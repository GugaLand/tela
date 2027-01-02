// tela-helper: captura a tela, codifica uma única vez na GPU e envia o mesmo
// stream para todos os espectadores via WebRTC, só pela rede ZeroTier.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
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
//	tela-helper phone             repassa as transmissões para o celular (rede de casa)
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
	case "probe":
		// Descobre qual encoder este PC usa (o app chama ao abrir).
		ffmpegPath := fs.String("ffmpeg", "", "caminho do ffmpeg.exe")
		fs.Parse(args)
		ff := *ffmpegPath
		if ff == "" {
			ff = filepath.Join(exeDir(), "ffmpeg.exe")
		}
		logSystem(ff)
		if !ffmpegExists(ff) {
			emit("probe", map[string]any{"ok": false, "error": "no_ffmpeg"})
			os.Exit(1)
		}
		mons := listMonitors()
		if len(mons) == 0 {
			emit("probe", map[string]any{"ok": false})
			os.Exit(1)
		}
		m := mons[0]
		for _, mm := range mons {
			if mm.Primary {
				m = mm
			}
		}
		w, h := outputSize(m.Width, m.Height, 720)
		p := VideoParams{Src: CaptureSource{HMonitor: m.Handle, NativeW: m.Width, NativeH: m.Height}, Width: w, Height: h, FPS: 30}
		spec, err := probeEncoder(ff, p, "")
		if err != nil {
			emit("probe", map[string]any{"ok": false})
			os.Exit(1)
		}
		emit("probe", map[string]any{"ok": true, "encoder": spec.Name, "hardware": spec.Hardware})
		return
	case "audio-apps":
		// Apps tocando som agora (para a lista de exclusão do modo Tela inteira).
		ignorePID := fs.Uint("ignore-pid", 0, "processo a ignorar, com filhos (o app Tela)")
		fs.Parse(args)
		apps := listAudioApps([]uint32{uint32(os.Getpid()), uint32(*ignorePID)})
		b, _ := json.Marshal(apps)
		os.Stdout.Write(append(b, '\n'))
		return
	case "sysload":
		// Carga do processador e da placa de vídeo a cada 5 s (para o registro).
		fs.Parse(args)
		if err := runSysLoad(mainContext(*watchStdin, nil), 5*time.Second); err != nil {
			log.Fatal(err)
		}
		return
	case "monitors":
		b, _ := json.Marshal(listMonitors())
		os.Stdout.Write(append(b, '\n'))
		return
	case "discover":
		peers := fs.String("peers", "", "IPs extras separados por vírgula (digitados à mão)")
		fs.Parse(args)
		ctx := mainContext(*watchStdin, nil)
		zt := zerotierOrDie(*ipFlag)
		var extra []string
		if *peers != "" {
			extra = strings.Split(*peers, ",")
		}
		if err := runDiscover(ctx, zt, extra); err != nil {
			log.Fatal(err)
		}
		return
	case "phone":
		fs.Parse(args)
		if err := runPhone(*watchStdin, *ipFlag); err != nil {
			emit("phone", map[string]any{"ok": false, "error": err.Error()})
			log.Fatal(err)
		}
	case "serve":
		serve(fs, args, port, ipFlag, watchStdin)
	default:
		log.Fatalf("comando desconhecido: %s", cmd)
	}
}

// mainContext termina com Ctrl+C ou, com watchStdin, quando o app fecha o stdin.
// onLine (opcional) recebe cada linha do stdin: é por ali que o app manda
// comandos durante a transmissão (por exemplo, trocar a qualidade).
func mainContext(watchStdin bool, onLine func(string)) context.Context {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	if watchStdin {
		go func() {
			sc := bufio.NewScanner(os.Stdin)
			for sc.Scan() {
				if onLine != nil {
					line := sc.Text()
					safe("comando do app", func() { onLine(line) })
				}
			}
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
		res        = fs.Int("res", 1080, "altura de saída: 720, 1080, 1440, 2160 (4K) ou 0 (fonte)")
		fps        = fs.Int("fps", 60, "quadros por segundo: 30, 60 ou 120 (15 ainda aceito)")
		encoder    = fs.String("encoder", "auto", "auto, nvenc, amf, qsv, *-copy ou x264")
		ffmpegPath = fs.String("ffmpeg", "", "caminho do ffmpeg.exe (padrão: ao lado do helper)")
		name       = fs.String("name", "", "nome de quem transmite")
		title      = fs.String("title", "", "o que está sendo transmitido (ex.: \"Tela inteira\")")
		hwnd       = fs.Uint64("hwnd", 0, "capturar esta janela em vez de um monitor")
		audioMode  = fs.String("audio", "auto", "none, window, screen ou auto (window com -hwnd, senão screen)")
		audioExcl  = fs.String("audio-exclude", "discord.exe,discordptb.exe,discordcanary.exe", "executáveis excluídos do áudio (Tela inteira)")
		parentPID  = fs.Uint("parent-pid", 0, "processo do app Tela (excluído do áudio, com filhos)")
		audioPID   = fs.Uint("audio-pid", 0, "(testes) captura o áudio só deste processo")
		pointing   = fs.Bool("point", false, "quem assiste pode apontar na tela")
		boostMax   = fs.Int("boost-max", boostMaxSum, "maior envio somado (kbps) com a imagem mais nítida; 0 desliga")
		idFlag     = fs.String("id", "", "identificador da transmissão (o app mantém o mesmo ao reiniciar)")
	)
	fs.Parse(args)

	// Prioridade acima do normal: o helper usa ~1–3% de um núcleo, mas o envio do
	// vídeo precisa ser pontual; com um jogo lotando o processador, a imagem saía
	// em trancos para quem assiste. (O x264, que pesa, continua com prioridade baixa.)
	_ = windows.SetPriorityClass(windows.CurrentProcess(), windows.ABOVE_NORMAL_PRIORITY_CLASS)

	ff := *ffmpegPath
	if ff == "" {
		ff = filepath.Join(exeDir(), "ffmpeg.exe")
	}
	logSystem(ff)
	if !ffmpegExists(ff) {
		emit("error", map[string]any{"code": "no_ffmpeg"})
		log.Fatal("ffmpeg não encontrado")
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
		log.Printf("capturando janela %d: %dx%d", h, ww, wh)
	} else {
		mons := listMonitors()
		if *monitorIdx < 0 || *monitorIdx >= len(mons) {
			emit("error", map[string]any{"code": "no_monitor"})
			log.Fatalf("monitor %d não existe (há %d)", *monitorIdx, len(mons))
		}
		mon := mons[*monitorIdx]
		log.Printf("capturando monitor %d: %dx%d", *monitorIdx, mon.Width, mon.Height)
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
	id := *idFlag
	if id == "" {
		id = randomID()
	}
	ladder := buildLadder(src.NativeW, src.NativeH, *res, *fps)
	ctl := newEncoderCtl(ff, spec, params, b.video, func() int { return b.laneCount(laneMain) }, "")
	light := newEncoderCtl(ff, spec, params, b.light, func() int { return b.laneCount(laneLight) }, " (leve)")
	b.onKeyframeRequest = func(l lane, who string) bool {
		if l == laneLight {
			return light.RequestKeyframe(who)
		}
		return ctl.RequestKeyframe(who)
	}
	b.pointing.Store(*pointing)
	b.onPoint = func(name string, x, y float64) {
		p := ctl.Params()
		if r, ok := sourceRect(src); ok {
			if sx, sy, ok := pointToScreen(x, y, p.Width, p.Height, r); ok {
				emit("point", map[string]any{"name": name, "x": sx, "y": sy})
			}
		}
	}
	announce := func() Announcement {
		p := ctl.Params()
		return Announcement{ID: id, Name: *name, Title: *title, Port: *port,
			Width: p.Width, Height: p.Height, FPS: p.FPS, Viewers: b.PublicViewerCount()}
	}
	b.info = func() any { return announce() }

	emitQuality := func(r Rung, level int, reason string) {
		emit("quality", map[string]any{"width": r.Width, "height": r.Height, "fps": r.FPS,
			"reduced": level > 0, "reason": reason})
	}
	q := newQualityCtl(ladder, func(r Rung, level int, reason string) {
		ctl.reconfigure(r)
		emitQuality(r, level, reason)
	})
	// "PC no limite" só no modo sem placa de vídeo (x264). Encoders da placa
	// (NVENC/AMF/QSV) praticamente não ficam sobrecarregados em 1080p/1440p, e
	// a medição dava alarme falso quando a tela gera poucos quadros.
	if !spec.Hardware {
		ctl.onLag = q.EncoderLag
	}
	if spec.Hardware {
		q.boost.max = *boostMax
	}
	q.boost.onBad = func(kbps int) { emit("boost_bad", map[string]any{"kbps": kbps}) }
	log.Printf("escada de qualidade: %v", ladder)
	split := &splitter{b: b, qMain: q, light: light, enabled: spec.Hardware,
		qLight: newQualityCtl(ladder, func(r Rung, _ int, _ string) { light.reconfigure(r) })}

	// Áudio: só do app da janela (modo aplicativo) ou de todos os apps menos os
	// excluídos (modo tela inteira). O próprio Tela nunca entra.
	mode := *audioMode
	if mode == "auto" {
		mode = "screen"
		if *hwnd != 0 {
			mode = "window"
		}
	}
	acfg := AudioConfig{Mode: mode, Exclude: parseExclude(*audioExcl),
		IgnoreRoots: []uint32{uint32(os.Getpid()), uint32(*parentPID)}}
	if *audioPID != 0 {
		mode, acfg.Mode = "window", "window"
		acfg.WindowPID = uint32(*audioPID)
	} else if mode == "window" {
		acfg.WindowPID = windowPID(uintptr(*hwnd))
		for _, r := range acfg.IgnoreRoots {
			if r != 0 && descendsFrom(processTree(), acfg.WindowPID, r) {
				acfg.Mode = "none" // transmitindo a janela do próprio Tela: sem áudio (evita eco)
			}
		}
	}
	actl := &audioCtl{cfg: acfg, ffmpeg: ff, viewersNow: b.ViewerCount}
	if acfg.Mode != "none" {
		if err := b.EnableAudio(); err != nil {
			log.Printf("áudio desativado: %v", err)
			acfg.Mode = "none"
			actl.cfg.Mode = "none"
		}
		actl.onOpus = b.WriteAudio
	}
	log.Printf("áudio: modo %s (pid janela %d, excluídos %v)", acfg.Mode, acfg.WindowPID, *audioExcl)

	var changeMu sync.Mutex // um aviso por vez: entrada, saída e troca de versão podem coincidir
	b.onViewerCount = func(total, public int) {
		changeMu.Lock()
		defer changeMu.Unlock()
		names := b.PublicViewerNames()
		log.Printf("espectadores: %d (conexões, incluindo a prévia: %d) %q", public, total, names)
		emit("viewers", map[string]any{"count": public, "names": names, "light": b.LightViewerNames()})
		if public == 0 {
			q.ViewersLeft()
		}
		ctl.setViewers(b.laneCount(laneMain))
		light.setViewers(b.laneCount(laneLight))
		actl.setViewers(total)
	}

	// Comandos do app durante a transmissão (uma linha JSON por comando):
	//   {"cmd":"quality","res":720,"fps":30}  troca resolução/FPS sem parar
	ctx := mainContext(*watchStdin, func(line string) {
		var c struct {
			Cmd string `json:"cmd"`
			Res int    `json:"res"`
			FPS int    `json:"fps"`
			On  bool   `json:"on"`
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff")) // tolera BOM e \r
		if json.Unmarshal([]byte(line), &c) != nil {
			log.Printf("comando do app inválido: %q", line)
			return
		}
		switch c.Cmd {
		case "point":
			b.SetPointing(c.On)
		case "quality":
			if c.FPS != 15 && c.FPS != 30 && c.FPS != 60 && c.FPS != 120 {
				c.FPS = ctl.Params().FPS
			}
			nl := buildLadder(src.NativeW, src.NativeH, c.Res, c.FPS)
			q.SetLadder(nl)
			if low := lightLadder(nl, 0); low != nil {
				split.qLight.SetLadder(low)
				light.reconfigure(low[0])
			}
			ctl.reconfigure(nl[0]) // troca sem piscar (o ffmpeg novo assume no 1º keyframe)
			log.Printf("qualidade escolhida durante a transmissão: %s", nl[0])
			emitQuality(nl[0], 0, "")
			emit("settings", map[string]any{"res": c.Res, "fps": c.FPS, "width": nl[0].Width, "height": nl[0].Height})
		}
	})
	if err := b.serveHTTP(ctx, zt, *port, nil); err != nil {
		emit("error", map[string]any{"code": "network", "detail": err.Error()})
		log.Fatal(err)
	}
	sayBye, err := runResponder(ctx, zt, announce)
	if err != nil {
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

	// A cada 2 s: mede a saúde de cada espectador e ajusta a qualidade.
	diagTick := 0
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !ctl.Running() && !light.Running() {
					continue
				}
				hs := b.Health()
				split.Tick(hs)
				diagTick++
				if diagTick%5 == 0 { // a cada 10 s: registro para diagnosticar problemas
					logDiag(b, ctl, light, hs)
				}
				if os.Getenv("TELA_DEBUG_HEALTH") != "" {
					log.Printf("saúde: %+v", hs)
				}
			}
		}
	}()

	<-ctx.Done()
	b.Goodbye() // avisa quem está assistindo que a transmissão terminou
	sayBye()    // e tira o cartão da lista "Ao vivo agora" de todo mundo
	ctl.stop()
	light.stop()
	actl.Stop()
}

var lastDiag struct {
	frames, bytes, light int64
	at                   time.Time
}

// logDiag registra o que está saindo e como cada espectador está recebendo.
func logDiag(b *Broadcaster, ctl, light *encoderCtl, hs []ViewerHealth) {
	frames, bytes := b.video.frames.Load(), b.video.bytes.Load()
	now := time.Now()
	if !lastDiag.at.IsZero() {
		secs := now.Sub(lastDiag.at).Seconds()
		p := ctl.Params()
		lag, gap, keyReqs, restarts := ctl.takeDiag()
		line := fmt.Sprintf("diagnóstico: enviando %.1f quadros/s, %.0f kbps (alvo %dx%d@%d %d kbps), fila de envio %d ms,"+
			" atraso do encoder até %.2f s, maior pausa %.2f s, keyframes pedidos %d, encoder reiniciado %d, na frente: %s",
			float64(frames-lastDiag.frames)/secs, float64(bytes-lastDiag.bytes)*8/secs/1000,
			p.Width, p.Height, p.FPS, p.BitrateKbps, b.video.BacklogMs(), lag, gap.Seconds(), keyReqs, restarts, foreground())
		if light.Running() {
			line += fmt.Sprintf(" | versão leve %s, enviando %.0f kbps", light.rung(), float64(b.light.bytes.Load()-lastDiag.light)*8/secs/1000)
		}
		for _, h := range hs {
			who := h.Who
			if h.Light {
				who += " (leve)"
			}
			line += fmt.Sprintf(" | %s: perda %.1f%%, ping %.0f ms, jitter %.0f ms", who, h.Loss*100, h.RTT*1000, h.Jitter*1000)
		}
		log.Print(line)
	}
	lastDiag.frames, lastDiag.bytes, lastDiag.light, lastDiag.at = frames, bytes, b.light.bytes.Load(), now
}
