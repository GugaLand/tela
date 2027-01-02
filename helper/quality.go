package main

import (
	"fmt"
	"log"
	"math"
	"os"
	"strings"
	"sync"
	"time"
)

// Rung é um degrau da "escada" de qualidade.
type Rung struct {
	Width, Height, FPS, Kbps int
}

func (r Rung) String() string {
	return fmt.Sprintf("%dx%d@%d %dkbps", r.Width, r.Height, r.FPS, r.Kbps)
}

// buildLadder monta a escada a partir do que a pessoa escolheu: primeiro baixa
// o bitrate, depois o FPS, depois a resolução. O degrau 0 é o escolhido.
func buildLadder(nativeW, nativeH, targetH, targetFPS int) []Rung {
	var out []Rung
	add := func(h, fps int, factor float64) {
		w, hh := outputSize(nativeW, nativeH, h)
		k := int(float64(autoBitrate(w, hh, fps)) * factor)
		if k < 600 {
			k = 600
		}
		if len(out) > 0 && k > out[len(out)-1].Kbps {
			k = out[len(out)-1].Kbps // descer na escada nunca aumenta o bitrate
		}
		r := Rung{w, hh, fps, k}
		if len(out) > 0 {
			last := out[len(out)-1]
			if last == r || (last.Width == r.Width && last.FPS == r.FPS && r.Kbps >= last.Kbps) {
				return
			}
		}
		out = append(out, r)
	}
	h := targetH
	if h <= 0 || (h > nativeH && !allowUpscale) {
		h = nativeH
	}
	add(h, targetFPS, 1.0)
	add(h, targetFPS, 0.7)
	add(h, targetFPS, 0.5)
	fps := targetFPS
	if fps > 60 { // 120 fps: antes de cair para 30, tenta 60
		fps = 60
		add(h, fps, 0.7)
	}
	if fps > 30 {
		fps = 30
		add(h, fps, 0.6)
	}
	for _, hh := range []int{1440, 1080, 720, 480, 360} {
		if hh < h {
			add(hh, fps, 0.8)
			add(hh, fps, 0.5)
		}
	}
	if fps > 15 {
		add(360, 15, 0.6)
	}
	return out
}

var debugLag = os.Getenv("TELA_DEBUG_LAG") != ""

// ViewerHealth é o que medimos de cada espectador.
type ViewerHealth struct {
	Who       string  // endereço do espectador (para o registro)
	Loss      float64 // fração perdida no último relatório (0..1)
	RTT       float64 // segundos
	BaseRTT   float64 // menor RTT visto (referência)
	HaveLSR   bool    // o relatório trouxe referência para medir o ping
	Jitter    float64 // irregularidade na chegada dos pacotes (segundos)
	Congested bool
	Light     bool // está na versão leve (ver lanes.go)
	v         *viewer
}

// QualityCtl decide em que degrau ficar, com histerese para não ficar
// reiniciando o encoder toda hora.
type QualityCtl struct {
	mu        sync.Mutex
	ladder    []Rung
	level     int
	lastDown  time.Time
	lastUp    time.Time
	cleanFrom time.Time
	upWait    time.Duration
	reason    string // "", "upload", "viewer" ou "pc"
	apply     func(r Rung, level int, reason string)
	overload  int // leituras seguidas de encoder lento
	lastLag   float64
	fake      fakeCond
	started   time.Time

	boost boostState // imagem mais nítida (ver boost.go)
}

func newQualityCtl(ladder []Rung, apply func(Rung, int, string)) *QualityCtl {
	return &QualityCtl{ladder: ladder, apply: apply, upWait: 20 * time.Second,
		cleanFrom: time.Now(), fake: parseFake(), started: time.Now()}
}

// Ladder devolve a escada e o degrau atual.
func (q *QualityCtl) Ladder() ([]Rung, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.ladder, q.level
}

func (q *QualityCtl) Current() (Rung, int, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.ladder[q.level], q.level, q.reason
}

// EncoderLag recebe quantos segundos o encoder está atrasado em relação ao
// relógio. Atraso acima de meio segundo por 3 leituras seguidas = PC no limite.
func (q *QualityCtl) EncoderLag(lag float64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.fake.active("TELA_FAKE_OVERLOAD", q.started) {
		lag = math.Max(1.1, q.lastLag+0.3) // simula fila crescendo
	}
	if debugLag {
		log.Printf("atraso do encoder: %.3f s", lag)
	}
	// Sobrecarga = atraso acima de 1 s E crescendo leitura após leitura.
	if lag > 1.0 && lag > q.lastLag+0.05 {
		q.overload++
	} else if lag <= 1.0 {
		q.overload = 0
	}
	q.lastLag = lag
}

// Tick é chamado a cada 2 s com a saúde de cada espectador.
func (q *QualityCtl) Tick(viewers []ViewerHealth) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()

	congested := 0
	for _, v := range viewers {
		if v.Congested {
			congested++
		}
	}
	if q.fake.active("TELA_FAKE_CONGESTION", q.started) && len(viewers) > 0 && !now.Before(q.boost.settle) {
		congested = len(viewers)
	}
	// Só a rede de quem transmite (ou a maioria) justifica baixar para todos.
	netBad := len(viewers) > 0 && congested*2 >= len(viewers)
	pcBad := q.overload >= 3

	if pcBad || netBad {
		q.cleanFrom = now
		if now.Sub(q.lastDown) < 5*time.Second || q.level >= len(q.ladder)-1 {
			return
		}
		next := q.level + 1
		// Vários espectadores com problema ao mesmo tempo = internet de quem
		// transmite no limite. Um só = a rede daquele espectador.
		reason := "upload"
		if len(viewers) == 1 {
			reason = "viewer"
		}
		if pcBad {
			reason = "pc"
			// Encoder lento: bitrate não resolve, pula para menos FPS/resolução.
			cur := q.ladder[q.level]
			for next < len(q.ladder)-1 && q.ladder[next].FPS == cur.FPS && q.ladder[next].Width == cur.Width {
				next++
			}
			q.overload = 0
		}
		// Se acabou de subir e piorou, espera mais antes de tentar de novo.
		if now.Sub(q.lastUp) < 15*time.Second {
			q.upWait = min(q.upWait*2, 2*time.Minute)
		}
		q.set(next, reason, now)
		q.lastDown = now
		return
	}

	if q.level > 0 && now.Sub(q.cleanFrom) >= q.upWait && now.Sub(q.lastUp) >= q.upWait {
		reason := q.reason
		if q.level-1 == 0 {
			reason = ""
		}
		q.set(q.level-1, reason, now)
		q.lastUp = now
		q.cleanFrom = now
	}
	if q.level == 0 && now.Sub(q.lastDown) > 2*time.Minute {
		q.upWait = 20 * time.Second
	}
}

func (q *QualityCtl) set(level int, reason string, now time.Time) {
	old := q.ladder[q.level]
	q.level = level
	q.reason = reason
	r := q.ladder[level]
	q.boost.on = false
	log.Printf("qualidade: %s -> %s (degrau %d, motivo %q)", old, r, level, reason)
	if q.apply != nil {
		go q.apply(r, level, reason)
	}
}

// SetLadder troca a escada inteira (quem transmite escolheu outra resolução/FPS
// durante a transmissão) e volta ao degrau 0 dela, sem aviso de redução.
func (q *QualityCtl) SetLadder(l []Rung) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	q.ladder = l
	q.level = 0
	q.reason = ""
	q.boost.on = false
	q.boost.n = 0 // conta de novo os segundos bons
	q.overload = 0
	q.lastLag = 0
	q.cleanFrom = now
	q.lastDown = now // dá alguns segundos antes de qualquer redução automática
	q.upWait = 20 * time.Second
}

// ViewersLeft é chamado quando não sobra ninguém assistindo. Se a qualidade
// tinha caído só por causa da rede de um espectador, quem chegar depois começa
// de novo na qualidade escolhida.
func (q *QualityCtl) ViewersLeft() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.level > 0 && q.reason == "viewer" {
		q.set(0, "", time.Now())
		q.upWait = 20 * time.Second
	}
}

// ---- simulação para testes (variáveis de ambiente, só desenvolvimento) ----
// TELA_FAKE_CONGESTION=10-40  → espectadores "congestionados" entre 10 s e 40 s
// TELA_FAKE_OVERLOAD=10-30    → encoder "lento" entre 10 s e 30 s
type fakeCond map[string][2]float64

func parseFake() fakeCond {
	f := fakeCond{}
	for _, k := range []string{"TELA_FAKE_CONGESTION", "TELA_FAKE_OVERLOAD"} {
		var a, b float64
		if v := os.Getenv(k); v != "" {
			if _, err := fmt.Sscanf(strings.ReplaceAll(v, "-", " "), "%g %g", &a, &b); err == nil {
				f[k] = [2]float64{a, b}
				log.Printf("simulação %s entre %gs e %gs", k, a, b)
			}
		}
	}
	return f
}

func (f fakeCond) active(k string, since time.Time) bool {
	w, ok := f[k]
	if !ok {
		return false
	}
	t := time.Since(since).Seconds()
	return t >= w[0] && t < w[1]
}
