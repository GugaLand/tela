package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
)

// encoderCtl liga o ffmpeg quando aparece o primeiro espectador e desliga
// alguns segundos depois que o último sai: sem ninguém assistindo, custo zero.
//
// Para mudar a qualidade sem a imagem piscar, um ffmpeg novo é iniciado com os
// parâmetros novos e só passa a ser usado quando entrega o primeiro quadro
// (um keyframe); aí o antigo é encerrado.
type encoderCtl struct {
	ffmpeg string
	spec   *encoderSpec
	video  *pacedVideo // por onde os quadros saem
	count  func() int  // quantos assistem esta versão
	tag    string      // "" ou " (leve)", para o registro
	onLag  func(float64)

	mu        sync.Mutex
	params    VideoParams
	running   bool
	gen       int // geração mais nova (cada ffmpeg iniciado ganha uma)
	active    int // geração cujos quadros estão indo para os espectadores
	cancels   map[int]context.CancelFunc
	stopTimer *time.Timer
	lastWrite time.Time
	// keyframes: último que saiu e último forçado a pedido de um espectador
	lastIDR, lastForced time.Time
	// para o registro de 10 em 10 s: pior atraso do encoder, keyframes pedidos
	// e reinícios do ffmpeg desde a última leitura
	diagLag               float64
	diagKeyReqs, diagRest int
	diagGap               time.Duration // maior pausa entre dois quadros
}

// takeDiag devolve e zera os números do registro.
func (c *encoderCtl) takeDiag() (lag float64, gap time.Duration, keyReqs, restarts int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lag, gap, keyReqs, restarts = c.diagLag, c.diagGap, c.diagKeyReqs, c.diagRest
	c.diagLag, c.diagGap, c.diagKeyReqs, c.diagRest = 0, 0, 0, 0
	return
}

func newEncoderCtl(ffmpeg string, spec *encoderSpec, p VideoParams, video *pacedVideo, count func() int, tag string) *encoderCtl {
	video.SetBitrate(p.BitrateKbps)
	return &encoderCtl{ffmpeg: ffmpeg, spec: spec, params: p, video: video, count: count, tag: tag, cancels: map[int]context.CancelFunc{}}
}

func (c *encoderCtl) Params() VideoParams {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.params
}

func (c *encoderCtl) rung() Rung {
	p := c.Params()
	return Rung{p.Width, p.Height, p.FPS, p.BitrateKbps}
}

func (c *encoderCtl) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running
}

func (c *encoderCtl) setViewers(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > 0 {
		if c.stopTimer != nil {
			c.stopTimer.Stop()
			c.stopTimer = nil
		}
		if !c.running {
			c.running = true
			c.launchLocked()
			log.Printf("encoder ligado%s", c.tag)
		}
		return
	}
	if c.running && c.stopTimer == nil {
		c.stopTimer = time.AfterFunc(5*time.Second, func() {
			if c.count() == 0 {
				c.stop()
				return
			}
			// Alguém entrou nesse meio-tempo: libera o próximo desligamento.
			c.mu.Lock()
			c.stopTimer = nil
			c.mu.Unlock()
		})
	}
}

// reconfigure aplica um novo degrau de qualidade.
func (c *encoderCtl) reconfigure(r Rung) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.params.Width, c.params.Height, c.params.FPS, c.params.BitrateKbps = r.Width, r.Height, r.FPS, r.Kbps
	c.video.SetBitrate(r.Kbps)
	if !c.running {
		return
	}
	// Uma troca anterior que ainda não entregou quadro é descartada.
	for g, cancel := range c.cancels {
		if g != c.active {
			cancel()
			delete(c.cancels, g)
		}
	}
	c.launchLocked()
}

// RequestKeyframe: um espectador perdeu a imagem e precisa de um quadro
// completo (PLI). O encoder é um ffmpeg separado e não aceita esse pedido, então
// um novo é ligado por baixo — ele começa com keyframe — e assume sem piscar.
// A recuperação cai de até 4 s (próximo keyframe automático) para ~0,3 s.
// No máximo um a cada 2 s, e ignorado se um keyframe acabou de sair.
// Devolve true se ligou um encoder novo.
func (c *encoderCtl) RequestKeyframe(who string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running || c.gen != c.active { // parado, ou uma troca já vai trazer keyframe
		return false
	}
	now := time.Now()
	if now.Sub(c.lastIDR) < 700*time.Millisecond || now.Sub(c.lastForced) < 2*time.Second {
		return false
	}
	c.lastForced = now
	c.diagKeyReqs++
	log.Printf("keyframe pedido por %s: ligando encoder novo%s", who, c.tag)
	c.launchLocked()
	return true
}

func (c *encoderCtl) launchLocked() {
	c.gen++
	g := c.gen
	if len(c.cancels) == 0 {
		c.active = g // primeira geração: escreve direto
		c.lastWrite = time.Time{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancels[g] = cancel
	go c.loop(ctx, g, c.params)
}

func (c *encoderCtl) loop(ctx context.Context, g int, p VideoParams) {
	for ctx.Err() == nil {
		t0 := time.Now()
		first := true
		// safeErr: um erro inesperado aqui reinicia o encoder em vez de derrubar o helper.
		err := safeErr("encoder", func() error {
			return runEncoder(ctx, c.ffmpeg, c.spec, p, func(au []byte) {
				if first {
					first = false
					// O tamanho do primeiro quadro (keyframe) mostra se quem entra vê
					// imagem nítida ou borrada: em 1440p, abaixo de ~100 KB fica borrado.
					log.Printf("ffmpeg #%d%s (%dx%d@%d %dkbps): primeiro quadro em %v, %d KB",
						g, c.tag, p.Width, p.Height, p.FPS, p.BitrateKbps, time.Since(t0).Round(time.Millisecond), (len(au)+512)/1024)
				}
				c.onAU(g, au, p.FPS)
			}, func(lag float64) {
				c.mu.Lock()
				isActive := g == c.active
				if isActive && lag > c.diagLag {
					c.diagLag = lag
				}
				c.mu.Unlock()
				if isActive && c.onLag != nil {
					c.onLag(lag)
				}
			})
		})
		if ctx.Err() != nil {
			return
		}
		if h := p.Src.HWND; h != 0 && !isWindow(h) {
			log.Printf("a janela foi fechada; encerrando")
			emit("error", map[string]any{"code": "window_gone"})
			os.Exit(3)
		}
		c.mu.Lock()
		c.diagRest++
		c.mu.Unlock()
		log.Printf("encoder%s parou (%v); reiniciando", c.tag, err)
		emit("encoder_restart", map[string]any{"detail": fmt.Sprint(err)})
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (c *encoderCtl) onAU(g int, au []byte, fps int) {
	c.mu.Lock()
	if g != c.active {
		if g != c.gen {
			c.mu.Unlock()
			return
		}
		// A geração nova entregou o primeiro quadro (keyframe): troca agora.
		if cancel, ok := c.cancels[c.active]; ok {
			cancel()
			delete(c.cancels, c.active)
		}
		c.active = g
	}
	now := time.Now()
	// O carimbo de tempo do vídeo anda o mesmo tanto que o relógio, mesmo
	// depois de segundos de tela parada (o Windows não manda quadro). Antes,
	// pausas acima de 1 s contavam como 1/fps: o navegador de quem assiste via
	// o pacote chegar segundos "atrasado", calculava 100–300 ms de jitter e a
	// qualidade despencava até 360p@15 por um problema de rede que não existia.
	dur := now.Sub(c.lastWrite)
	if c.lastWrite.IsZero() || dur <= 0 {
		dur = time.Second / time.Duration(fps)
	}
	c.lastWrite = now
	c.diagGap = max(c.diagGap, dur)
	if hasIDR(au) {
		c.lastIDR = now
	}
	c.mu.Unlock()
	c.video.Write(au, dur)
}

func (c *encoderCtl) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopTimer != nil {
		c.stopTimer.Stop()
		c.stopTimer = nil
	}
	for g, cancel := range c.cancels {
		cancel()
		delete(c.cancels, g)
	}
	if c.running {
		c.running = false
		log.Printf("encoder desligado%s", c.tag)
	}
}
