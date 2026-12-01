package main

import (
	"testing"
	"time"
)

// simula um espectador: um relatório por segundo, avaliação a cada 2 s
// (como no helper). Devolve em quais segundos ele foi considerado com problema.
func simulate(rtt func(t int) float64, loss func(t int) float64, seconds int) []int {
	return simulateJ(rtt, loss, func(int) float64 { return 0.003 }, seconds)
}

func simulateJ(rtt, loss, jitter func(t int) float64, seconds int) []int {
	v := &viewer{}
	start := time.Now().Add(-time.Duration(seconds) * time.Second)
	var bad []int
	for t := 0; t <= seconds; t++ {
		now := start.Add(time.Duration(t) * time.Second)
		v.health.Loss = loss(t)
		v.health.RTT = rtt(t)
		v.health.Jitter = jitter(t)
		v.rttHist = append(v.rttHist, rttSample{now, rtt(t)})
		if t%2 == 0 {
			// evaluateLocked usa time.Now(); ajusta o histórico para "agora = t"
			shift := time.Since(now)
			saved := v.rttHist
			adj := make([]rttSample, len(saved))
			for i, s := range saved {
				adj[i] = rttSample{s.at.Add(shift), s.rtt}
			}
			v.rttHist = adj
			v.evaluateLocked()
			v.rttHist = saved
			if v.health.Congested {
				bad = append(bad, t)
			}
		}
	}
	return bad
}

func TestPingMudaDePatamarNaoEhCongestionamento(t *testing.T) {
	// ZeroTier troca de caminho: ping vai de 2 ms para 236 ms e fica lá, sem perda.
	bad := simulate(func(t int) float64 {
		if t < 10 {
			return 0.002
		}
		return 0.236
	}, func(int) float64 { return 0 }, 60)
	if len(bad) > 0 {
		t.Fatalf("não deveria acusar problema, mas acusou nos segundos %v", bad)
	}
}

func TestPerdaDePacotesEhCongestionamento(t *testing.T) {
	// rede ruim de verdade: 8% de perda a partir do segundo 10.
	bad := simulate(func(int) float64 { return 0.04 }, func(t int) float64 {
		if t >= 10 {
			return 0.08
		}
		return 0
	}, 30)
	if len(bad) == 0 || bad[0] > 14 {
		t.Fatalf("deveria acusar problema logo depois do segundo 10, acusou em %v", bad)
	}
}

func TestPerdaIsoladaNaoEhCongestionamento(t *testing.T) {
	// um único relatório com 6% de perda (oscilação passageira).
	bad := simulate(func(int) float64 { return 0.04 }, func(t int) float64 {
		if t == 10 {
			return 0.06
		}
		return 0
	}, 30)
	if len(bad) > 0 {
		t.Fatalf("uma oscilação isolada não deveria derrubar a qualidade: %v", bad)
	}
}

func TestPingSubindoSemParar(t *testing.T) {
	// fila enchendo (bufferbloat): ping sobe 60 ms por segundo a partir do segundo 10.
	bad := simulate(func(t int) float64 {
		if t < 10 {
			return 0.04
		}
		return 0.04 + 0.06*float64(t-10)
	}, func(int) float64 { return 0 }, 30)
	if len(bad) == 0 {
		t.Fatalf("ping subindo sem parar deveria acusar problema")
	}
}

func TestTrocaDeCaminhoComPicoDeJitter(t *testing.T) {
	// na troca de caminho o jitter dá um pico (~15 ms) e volta ao normal.
	bad := simulateJ(func(t int) float64 {
		if t < 10 {
			return 0.002
		}
		return 0.236
	}, func(int) float64 { return 0 }, func(t int) float64 {
		if t >= 10 && t < 14 {
			return 0.015
		}
		return 0.003
	}, 60)
	if len(bad) > 0 {
		t.Fatalf("troca de caminho não deveria acusar problema: %v", bad)
	}
}

func TestConexaoEntupidaSemPerda(t *testing.T) {
	// fila no roteador: chegada irregular (60 ms de jitter), ping alto mas
	// estável e nenhuma perda — antes passava despercebido.
	bad := simulateJ(func(t int) float64 {
		if t < 10 {
			return 0.04
		}
		return 0.4
	}, func(int) float64 { return 0 }, func(t int) float64 {
		if t >= 10 {
			return 0.06
		}
		return 0.003
	}, 30)
	if len(bad) == 0 || bad[0] > 16 {
		t.Fatalf("conexão entupida deveria ser detectada em até ~6 s, foi em %v", bad)
	}
}
