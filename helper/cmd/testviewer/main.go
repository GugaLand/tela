// testviewer: espectador sintético para testes. Conecta via WebSocket, recebe
// o vídeo pelo WebRTC e mede quadros, bitrate e keyframes.
//
//	go run ./cmd/testviewer -url ws://<IP-ZeroTier>:47800/ws -n 3 -t 10
package main

import (
	"flag"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

var freezeAfter, pliEvery time.Duration

type result struct {
	id         int
	firstFrame time.Duration
	frames     int64
	bytes      int64
	keyframes  int64
	lost       int64
	maxGap     time.Duration
	audioPkts  int64
	pliWaits   []time.Duration
	audioBytes int64
	sizes      map[string]int
	err        error
}

func main() {
	url := flag.String("url", "", "endereço de sinalização, ex.: ws://<IP-ZeroTier>:47800/ws")
	n := flag.Int("n", 1, "número de espectadores simultâneos")
	dur := flag.Duration("t", 10*time.Second, "duração")
	freeze := flag.Duration("freeze", 0, "espectador 1 para de ler o vídeo depois desse tempo (simula PC/rede travada)")
	pli := flag.Duration("pli", 0, "espectador 1 pede keyframe (PLI) a cada intervalo e mede quanto demora")
	flag.Parse()
	freezeAfter = *freeze
	pliEvery = *pli
	if *url == "" {
		log.Fatal("informe -url ws://<IP-ZeroTier>:47800/ws")
	}

	var wg sync.WaitGroup
	results := make([]*result, *n)
	for i := 0; i < *n; i++ {
		results[i] = &result{id: i + 1}
		wg.Add(1)
		go func(r *result) { defer wg.Done(); r.err = run(*url, *dur, r) }(results[i])
	}
	wg.Wait()
	for _, r := range results {
		if r.err != nil {
			fmt.Printf("espectador %d: ERRO %v\n", r.id, r.err)
			continue
		}
		secs := dur.Seconds() - r.firstFrame.Seconds()
		fmt.Printf("espectador %d: 1º quadro em %v | %d quadros (%.1f fps) | %.2f Mbps | %d keyframes | %d pacotes perdidos | maior intervalo entre quadros %v\n",
			r.id, r.firstFrame.Round(time.Millisecond), r.frames, float64(r.frames)/secs,
			float64(r.bytes)*8/secs/1e6, r.keyframes, r.lost, r.maxGap.Round(time.Millisecond))
		if len(r.pliWaits) > 0 {
			var max, sum time.Duration
			for _, w := range r.pliWaits {
				sum += w
				if w > max {
					max = w
				}
			}
			fmt.Printf("   keyframe pedido %d vezes: chegou em média em %v (pior caso %v)\n", len(r.pliWaits),
				(sum / time.Duration(len(r.pliWaits))).Round(time.Millisecond), max.Round(time.Millisecond))
		}
		if r.audioPkts > 0 {
			fmt.Printf("   áudio: %d pacotes (%.0f/s), %.0f kbps\n", r.audioPkts, float64(r.audioPkts)/secs, float64(r.audioBytes)*8/secs/1000)
		}
	}
}

func run(url string, dur time.Duration, res *result) error {
	ws, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		return err
	}
	defer ws.Close()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer pc.Close()

	start := time.Now()
	var gotFirst atomic.Bool
	var pliAt atomic.Int64 // momento do último PLI ainda sem keyframe (unix nano)
	pc.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		log.Printf("[%d] track %s %s", res.id, t.Kind(), t.Codec().SDPFmtpLine)
		if res.id == 1 && pliEvery > 0 && t.Kind() == webrtc.RTPCodecTypeVideo {
			go func() {
				time.Sleep(3 * time.Second)
				for {
					if pliAt.Load() == 0 {
						pliAt.Store(time.Now().UnixNano())
						pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(t.SSRC())}})
					}
					time.Sleep(pliEvery)
				}
			}()
		}
		var lastFrame time.Time
		var lastSeq uint16
		var haveSeq bool
		var pkt rtp.Packet
		buf := make([]byte, 1600)
		for {
			if res.id == 1 && freezeAfter > 0 && time.Since(start) > freezeAfter {
				log.Printf("[1] travando de propósito")
				select {} // nunca mais lê: o buffer dele enche
			}
			n, _, err := t.Read(buf)
			if err != nil {
				return
			}
			if pkt.Unmarshal(buf[:n]) != nil {
				continue
			}
			if haveSeq {
				d := int16(pkt.SequenceNumber - lastSeq)
				if d <= 0 {
					continue // retransmissão/fora de ordem: não conta de novo
				}
				if d > 1 {
					atomic.AddInt64(&res.lost, int64(d-1))
				}
			}
			lastSeq, haveSeq = pkt.SequenceNumber, true
			if t.Kind() == webrtc.RTPCodecTypeAudio {
				atomic.AddInt64(&res.audioPkts, 1)
				atomic.AddInt64(&res.audioBytes, int64(len(pkt.Payload)))
				continue
			}
			atomic.AddInt64(&res.bytes, int64(len(pkt.Payload)))
			if t.Kind() == webrtc.RTPCodecTypeVideo {
				if isKeyframe(pkt.Payload) {
					atomic.AddInt64(&res.keyframes, 1)
					if at := pliAt.Swap(0); at != 0 {
						res.pliWaits = append(res.pliWaits, time.Since(time.Unix(0, at)))
					}
				}
				if pkt.Marker {
					if gotFirst.CompareAndSwap(false, true) {
						res.firstFrame = time.Since(start)
					}
					if !lastFrame.IsZero() {
						if g := time.Since(lastFrame); g > res.maxGap {
							res.maxGap = g
						}
					}
					lastFrame = time.Now()
					atomic.AddInt64(&res.frames, 1)
				}
			}
		}
	})

	var msg struct {
		Type string `json:"type"`
		SDP  string `json:"sdp"`
	}
	if err := ws.ReadJSON(&msg); err != nil {
		return err
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: msg.SDP}); err != nil {
		return err
	}
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		return err
	}
	g := webrtc.GatheringCompletePromise(pc)
	pc.SetLocalDescription(ans)
	<-g
	if err := ws.WriteJSON(map[string]string{"type": "answer", "sdp": pc.LocalDescription().SDP}); err != nil {
		return err
	}
	go func() {
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}()
	time.Sleep(dur)
	return nil
}

// isKeyframe detecta IDR (NAL 5) num payload RTP H.264 (único, STAP-A ou início de FU-A).
func isKeyframe(p []byte) bool {
	if len(p) < 2 {
		return false
	}
	switch p[0] & 0x1f {
	case 5:
		return true
	case 24: // STAP-A
		i := 1
		for i+2 < len(p) {
			sz := int(p[i])<<8 | int(p[i+1])
			if i+2 < len(p) && p[i+2]&0x1f == 5 {
				return true
			}
			i += 2 + sz
		}
	case 28: // FU-A
		return p[1]&0x80 != 0 && p[1]&0x1f == 5
	}
	return false
}

var _ = codecs.H264Packet{}
