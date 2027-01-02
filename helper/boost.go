package main

import (
	"log"
	"strings"
	"time"
)

// Imagem mais nítida: um degrau acima do que a pessoa escolheu, com a mesma
// resolução e FPS e mais dados. Num jogo rápido o bitrate normal borra: medido
// em 900p60 com a AMF, a nota de imagem (VMAF) foi de 77–91 no normal para
// 92–94 com o dobro. Só liga quando a internet de todos aguenta e, ao primeiro
// sinal de problema, volta ao normal sem culpar ninguém nem avisar de qualidade
// reduzida: o normal é o que a pessoa escolheu.

const (
	boostAfter  = 10 * time.Second // todos bem por esse tempo: liga
	boostProve  = 2 * time.Minute  // problema dentro deste tempo: a culpa deve ser dos dados a mais
	boostPing   = 30 * time.Second // e, neste começo, ping subindo também conta
	boostWait   = 2 * time.Minute  // problema que não é dela: espera isto para ligar de novo
	boostRetry  = 10 * time.Minute // não aguentou: só tenta de novo depois disto
	boostMaxSum = 40000            // kbps, somando o envio para todos
)

type boostState struct {
	on   bool
	max  int       // maior soma de envio permitida, em kbps (0 = nunca liga)
	n    int       // com quantos assistindo ligou (desligada: quantos há, desde from)
	from time.Time // desligada: desde quando todos recebem bem
	at   time.Time // quando ligou

	settle  time.Time // acabou de desligar por problema: as medidas ainda são de antes
	trial   int       // soma que parece ter falhado; confirma depois de settle
	fail    int       // menor soma que já falhou uma vez
	off     time.Time // até aqui não liga...
	offFrom int       // ...com soma igual ou maior que esta
	onBad   func(kbps int)
}

// boostRung: o degrau nítido. Vazio: não há folga que valha a troca.
func boostRung(r Rung) Rung {
	maxKbps := 16000
	if r.Width*r.Height > 2560*1440 {
		maxKbps = 30000
	}
	b := r
	b.Kbps = min(r.Kbps*9/5, maxKbps)
	if b.Kbps*10 < r.Kbps*12 {
		return Rung{}
	}
	return b
}

// boostCalm: não manda mais dados com alguém na versão leve, nem para celular
// (ele recebe pelo PC de casa, e daqui não dá para ver como está o Wi-Fi dele).
func boostCalm(hs []ViewerHealth) bool {
	for _, h := range hs {
		if st := h.v.laneNow(); st.cur != laneMain || st.want != laneMain || strings.HasSuffix(h.v.name, "(celular)") {
			return false
		}
	}
	return true
}

// boostTick roda antes das outras decisões. Devolve true se as medidas ruins de
// agora são do tempo da imagem nítida e não devem valer contra ninguém.
func (q *QualityCtl) boostTick(viewers []ViewerHealth, calm bool, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	s := &q.boost
	n := len(viewers)
	b := boostRung(q.ladder[0])
	sum := b.Kbps * n

	bad := q.fake.active("TELA_FAKE_CONGESTION", q.started) && n > 0
	for _, v := range viewers {
		bad = bad || v.Congested
	}

	if s.on {
		return q.boostCheck(viewers, sum, calm, bad, now)
	}
	if now.Before(s.settle) {
		return true
	}
	if s.trial > 0 {
		// De volta ao normal e todos bem: eram mesmo os dados a mais. Se alguém
		// continua mal, o problema é outro e isto não conta.
		if !bad {
			s.failed(s.trial, now)
		}
		s.trial = 0
	}
	if bad {
		s.off, s.offFrom = now.Add(boostWait), 0
	}
	if bad || !calm || n == 0 || n != s.n || q.level != 0 {
		s.from, s.n = now, n
		return false
	}
	if b.Kbps == 0 || sum > s.max || now.Sub(s.from) < boostAfter || now.Before(s.off) && sum >= s.offFrom {
		return false
	}
	s.on, s.at = true, now
	for _, v := range viewers {
		v.v.boostRTT, v.v.boostSlow = v.BaseRTT, 0
	}
	log.Printf("imagem mais nítida: %s -> %s", q.ladder[0], b)
	if q.apply != nil {
		go q.apply(b, 0, "")
	}
	return false
}

// boostCheck: com a imagem nítida ligada, vê se ela pode continuar.
func (q *QualityCtl) boostCheck(viewers []ViewerHealth, sum int, calm, bad bool, now time.Time) bool {
	s := &q.boost
	age := now.Sub(s.at)
	slow := false
	if age <= boostPing {
		// Fila enchendo na internet de quem transmite: o ping sobe e fica, muitas
		// vezes sem perder pacote, e o ajuste normal não vê (ver evaluateLocked).
		for _, v := range viewers {
			if v.v.boostRTT > 0 && v.RTT > v.v.boostRTT+0.08 {
				v.v.boostSlow++
			} else {
				v.v.boostSlow = 0
			}
			slow = slow || v.v.boostSlow >= 3
		}
	}
	var why string
	switch {
	case len(viewers) == 0:
		why = "ninguém assistindo"
	case len(viewers) > s.n:
		why = "entrou mais gente" // a soma cresceu: mede de novo no normal
	case !calm:
		why = "celular ou versão leve"
	case (bad || slow) && age < boostProve:
		why = "a internet não aguentou"
		s.trial = sum
		s.off, s.offFrom = now.Add(boostRetry), sum
	case bad:
		why = "alguém com a internet ruim"
		s.off, s.offFrom = now.Add(boostWait), 0
	default:
		if age >= boostRetry {
			s.fail = 0
		}
		return false
	}
	s.on = false
	s.from, s.n = now, len(viewers)
	if bad || slow {
		s.settle = now.Add(laneSettle)
	}
	log.Printf("imagem de volta ao normal: %s (%s)", q.ladder[0], why)
	if q.apply != nil {
		go q.apply(q.ladder[0], 0, "")
	}
	return bad || slow
}

// failed: esta soma não coube. Na segunda vez, desiste dela (e de mais que ela),
// e o app lembra por um dia.
func (s *boostState) failed(sum int, now time.Time) {
	if s.fail == 0 || sum < s.fail {
		s.fail = sum
		return
	}
	s.max = sum - 1
	log.Printf("imagem nítida: desistindo de somas a partir de %d kbps", sum)
	if s.onBad != nil {
		go s.onBad(sum)
	}
}
