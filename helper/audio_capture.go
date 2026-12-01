package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	audioRate     = 48000
	audioChannels = 2
)

// pcmRing guarda amostras float32 intercaladas (L, R, L, R...) de um processo.
type pcmRing struct {
	mu     sync.Mutex
	buf    []float32
	primed bool
}

func (r *pcmRing) push(s []float32) {
	r.mu.Lock()
	r.buf = append(r.buf, s...)
	// Nunca deixa acumular mais de 300 ms (latência).
	if max := audioRate * audioChannels * 3 / 10; len(r.buf) > max {
		r.buf = append(r.buf[:0], r.buf[len(r.buf)-max:]...)
	}
	r.mu.Unlock()
}

// mixInto soma até n amostras em dst. Espera juntar ~30 ms antes de começar
// (absorve a variação de tempo entre pacotes) e recomeça a espera se esvaziar.
func (r *pcmRing) mixInto(dst []float32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(dst)
	prime := audioRate * audioChannels * 2 / 100 // 20 ms de folga
	if !r.primed {
		if len(r.buf) < n+prime {
			return
		}
		r.primed = true
	}
	if len(r.buf) < n {
		n = len(r.buf)
		r.primed = false
	}
	for i := 0; i < n; i++ {
		dst[i] += r.buf[i]
	}
	r.buf = append(r.buf[:0], r.buf[n:]...)
	// Se acumulou muito (>60 ms), descarta o excesso para manter o atraso baixo.
	if keep := audioRate * audioChannels * 3 / 100; len(r.buf) > audioRate*audioChannels*6/100 {
		r.buf = append(r.buf[:0], r.buf[len(r.buf)-keep:]...)
	}
}

// processCapture captura o áudio de um processo (e filhos) via process loopback.
type processCapture struct {
	pid    uint32
	ring   *pcmRing
	cancel context.CancelFunc
	done   chan struct{}
}

var activateMu sync.Mutex

func startProcessCapture(pid uint32) (*processCapture, error) {
	ctx, cancel := context.WithCancel(context.Background())
	pc := &processCapture{pid: pid, ring: &pcmRing{}, cancel: cancel, done: make(chan struct{})}
	ready := make(chan error, 1)
	go pc.run(ctx, ready)
	if err := <-ready; err != nil {
		cancel()
		return nil, err
	}
	return pc, nil
}

func (pc *processCapture) Stop() {
	pc.cancel()
	<-pc.done
}

func (pc *processCapture) run(ctx context.Context, ready chan<- error) {
	defer close(pc.done)
	defer func() {
		if r := recover(); r != nil {
			log.Printf("áudio: erro inesperado na captura do processo %d (ignorado): %v", pc.pid, r)
			select {
			case ready <- fmt.Errorf("erro inesperado: %v", r):
			default:
			}
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	coInit()

	client, err := activateProcessLoopback(pc.pid)
	if err != nil {
		ready <- err
		return
	}
	defer client.Release()

	wfx := waveFormatEx{FormatTag: 3 /* IEEE float */, Channels: audioChannels, SamplesPerSec: audioRate,
		BitsPerSample: 32, BlockAlign: 4 * audioChannels, AvgBytesPerSec: audioRate * 4 * audioChannels}
	const (
		loopback       = 0x00020000
		eventCallback  = 0x00040000
		autoConvertPCM = 0x80000000
		srcDefaultQ    = 0x08000000
	)
	hr := client.call(3, 0, loopback|eventCallback|autoConvertPCM|srcDefaultQ, 200000 /* 20 ms */, 0,
		uintptr(unsafe.Pointer(&wfx)), 0)
	if hr < 0 {
		ready <- hrErr("IAudioClient.Initialize", hr)
		return
	}
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		ready <- err
		return
	}
	defer windows.CloseHandle(event)
	if hr := client.call(13, uintptr(event)); hr < 0 { // SetEventHandle
		ready <- hrErr("SetEventHandle", hr)
		return
	}
	var capture *comObj
	if hr := client.call(14, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capture))); hr < 0 || capture == nil {
		ready <- hrErr("GetService(IAudioCaptureClient)", hr)
		return
	}
	defer capture.Release()
	if hr := client.call(10); hr < 0 { // Start
		ready <- hrErr("Start", hr)
		return
	}
	defer client.call(11) // Stop
	ready <- nil

	for ctx.Err() == nil {
		windows.WaitForSingleObject(event, 100)
		for {
			var next uint32
			if capture.call(5, uintptr(unsafe.Pointer(&next))) < 0 || next == 0 {
				break
			}
			var data *byte
			var frames, flags uint32
			if hr := capture.call(3, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)),
				uintptr(unsafe.Pointer(&flags)), 0, 0); hr < 0 {
				break
			}
			n := int(frames) * audioChannels
			samples := make([]float32, n)
			if flags&0x2 == 0 && data != nil { // AUDCLNT_BUFFERFLAGS_SILENT = 2
				copy(samples, unsafe.Slice((*float32)(unsafe.Pointer(data)), n))
			}
			capture.call(4, uintptr(frames)) // ReleaseBuffer
			pc.ring.push(samples)
		}
	}
}

func activateProcessLoopback(pid uint32) (*comObj, error) {
	activateMu.Lock()
	defer activateMu.Unlock()
	initCompletionHandler()
	select { // descarta um sinal antigo, se houver
	case <-activateDone:
	default:
	}
	params := audioClientActivationParams{ActivationType: 1, TargetProcessID: pid, ProcessLoopbackMode: 0}
	pv := propVariantBlob{vt: vtBlob, cbSize: uint32(unsafe.Sizeof(params)), pBlobData: &params}
	path, _ := windows.UTF16PtrFromString(`VAD\Process_Loopback`)
	var op *comObj
	r, _, _ := procActivateAudioInterfaceAsync.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&iidIAudioClient)),
		uintptr(unsafe.Pointer(&pv)), uintptr(unsafe.Pointer(&handlerObj)), uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(&params)
	if int32(r) < 0 || op == nil {
		return nil, hrErr("ActivateAudioInterfaceAsync", int32(r))
	}
	defer op.Release()
	select {
	case <-activateDone:
	case <-time.After(5 * time.Second):
		return nil, errors.New("ativação do áudio demorou demais")
	}
	var hrAct int32
	var unk *comObj
	if hr := op.call(3, uintptr(unsafe.Pointer(&hrAct)), uintptr(unsafe.Pointer(&unk))); hr < 0 {
		return nil, hrErr("GetActivateResult", hr)
	}
	if hrAct < 0 || unk == nil {
		return nil, hrErr("ativação do process loopback", hrAct)
	}
	defer unk.Release()
	return unk.QueryInterface(&iidIAudioClient)
}

// ---------------- Mixer ----------------

// audioMixer soma as capturas ativas e entrega PCM 16 bits estéreo 48 kHz em
// ritmo de tempo real (blocos de 10 ms).
type audioMixer struct {
	mu      sync.Mutex
	sources map[uint32]*processCapture
}

func newAudioMixer() *audioMixer { return &audioMixer{sources: map[uint32]*processCapture{}} }

func (m *audioMixer) Has(pid uint32) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.sources[pid]
	return ok
}

func (m *audioMixer) PIDs() []uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]uint32, 0, len(m.sources))
	for p := range m.sources {
		out = append(out, p)
	}
	return out
}

func (m *audioMixer) Add(pid uint32) error {
	if m.Has(pid) {
		return nil
	}
	c, err := startProcessCapture(pid)
	if err != nil {
		return fmt.Errorf("capturar áudio do processo %d: %w", pid, err)
	}
	m.mu.Lock()
	m.sources[pid] = c
	m.mu.Unlock()
	return nil
}

func (m *audioMixer) Remove(pid uint32) {
	m.mu.Lock()
	c, ok := m.sources[pid]
	delete(m.sources, pid)
	m.mu.Unlock()
	if ok {
		c.Stop()
	}
}

func (m *audioMixer) StopAll() {
	for _, p := range m.PIDs() {
		m.Remove(p)
	}
}

var (
	debugAudio = os.Getenv("TELA_DEBUG_AUDIO") != ""
	dbgEnergy  float64
	dbgSamples int
	dbgLast    = time.Now()
)

// Run produz PCM s16le em tempo real até ctx acabar.
func (m *audioMixer) Run(ctx context.Context, out func([]byte) error) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	start := time.Now()
	produced := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		target := int(time.Since(start).Seconds() * audioRate)
		need := target - produced
		if need <= 0 {
			continue
		}
		if need > audioRate/5 { // atrasou >200 ms (PC travou): recomeça o relógio
			start = time.Now()
			produced = 0
			continue
		}
		mix := make([]float32, need*audioChannels)
		m.mu.Lock()
		for _, s := range m.sources {
			s.ring.mixInto(mix)
		}
		m.mu.Unlock()
		pcm := make([]byte, len(mix)*2)
		for i, v := range mix {
			if v > 1 {
				v = 1
			} else if v < -1 {
				v = -1
			}
			s := int16(v * 32767)
			pcm[2*i] = byte(s)
			pcm[2*i+1] = byte(uint16(s) >> 8)
		}
		if debugAudio {
			var sum float64
			for _, v := range mix {
				sum += float64(v * v)
			}
			dbgEnergy += sum
			dbgSamples += len(mix)
			if time.Since(dbgLast) > 2*time.Second {
				rms := 0.0
				if dbgSamples > 0 {
					rms = math.Sqrt(dbgEnergy / float64(dbgSamples))
				}
				log.Printf("áudio: nível RMS %.4f (%d fontes)", rms, len(m.sources))
				dbgEnergy, dbgSamples, dbgLast = 0, 0, time.Now()
			}
		}
		if err := out(pcm); err != nil {
			log.Printf("áudio: %v", err)
			return
		}
		produced += need
	}
}
