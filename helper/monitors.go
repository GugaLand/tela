package main

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                        = windows.NewLazySystemDLL("user32.dll")
	procEnumDisplayMonitors       = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW           = user32.NewProc("GetMonitorInfoW")
	procSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")
)

type rect struct{ Left, Top, Right, Bottom int32 }

type monitorInfoEx struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
	SzDevice  [32]uint16
}

// Monitor descreve um monitor físico.
type Monitor struct {
	Index   int     `json:"index"`
	Handle  uintptr `json:"handle"`
	Name    string  `json:"name"`
	X       int     `json:"x"`
	Y       int     `json:"y"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Primary bool    `json:"primary"`
}

func init() {
	// Coordenadas em pixels físicos (sem a escala de DPI do Windows).
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	if procSetProcessDpiAwarenessCtx.Find() == nil {
		procSetProcessDpiAwarenessCtx.Call(uintptr(^uintptr(3)))
	}
}

// Um callback só para o processo inteiro: o Go nunca libera os que cria e, com
// 2000, derruba o programa (esta lista é lida a cada clique de "apontar").
var (
	monMu   sync.Mutex
	monList []Monitor
	monCB   = sync.OnceValue(func() uintptr { return syscall.NewCallback(monitorFound) })
)

func monitorFound(hmon, hdc, lprc, lparam uintptr) uintptr {
	var mi monitorInfoEx
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	r, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi)))
	if r != 0 {
		monList = append(monList, Monitor{
			Index:   len(monList),
			Handle:  hmon,
			Name:    windows.UTF16ToString(mi.SzDevice[:]),
			X:       int(mi.RcMonitor.Left),
			Y:       int(mi.RcMonitor.Top),
			Width:   int(mi.RcMonitor.Right - mi.RcMonitor.Left),
			Height:  int(mi.RcMonitor.Bottom - mi.RcMonitor.Top),
			Primary: mi.DwFlags&1 != 0,
		})
	}
	return 1
}

func listMonitors() []Monitor {
	monMu.Lock()
	defer monMu.Unlock()
	monList = nil
	procEnumDisplayMonitors.Call(0, 0, monCB(), 0)
	return monList
}
