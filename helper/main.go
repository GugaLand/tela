// tela-helper: captura a tela, codifica uma única vez na GPU e envia o mesmo
// stream para todos os espectadores via WebRTC, só pela rede ZeroTier.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

const (
	defaultPort = 47800 // TCP: sinalização (WebSocket) | UDP: mídia (ICE)
)

var stdoutMu sync.Mutex

// emit escreve um evento JSON por linha no stdout (lido pelo Electron).
func emit(event string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["event"] = event
	stdoutMu.Lock()
	defer stdoutMu.Unlock()
	b, _ := json.Marshal(data)
	os.Stdout.Write(append(b, '\n'))
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func main() {
	var (
		monitorIdx = flag.Int("monitor", 0, "índice do monitor")
		res        = flag.Int("res", 1080, "altura de saída: 720, 1080, 1440 ou 0 (fonte)")
		fps        = flag.Int("fps", 60, "quadros por segundo: 15, 30 ou 60")
		port       = flag.Int("port", defaultPort, "porta TCP (sinalização) e UDP (mídia)")
		encoder    = flag.String("encoder", "auto", "auto, nvenc, amf, qsv, *-copy ou x264")
		ipFlag     = flag.String("ip", "", "IP ZeroTier manual (se a detecção automática falhar)")
		ffmpegPath = flag.String("ffmpeg", "", "caminho do ffmpeg.exe (padrão: ao lado do helper)")
		name       = flag.String("name", "", "nome de quem transmite")
	)
	flag.Parse()
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	log.SetOutput(os.Stderr)

	// Prioridade baixa: o jogo vem primeiro.
	windows.SetPriorityClass(windows.CurrentProcess(), windows.BELOW_NORMAL_PRIORITY_CLASS)

	ff := *ffmpegPath
	if ff == "" {
		ff = filepath.Join(exeDir(), "ffmpeg.exe")
	}

	var zt []ZTAddr
	if *ipFlag != "" {
		zt = manualZT(*ipFlag)
	} else {
		var err error
		zt, err = findZeroTier()
		if err != nil {
			log.Printf("erro ao procurar ZeroTier: %v", err)
		}
	}
	if len(zt) == 0 {
		emit("error", map[string]any{"code": "no_zerotier"})
		log.Fatal("nenhuma interface ZeroTier ativa encontrada")
	}
	for _, z := range zt {
		log.Printf("ZeroTier: %s %s (%s)", z.IP, z.Net, z.IfName)
	}

	mons := listMonitors()
	if *monitorIdx < 0 || *monitorIdx >= len(mons) {
		log.Fatalf("monitor %d não existe (há %d)", *monitorIdx, len(mons))
	}
	mon := mons[*monitorIdx]
	w, h := outputSize(mon.Width, mon.Height, *res)
	params := VideoParams{
		Src:   CaptureSource{HMonitor: mon.Handle, NativeW: mon.Width, NativeH: mon.Height},
		Width: w, Height: h, FPS: *fps,
	}
	params.BitrateKbps = autoBitrate(w, h, *fps)

	spec, err := probeEncoder(ff, params, *encoder)
	if err != nil {
		emit("error", map[string]any{"code": "no_encoder"})
		log.Fatal(err)
	}
	log.Printf("vídeo: monitor %d (%dx%d) -> %dx%d@%d, %d kbps, encoder %s",
		mon.Index, mon.Width, mon.Height, w, h, *fps, params.BitrateKbps, spec.Name)

	b, err := newBroadcaster(zt, *port)
	if err != nil {
		emit("error", map[string]any{"code": "network", "detail": err.Error()})
		log.Fatal(err)
	}
	hostname, _ := os.Hostname()
	if *name == "" {
		*name = hostname
	}
	b.info = func() any {
		return map[string]any{"name": *name, "width": params.Width, "height": params.Height, "fps": params.FPS, "viewers": b.ViewerCount()}
	}

	ctl := &encoderCtl{ffmpeg: ff, spec: spec, params: params, b: b}
	b.onViewerCount = func(n int) {
		log.Printf("espectadores: %d", n)
		emit("viewers", map[string]any{"count": n})
		ctl.setViewers(n)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := b.serveHTTP(ctx, zt, *port, nil); err != nil {
		emit("error", map[string]any{"code": "network", "detail": err.Error()})
		log.Fatal(err)
	}
	ips := []string{}
	for _, z := range zt {
		ips = append(ips, z.IP.String())
	}
	emit("ready", map[string]any{"ips": ips, "port": *port, "encoder": spec.Name, "hardware": spec.Hardware,
		"width": w, "height": h, "fps": *fps})

	<-ctx.Done()
	ctl.stop()
}

// encoderCtl liga o ffmpeg quando aparece o primeiro espectador e desliga
// alguns segundos depois que o último sai: sem ninguém assistindo, custo zero.
type encoderCtl struct {
	ffmpeg string
	spec   *encoderSpec
	params VideoParams
	b      *Broadcaster

	mu        sync.Mutex
	cancel    context.CancelFunc
	stopTimer *time.Timer
}

func (c *encoderCtl) setViewers(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > 0 {
		if c.stopTimer != nil {
			c.stopTimer.Stop()
			c.stopTimer = nil
		}
		if c.cancel == nil {
			c.startLocked()
		}
		return
	}
	if c.cancel != nil && c.stopTimer == nil {
		c.stopTimer = time.AfterFunc(5*time.Second, func() {
			if c.b.ViewerCount() == 0 {
				c.stop()
			}
		})
	}
}

func (c *encoderCtl) startLocked() {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	go func() {
		for ctx.Err() == nil {
			var last time.Time
			frames := 0
			t0 := time.Now()
			err := runEncoder(ctx, c.ffmpeg, c.spec, c.params, func(au []byte) {
				now := time.Now()
				dur := time.Second / time.Duration(c.params.FPS)
				if !last.IsZero() {
					dur = now.Sub(last)
				}
				last = now
				frames++
				if frames == 1 {
					log.Printf("primeiro quadro em %v", now.Sub(t0).Round(time.Millisecond))
				}
				c.b.WriteVideo(au, dur)
			})
			if ctx.Err() != nil {
				return
			}
			log.Printf("encoder parou (%v); reiniciando", err)
			emit("encoder_restart", map[string]any{"detail": fmt.Sprint(err)})
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
	log.Printf("encoder ligado")
}

func (c *encoderCtl) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopTimer != nil {
		c.stopTimer.Stop()
		c.stopTimer = nil
	}
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
		log.Printf("encoder desligado")
	}
}
