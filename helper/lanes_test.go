package main

import (
	"testing"
	"time"

	"github.com/pion/rtp"
)

func pk(seq uint16, ts uint32) *rtp.Packet {
	return &rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}}
}

// Para o navegador, trocar de versão não pode parecer pacote perdido nem velho.
func TestTrocaDeVersaoNaoTemSalto(t *testing.T) {
	var s laneState
	now := time.Now()
	send := func(l lane, p *rtp.Packet, key bool) *rtp.Packet {
		now = now.Add(10 * time.Millisecond)
		o, _ := s.next(l, p, key, now)
		return o
	}
	last := send(laneMain, pk(65534, 4294967000), true)
	last = send(laneMain, pk(65535, 4294967100), false)
	s.want = laneLight
	if send(laneLight, pk(100, 5), false) != nil {
		t.Fatal("trocou no meio de um quadro que não é keyframe")
	}
	last = send(laneMain, pk(0, 200), false) // a sequência dá a volta
	check := func(o *rtp.Packet, what string) {
		t.Helper()
		if o == nil {
			t.Fatalf("%s: nada enviado", what)
		}
		if o.SequenceNumber != last.SequenceNumber+1 {
			t.Fatalf("%s: sequência %d depois de %d", what, o.SequenceNumber, last.SequenceNumber)
		}
		if d := int32(o.Timestamp - last.Timestamp); d <= 0 || d > 9000 {
			t.Fatalf("%s: relógio andou %d", what, d)
		}
		last = o
	}
	check(send(laneLight, pk(101, 6), true), "para a leve")
	if send(laneMain, pk(1, 300), false) != nil {
		t.Fatal("continuou recebendo a normal")
	}
	check(send(laneLight, pk(102, 900), false), "na leve")
	s.want = laneMain
	check(send(laneMain, pk(777, 12345), true), "de volta à normal")
	if orig := pk(9, 9); send(laneMain, orig, false) != nil && orig.SequenceNumber != 9 {
		t.Fatal("mexeu no pacote que vai para os outros")
	}
}

type sim struct {
	s   *splitter
	vs  []*viewer
	now time.Time
	bad map[string]bool
}

func newSim(names ...string) *sim {
	l := buildLadder(1920, 1080, 1080, 60)
	b := &Broadcaster{viewers: map[*viewer]struct{}{}}
	m := &sim{now: time.Now(), bad: map[string]bool{}}
	for i, n := range names {
		v := &viewer{id: int64(i), name: n}
		b.viewers[v] = struct{}{}
		m.vs = append(m.vs, v)
	}
	light := newEncoderCtl("", nil, VideoParams{}, newPacedVideo(func(*rtp.Packet, bool) {}), func() int { return 0 }, "")
	m.s = &splitter{b: b, enabled: true, light: light, qMain: newQualityCtl(l, nil), qLight: newQualityCtl(l, nil)}
	return m
}

// run simula n leituras de 2 s; o keyframe da versão pedida chega na hora.
func (m *sim) run(n int, deliver bool) {
	for i := 0; i < n; i++ {
		m.now = m.now.Add(2 * time.Second)
		var hs []ViewerHealth
		for _, v := range m.vs {
			hs = append(hs, ViewerHealth{v: v, Congested: m.bad[v.name] && v.lane.cur == laneMain})
		}
		m.s.tick(hs, m.now)
		for _, v := range m.vs {
			if deliver && v.lane.want != v.lane.cur {
				v.lane.cur, v.lane.since = v.lane.want, m.now
			}
		}
	}
}

func (m *sim) level() int { _, l, _ := m.s.qMain.Current(); return l }

func TestUmRuimNaoDerrubaOsOutros(t *testing.T) {
	for _, names := range [][]string{{"a", "b"}, {"a", "b", "c", "d"}} {
		m := newSim(names...)
		m.bad["b"] = true
		m.run(3, true)
		for _, v := range m.vs {
			if (v.lane.cur == laneLight) != (v.name == "b") {
				t.Fatalf("%v: %q ficou na versão %d", names, v.name, v.lane.cur)
			}
		}
		if m.level() != 0 {
			t.Fatalf("%v: a versão normal baixou para o degrau %d", names, m.level())
		}
		m.bad["b"] = false
		m.run(10, true)
		if m.vs[1].lane.cur != laneLight {
			t.Fatal("voltou cedo demais")
		}
		m.run(12, true)
		if m.vs[1].lane.cur != laneMain {
			t.Fatal("melhorou e não voltou para a normal")
		}
	}
}

func TestMaioriaRuimBaixaParaTodos(t *testing.T) {
	m := newSim("a", "b", "c")
	m.bad["a"], m.bad["b"], m.bad["c"] = true, true, true
	m.s.qMain.lastDown = time.Now().Add(-time.Minute)
	m.run(2, true)
	if m.level() == 0 {
		t.Fatal("internet de quem transmite no limite: a normal deveria baixar")
	}
	for _, v := range m.vs {
		if v.lane.want != laneMain {
			t.Fatal("não era caso de versão leve")
		}
	}
}

func TestSozinhoContinuaComoAntes(t *testing.T) {
	m := newSim("a")
	m.bad["a"] = true
	m.run(2, true)
	if m.vs[0].lane.want != laneMain || m.level() == 0 {
		t.Fatalf("um espectador só: a normal é que baixa (versão %d, degrau %d)", m.vs[0].lane.want, m.level())
	}
}

func TestRecaidaEsperaMais(t *testing.T) {
	m := newSim("a", "b", "c")
	m.bad["b"] = true
	m.run(3, true)
	m.bad["b"] = false
	m.run(22, true)
	m.bad["b"] = true
	m.run(6, true)
	if v := m.vs[1]; v.lane.cur != laneLight || v.upWait != 2*laneUpWait {
		t.Fatalf("recaiu logo depois de voltar: versão %d, espera %v", v.lane.cur, v.upWait)
	}
}

func TestLeveQueNaoLigaVoltaParaNormal(t *testing.T) {
	m := newSim("a", "b", "c")
	m.bad["b"] = true
	m.run(2, false)
	v := m.vs[1]
	if v.lane.want != laneLight {
		t.Fatal("não pediu a leve")
	}
	v.lane.wantAt = m.now.Add(-laneTimeout)
	m.run(1, false)
	if v.lane.want != laneMain || !m.s.blockedTill.After(m.now) {
		t.Fatal("o encoder leve não ligou e ele ficou esperando")
	}
	m.run(5, false)
	if v.lane.want != laneMain {
		t.Fatal("tentou de novo antes da hora")
	}
}

func TestApontar(t *testing.T) {
	mon := rect{1920, 0, 3840, 1080}
	for _, c := range []struct {
		x, y   float64
		w, h   int
		src    rect
		sx, sy int
		ok     bool
	}{
		{0, 0, 1280, 720, mon, 1920, 0, true},
		{0.5, 0.5, 1280, 720, mon, 2880, 540, true},
		{1, 1, 1280, 720, mon, 3839, 1079, true},
		// janela que ficou mais larga: a imagem encosta no topo e sobra preto embaixo
		{0.5, 0.25, 400, 400, rect{0, 0, 800, 400}, 400, 200, true},
		{0.5, 0.9, 400, 400, rect{0, 0, 800, 400}, 0, 0, false},
		{0.5, 0.5, 400, 400, rect{}, 0, 0, false},
	} {
		sx, sy, ok := pointToScreen(c.x, c.y, c.w, c.h, c.src)
		if ok != c.ok || ok && (sx != c.sx || sy != c.sy) {
			t.Errorf("%+v -> %d,%d %v", c, sx, sy, ok)
		}
	}
	b := &Broadcaster{viewers: map[*viewer]struct{}{}}
	n := 0
	b.onPoint = func(string, float64, float64) { n++ }
	v, now := &viewer{}, time.Now()
	b.point(v, .5, .5, now) // desligado
	b.pointing.Store(true)
	b.point(v, .5, .5, now)
	b.point(v, .5, .5, now.Add(pointEvery/2)) // rápido demais
	b.point(v, 1.5, .5, now.Add(time.Second)) // fora do vídeo
	b.point(&viewer{preview: true}, .5, .5, now)
	if n != 1 {
		t.Fatalf("passaram %d pontos, devia ser 1", n)
	}
}
