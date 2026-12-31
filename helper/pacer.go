package main

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

// pacedVideo empacota cada quadro H.264 em pacotes RTP e os envia de forma
// cadenciada (no máximo ~2,5x o bitrate), em vez de despejar um keyframe
// inteiro de uma vez. Rajadas grandes enchem a fila do roteador de quem
// transmite e fazem quadros se perderem ou atrasarem do outro lado.
// Cada pacote sai uma vez em out, que o entrega a quem assiste esta versão.
type pacedVideo struct {
	out func(pkt *rtp.Packet, keyStart bool)

	mu         sync.Mutex
	packetizer rtp.Packetizer

	queue chan pacedPacket
	rate  atomic.Int64 // bytes por segundo

	// estatísticas para o registro de diagnóstico
	frames, bytes atomic.Int64
	backlog       atomic.Int64 // bytes esperando na fila
}

// pacedPacket: keyStart marca o primeiro pacote de um keyframe (é onde um
// espectador pode trocar de versão, ver lanes.go).
type pacedPacket struct {
	*rtp.Packet
	keyStart bool
}

const (
	videoMTU   = 1200
	pacerBurst = 16 * 1024 // até 16 KB saem sem esperar
)

func newPacedVideo(out func(pkt *rtp.Packet, keyStart bool)) *pacedVideo {
	p := &pacedVideo{
		out: out,
		// SSRC e payload type são reescritos por espectador pelo Pion.
		packetizer: rtp.NewPacketizer(videoMTU, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000),
		queue:      make(chan pacedPacket, 8192),
	}
	p.SetBitrate(8000)
	go func() {
		for { // se o envio der erro inesperado, recomeça (não derruba o helper)
			safe("envio de vídeo", p.run)
			time.Sleep(100 * time.Millisecond)
		}
	}()
	return p
}

// SetBitrate ajusta a velocidade do envio cadenciado ao bitrate do encoder.
func (p *pacedVideo) SetBitrate(kbps int) {
	bps := int64(kbps) * 1000 * 5 / 2 // 2,5x o bitrate
	if bps < 6_000_000 {
		bps = 6_000_000
	}
	p.rate.Store(bps / 8)
}

// Write envia um quadro; dur é o tempo desde o quadro anterior. O carimbo de
// tempo avança ANTES de empacotar: o Packetize do Pion só avança depois, e aí
// o quadro que chega após uma pausa levava o carimbo de quem não esperou nada
// (e o seguinte levava a pausa inteira). Quem assiste media isso como jitter.
func (p *pacedVideo) Write(au []byte, dur time.Duration) {
	p.mu.Lock()
	p.packetizer.SkipSamples(uint32(dur.Seconds()*90000 + 0.5))
	pkts := p.packetizer.Packetize(au, 0)
	p.mu.Unlock()
	p.frames.Add(1)
	// Conta o que vai para a rede: o Pion descarta o enchimento (NAL 12) que a
	// NVENC em CBR punha em cada quadro, e o registro dizia "7964 kbps" quando
	// saíam 1500.
	for _, pkt := range pkts {
		p.bytes.Add(int64(len(pkt.Payload)))
	}
	key := hasIDR(au)
	for i, pkt := range pkts {
		p.backlog.Add(int64(pkt.MarshalSize()))
		p.queue <- pacedPacket{pkt, key && i == 0}
	}
}

func (p *pacedVideo) run() {
	tokens := float64(pacerBurst)
	last := time.Now()
	for pkt := range p.queue {
		size := float64(pkt.MarshalSize())
		for {
			now := time.Now()
			rate := float64(p.rate.Load())
			tokens += now.Sub(last).Seconds() * rate
			last = now
			if tokens > pacerBurst {
				tokens = pacerBurst
			}
			if tokens >= size {
				break
			}
			time.Sleep(time.Duration((size - tokens) / rate * float64(time.Second)))
		}
		tokens -= size
		p.backlog.Add(-int64(size))
		p.out(pkt.Packet, pkt.keyStart)
	}
}

// BacklogMs diz quanto tempo de vídeo está esperando na fila do envio.
func (p *pacedVideo) BacklogMs() int64 {
	r := p.rate.Load()
	if r == 0 {
		return 0
	}
	return p.backlog.Load() * 1000 / r
}
