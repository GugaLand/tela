package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// CaptureSource diz o que capturar: um monitor (HMonitor) ou uma janela (HWND).
type CaptureSource struct {
	HMonitor uintptr
	HWND     uintptr
	// Tamanho nativo da fonte (pixels físicos), usado para calcular a escala.
	NativeW, NativeH int
}

// VideoParams é o que o ffmpeg precisa para uma sessão de captura+encode.
type VideoParams struct {
	Src         CaptureSource
	Width       int // resolução de saída (já calculada, par)
	Height      int
	FPS         int
	BitrateKbps int
}

// encoderSpec descreve um caminho captura→encoder. "filter" é anexado ao
// gfxcapture (que entrega texturas D3D11 BGRA na GPU).
type encoderSpec struct {
	Name     string
	Hardware bool
	filter   string
	args     func(p VideoParams) []string
}

// captureRateFactor: a captura pede até FPS*2 quadros/s (ver sourceFilter) e
// declara essa taxa ao encoder, que divide o bitrate por ela para saber quanto
// cabe em cada quadro. Como o select só deixa passar FPS quadros/s, sem
// compensar saía metade do bitrate (7962 kbps pedidos, 3983 enviados).
const captureRateFactor = 2

func rcArgs(p VideoParams) []string {
	b := strconv.Itoa(p.BitrateKbps*captureRateFactor) + "k"
	// Buffer de ~250 ms. Com tela parada o Windows não manda quadro, então o
	// quadro logo depois de uma mudança (trocar de app) é o que fica na tela:
	// com 100 ms ele saía com ~30 KB e a metade de baixo borrada até a próxima
	// mudança. 250 ms deixa um quadro de texto denso sair nítido (~150–250 KB)
	// sem os keyframes de 15x que 0,5 s causava (o envio cadenciado espalha).
	buf := strconv.Itoa(p.BitrateKbps/4) + "k"
	return []string{"-b:v", b, "-maxrate", b, "-bufsize", buf}
}

func amfArgs(p VideoParams) []string {
	// -refs 1: a AMF usava até 4 quadros de referência; o decoder de placas
	// NVIDIA no Chromium travava com esse fluxo (pedia keyframe sem parar).
	// Com 1 referência o fluxo fica igual ao da NVENC.
	// hqcbr: o cbr comum dá a cada quadro só a sua fatia do bitrate, mesmo com
	// tela parada; o quadro depois de trocar de app saía borrado e ficava assim.
	// O hqcbr usa a folga (quadros até ~240 KB) e mantém a média no alvo.
	return append([]string{"-c:v", "h264_amf", "-usage", "ultralowlatency", "-quality", "speed",
		"-profile:v", "high", "-rc", "hqcbr", "-bf", "0", "-refs", "1", "-async_depth", "1", "-forced_idr", "1"}, rcArgs(p)...)
}

// vbr com teto (maxrate/bufsize): em cbr a NVENC enchia cada quadro até a sua
// fatia com dados de enchimento (o Pion joga fora) em vez de usar os bits na
// imagem; com tela parada o quadro depois de uma mudança ficava borrado.
//
// init_qp*: sem isso a NVENC começa no mínimo de qualidade e sobe aos poucos.
// Como cada espectador que entra liga um encoder novo (RequestKeyframe), o
// primeiro keyframe saía com ~35 KB em 1440p (borrado até a cena mexer bastante).
// Começando em QP 24 ele sai nítido; o controle de bitrate assume nos seguintes.
func nvencArgs(p VideoParams) []string {
	return append([]string{"-c:v", "h264_nvenc", "-preset", "p1", "-tune", "ull", "-profile:v", "high",
		"-rc", "vbr", "-bf", "0", "-zerolatency", "1", "-delay", "0", "-forced-idr", "1",
		"-init_qpI", "24", "-init_qpP", "26", "-init_qpB", "28"}, rcArgs(p)...)
}

func qsvArgs(p VideoParams) []string {
	return append([]string{"-c:v", "h264_qsv", "-preset", "veryfast", "-profile:v", "high",
		"-bf", "0", "-async_depth", "1", "-forced_idr", "1", "-low_delay_brc", "1", "-look_ahead", "0"}, rcArgs(p)...)
}

func x264Args(p VideoParams) []string {
	return append([]string{"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
		"-profile:v", "high", "-bf", "0", "-x264-params", "nal-hrd=none"}, rcArgs(p)...)
}

const cpuCopy = ",hwdownload,format=bgra,format=nv12"

// Ordem de preferência: zero-copy na GPU primeiro, depois com cópia, depois x264.
var encoderSpecs = []encoderSpec{
	{Name: "nvenc", Hardware: true, filter: "", args: nvencArgs},
	{Name: "amf", Hardware: true, filter: ",vpp_amf=format=nv12", args: amfArgs},
	{Name: "qsv", Hardware: true, filter: ",hwmap=derive_device=qsv,format=qsv,vpp_qsv=format=nv12", args: qsvArgs},
	{Name: "nvenc-copy", Hardware: true, filter: cpuCopy, args: nvencArgs},
	{Name: "amf-copy", Hardware: true, filter: cpuCopy, args: amfArgs},
	{Name: "qsv-copy", Hardware: true, filter: cpuCopy, args: qsvArgs},
	{Name: "x264", Hardware: false, filter: ",hwdownload,format=bgra,format=yuv420p", args: x264Args},
}

func findSpec(name string) *encoderSpec {
	for i := range encoderSpecs {
		if encoderSpecs[i].Name == name {
			return &encoderSpecs[i]
		}
	}
	return nil
}

func sourceFilter(p VideoParams) string {
	var sb strings.Builder
	sb.WriteString("gfxcapture=")
	if p.Src.HWND != 0 {
		fmt.Fprintf(&sb, "hwnd=%d", p.Src.HWND)
	} else {
		fmt.Fprintf(&sb, "hmonitor=%d", p.Src.HMonitor)
	}
	// max_framerate do Windows é um intervalo MÍNIMO entre quadros: com monitor
	// de 180 Hz (um quadro a cada 5,6 ms) e limite 120 (8,3 ms), ele descarta um
	// sim, um não e sobram 90; com 144 Hz e limite 60 sobravam 48. Então a
	// captura pega até o dobro e o select abaixo escolhe os quadros por igual.
	fmt.Fprintf(&sb, ":max_framerate=%d:capture_cursor=1", p.FPS*captureRateFactor)
	if p.Width != p.Src.NativeW || p.Height != p.Src.NativeH {
		// Redimensiona na GPU, dentro da própria captura.
		fmt.Fprintf(&sb, ":width=%d:height=%d:resize_mode=scale_aspect", p.Width, p.Height)
	} else {
		// -2: arredonda para número par (janela com tamanho ímpar, ex.: 1428x747,
		// fazia todos os encoders recusarem a imagem).
		sb.WriteString(":width=-2:height=-2:resize_mode=scale_aspect")
	}
	sb.WriteString("," + frameSelect(p.FPS))
	return sb.String()
}

// frameSelect deixa passar no máximo ~um quadro a cada 1/fps s, escolhido por
// "faixas" de tempo (não por intervalo mínimo, que só sabe pular 1 em 2, 1 em
// 3...). Um quadro ≥ 90% do intervalo depois do anterior também passa, para não
// perder quadro quando o monitor tem a mesma frequência pedida (60 Hz a 60 fps).
// Tela parada: o Windows não manda quadro e o select não inventa repetidos.
func frameSelect(fps int) string {
	return fmt.Sprintf("select='isnan(prev_selected_t)+gt(floor(t*%d),floor(prev_selected_t*%d))+gte(t-prev_selected_t,%.5f)'",
		fps, fps, 0.9/float64(fps))
}

func ffmpegArgs(spec *encoderSpec, p VideoParams, probe bool) []string {
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error",
		"-filter_complex", sourceFilter(p) + spec.filter,
		"-an", "-fps_mode", "passthrough"}
	args = append(args, spec.args(p)...)
	if probe {
		// Só 1 quadro: o Windows só manda quadro novo quando algo muda na tela.
		// Com 3, uma janela parada nunca completava o teste e TODOS os encoders
		// "falhavam" por tempo (erro "Não foi possível iniciar a transmissão").
		return append(args, "-frames:v", "1", "-f", "null", "-")
	}
	gop := strconv.Itoa(p.FPS * 5)
	args = append(args,
		"-g", gop,
		// Keyframe automático a cada 4 s, com SPS/PPS repetidos. Quem entra ou perde
		// a imagem pede um na hora (PLI) e o helper liga um encoder novo (ver
		// RequestKeyframe), então o automático pode ser mais espaçado: menos picos.
		"-force_key_frames", "expr:gte(t,n_forced*4)",
		"-bsf:v", "dump_extra=freq=keyframe,h264_metadata=aud=insert",
		"-flush_packets", "1", "-f", "h264", "pipe:1")
	return args
}

// hiddenProc esconde a janela do ffmpeg. Prioridade:
//   - encoder na placa de vídeo: ACIMA DO NORMAL. Ele usa pouquíssimo
//     processador, mas precisa ser atendido na hora. Com o processador lotado
//     por um jogo, em prioridade normal os quadros saíam em trancos (pausas de
//     até 160 ms); assim, a maior pausa ficou em ~30 ms.
//   - x264 (sem placa): ABAIXO DO NORMAL, porque ele pesa no processador e o
//     jogo tem que vir primeiro.
func hiddenProc(lowPriority bool) *syscall.SysProcAttr {
	flags := uint32(windows.CREATE_NO_WINDOW | windows.ABOVE_NORMAL_PRIORITY_CLASS)
	if lowPriority {
		flags = windows.CREATE_NO_WINDOW | windows.BELOW_NORMAL_PRIORITY_CLASS
	}
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
}

// probeEncoder testa cada caminho com a fonte real e devolve o primeiro que funciona.
func probeEncoder(ffmpeg string, p VideoParams, only string) (*encoderSpec, error) {
	pp := p
	pp.BitrateKbps = 2000
	// Um encoder já conhecido (guardado pelo app) é testado primeiro; se falhar,
	// testa todos de novo (driver atualizado, GPU trocada etc.).
	order := []*encoderSpec{}
	if s := findSpec(only); s != nil {
		order = append(order, s)
	}
	for i := range encoderSpecs {
		if encoderSpecs[i].Name != only {
			order = append(order, &encoderSpecs[i])
		}
	}
	for _, spec := range order {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		cmd := exec.CommandContext(ctx, ffmpeg, ffmpegArgs(spec, pp, true)...)
		cmd.SysProcAttr = hiddenProc(true)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		start := time.Now()
		err := cmd.Run()
		timedOut := ctx.Err() == context.DeadlineExceeded
		cancel()
		if err == nil {
			log.Printf("encoder %s OK (%v)", spec.Name, time.Since(start).Round(time.Millisecond))
			return spec, nil
		}
		msg := strings.TrimSpace(stderr.String())
		if timedOut {
			msg = "não respondeu em 8 s (nenhum quadro chegou da captura) " + msg
		}
		// O motivo aparece no começo ou no fim da mensagem do ffmpeg: guarda os dois.
		if len(msg) > 800 {
			msg = strings.ToValidUTF8(msg[:300]+" … "+msg[len(msg)-500:], "")
		}
		msg = strings.ReplaceAll(msg, "\r\n", " | ")
		msg = strings.ReplaceAll(msg, "\n", " | ")
		log.Printf("encoder %s indisponível: %v %s", spec.Name, err, msg)
	}
	return nil, fmt.Errorf("nenhum encoder funcionou")
}

// runEncoder roda o ffmpeg até ctx ser cancelado, entregando cada quadro (access unit) em onAU.
// onLag recebe, a cada segundo, quantos segundos o encoder está atrasado em
// relação ao relógio (só quando saíram quadros novos). Se cresce, o PC não
// está dando conta.
func runEncoder(ctx context.Context, ffmpeg string, spec *encoderSpec, p VideoParams, onAU func([]byte), onLag func(float64)) error {
	args := ffmpegArgs(spec, p, false)
	// -progress vai para o stderr: linhas "chave=valor" a cada segundo.
	args = append([]string{"-progress", "pipe:2", "-stats_period", "1"}, args...)
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	cmd.SysProcAttr = hiddenProc(!spec.Hardware)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var errMu sync.Mutex
	var errText strings.Builder
	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		sc := bufio.NewScanner(stderrPipe)
		var frames, lastFrames int64
		var outUs int64
		minGap := math.Inf(1)
		start := time.Now()
		for sc.Scan() {
			line := sc.Text()
			// Com -fps_mode passthrough, out_time acompanha o relógio da captura.
			// gap = relógio − out_time; o menor gap visto é a referência.
			if v, ok := strings.CutPrefix(line, "frame="); ok {
				frames, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				continue
			}
			if v, ok := strings.CutPrefix(line, "out_time_us="); ok {
				outUs, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				continue
			}
			if strings.HasPrefix(line, "progress=") {
				if frames > lastFrames && outUs > 0 {
					gap := time.Since(start).Seconds() - float64(outUs)/1e6
					if gap < minGap {
						minGap = gap
					}
					if onLag != nil && time.Since(start) > 3*time.Second {
						onLag(gap - minGap)
					}
				}
				lastFrames = frames
				continue
			}
			if k, _, ok := strings.Cut(line, "="); ok && !strings.Contains(k, " ") {
				continue // outras linhas do -progress
			}
			errMu.Lock()
			if errText.Len() < 4096 {
				errText.WriteString(line + "\n")
			}
			errMu.Unlock()
		}
	}()
	splitErr := splitAccessUnits(stdout, onAU)
	werr := cmd.Wait()
	<-errDone
	if ctx.Err() != nil {
		return nil
	}
	if werr != nil {
		errMu.Lock()
		defer errMu.Unlock()
		return fmt.Errorf("ffmpeg saiu: %v: %s", werr, strings.TrimSpace(errText.String()))
	}
	return splitErr
}

// hasIDR diz se o quadro (Annex B) tem um slice IDR (NAL 5), ou seja, é keyframe.
func hasIDR(au []byte) bool {
	for i := 0; i+3 < len(au); i++ {
		if au[i] == 0 && au[i+1] == 0 && au[i+2] == 1 {
			if au[i+3]&0x1f == 5 {
				return true
			}
			i += 2
		}
	}
	return false
}

// splitAccessUnits lê H.264 Annex B e corta em quadros usando o AUD (NAL 9)
// que o bitstream filter h264_metadata insere antes de cada quadro.
func splitAccessUnits(r io.Reader, onAU func([]byte)) error {
	buf := make([]byte, 0, 2<<20)
	tmp := make([]byte, 256<<10)
	scan := 0
	hasVCL := false
	for {
		n, err := r.Read(tmp)
		buf = append(buf, tmp[:n]...)
		for {
			i := bytes.Index(buf[scan:], []byte{0, 0, 1})
			if i < 0 || scan+i+3 >= len(buf) {
				if len(buf) > 3 {
					scan = len(buf) - 3
				}
				break
			}
			i += scan
			nalType := buf[i+3] & 0x1f
			sc := i
			if i > 0 && buf[i-1] == 0 {
				sc = i - 1
			}
			if nalType == 9 && hasVCL {
				au := make([]byte, sc)
				copy(au, buf[:sc])
				onAU(au)
				rest := copy(buf, buf[sc:])
				buf = buf[:rest]
				i -= sc
				hasVCL = false
			}
			if nalType == 1 || nalType == 5 {
				hasVCL = true
			}
			scan = i + 3
		}
		if err != nil {
			if hasVCL && len(buf) > 0 {
				onAU(append([]byte(nil), buf...))
			}
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// outputSize calcula a resolução de saída a partir da altura escolhida
// (0 = fonte), mantendo a proporção e sem aumentar a imagem.
func outputSize(nativeW, nativeH, targetH int) (int, int) {
	if allowUpscale && targetH > nativeH {
		// (só para testes) amplia, para testar 4K num monitor menor
		w := int(float64(nativeW)*float64(targetH)/float64(nativeH) + 0.5)
		return w &^ 1, targetH &^ 1
	}
	if targetH <= 0 || targetH >= nativeH {
		return nativeW &^ 1, nativeH &^ 1
	}
	w := int(float64(nativeW)*float64(targetH)/float64(nativeH) + 0.5)
	return w &^ 1, targetH &^ 1
}

// TELA_ALLOW_UPSCALE (só testes): permite ampliar a imagem acima da fonte.
var allowUpscale = os.Getenv("TELA_ALLOW_UPSCALE") != ""

// autoBitrate escolhe o bitrate (kbps) pela resolução e FPS, com teto
// (12 Mbps até 1440p; 20 Mbps acima disso, para 4K).
func autoBitrate(w, h, fps int) int {
	// ~0.08 bit por pixel a 30 fps; o custo cresce menos que linearmente com o FPS.
	pixels := float64(w * h)
	fpsFactor := float64(fps) / 30.0
	if fpsFactor > 1 {
		fpsFactor = 1 + (fpsFactor-1)*0.6
	}
	kbps := int(pixels * 30 * 0.08 * fpsFactor / 1000)
	if kbps < 800 {
		kbps = 800
	}
	maxKbps := 12000
	if pixels > 2560*1440 {
		maxKbps = 20000
	}
	if kbps > maxKbps {
		kbps = maxKbps
	}
	return kbps
}
