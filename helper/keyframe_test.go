package main

import (
	"testing"
	"time"
)

// simula o caminho real: PLI -> allowKeyframe -> encoder (no máximo 1 reinício
// a cada 2 s) -> keyframeRestarted. Devolve quantos reinícios aconteceram.
func simulatePLIs(v *viewer, times []time.Duration) int {
	t0 := time.Unix(1000, 0)
	var lastForced time.Time
	restarts := 0
	for _, d := range times {
		now := t0.Add(d)
		if !v.allowKeyframe(now) {
			continue
		}
		if !lastForced.IsZero() && now.Sub(lastForced) < 2*time.Second {
			continue
		}
		lastForced = now
		restarts++
		v.keyframeRestarted(now)
	}
	return restarts
}

// Caso real (placa NVIDIA): ~4 pedidos por segundo, sem parar, por 2 minutos.
// Sem a pausa seriam 60 reinícios do encoder.
func TestKeyframeStormIsMuted(t *testing.T) {
	v := &viewer{id: 1, addr: "teste"}
	var times []time.Duration
	for ms := 0; ms < 120000; ms += 250 {
		times = append(times, time.Duration(ms)*time.Millisecond)
	}
	r := simulatePLIs(v, times)
	if r > 12 {
		t.Fatalf("reinícios demais: %d", r)
	}
	if r < 3 {
		t.Fatalf("reinícios de menos: %d", r)
	}
}

// Espectador normal: entra (rajada de PLIs) e perde a imagem de vez em quando.
func TestKeyframeNormalViewer(t *testing.T) {
	v := &viewer{id: 2, addr: "teste"}
	times := []time.Duration{0, 200 * time.Millisecond, 400 * time.Millisecond, // entrou
		15 * time.Second, 40 * time.Second, 41 * time.Second, 70 * time.Second, 75 * time.Second}
	// esperado: 0, 15, 40, 70, 75 (41 cai no limite de 2 s do encoder)
	if r := simulatePLIs(v, times); r != 5 {
		t.Fatalf("esperava 5 reinícios, foram %d", r)
	}
}
