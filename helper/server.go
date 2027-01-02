package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/gorilla/websocket"
	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

//go:embed viewer.html
var viewerHTML []byte

// Broadcaster empacota cada quadro codificado uma única vez e entrega os mesmos
// pacotes a todos que assistem aquela versão do vídeo (ver lanes.go).
type Broadcaster struct {
	api        *webrtc.API
	video      *pacedVideo // versão normal
	light      *pacedVideo // versão leve
	feed       atomic.Pointer[[]*viewer] // cópia de viewers para o envio, sem trava
	audioTrack *webrtc.TrackLocalStaticSample // nil = sem áudio

	mu      sync.Mutex
	viewers map[*viewer]struct{}

	// Chamado quando entra/sai alguém ou alguém troca de versão. total inclui a prévia de quem transmite
	// (liga o encoder); public é só quem está assistindo de verdade.
	onViewerCount func(total, public int)
	// Chamado quando um espectador de verdade pede keyframe (perdeu a imagem).
	// Devolve true se ligou mesmo um encoder novo.
	onKeyframeRequest func(l lane, who string) bool

	pointing atomic.Bool // quem assiste pode apontar (ver point.go)
	onPoint  func(name string, x, y float64)

	pliCount atomic.Int64
	info     func() any
}

type viewer struct {
	preview  bool
	name     string // nome de quem assiste (Tela 2.0+; vazio nas versões antigas)
	healthMu sync.Mutex
	health   ViewerHealth
	lastRR   time.Time
	// histórico de ping (últimos segundos) e sequências de leituras ruins
	rttHist                             []rttSample
	lossStreak, rttStreak, jitterStreak int
	id                                  int64
	pc                                  *webrtc.PeerConnection
	ws                                  *websocket.Conn
	wsMu                                sync.Mutex
	addr                                string
	track                               *webrtc.TrackLocalStaticRTP
	laneMu                              sync.Mutex
	lane                                laneState
	// só o splitter usa (uma goroutine)
	badTicks int
	goodFrom time.Time
	upWait   time.Duration
	// ping de quando a imagem nítida ligou, e leituras seguidas bem acima dele
	boostRTT  float64
	boostSlow int
	pointAt   time.Time // só o handleWS dele usa
	// pedidos de keyframe deste espectador (ver allowKeyframe/keyframeRestarted)
	kfMu        sync.Mutex
	kfRestarts  []time.Time // reinícios do encoder causados por ele
	kfMuteUntil time.Time
	kfMuteDur   time.Duration
	kfLastMute  time.Time
	kfIgnored   int
}

// allowKeyframe diz se um pedido de keyframe (PLI) deste espectador ainda pode
// reiniciar o encoder (falso durante uma pausa, ver keyframeRestarted).
func (v *viewer) allowKeyframe(now time.Time) bool {
	v.kfMu.Lock()
	defer v.kfMu.Unlock()
	if now.Before(v.kfMuteUntil) {
		v.kfIgnored++
		return false
	}
	if v.kfIgnored > 0 {
		log.Printf("espectador %d (%s): fim da pausa nos pedidos de keyframe (%d ignorados)", v.id, v.addr, v.kfIgnored)
		v.kfIgnored = 0
	}
	return true
}

// keyframeRestarted registra que um pedido deste espectador reiniciou o
// encoder. Se ele causou 3 reinícios em 12 s, o decoder dele está pedindo sem
// parar — caso real: placa NVIDIA mandando ~4 pedidos por segundo, o que
// reiniciava o encoder de quem transmite a cada 2 s, para todo mundo, por meia
// hora. Aí os pedidos dele ficam em pausa (30 s, dobrando se voltar a
// acontecer, até 5 min); ele segue com o keyframe automático a cada 4 s.
func (v *viewer) keyframeRestarted(now time.Time) {
	v.kfMu.Lock()
	defer v.kfMu.Unlock()
	keep := v.kfRestarts[:0]
	for _, t := range v.kfRestarts {
		if now.Sub(t) < 12*time.Second {
			keep = append(keep, t)
		}
	}
	v.kfRestarts = append(keep, now)
	if len(v.kfRestarts) < 3 {
		return
	}
	v.kfRestarts = v.kfRestarts[:0]
	if v.kfMuteDur == 0 || now.Sub(v.kfLastMute) > 2*time.Minute+v.kfMuteDur {
		v.kfMuteDur = 30 * time.Second
	} else if v.kfMuteDur < 5*time.Minute {
		v.kfMuteDur *= 2
	}
	v.kfLastMute = now
	v.kfMuteUntil = now.Add(v.kfMuteDur)
	log.Printf("espectador %d (%s) pede keyframe sem parar (3 reinícios em 12 s): pedidos dele em pausa por %v"+
		" (o PC dele pode não estar conseguindo decodificar; ele segue com o keyframe automático a cada 4 s)", v.id, v.addr, v.kfMuteDur)
}

func (v *viewer) send(msg any) error {
	v.wsMu.Lock()
	defer v.wsMu.Unlock()
	v.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return v.ws.WriteJSON(msg)
}

const h264Fmtp = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f"

// newRTC prepara o WebRTC (H.264 + Opus) preso aos endereços dados. icePort 0:
// porta qualquer (usado por quem só recebe).
func newRTC(zt []ZTAddr, icePort int) (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	fb := []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}, {Type: "goog-remb"}, {Type: "transport-cc"}}
	// O encoder gera perfil High sem B-frames. Oferecemos High, depois Main e
	// Baseline: qualquer decoder H.264 do Chromium decodifica esse fluxo.
	codecs := []webrtc.RTPCodecParameters{}
	for i, pl := range []string{"64001f", "4d001f", "42e01f"} {
		codecs = append(codecs, webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
				SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + pl, RTCPFeedback: fb},
			PayloadType: webrtc.PayloadType(102 + 2*i),
		})
	}
	for _, c := range codecs {
		if err := m.RegisterCodec(c, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
	}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1;stereo=1;sprop-stereo=1"},
		PayloadType:        111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}

	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}

	// Só a rede pedida (ZeroTier, ou a de casa para o celular): filtra
	// interfaces/IPs e usa UMA porta UDP para todo mundo (facilita o firewall).
	// Sem STUN/TURN, sem mDNS.
	ztNames := map[string]bool{}
	for _, z := range zt {
		ztNames[z.IfName] = true
	}
	ipOK := func(ip net.IP) bool {
		for _, z := range zt {
			if z.IP.Equal(ip) {
				return true
			}
		}
		return false
	}
	se := webrtc.SettingEngine{}
	se.SetInterfaceFilter(func(name string) bool { return ztNames[name] })
	se.SetIPFilter(ipOK)
	se.SetIncludeLoopbackCandidate(len(zt) > 0 && zt[0].IP.IsLoopback()) // só testes (-ip 127.0.0.1)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	var muxes []ice.UDPMux
	for _, z := range zt {
		if icePort == 0 {
			break
		}
		conn, err := retryListen(func() (*net.UDPConn, error) {
			return net.ListenUDP("udp4", &net.UDPAddr{IP: z.IP, Port: icePort})
		})
		if err != nil {
			return nil, fmt.Errorf("porta UDP %d em %s: %w", icePort, z.IP, err)
		}
		muxes = append(muxes, ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: conn}))
	}
	if len(muxes) > 0 {
		se.SetICEUDPMux(ice.NewMultiUDPMuxDefault(muxes...))
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)), nil
}

func newBroadcaster(zt []ZTAddr, icePort int) (*Broadcaster, error) {
	api, err := newRTC(zt, icePort)
	if err != nil {
		return nil, err
	}
	b := &Broadcaster{api: api, viewers: map[*viewer]struct{}{}}
	b.video = newPacedVideo(func(p *rtp.Packet, key bool) { b.fanout(laneMain, p, key) })
	b.light = newPacedVideo(func(p *rtp.Packet, key bool) { b.fanout(laneLight, p, key) })
	return b, nil
}

// EnableAudio cria a trilha Opus. Ela fica num "stream" separado do vídeo de
// propósito: assim o navegador de quem assiste não atrasa a imagem para
// sincronizar com o som (o mouse ficava bem mais lento). O caminho do áudio é
// curto, então a diferença entre som e imagem fica pequena.
// Precisa ser chamado antes dos espectadores chegarem.
func (b *Broadcaster) EnableAudio() error {
	t, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2,
			SDPFmtpLine: "minptime=10;useinbandfec=1;stereo=1;sprop-stereo=1"},
		"audio", "tela-audio")
	if err != nil {
		return err
	}
	b.audioTrack = t
	return nil
}

func (b *Broadcaster) WriteAudio(packet []byte) {
	if b.audioTrack != nil {
		_ = b.audioTrack.WriteSample(media.Sample{Data: packet, Duration: opusFrame})
	}
}

// Health devolve a saúde de cada espectador conectado, calculada a partir dos
// relatórios RTCP (Receiver Report) que o navegador dele manda.
func (b *Broadcaster) Health() []ViewerHealth {
	b.mu.Lock()
	vs := make([]*viewer, 0, len(b.viewers))
	for v := range b.viewers {
		vs = append(vs, v)
	}
	b.mu.Unlock()
	out := []ViewerHealth{}
	for _, v := range vs {
		if v.preview || v.pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
			continue
		}
		ln := v.laneNow().cur
		v.healthMu.Lock()
		if !v.lastRR.IsZero() && time.Since(v.lastRR) < 6*time.Second {
			v.evaluateLocked()
			v.health.Who = v.addr
			h := v.health
			h.v, h.Light = v, ln == laneLight
			h.Congested = h.Congested || fakeWeak(v.name, ln)
			out = append(out, h)
		} else if !v.lastRR.IsZero() {
			// Parou de mandar relatórios: a rede dele está muito ruim.
			h := v.health
			h.Who = v.addr
			h.Congested = true
			h.v, h.Light = v, ln == laneLight
			out = append(out, h)
		}
		v.healthMu.Unlock()
	}
	return out
}

// Goodbye avisa todos os espectadores que a transmissão terminou (de propósito),
// para o app deles mostrar "A transmissão terminou" na hora.
func (b *Broadcaster) Goodbye() {
	b.mu.Lock()
	vs := make([]*viewer, 0, len(b.viewers))
	for v := range b.viewers {
		vs = append(vs, v)
	}
	b.mu.Unlock()
	for _, v := range vs {
		_ = v.send(map[string]any{"type": "end"})
	}
}

// ViewerCount conta todas as conexões (inclusive a prévia de quem transmite).
func (b *Broadcaster) ViewerCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.viewers)
}

// PublicViewerCount conta só quem está assistindo de verdade.
func (b *Broadcaster) PublicViewerCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.publicLocked()
}

// PublicViewerNames: os nomes de quem está assistindo (sem a prévia), em ordem
// de chegada. Quem usa uma versão antiga do Tela não manda nome: vem "".
func (b *Broadcaster) PublicViewerNames() []string {
	b.mu.Lock()
	vs := make([]*viewer, 0, len(b.viewers))
	for v := range b.viewers {
		if !v.preview {
			vs = append(vs, v)
		}
	}
	b.mu.Unlock()
	sort.Slice(vs, func(i, j int) bool { return vs[i].id < vs[j].id })
	names := make([]string, len(vs))
	for i, v := range vs {
		names[i] = v.name
	}
	return names
}

// LightViewerNames: quem está recebendo a versão leve agora.
func (b *Broadcaster) LightViewerNames() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	names := []string{}
	for v := range b.viewers {
		if !v.preview && v.laneNow().cur == laneLight {
			names = append(names, v.name)
		}
	}
	sort.Strings(names)
	return names
}

func cleanViewerName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > 32 {
		s = string(r[:32])
	}
	return s
}

func (b *Broadcaster) publicLocked() int {
	n := 0
	for v := range b.viewers {
		if !v.preview {
			n++
		}
	}
	return n
}

var viewerSeq atomic.Int64

// retryListen tenta abrir a porta por até 3 s: ao parar e transmitir de novo
// logo em seguida, o helper anterior ainda pode estar soltando a porta.
func retryListen[T any](open func() (T, error)) (T, error) {
	var v T
	var err error
	for i := 0; i < 15; i++ {
		if v, err = open(); err == nil {
			return v, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return v, err
}

var upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

func (b *Broadcaster) handleWS(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	pc, err := b.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		log.Printf("peerconnection: %v", err)
		return
	}
	v := &viewer{id: viewerSeq.Add(1), pc: pc, ws: ws, addr: r.RemoteAddr,
		// ?preview=1: é quem transmite vendo a própria transmissão no app. Não conta
		// como espectador nem influencia o ajuste de qualidade.
		preview: r.URL.Query().Get("preview") == "1",
		name:    cleanViewerName(r.URL.Query().Get("name"))}
	defer b.removeViewer(v)

	v.track, err = webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: h264Fmtp},
		"video", "tela-video")
	if err != nil {
		log.Printf("trilha de vídeo: %v", err)
		return
	}
	tr, err := pc.AddTransceiverFromTrack(v.track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		log.Printf("addtrack: %v", err)
		return
	}
	go safe("relatórios do espectador", func() { b.readRTCP(v, tr.Sender()) })
	if b.audioTrack != nil {
		atr, err := pc.AddTransceiverFromTrack(b.audioTrack, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
		if err != nil {
			log.Printf("addtrack áudio: %v", err)
			return
		}
		go func() { // o RTCP do áudio precisa ser lido para os interceptors funcionarem
			for {
				if _, _, err := atr.Sender().ReadRTCP(); err != nil {
					return
				}
			}
		}()
	}

	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		log.Printf("espectador %d (%s %q): %s", v.id, v.addr, v.name, s)
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			ws.Close()
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return
	}
	gather := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		return
	}
	select {
	case <-gather:
	case <-time.After(3 * time.Second):
	}
	b.addViewer(v)
	if err := v.send(map[string]any{"type": "offer", "sdp": pc.LocalDescription().SDP, "info": b.infoSnapshot(),
		"pointing": b.pointing.Load()}); err != nil {
		return
	}

	for {
		var msg struct {
			Type      string                   `json:"type"`
			SDP       string                   `json:"sdp"`
			Candidate *webrtc.ICECandidateInit `json:"candidate"`
			X         float64                  `json:"x"`
			Y         float64                  `json:"y"`
		}
		// Sem prazo de leitura: quem detecta queda é o próprio WebRTC
		// (estado "failed" fecha o WebSocket).
		if err := ws.ReadJSON(&msg); err != nil {
			return
		}
		switch msg.Type {
		case "answer":
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: msg.SDP}); err != nil {
				log.Printf("answer inválida: %v", err)
				return
			}
			for _, c := range tr.Sender().GetParameters().Codecs {
				log.Printf("espectador %d: codec %s %s", v.id, c.MimeType, c.SDPFmtpLine)
			}
			for _, line := range strings.Split(msg.SDP, "\n") {
				if strings.Contains(line, "profile-level-id") {
					log.Printf("espectador %d aceita: %s", v.id, strings.TrimSpace(line))
				}
			}
		case "candidate":
			if msg.Candidate != nil {
				_ = pc.AddICECandidate(*msg.Candidate)
			}
		case "point":
			b.point(v, msg.X, msg.Y, time.Now())
		case "ping":
			_ = v.send(map[string]any{"type": "pong", "info": b.infoSnapshot()})
		}
	}
}

func (b *Broadcaster) infoSnapshot() any {
	if b.info == nil {
		return nil
	}
	return b.info()
}

func (b *Broadcaster) readRTCP(v *viewer, s *webrtc.RTPSender) {
	var videoSSRC webrtc.SSRC
	if enc := s.GetParameters().Encodings; len(enc) > 0 {
		videoSSRC = enc[0].SSRC
	}
	for {
		pkts, _, err := s.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range pkts {
			switch p := p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				// Espectador perdeu a imagem: pede um keyframe na hora (ver
				// encoderCtl.RequestKeyframe). A prévia de quem transmite não pede —
				// um engasgo no PC dele não deve forçar um quadro pesado para todos.
				b.pliCount.Add(1)
				if !v.preview && b.onKeyframeRequest != nil && v.allowKeyframe(time.Now()) {
					if b.onKeyframeRequest(v.laneNow().cur, fmt.Sprintf("espectador %d (%s)", v.id, v.addr)) {
						v.keyframeRestarted(time.Now())
					}
				}
			case *rtcp.ReceiverReport:
				for _, r := range p.Reports {
					if videoSSRC == 0 || webrtc.SSRC(r.SSRC) == videoSSRC {
						v.updateHealth(r)
					}
				}
			case *rtcp.SenderReport:
				for _, r := range p.Reports {
					if videoSSRC == 0 || webrtc.SSRC(r.SSRC) == videoSSRC {
						v.updateHealth(r)
					}
				}
			}
		}
	}
}

// updateHealth guarda perda e ping a partir de um bloco de Receiver Report.
// Ping = agora − LSR − DLSR (em unidades de 1/65536 s, formato NTP compacto).
func (v *viewer) updateHealth(r rtcp.ReceptionReport) {
	v.healthMu.Lock()
	defer v.healthMu.Unlock()
	now := time.Now()
	v.lastRR = now
	v.health.Loss = float64(r.FractionLost) / 256
	v.health.Jitter = float64(r.Jitter) / 90000 // em unidades de 1/90000 s (vídeo)
	v.health.HaveLSR = r.LastSenderReport != 0
	if r.LastSenderReport != 0 {
		rtt := float64(ntpCompact(now)-r.LastSenderReport-r.Delay) / 65536
		if rtt >= 0 && rtt < 10 {
			v.health.RTT = rtt
			v.rttHist = append(v.rttHist, rttSample{now, rtt})
			// guarda só os últimos 10 s
			i := 0
			for i < len(v.rttHist) && now.Sub(v.rttHist[i].at) > 10*time.Second {
				i++
			}
			v.rttHist = v.rttHist[i:]
		}
	}
}

type rttSample struct {
	at  time.Time
	rtt float64
}

// evaluateLocked decide se este espectador está com problema de rede.
//   - Perda de pacotes é o sinal principal: acima de 5% em 2 leituras seguidas
//     (ou acima de 15% de uma vez).
//   - Chegada irregular dos pacotes (jitter) acima de 30 ms por 3 leituras
//     seguidas (6 s): é o sinal de conexão entupida (fila no roteador), que
//     trava a imagem mesmo sem perder pacotes. Trocar de caminho não causa isso.
//   - Ping só conta se SUBIR em relação aos últimos 6 s e ficar alto por 5
//     leituras seguidas (10 s). Quando o ZeroTier troca de caminho (direto ↔
//     retransmitido), o ping muda de patamar e fica estável: isso não é
//     congestionamento e não deve derrubar a qualidade.
func (v *viewer) evaluateLocked() {
	h := &v.health
	base := 0.0
	cut := time.Now().Add(-6 * time.Second)
	for _, s := range v.rttHist {
		if s.at.After(cut) && (base == 0 || s.rtt < base) {
			base = s.rtt
		}
	}
	h.BaseRTT = base
	if h.Loss > 0.05 {
		v.lossStreak++
	} else {
		v.lossStreak = 0
	}
	if base > 0 && h.RTT > base+math.Max(0.15, base*0.5) {
		v.rttStreak++
	} else {
		v.rttStreak = 0
	}
	if h.Jitter > 0.03 {
		v.jitterStreak++
	} else {
		v.jitterStreak = 0
	}
	h.Congested = h.Loss > 0.15 || v.lossStreak >= 2 || v.rttStreak >= 5 || v.jitterStreak >= 3
}

func ntpCompact(t time.Time) uint32 {
	// segundos desde 1900 (16 bits baixos) + fração (16 bits altos)
	const ntpEpochOffset = 2208988800
	secs := uint64(t.Unix()) + ntpEpochOffset
	frac := uint64(t.Nanosecond()) * (1 << 32) / 1e9
	return uint32((secs&0xffff)<<16 | (frac>>16)&0xffff)
}

func (b *Broadcaster) addViewer(v *viewer) {
	b.mu.Lock()
	b.viewers[v] = struct{}{}
	b.refeedLocked()
	b.mu.Unlock()
	b.changed()
}

func (b *Broadcaster) refeedLocked() {
	vs := make([]*viewer, 0, len(b.viewers))
	for v := range b.viewers {
		vs = append(vs, v)
	}
	b.feed.Store(&vs)
}

// changed avisa que mudou quem assiste, ou quem está em qual versão.
func (b *Broadcaster) changed() {
	b.mu.Lock()
	total, public := len(b.viewers), b.publicLocked()
	b.mu.Unlock()
	if b.onViewerCount != nil {
		b.onViewerCount(total, public)
	}
}

func (b *Broadcaster) removeViewer(v *viewer) {
	v.pc.Close()
	b.mu.Lock()
	_, ok := b.viewers[v]
	delete(b.viewers, v)
	b.refeedLocked()
	b.mu.Unlock()
	if ok {
		b.changed()
	}
}

// serveHTTP escuta só nos IPs do ZeroTier.
func (b *Broadcaster) serveHTTP(ctx context.Context, zt []ZTAddr, port int, extra map[string]http.HandlerFunc) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", b.handleWS)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(viewerHTML)
	})
	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		json.NewEncoder(w).Encode(b.infoSnapshot())
	})
	for p, h := range extra {
		mux.HandleFunc(p, h)
	}
	errc := make(chan error, len(zt))
	var servers []*http.Server
	for _, z := range zt {
		addr := net.JoinHostPort(z.IP.String(), fmt.Sprint(port))
		ln, err := retryListen(func() (net.Listener, error) { return net.Listen("tcp4", addr) })
		if err != nil {
			return fmt.Errorf("escutar %s: %w", addr, err)
		}
		srv := &http.Server{Handler: mux}
		servers = append(servers, srv)
		go func() { errc <- srv.Serve(ln) }()
		log.Printf("sinalização em http://%s/", addr)
	}
	go func() {
		<-ctx.Done()
		for _, s := range servers {
			s.Close()
		}
	}()
	return nil
}
