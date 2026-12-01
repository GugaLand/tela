package main

import (
	"testing"
	"time"
)

// Espectador cujo decoder pede keyframe sem parar (caso real: a cada ~2 s, em
// rajadas de vários PLIs): depois de 4 episódios, os pedidos dele param de
// reiniciar o encoder por 30 s.
func TestKeyframeLoopIsMuted(t *testing.T) {
	v := &viewer{id: 1, addr: "teste"}
	t0 := time.Unix(1000, 0)
	allowed := 0
	for i := 0; i < 30; i++ { // 60 s de pedidos a cada 2 s, 3 PLIs por rajada
		at := t0.Add(time.Duration(i) * 2 * time.Second)
		for k := 0; k < 3; k++ {
			if v.allowKeyframe(at.Add(time.Duration(k) * 250 * time.Millisecond)) {
				allowed++
			}
		}
	}
	// sem a trava seriam 90 pedidos (30 reinícios); com ela, poucas rajadas passam
	if allowed > 24 {
		t.Fatalf("pedidos liberados demais: %d", allowed)
	}
	if allowed == 0 {
		t.Fatal("nenhum pedido liberado")
	}
}

// Espectador normal: entra (rajada de PLIs) e perde a imagem de vez em quando.
// Todos os pedidos têm que passar.
func TestKeyframeNormalViewer(t *testing.T) {
	v := &viewer{id: 2, addr: "teste"}
	t0 := time.Unix(1000, 0)
	times := []time.Duration{0, 200 * time.Millisecond, 400 * time.Millisecond, // entrou
		15 * time.Second, 40 * time.Second, 41 * time.Second, 70 * time.Second}
	for _, d := range times {
		if !v.allowKeyframe(t0.Add(d)) {
			t.Fatalf("pedido em %v foi ignorado", d)
		}
	}
}
