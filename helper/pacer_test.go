package main

import (
	"math"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

// Tela parada: o Windows só manda quadro quando algo muda, então os quadros
// chegam com pausas irregulares. O jitter que o navegador de quem assiste
// calcula (RFC 3550) tem que continuar baixo, senão a qualidade cai à toa.
func TestPacerTimestampsFollowClock(t *testing.T) {
	p := &pacedVideo{
		packetizer: rtp.NewPacketizer(videoMTU, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000),
		queue:      make(chan *rtp.Packet, 1<<16),
	}
	au := []byte{0, 0, 0, 1, 0x65, 1, 2, 3}

	// Intervalos entre quadros: 60 fps, pausa de 3 s, quadros esparsos, 60 fps.
	gaps := []time.Duration{}
	for i := 0; i < 120; i++ {
		gaps = append(gaps, time.Second/60)
	}
	gaps = append(gaps, 3*time.Second, 400*time.Millisecond, 20*time.Millisecond, 900*time.Millisecond, 2*time.Second)
	for i := 0; i < 120; i++ {
		gaps = append(gaps, time.Second/60)
	}

	var now time.Duration
	var jitter, maxJitter float64
	var prevArrival, prevTS float64
	first := true
	for _, g := range gaps {
		now += g
		p.Write(au, g)
		pkt := <-p.queue
		arrival := now.Seconds()
		ts := float64(pkt.Timestamp) / 90000
		if !first {
			d := (arrival - prevArrival) - (ts - prevTS)
			jitter += (math.Abs(d) - jitter) / 16
			maxJitter = math.Max(maxJitter, jitter)
		}
		first = false
		prevArrival, prevTS = arrival, ts
	}
	if maxJitter > 0.005 {
		t.Fatalf("jitter chegou a %.0f ms com a tela parada (devia ficar perto de 0)", maxJitter*1000)
	}
}
