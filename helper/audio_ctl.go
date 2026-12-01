package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Duração de cada pacote Opus (curta = menos atraso).
const opusFrame = 10 * time.Millisecond

// AudioMode: "none", "window" (só o app da janela) ou "screen" (todos os apps
// tocando som, menos os excluídos).
type AudioConfig struct {
	Mode        string
	WindowPID   uint32
	Exclude     map[string]bool // executáveis excluídos (minúsculas)
	IgnoreRoots []uint32        // o próprio Tela (helper + app), com filhos
}

// audioCtl liga/desliga a captura junto com o vídeo (só quando há espectadores).
type audioCtl struct {
	cfg        AudioConfig
	ffmpeg     string
	onOpus     func(packet []byte)
	viewersNow func() int
	mu         sync.Mutex
	cancel     context.CancelFunc
}

func (a *audioCtl) setViewers(n int) {
	if a.cfg.Mode == "none" {
		return
	}
	if n > 0 {
		a.mu.Lock()
		if a.cancel == nil {
			ctx, cancel := context.WithCancel(context.Background())
			a.cancel = cancel
			go safe("áudio", func() { a.run(ctx) })
		}
		a.mu.Unlock()
		return
	}
	// Desliga junto com o vídeo, alguns segundos depois que o último sai.
	time.AfterFunc(5*time.Second, func() {
		if a.viewersNow() == 0 {
			a.Stop()
		}
	})
}

func (a *audioCtl) Stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
		log.Printf("áudio desligado")
	}
}

func (a *audioCtl) run(ctx context.Context) {
	log.Printf("áudio ligado (modo %s)", a.cfg.Mode)
	mixer := newAudioMixer()
	defer mixer.StopAll()

	// Codificador Opus (ffmpeg) alimentado pelo mixer.
	for ctx.Err() == nil {
		err := a.runOpus(ctx, mixer)
		if ctx.Err() != nil {
			return
		}
		log.Printf("áudio: codificador parou (%v); reiniciando", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (a *audioCtl) runOpus(ctx context.Context, mixer *audioMixer) error {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, a.ffmpeg, "-hide_banner", "-loglevel", "error",
		"-f", "s16le", "-ar", "48000", "-ac", "2", "-i", "pipe:0",
		"-c:a", "libopus", "-b:a", "128k", "-vbr", "on", "-application", "lowdelay", "-frame_duration", "10",
		"-f", "ogg", "-page_duration", "10000", "-flush_packets", "1", "-avioflags", "direct", "pipe:1")
	cmd.SysProcAttr = hiddenProc(false) // Opus: quase nada de processador
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}

	// Quem capturar: atualiza a cada 2 s (apps que começam a tocar entram sozinhos).
	go safe("lista de apps com som", func() { a.watchSources(cctx, mixer) })
	go safe("mixer de áudio", func() {
		mixer.Run(cctx, func(pcm []byte) error {
			_, err := stdin.Write(pcm)
			return err
		})
	})

	err = readOggOpus(stdout, a.onOpus)
	cancel()
	cmd.Wait()
	return err
}

func (a *audioCtl) watchSources(ctx context.Context, mixer *audioMixer) {
	failed := map[uint32]time.Time{}
	update := func() {
		want := a.wantedPIDs()
		wantSet := map[uint32]bool{}
		for _, p := range want {
			wantSet[p] = true
			if mixer.Has(p) {
				continue
			}
			if t, ok := failed[p]; ok && time.Since(t) < 10*time.Second {
				continue
			}
			if err := mixer.Add(p); err != nil {
				log.Printf("%v", err)
				failed[p] = time.Now()
			} else {
				log.Printf("áudio: capturando processo %d (%s)", p, filepath.Base(processPath(p)))
			}
		}
		for _, p := range mixer.PIDs() {
			if !wantSet[p] && (a.cfg.Mode == "screen" || !processAlive(p)) {
				mixer.Remove(p)
				log.Printf("áudio: parou de capturar processo %d", p)
			}
		}
	}
	update()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			safe("lista de apps com som", update)
		}
	}
}

// wantedPIDs decide quais processos capturar agora.
func (a *audioCtl) wantedPIDs() []uint32 {
	if a.cfg.Mode == "window" {
		if a.cfg.WindowPID != 0 && processAlive(a.cfg.WindowPID) {
			return []uint32{a.cfg.WindowPID} // inclui a árvore de processos filhos
		}
		return nil
	}
	apps := listAudioApps(a.cfg.IgnoreRoots)
	tree := processTree()
	var pids []uint32
	for _, app := range apps {
		if a.cfg.Exclude[app.Exe] {
			continue
		}
		pids = append(pids, app.PIDs...)
	}
	// Se um processo e um "pai" dele estão na lista, captura só o pai (que já
	// inclui os filhos) para não duplicar o som.
	var out []uint32
	for _, p := range pids {
		dup := false
		for _, q := range pids {
			if q != p && descendsFrom(tree, p, q) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, p)
		}
	}
	return out
}

// readOggOpus lê páginas Ogg e entrega cada pacote Opus (pulando cabeçalhos).
func readOggOpus(r io.Reader, onPacket func([]byte)) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var partial []byte
	packets := 0
	hdr := make([]byte, 27)
	for {
		if _, err := io.ReadFull(br, hdr); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		if string(hdr[:4]) != "OggS" {
			return errors.New("fluxo Ogg inválido")
		}
		nseg := int(hdr[26])
		segs := make([]byte, nseg)
		if _, err := io.ReadFull(br, segs); err != nil {
			return err
		}
		total := 0
		for _, s := range segs {
			total += int(s)
		}
		body := make([]byte, total)
		if _, err := io.ReadFull(br, body); err != nil {
			return err
		}
		_ = binary.LittleEndian // (granule não é necessário)
		off := 0
		for _, s := range segs {
			partial = append(partial, body[off:off+int(s)]...)
			off += int(s)
			if s < 255 { // fim de pacote
				packets++
				if packets > 2 && len(partial) > 0 { // 1º = OpusHead, 2º = OpusTags
					onPacket(partial)
				}
				partial = nil
			}
		}
	}
}

// parseExclude transforma "a.exe,b.exe" em conjunto (minúsculas).
func parseExclude(s string) map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Split(s, ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			m[e] = true
		}
	}
	return m
}
