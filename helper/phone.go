package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// "Ver no celular": o celular não está no ZeroTier, só no Wi-Fi de casa. Este
// processo recebe a transmissão do amigo pelo ZeroTier, como qualquer
// espectador, e repassa os mesmos pacotes para o celular pela rede de casa.
// Nada é decodificado nem convertido, então pesa quase nada.
//
// O celular acha o PC perguntando "TELA-CEL?1" em broadcast na rede de casa e
// conversa por um WebSocket. Na primeira vez a pessoa digita o código que o Tela
// mostra; o celular guarda a chave que recebe e não pergunta de novo.
//
//	celular -> PC: {type:"hello",key} ou {type:"pair",code,device}
//	PC -> celular: {type:"ok",key,pc} ou {type:"denied"}; depois {type:"live",list}
//	celular -> PC: {type:"watch",id} (numa conexão só para isso)
//	PC -> celular: {type:"offer",sdp,pointing,light}, {type:"net",rtt}, {type:"end"}
//	apontar (ver point.go): {type:"point",x,y} do celular vai para o amigo;
//	{type:"point"|"pointing"|"lane"} do amigo vão para o celular como chegam
const (
	phonePort      = 47810 // TCP: conversa | UDP: vídeo e som
	phoneDiscovery = 47811 // UDP: "cadê o Tela?"
	phoneQuery     = "TELA-CEL?1"
)

type phoneHub struct {
	down, up *webrtc.API // celular (rede de casa) e amigos (ZeroTier)

	mu      sync.Mutex
	key     string
	code    string
	name    string // nome da pessoa: aparece para o amigo como "Fulano (celular)"
	list    []Announcement
	clients map[*phoneClient]struct{}
	relays  map[string]*relay

	pairMu sync.Mutex // um código por vez: não dá para tentar vários em paralelo
	wrong  int
}

type phoneClient struct {
	ws   *websocket.Conn
	wsMu sync.Mutex
	addr string
	list bool // recebe a lista "ao vivo" (falso: conexão de assistir)
}

func (c *phoneClient) send(msg any) error {
	c.wsMu.Lock()
	defer c.wsMu.Unlock()
	c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return c.ws.WriteJSON(msg)
}

// keyID identifica a chave sem revelá-la: o celular sabe qual das que guardou
// é a deste PC (ou que precisa de um código novo).
func keyID(key string) string {
	s := sha256.Sum256([]byte("tela-cel:" + key))
	return hex.EncodeToString(s[:6])
}

func newPairCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func runPhone(watchStdin bool, manualIP string) error {
	lan, err := findLAN()
	if manualIP != "" {
		lan, err = manualZT(manualIP), nil // testes
	}
	if err != nil {
		return err
	}
	if len(lan) == 0 {
		return errors.New("no_lan")
	}
	zt, _ := findZeroTier()
	if manualIP != "" {
		zt = lan
	}
	if len(zt) == 0 {
		return errors.New("no_zerotier")
	}
	h := &phoneHub{code: newPairCode(), clients: map[*phoneClient]struct{}{}, relays: map[string]*relay{}}
	if h.down, err = newRTC(lan, phonePort); err != nil {
		return err
	}
	if h.up, err = newRTC(zt, 0); err != nil {
		return err
	}

	ready := make(chan struct{})
	var once sync.Once
	ctx := mainContext(watchStdin, func(line string) {
		var c struct {
			Cmd  string         `json:"cmd"`
			Key  string         `json:"key"`
			Name string         `json:"name"`
			List []Announcement `json:"list"`
		}
		if json.Unmarshal([]byte(line), &c) != nil {
			log.Print("comando do app inválido")
			return
		}
		switch c.Cmd {
		case "init": // chave trocada: derruba quem usava a antiga
			h.mu.Lock()
			changed := h.key != "" && h.key != c.Key
			h.key, h.name = c.Key, cleanViewerName(c.Name)
			h.mu.Unlock()
			if changed {
				h.dropAll()
			}
			if c.Key != "" {
				once.Do(func() { close(ready) })
			}
		case "live":
			h.setLive(c.List)
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
		return nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/cel", h.handle)
	ips := []string{}
	for _, l := range lan {
		addr := net.JoinHostPort(l.IP.String(), strconv.Itoa(phonePort))
		ln, err := retryListen(func() (net.Listener, error) { return net.Listen("tcp4", addr) })
		if err != nil {
			return err
		}
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		go srv.Serve(ln)
		ips = append(ips, l.IP.String())
	}
	if err := h.answerDiscovery(ctx, lan); err != nil {
		return err
	}
	log.Printf("celular: esperando em %s, porta %d", strings.Join(ips, ", "), phonePort)
	emit("phone", map[string]any{"ok": true, "code": h.code, "ips": ips, "port": phonePort})

	// O roteador pode dar outro endereço ao PC, e o ZeroTier pode cair e voltar:
	// sai, e o app liga de novo já com os endereços certos.
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			h.dropAll()
			return nil
		case <-tick.C:
			if manualIP != "" {
				continue
			}
			l, err1 := findLAN()
			z, err2 := findZeroTier()
			if err1 == nil && err2 == nil && len(l) > 0 && len(z) > 0 && (ztSig(l) != ztSig(lan) || ztSig(z) != ztSig(zt)) {
				return fmt.Errorf("a rede mudou (%s | %s)", ztSig(l), ztSig(z))
			}
		}
	}
}

func (h *phoneHub) answerDiscovery(ctx context.Context, lan []ZTAddr) error {
	lc := net.ListenConfig{Control: broadcastSock}
	host := "0.0.0.0"
	if lan[0].IP.IsLoopback() {
		host = "127.0.0.1" // testes: sem abrir nada na rede
	}
	pc, err := lc.ListenPacket(ctx, "udp4", net.JoinHostPort(host, strconv.Itoa(phoneDiscovery)))
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); pc.Close() }()
	go safe("busca do celular", func() {
		buf := make([]byte, 64)
		for {
			n, from, err := pc.ReadFrom(buf)
			if ctx.Err() != nil {
				return
			}
			src, ok := from.(*net.UDPAddr)
			if err != nil || !ok || string(buf[:n]) != phoneQuery || ztFor(lan, src.IP) == nil {
				continue
			}
			h.mu.Lock()
			b, _ := json.Marshal(map[string]any{"tela": 1, "id": keyID(h.key), "pc": h.name, "port": phonePort})
			h.mu.Unlock()
			pc.WriteTo(b, src)
		}
	})
	return nil
}

func (h *phoneHub) setLive(list []Announcement) {
	h.mu.Lock()
	h.list = list
	h.mu.Unlock()
	h.publish()
}

// publicList: o que o celular precisa saber (sem os endereços do ZeroTier).
func (h *phoneHub) publicListLocked() []map[string]any {
	out := []map[string]any{}
	for _, a := range h.list {
		out = append(out, map[string]any{"id": a.ID, "name": a.Name, "title": a.Title,
			"width": a.Width, "height": a.Height, "fps": a.FPS, "viewers": a.Viewers, "self": a.Self})
	}
	return out
}

func (h *phoneHub) publish() {
	h.mu.Lock()
	msg := map[string]any{"type": "live", "list": h.publicListLocked()}
	var cs []*phoneClient
	for c := range h.clients {
		if c.list {
			cs = append(cs, c)
		}
	}
	h.mu.Unlock()
	for _, c := range cs {
		go c.send(msg) // um celular travado não segura os outros
	}
}

func (h *phoneHub) dropAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.ws.Close()
	}
}

func (h *phoneHub) emitCount() {
	h.mu.Lock()
	n := 0
	for c := range h.clients {
		if c.list {
			n++
		}
	}
	h.mu.Unlock()
	emit("phones", map[string]any{"count": n})
}

// pair confere o código. Errou: espera 1 s; 5 erros: código novo.
func (h *phoneHub) pair(code string) (key string, ok bool) {
	h.pairMu.Lock()
	defer h.pairMu.Unlock()
	h.mu.Lock()
	want, key := h.code, h.key
	h.mu.Unlock()
	if subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
		h.wrong = 0
		h.renewCode() // cada código vale para um celular
		return key, true
	}
	time.Sleep(time.Second)
	if h.wrong++; h.wrong >= 5 {
		h.wrong = 0
		h.renewCode()
	}
	return "", false
}

func (h *phoneHub) renewCode() {
	c := newPairCode()
	h.mu.Lock()
	h.code = c
	h.mu.Unlock()
	emit("phone-code", map[string]any{"code": c})
}

type phoneMsg struct {
	Type   string  `json:"type"`
	Key    string  `json:"key"`
	Code   string  `json:"code"`
	Device string  `json:"device"`
	ID     string  `json:"id"`
	SDP    string  `json:"sdp"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
}

func (h *phoneHub) handle(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(256 << 10)
	c := &phoneClient{ws: ws, addr: r.RemoteAddr}

	// Primeira mensagem: chave guardada ou código digitado.
	var m phoneMsg
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	if ws.ReadJSON(&m) != nil {
		return
	}
	h.mu.Lock()
	key, name := h.key, h.name
	h.mu.Unlock()
	switch {
	case m.Type == "hello" && subtle.ConstantTimeCompare([]byte(m.Key), []byte(key)) == 1:
	case m.Type == "pair":
		k, ok := h.pair(m.Code)
		if !ok {
			log.Printf("celular: código errado (%s)", c.addr)
			c.send(map[string]any{"type": "denied", "reason": "code"})
			return
		}
		key = k
		log.Printf("celular: %q ligado a este PC (%s)", cleanViewerName(m.Device), c.addr)
	default:
		c.send(map[string]any{"type": "denied", "reason": "key"})
		return
	}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
		if c.list {
			h.emitCount()
		}
	}()
	if c.send(map[string]any{"type": "ok", "key": key, "id": keyID(key), "pc": name}) != nil {
		return
	}

	// Celular saiu do Wi-Fi ou apagou a tela: sem resposta por 20 s, fecha.
	alive := func(string) error { return ws.SetReadDeadline(time.Now().Add(20 * time.Second)) }
	alive("")
	ws.SetPongHandler(alive)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(3*time.Second)) != nil {
					ws.Close()
					return
				}
			}
		}
	}()

	for {
		m = phoneMsg{}
		if ws.ReadJSON(&m) != nil {
			return
		}
		switch m.Type {
		case "list":
			h.mu.Lock()
			c.list = true
			msg := map[string]any{"type": "live", "list": h.publicListLocked()}
			h.mu.Unlock()
			c.send(msg)
			h.emitCount()
		case "watch":
			h.watch(c, m.ID)
			return
		}
	}
}

// watch entrega uma transmissão a um celular até um dos lados sair.
func (h *phoneHub) watch(c *phoneClient, id string) {
	rl := h.join(id)
	if rl == nil {
		c.send(map[string]any{"type": "end"})
		return
	}
	defer h.leave(rl)
	select {
	case <-rl.ready:
	case <-rl.done:
		if rl.ended.Load() {
			c.send(map[string]any{"type": "end"})
		}
		return
	}

	pc, err := h.down.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		log.Printf("celular: %v", err)
		return
	}
	defer pc.Close()
	tracks := []*webrtc.TrackLocalStaticRTP{rl.video}
	if rl.hasAudio {
		tracks = append(tracks, rl.audio)
	}
	for i, t := range tracks {
		tr, err := pc.AddTransceiverFromTrack(t, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
		if err != nil {
			log.Printf("celular: %v", err)
			return
		}
		video := i == 0
		go safe("relatórios do celular", func() {
			for {
				pkts, _, err := tr.Sender().ReadRTCP()
				if err != nil {
					return
				}
				for _, p := range pkts {
					switch p.(type) {
					case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
						if video {
							rl.askKeyframe()
						}
					}
				}
			}
		})
	}
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		log.Printf("celular %s assistindo %s: %s", c.addr, rl.label, s)
		switch s {
		case webrtc.PeerConnectionStateConnected:
			rl.askKeyframe()
		case webrtc.PeerConnectionStateFailed:
			c.ws.Close()
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return
	}
	gather := webrtc.GatheringCompletePromise(pc)
	if pc.SetLocalDescription(offer) != nil {
		return
	}
	select {
	case <-gather:
	case <-time.After(3 * time.Second):
	}
	// Entra na lista antes de mandar a oferta: um aviso que chegar nesse meio
	// tempo repete o que a oferta já diz, mas não se perde.
	rl.add(c)
	defer rl.remove(c)
	if c.send(map[string]any{"type": "offer", "sdp": pc.LocalDescription().SDP, "pointing": rl.pointing.Load(), "light": rl.light.Load()}) != nil {
		return
	}

	gone := make(chan struct{})
	defer close(gone)
	go func() {
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-gone:
				return
			case <-rl.done: // o amigo parou ou a conexão com ele caiu
				if rl.ended.Load() {
					c.send(map[string]any{"type": "end"})
				}
				c.ws.Close()
				return
			case <-t.C:
				// O ping com o amigo (não o do Wi-Fi) decide quanto o celular
				// segura o vídeo, como no Tela do PC.
				if ms, ok := rl.rtt(); ok {
					c.send(map[string]any{"type": "net", "rtt": ms})
				}
			}
		}
	}()
	for {
		var m phoneMsg
		if c.ws.ReadJSON(&m) != nil {
			return
		}
		if m.Type == "point" && rl.pointing.Load() {
			// Para o amigo é um espectador só ("Fulano (celular)"), e ele não devolve
			// o ponto a quem apontou: os outros celulares da casa recebem daqui.
			rl.say(map[string]any{"type": "point", "x": m.X, "y": m.Y})
			rl.tell(c, map[string]any{"type": "point", "name": rl.who, "x": m.X, "y": m.Y})
		}
		if m.Type == "answer" {
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: m.SDP}); err != nil {
				log.Printf("celular: resposta inválida: %v", err)
				return
			}
		}
	}
}

// relay é UMA conexão com um amigo, dividida por todos os celulares que assistem
// a ele: o amigo envia o vídeo uma vez só para eles.
type relay struct {
	id, label    string
	who          string // como o amigo nos vê
	video, audio *webrtc.TrackLocalStaticRTP
	hasAudio     bool          // vale depois de ready
	ready        chan struct{} // o amigo respondeu
	done         chan struct{} // acabou
	ended        atomic.Bool   // acabou porque ele parou de transmitir
	stop         context.CancelFunc
	refs         int // com h.mu

	pc      atomic.Pointer[webrtc.PeerConnection]
	ssrc    atomic.Uint32
	pliMu   sync.Mutex
	lastPLI time.Time

	pointing, light atomic.Bool // o amigo deixa apontar; estamos na versão leve

	wsMu   sync.Mutex // protege ws (um escritor por vez) e phones
	ws     *websocket.Conn
	phones map[*phoneClient]struct{}
}

// say manda uma mensagem ao amigo.
func (rl *relay) say(msg any) error {
	rl.wsMu.Lock()
	defer rl.wsMu.Unlock()
	if rl.ws == nil {
		return errors.New("sem conexão")
	}
	rl.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return rl.ws.WriteJSON(msg)
}

func (rl *relay) add(c *phoneClient) {
	rl.wsMu.Lock()
	defer rl.wsMu.Unlock()
	rl.phones[c] = struct{}{}
}

func (rl *relay) remove(c *phoneClient) {
	rl.wsMu.Lock()
	defer rl.wsMu.Unlock()
	delete(rl.phones, c)
}

// tell manda uma mensagem aos celulares que assistem, menos um.
func (rl *relay) tell(except *phoneClient, msg any) {
	rl.wsMu.Lock()
	defer rl.wsMu.Unlock()
	for c := range rl.phones {
		if c != except {
			go c.send(msg)
		}
	}
}

func (h *phoneHub) join(id string) *relay {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rl := h.relays[id]; rl != nil {
		select {
		case <-rl.done:
		default:
			rl.refs++
			return rl
		}
	}
	i := slices.IndexFunc(h.list, func(a Announcement) bool { return a.ID == id })
	if i < 0 {
		return nil
	}
	a := h.list[i]
	v, err1 := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: h264Fmtp}, "video", "tela-video")
	s, err2 := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2,
		SDPFmtpLine: "minptime=10;useinbandfec=1;stereo=1;sprop-stereo=1"}, "audio", "tela-audio")
	if err1 != nil || err2 != nil {
		log.Printf("celular: %v %v", err1, err2)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	who := strings.TrimSpace(h.name + " (celular)")
	rl := &relay{id: id, label: label(a), who: who, phones: map[*phoneClient]struct{}{}, video: v, audio: s, ready: make(chan struct{}), done: make(chan struct{}), stop: cancel, refs: 1}
	h.relays[id] = rl
	go func() {
		defer close(rl.done)
		defer cancel()
		if err := safeErr("repasse para o celular", func() error { return rl.run(ctx, h.up, a, who) }); err != nil && ctx.Err() == nil {
			log.Printf("celular: conexão com %s: %v", rl.label, err)
		}
	}()
	return rl
}

// leave: saiu o último celular. Espera 3 s antes de desligar do amigo, porque
// girar a tela ou reconectar volta logo em seguida.
func (h *phoneHub) leave(rl *relay) {
	h.mu.Lock()
	rl.refs--
	last := rl.refs == 0
	h.mu.Unlock()
	if !last {
		return
	}
	time.AfterFunc(3*time.Second, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if rl.refs == 0 {
			rl.stop()
			if h.relays[rl.id] == rl {
				delete(h.relays, rl.id)
			}
		}
	})
}

func (rl *relay) run(ctx context.Context, api *webrtc.API, a Announcement, who string) error {
	ips := a.IPs
	if len(ips) == 0 {
		ips = []string{a.IP}
	}
	var ws *websocket.Conn
	var err error
	for _, ip := range ips {
		u := url.URL{Scheme: "ws", Host: net.JoinHostPort(ip, strconv.Itoa(a.Port)), Path: "/ws", RawQuery: url.Values{"name": {who}}.Encode()}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ws, _, err = websocket.DefaultDialer.DialContext(dctx, u.String(), nil)
		cancel()
		if err == nil {
			break
		}
	}
	if err != nil {
		return err
	}
	defer ws.Close()
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer pc.Close()
	rl.pc.Store(pc)
	rl.wsMu.Lock()
	rl.ws = ws
	rl.wsMu.Unlock()
	unhook := context.AfterFunc(ctx, func() { ws.Close() })
	defer unhook()

	pc.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		out := rl.audio
		if t.Kind() == webrtc.RTPCodecTypeVideo {
			out = rl.video
			rl.ssrc.Store(uint32(t.SSRC()))
		}
		safe("repasse de "+t.Kind().String(), func() {
			for {
				p, _, err := t.ReadRTP()
				if err != nil {
					return
				}
				// Mesma numeração do amigo: um pacote perdido continua faltando para o
				// celular, e o reenvio que chegar depois encaixa no lugar certo. As
				// extensões são daquela conexão e não valem nesta.
				p.Extension, p.Extensions, p.ExtensionProfile = false, nil, 0
				p.Padding, p.PaddingSize = false, 0
				_ = out.WriteRTP(p)
			}
		})
	})
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		log.Printf("celular: recebendo de %s: %s", rl.label, s)
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			ws.Close()
		}
	})
	for {
		var m struct {
			Type     string  `json:"type"`
			SDP      string  `json:"sdp"`
			Pointing bool    `json:"pointing"`
			On       bool    `json:"on"`
			Light    bool    `json:"light"`
			Name     string  `json:"name"`
			X        float64 `json:"x"`
			Y        float64 `json:"y"`
		}
		if err := ws.ReadJSON(&m); err != nil {
			return err
		}
		switch m.Type {
		case "end":
			rl.ended.Store(true)
			return nil
		case "pointing":
			rl.pointing.Store(m.On)
			rl.tell(nil, map[string]any{"type": "pointing", "on": m.On})
		case "point":
			rl.tell(nil, map[string]any{"type": "point", "name": m.Name, "x": m.X, "y": m.Y})
		case "lane":
			rl.light.Store(m.Light)
			rl.tell(nil, map[string]any{"type": "lane", "light": m.Light})
		case "offer":
			rl.pointing.Store(m.Pointing)
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: m.SDP}); err != nil {
				return err
			}
			ans, err := pc.CreateAnswer(nil)
			if err != nil {
				return err
			}
			gather := webrtc.GatheringCompletePromise(pc)
			if err := pc.SetLocalDescription(ans); err != nil {
				return err
			}
			select {
			case <-gather:
			case <-time.After(3 * time.Second):
			}
			if err := rl.say(map[string]any{"type": "answer", "sdp": pc.LocalDescription().SDP}); err != nil {
				return err
			}
			rl.hasAudio = bytes.Contains([]byte(m.SDP), []byte("m=audio"))
			close(rl.ready)
		}
	}
}

// askKeyframe pede uma imagem inteira ao amigo, no máximo uma vez por segundo:
// cada pedido faz o Tela dele religar o encoder.
func (rl *relay) askKeyframe() {
	pc, ssrc := rl.pc.Load(), rl.ssrc.Load()
	if pc == nil || ssrc == 0 {
		return
	}
	rl.pliMu.Lock()
	defer rl.pliMu.Unlock()
	if time.Since(rl.lastPLI) < time.Second {
		return
	}
	rl.lastPLI = time.Now()
	_ = pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}})
}

// rtt: ping com o amigo, em ms.
func (rl *relay) rtt() (int, bool) {
	pc := rl.pc.Load()
	if pc == nil {
		return 0, false
	}
	for _, s := range pc.GetStats() {
		if p, ok := s.(webrtc.ICECandidatePairStats); ok && p.Nominated && p.CurrentRoundTripTime > 0 {
			return int(p.CurrentRoundTripTime * 1000), true
		}
	}
	return 0, false
}
