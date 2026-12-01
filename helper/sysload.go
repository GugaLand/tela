package main

import (
	"context"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Carga do PC (os mesmos contadores do Gerenciador de Tarefas), para o registro:
// processador e os motores da placa de vídeo (3D = jogos/desenho, VideoEncode =
// transmitir, VideoDecode = assistir). Serve para ver se uma travada coincide
// com o PC ou a placa no limite.

var (
	pdh                            = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQueryW              = pdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW      = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData        = pdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterArrW = pdh.NewProc("PdhGetFormattedCounterArrayW")
	procPdhCloseQuery              = pdh.NewProc("PdhCloseQuery")
)

const (
	pdhFmtDouble  = 0x00000200
	pdhFmtNoCap   = 0x00008000
	pdhMoreData   = 0x800007D2
	pdhCstatusOK  = 0
	pdhCstatusNew = 1
)

type pdhFmtCounterValue struct {
	CStatus uint32
	_       uint32
	Value   float64
}

type pdhFmtCounterValueItem struct {
	Name  *uint16
	Value pdhFmtCounterValue
}

// SysLoad é uma leitura da carga, em % (0–100).
type SysLoad struct {
	CPU    float64 `json:"cpu"`
	GPU3D  float64 `json:"gpu3d"`
	GPUEnc float64 `json:"gpuEnc"`
	GPUDec float64 `json:"gpuDec"`
	// AMD: codificar e decodificar no mesmo motor
	GPUCodec float64 `json:"gpuCodec"`
}

type sysLoadReader struct {
	query      uintptr
	cpu, gpu   uintptr
	haveGPU    bool
}

func newSysLoadReader() (*sysLoadReader, error) {
	r := &sysLoadReader{}
	if err := procPdhOpenQueryW.Find(); err != nil {
		return nil, err
	}
	if st, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&r.query))); st != 0 {
		return nil, windows.Errno(st)
	}
	add := func(path string, h *uintptr) bool {
		p, _ := windows.UTF16PtrFromString(path)
		st, _, _ := procPdhAddEnglishCounterW.Call(r.query, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(h)))
		return st == 0
	}
	// "% Processor Utility" é o número do Gerenciador de Tarefas; o outro é o reserva.
	if !add(`\Processor Information(_Total)\% Processor Utility`, &r.cpu) {
		add(`\Processor(_Total)\% Processor Time`, &r.cpu)
	}
	r.haveGPU = add(`\GPU Engine(*)\Utilization Percentage`, &r.gpu)
	procPdhCollectQueryData.Call(r.query) // contadores de taxa precisam de 2 leituras
	return r, nil
}

func (r *sysLoadReader) Close() { procPdhCloseQuery.Call(r.query) }

// array lê todas as instâncias de um contador com curinga.
func (r *sysLoadReader) array(h uintptr, fn func(name string, v float64)) {
	if h == 0 {
		return
	}
	var size, count uint32
	st, _, _ := procPdhGetFormattedCounterArrW.Call(h, pdhFmtDouble|pdhFmtNoCap, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(st) != pdhMoreData || size == 0 {
		return
	}
	buf := make([]byte, size)
	st, _, _ = procPdhGetFormattedCounterArrW.Call(h, pdhFmtDouble|pdhFmtNoCap, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if st != 0 {
		return
	}
	items := unsafe.Slice((*pdhFmtCounterValueItem)(unsafe.Pointer(&buf[0])), count)
	for _, it := range items {
		if it.Value.CStatus != pdhCstatusOK && it.Value.CStatus != pdhCstatusNew {
			continue
		}
		fn(windows.UTF16PtrToString(it.Name), it.Value.Value)
	}
}

// Read devolve a carga desde a leitura anterior.
func (r *sysLoadReader) Read() SysLoad {
	procPdhCollectQueryData.Call(r.query)
	var l SysLoad
	r.array(r.cpu, func(_ string, v float64) { l.CPU = v })
	if r.haveGPU {
		// Soma por placa (luid) e tipo de motor; fica com a placa mais ocupada.
		type key struct{ luid, eng string }
		sum := map[key]float64{}
		r.array(r.gpu, func(name string, v float64) {
			i := strings.Index(name, "luid_")
			j := strings.Index(name, "_phys_")
			k := strings.Index(name, "engtype_")
			if i < 0 || j < i || k < 0 {
				return
			}
			sum[key{name[i:j], name[k+8:]}] += v
		})
		// Nomes variam: NVIDIA/Intel têm "VideoEncode" e "VideoDecode"; AMD tem um
		// só, "Video Codec Engine", que faz os dois.
		for kk, v := range sum {
			v = min(v, 100)
			e := strings.ToLower(kk.eng)
			switch {
			case strings.HasPrefix(e, "3d"):
				l.GPU3D = max(l.GPU3D, v)
			case strings.Contains(e, "encode"):
				l.GPUEnc = max(l.GPUEnc, v)
			case strings.Contains(e, "decode"):
				l.GPUDec = max(l.GPUDec, v)
			case strings.Contains(e, "codec"):
				l.GPUCodec = max(l.GPUCodec, v)
			}
		}
	}
	l.CPU = min(l.CPU, 100)
	return l
}

// runSysLoad emite {"event":"load",...} a cada intervalo até ctx acabar.
func runSysLoad(ctx context.Context, every time.Duration) error {
	r, err := newSysLoadReader()
	if err != nil {
		return err
	}
	defer r.Close()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			l := r.Read()
			emit("load", map[string]any{"cpu": round1(l.CPU), "gpu3d": round1(l.GPU3D), "gpuEnc": round1(l.GPUEnc), "gpuDec": round1(l.GPUDec), "gpuCodec": round1(l.GPUCodec)})
		}
	}
}

func round1(v float64) float64 { return float64(int(v*10+0.5)) / 10 }
