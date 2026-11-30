// tela-helper: captura a tela, codifica uma única vez na GPU e envia o mesmo
// stream para todos os espectadores via WebRTC, só pela rede ZeroTier.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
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

// Uso:
//
//	tela-helper [serve] [flags]   transmite (padrão)
//	tela-helper discover [-peers ip1,ip2]   lista quem está ao vivo (JSON no stdout)
//	tela-helper firewall          cria as regras do firewall do Windows (pede UAC)
//	tela-helper firewall-check    sai com código 0 se as regras já existem
func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	log.SetOutput(os.Stderr)
	killChildrenWithMe()

	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	port := fs.Int("port", defaultPort, "porta TCP (sinalização) e UDP (mídia)")
	ipFlag := fs.String("ip", "", "IP ZeroTier manual (se a detecção automática falhar)")
	watchStdin := fs.Bool("stdin", false, "encerrar quando o stdin fechar (processo pai morreu)")

	switch cmd {
	case "firewall-check":
		fs.Parse(args)
		if firewallOK() {
			os.Exit(0)
		}
		os.Exit(1)
	case "firewall-apply": // já elevado (chamado por "firewall")
		fs.Parse(args)
		if err := firewallApply(*port); err != nil {
			log.Fatal(err)
		}
		return
	case "firewall":
		fs.Parse(args)
		if err := firewallSetup(*port); err != nil {
			emit("firewall", map[string]any{"ok": false, "detail": err.Error()})
			os.Exit(1)
		}
		emit("firewall", map[string]any{"ok": true})
		return
	case "monitors":
		b, _ := json.Marshal(listMonitors())
		os.Stdout.Write(append(b, '\n'))
		return
	case "discover":
		peers := fs.String("peers", "", "IPs extras separados por vírgula (digitados à mão)")
		fs.Parse(args)
		ctx := mainContext(*watchStdin)
		zt := zerotierOrDie(*ipFlag)
		var extra []string
		if *peers != "" {
			extra = strings.Split(*peers, ",")
		}
		if err := runDiscover(ctx, zt, extra); err != nil {
			log.Fatal(err)
		}
		return
	case "serve":
		serve(fs, args, port, ipFlag, watchStdin)
	default:
		log.Fatalf("comando desconhecido: %s", cmd)
	}
}

func mainContext(watchStdin bool) context.Context {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	if watchStdin {
		go func() {
			io.Copy(io.Discard, os.Stdin)
			cancel()
		}()
	}
	return ctx
}

func zerotierOrDie(manualIP string) []ZTAddr {
	var zt []ZTAddr
	if manualIP != "" {
		zt = manualZT(manualIP)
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
	return zt
}

func randomID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func serve(fs *flag.FlagSet, args []string, port *int, ipFlag *string, watchStdin *bool) {
	var (
		monitorIdx = fs.Int("monitor", 0, "índice do monitor")
		res        = fs.Int("res", 1080, "altura de saída: 720, 1080, 1440 ou 0 (fonte)")
		fps        = fs.Int("fps", 60, "quadros por segundo: 15, 30 ou 60")
		encoder    = fs.String("encoder", "auto", "auto, nvenc, amf, qsv, *-copy ou x264")
		ffmpegPath = fs.String("ffmpeg", "", "caminho do ffmpeg.exe (padrão: ao lado do helper)")
		name       = fs.String("name", "", "nome de quem transmite")
		title      = fs.String("title", "", "o que está sendo transmitido (ex.: \"Tela inteira\")")
		hwnd       = fs.Uint64("hwnd", 0, "capturar esta janela em vez de um monitor")
	)
	fs.Parse(args)

	// Prioridade baixa: o jogo vem primeiro.
	windows.SetPriorityClass(windows.CurrentProcess(), windows.BELOW_NORMAL_PRIORITY_CLASS)

	ff := *ffmpegPath
	if ff == "" {
		ff = filepath.Join(exeDir(), "ffmpeg.exe")
	}
	zt := zerotierOrDie(*ipFlag)

	var src CaptureSource
	if *hwnd != 0 {
		h := uintptr(*hwnd)
		if !isWindow(h) {
			emit("error", map[string]any{"code": "window_gone"})
			log.Fatal("a janela não existe mais")
		}
		if isMinimized(h) {
			emit("error", map[string]any{"code": "window_minimized"})
			log.Fatal("a janela está minimizada")
		}
		ww, wh, ok := windowSize(h)
		if !ok {
			emit("error", map[string]any{"code": "window_gone"})
			log.Fatal("não foi possível ler o tamanho da janela")
		}
		src = CaptureSource{HWND: h, NativeW: ww, NativeH: wh}
	} else {
		mons := listMonitors()
		if *monitorIdx < 0 || *monitorIdx >= len(mons) {
			log.Fatalf("monitor %d não existe (há %d)", *monitorIdx, len(mons))
		}
		mon := mons[*monitorIdx]
		src = CaptureSource{HMonitor: mon.Handle, NativeW: mon.Width, NativeH: mon.Height}
	}
	w, h := outputSize(src.NativeW, src.NativeH, *res)
	params := VideoParams{Src: src, Width: w, Height: h, FPS: *fps}
	params.BitrateKbps = autoBitrate(w, h, *fps)

	spec, err := probeEncoder(ff, params, *encoder)
	if err != nil {
		emit("error", map[string]any{"code": "no_encoder"})
		log.Fatal(err)
	}
	log.Printf("vídeo: fonte %dx%d -> %dx%d@%d, %d kbps, encoder %s",
		src.NativeW, src.NativeH, w, h, *fps, params.BitrateKbps, spec.Name)

	b, err := newBroadcaster(zt, *port)
	if err != nil {
		emit("error", map[string]any{"code": "network", "detail": err.Error()})
		log.Fatal(err)
	}
	hostname, _ := os.Hostname()
	if *name == "" {
		*name = hostname
	}
	if *title == "" {
		*title = "Tela inteira"
	}
	id := randomID()
	announce := func() Announcement {
		return Announcement{ID: id, Name: *name, Title: *title, Port: *port,
			Width: params.Width, Height: params.Height, FPS: params.FPS, Viewers: b.ViewerCount()}
	}
	b.info = func() any { return announce() }

	ctl := &encoderCtl{ffmpeg: ff, spec: spec, params: params, b: b}
	b.onViewerCount = func(n int) {
		log.Printf("espectadores: %d", n)
		emit("viewers", map[string]any{"count": n})
		ctl.setViewers(n)
	}

	ctx := mainContext(*watchStdin)
	if err := b.serveHTTP(ctx, zt, *port, nil); err != nil {
		emit("error", map[string]any{"code": "network", "detail": err.Error()})
		log.Fatal(err)
	}
	if err := runResponder(ctx, zt, announce); err != nil {
		emit("error", map[string]any{"code": "network", "detail": err.Error()})
		log.Fatal(err)
	}
	if !firewallOK() {
		emit("firewall", map[string]any{"ok": false})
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
			if h := c.params.Src.HWND; h != 0 && !isWindow(h) {
				log.Printf("a janela foi fechada; encerrando")
				emit("error", map[string]any{"code": "window_gone"})
				os.Exit(3)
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
