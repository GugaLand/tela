package main

import "testing"

// Cada passo de run() são 2 s.
const boostMin = 30

func boostSim(names ...string) *sim {
	m := newSim(names...)
	m.s.qMain = newQualityCtl(buildLadder(1600, 900, 0, 60), nil)
	m.s.qMain.boost.max = boostMaxSum
	return m
}

func (m *sim) want(t *testing.T, on bool, when string) {
	t.Helper()
	if m.s.qMain.boost.on != on {
		t.Fatalf("%s: nítida ligada = %v", when, !on)
	}
}

func (m *sim) join(name string) {
	v := &viewer{id: int64(len(m.vs)), name: name}
	m.s.b.viewers[v] = struct{}{}
	m.vs = append(m.vs, v)
}

// hiccup: esse espectador recebe mal por n leituras.
func (m *sim) hiccup(name string, n int) {
	m.bad[name] = true
	m.run(n, true)
	m.bad[name] = false
}

func TestNitidaLigaQuandoTodosRecebemBem(t *testing.T) {
	m := boostSim("a", "b")
	m.run(5, true)
	m.want(t, false, "antes de 10 s bons")
	m.run(2, true)
	m.want(t, true, "10 s bons")
	m.run(5*boostMin, true)
	m.want(t, true, "5 min depois")
}

func TestNitidaDesisteDepoisDeFalharDuasVezes(t *testing.T) {
	m := boostSim("a", "b", "c")
	sum := make(chan int, 1)
	m.s.qMain.boost.onBad = func(kbps int) { sum <- kbps }
	m.run(8, true)
	m.hiccup("b", 1)
	m.want(t, false, "alguém recebendo mal")
	m.run(20, true)
	if m.level() != 0 || m.vs[1].lane.want != laneMain {
		t.Fatalf("o normal resolvia: degrau %d, versão %d", m.level(), m.vs[1].lane.want)
	}
	m.run(8*boostMin, true)
	m.want(t, false, "antes de 10 min")
	m.run(2*boostMin, true)
	m.want(t, true, "depois de 10 min bons")
	m.hiccup("b", 1)
	m.run(60*boostMin, true)
	m.want(t, false, "falhou duas vezes")
	if got := <-sum; got != 3*9952 {
		t.Fatalf("avisou %d kbps", got)
	}
	// Com menos gente a soma é menor e não falhou: pode ligar.
	m.vs = m.vs[:2]
	m.run(8, true)
	m.want(t, true, "com dois, a soma cabe")
}

func TestNitidaTropecoTardioNaoConta(t *testing.T) {
	m := boostSim("a", "b")
	for range 5 {
		m.run(15*boostMin, true)
		m.want(t, true, "depois de um tropeço isolado")
		m.hiccup("a", 1)
		m.want(t, false, "durante o tropeço")
	}
	if s := &m.s.qMain.boost; s.fail != 0 || s.max != boostMaxSum {
		t.Fatalf("tropeços com horas de distância contaram como falha: %+v", *s)
	}
}

func TestNitidaNaoLevaACulpaDeInternetRuim(t *testing.T) {
	m := boostSim("a", "b", "c")
	m.run(8, true)
	m.hiccup("b", 12) // continua mal de volta ao normal: o problema é dele
	if m.s.qMain.boost.fail != 0 {
		t.Fatal("contou como falha da imagem nítida")
	}
	if m.vs[1].lane.cur != laneLight {
		t.Fatal("ele deveria ter ido para a versão leve")
	}
}

func TestNitidaMedeDeNovoQuandoEntraGente(t *testing.T) {
	m := boostSim("a")
	m.run(8, true)
	m.want(t, true, "um assistindo")
	m.join("b")
	m.run(1, true)
	m.want(t, false, "entrou mais um")
	m.run(8, true)
	m.want(t, true, "os dois bem")
	if m.s.qMain.boost.fail != 0 {
		t.Fatal("entrar gente não é falha")
	}
	for _, n := range []string{"c", "d", "e"} { // 5 x 9952 passa do limite
		m.join(n)
	}
	m.run(30, true)
	m.want(t, false, "gente demais")
}

func TestNitidaPingSubindo(t *testing.T) {
	m := boostSim("a")
	rtt := func(base, now float64) {
		m.now = m.now.Add(2e9)
		m.s.tick([]ViewerHealth{{v: m.vs[0], BaseRTT: base, RTT: now}}, m.now)
	}
	for range 7 {
		rtt(.02, .02)
	}
	m.want(t, true, "ping normal")
	rtt(.02, .2) // uma leitura alta sozinha não quer dizer nada
	rtt(.02, .02)
	rtt(.02, .2)
	rtt(.2, .2)
	m.want(t, true, "duas leituras altas")
	rtt(.2, .2) // o mínimo recente já subiu junto, mas vale o de antes de ligar
	m.want(t, false, "fila enchendo")
}

func TestNitidaNaoLiga(t *testing.T) {
	m := boostSim("a", "b (celular)")
	m.run(30, true)
	m.want(t, false, "celular assistindo")

	m = boostSim("a", "b", "c")
	m.hiccup("b", 3)
	m.run(8, true)
	if m.vs[1].lane.cur != laneLight {
		t.Fatal("b deveria estar na leve")
	}
	m.want(t, false, "alguém na versão leve")

	m = boostSim("a", "b", "c")
	m.hiccup("b", 1)
	m.run(50, true)
	m.want(t, false, "logo depois de um problema no normal")
	m.run(20, true)
	m.want(t, true, "2 min bons")

	m = boostSim("a")
	m.s.qMain.boost.max = 0
	m.run(30, true)
	m.want(t, false, "desligada")
}

func TestNitidaTrocaDeQualidadeRecomeca(t *testing.T) {
	m := boostSim("a")
	m.run(8, true)
	m.s.qMain.SetLadder(buildLadder(1600, 900, 720, 30))
	m.want(t, false, "trocou a qualidade")
	m.run(4, true)
	m.want(t, false, "tem que contar os 10 s de novo")
	m.run(4, true)
	m.want(t, true, "10 s depois")
}

func TestDegrauNitido(t *testing.T) {
	for _, c := range []struct{ w, h, fps, kbps int }{
		{1600, 900, 60, 9952}, {1920, 1080, 60, 14331}, {2560, 1440, 60, 16000}, {3840, 2160, 60, 30000},
	} {
		r := Rung{c.w, c.h, c.fps, autoBitrate(c.w, c.h, c.fps)}
		if b := boostRung(r); b.Kbps != c.kbps || b.Width != c.w || b.FPS != c.fps {
			t.Errorf("%v -> %v, esperado %d kbps", r, b, c.kbps)
		}
	}
	if b := boostRung(Rung{1920, 1080, 120, 14000}); b.Kbps != 0 {
		t.Errorf("folga pequena demais: %v", b)
	}
}

// O Go derruba o programa no callback de número 2000.
func TestListaDeMonitoresNaoGastaCallbacks(t *testing.T) {
	n := len(listMonitors())
	for range 2100 {
		if len(listMonitors()) != n {
			t.Fatal("a lista mudou de tamanho")
		}
	}
	_ = foreground()
}
