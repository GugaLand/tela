package main

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/pion/rtp"
)

// Duas versões do vídeo. Todos começam na normal. Quem está com a internet
// ruim passa para a leve, um segundo encoder com menos dados que só roda quando
// alguém precisa: um amigo com conexão fraca não derruba a imagem dos outros,
// nem fica travando sozinho.
type lane int

const (
	laneMain lane = iota
	laneLight
)

// laneState reescreve a numeração dos pacotes de um espectador. As duas versões
// têm sequência e relógio próprios; para o navegador dele tem que parecer uma
// transmissão só, sem salto, senão os pacotes "antigos" são jogados fora.
type laneState struct {
	cur, want lane
	seqOff    uint16
	tsOff     uint32
	lastSeq   uint16
	lastTS    uint32
	lastAt    time.Time // último pacote enviado
	wantAt    time.Time // quando pediu a troca
	since     time.Time // desde quando está em cur
}

// next devolve o pacote já renumerado, ou nil se este pacote não é para ele.
// A troca só acontece no começo de um keyframe da versão nova.
func (s *laneState) next(l lane, pkt *rtp.Packet, keyStart bool, now time.Time) (out *rtp.Packet, switched bool) {
	if l != s.cur {
		if l != s.want || !keyStart {
			return nil, false
		}
		if !s.lastAt.IsZero() {
			s.seqOff = s.lastSeq + 1 - pkt.SequenceNumber
			step := uint32(now.Sub(s.lastAt).Seconds() * 90000)
			s.tsOff = s.lastTS + max(step, 1) - pkt.Timestamp
		}
		s.cur, s.since, switched = l, now, true
	}
	q := *pkt // o mesmo pacote vai para os outros: não mexe no original
	q.SequenceNumber += s.seqOff
	q.Timestamp += s.tsOff
	s.lastSeq, s.lastTS, s.lastAt = q.SequenceNumber, q.Timestamp, now
	return &q, switched
}

// fanout entrega um pacote de uma versão a quem está nela.
func (b *Broadcaster) fanout(l lane, pkt *rtp.Packet, keyStart bool) {
	vs := b.feed.Load()
	if vs == nil {
		return
	}
	now := time.Now()
	for _, v := range *vs {
		v.laneMu.Lock()
		out, switched := v.lane.next(l, pkt, keyStart, now)
		if out != nil {
			_ = v.track.WriteRTP(out)
		}
		v.laneMu.Unlock()
		if switched {
			go safe("troca de versão", func() { b.laneSwitched(v, l) })
		}
	}
}

func (b *Broadcaster) laneSwitched(v *viewer, l lane) {
	log.Printf("espectador %d (%s %q): agora na versão %s", v.id, v.addr, v.name, map[lane]string{laneMain: "normal", laneLight: "leve"}[l])
	_ = v.send(map[string]any{"type": "lane", "light": l == laneLight})
	b.changed()
}

func (v *viewer) laneNow() laneState {
	v.laneMu.Lock()
	defer v.laneMu.Unlock()
	return v.lane
}

// setLane pede a troca de versão (acontece no próximo keyframe dela).
func (b *Broadcaster) setLane(v *viewer, l lane) {
	v.laneMu.Lock()
	if v.lane.want == l {
		v.laneMu.Unlock()
		return
	}
	v.lane.want, v.lane.wantAt = l, time.Now()
	v.laneMu.Unlock()
	b.changed()
}

// laneCount: quantos precisam desta versão ligada (quem está nela ou indo para ela).
func (b *Broadcaster) laneCount(l lane) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for v := range b.viewers {
		if s := v.laneNow(); s.cur == l || s.want == l {
			n++
		}
	}
	return n
}

// splitter decide, a cada 2 s, quem fica em qual versão.
type splitter struct {
	b           *Broadcaster
	qMain       *QualityCtl
	qLight      *QualityCtl
	light       *encoderCtl
	enabled     bool // só com encoder na placa de vídeo: dois x264 pesam demais
	blockedTill time.Time
}

const (
	laneSettle   = 6 * time.Second  // depois da troca, as medidas ainda são da versão anterior
	laneTimeout  = 10 * time.Second // a versão pedida não chegou: o encoder não ligou
	laneBlock    = 5 * time.Minute
	laneUpWait   = 30 * time.Second // bom por esse tempo na leve: tenta voltar
	laneUpMax    = 5 * time.Minute
	laneBadTicks = 2
)

// lightLadder: os degraus da versão leve, a partir de um com no máximo 40% dos
// dados da normal. Vazio: a normal já está baixa demais para valer a pena.
func lightLadder(main []Rung, level int) []Rung {
	for i := level + 1; i < len(main); i++ {
		if main[i].Kbps*10 <= main[level].Kbps*4 {
			return main[i:]
		}
	}
	return nil
}

func (s *splitter) Tick(hs []ViewerHealth) { s.tick(hs, time.Now()) }

func (s *splitter) tick(hs []ViewerHealth, now time.Time) {
	var onMain, onLight []ViewerHealth
	lightBusy := false
	for _, h := range hs {
		v := h.v
		st := v.laneNow()
		if st.want != st.cur {
			// Esperando o keyframe da outra versão.
			if st.want == laneLight && now.Sub(st.wantAt) > laneTimeout {
				log.Printf("a versão leve não ligou em %v: todos na normal por %v", laneTimeout, laneBlock)
				s.blockedTill = now.Add(laneBlock)
				s.b.setLane(v, laneMain)
			}
			lightBusy = true
			continue
		}
		settling := !st.since.IsZero() && now.Sub(st.since) < laneSettle
		if settling {
			h.Congested = false
			v.goodFrom = now
		}
		if h.Congested {
			v.badTicks++
			v.goodFrom = now
		} else {
			v.badTicks = 0
			if v.goodFrom.IsZero() {
				v.goodFrom = now
			}
		}
		if st.cur == laneLight {
			onLight = append(onLight, h)
		} else {
			onMain = append(onMain, h)
			if v.upWait > laneUpWait && now.Sub(st.since) > laneUpMax {
				v.upWait = 0 // ficou bem na normal por um bom tempo: esquece as recaídas
			}
		}
	}

	// Antes de culpar a internet de alguém, tira os dados a mais da imagem nítida.
	if s.qMain.boostTick(onMain, boostCalm(hs), now) {
		for i := range onMain {
			onMain[i].Congested = false
			onMain[i].v.badTicks = 0
		}
	}

	// Minoria com problema: vai para a leve, e a normal não muda. Maioria com
	// problema: o limite é a internet de quem transmite, e a normal baixa.
	bad := 0
	for _, h := range onMain {
		if h.Congested {
			bad++
		}
	}
	ladder, level := s.qMain.Ladder()
	low := lightLadder(ladder, level)
	split := s.enabled && now.After(s.blockedTill) && low != nil && bad > 0 && bad*2 <= len(onMain)
	if split {
		for i := range onMain {
			h := &onMain[i]
			if !h.Congested {
				continue
			}
			if h.v.badTicks >= laneBadTicks {
				if len(onLight) == 0 && !lightBusy {
					s.qLight.SetLadder(low)
					s.light.reconfigure(low[0])
					lightBusy = true
				}
				// Voltou para a normal há pouco e piorou: espera mais da próxima vez.
				if since := h.v.laneNow().since; !since.IsZero() && now.Sub(since) < 2*time.Minute {
					h.v.upWait = min(max(h.v.upWait, laneUpWait)*2, laneUpMax)
				}
				log.Printf("espectador %d (%q) com a internet ruim: passando para a versão leve (%s)", h.v.id, h.v.name, s.light.rung())
				s.b.setLane(h.v, laneLight)
			}
			h.Congested = false // o caso dele se resolve na leve
		}
	}
	s.qMain.Tick(onMain)

	if len(onLight) == 0 {
		return
	}
	s.qLight.Tick(onLight)
	if _, lv, _ := s.qLight.Current(); lv != 0 {
		return // a própria leve ainda está reduzida: cedo para voltar
	}
	for _, h := range onLight {
		if now.Sub(h.v.goodFrom) >= max(h.v.upWait, laneUpWait) {
			log.Printf("espectador %d (%q) estável: voltando para a versão normal", h.v.id, h.v.name)
			s.b.setLane(h.v, laneMain)
		}
	}
}

// TELA_FAKE_WEAK="nome:10-40" (só testes): esse espectador fica com a internet
// ruim entre 10 s e 40 s depois de a transmissão começar, enquanto na normal.
var fakeWeak = func() func(name string, l lane) bool {
	name, window, ok := strings.Cut(os.Getenv("TELA_FAKE_WEAK"), ":")
	var a, z float64
	if !ok {
		return func(string, lane) bool { return false }
	}
	if _, err := fmt.Sscanf(strings.ReplaceAll(window, "-", " "), "%g %g", &a, &z); err != nil {
		return func(string, lane) bool { return false }
	}
	start := time.Now()
	return func(n string, l lane) bool {
		t := time.Since(start).Seconds()
		return n == name && l == laneMain && t >= a && t < z
	}
}()
