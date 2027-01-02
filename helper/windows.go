package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	dwmapi                    = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")
	procIsWindow              = user32.NewProc("IsWindow")
	procIsIconic              = user32.NewProc("IsIconic")
	procGetWindowThreadPID    = user32.NewProc("GetWindowThreadProcessId")
	procGetClassNameW         = user32.NewProc("GetClassNameW")
	procEnumChildWindows      = user32.NewProc("EnumChildWindows")
	procGetForegroundWindow   = user32.NewProc("GetForegroundWindow")

	procSHQueryUserNotificationState = windows.NewLazySystemDLL("shell32.dll").NewProc("SHQueryUserNotificationState")
)

const dwmwaExtendedFrameBounds = 9

func isWindow(hwnd uintptr) bool {
	r, _, _ := procIsWindow.Call(hwnd)
	return r != 0
}

func isMinimized(hwnd uintptr) bool {
	r, _, _ := procIsIconic.Call(hwnd)
	return r != 0
}

// windowRect devolve a posição visível da janela na tela, em pixels físicos.
func windowRect(hwnd uintptr) (rect, bool) {
	var r rect
	hr, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r))
	return r, hr == 0
}

// windowSize devolve o tamanho visível da janela em pixels físicos.
func windowSize(hwnd uintptr) (int, int, bool) {
	r, ok := windowRect(hwnd)
	if !ok {
		return 0, 0, false
	}
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	return w, h, w > 0 && h > 0
}

// foreground diz qual programa está na frente e se ele está em tela cheia
// exclusiva (é quando a captura do Windows mais sofre). Para o registro: uma
// pausa na área de trabalho é só tela parada; no meio de um jogo, é travada.
func foreground() string {
	h, _, _ := procGetForegroundWindow.Call()
	if h == 0 {
		return "nada"
	}
	var pid uint32
	procGetWindowThreadPID.Call(h, uintptr(unsafe.Pointer(&pid)))
	name := filepath.Base(processPath(pid))
	if name == "." {
		name = "?"
	}
	var st uint32
	const runningD3DFullScreen = 3
	if r, _, _ := procSHQueryUserNotificationState.Call(uintptr(unsafe.Pointer(&st))); r == 0 && st == runningD3DFullScreen {
		name += " (tela cheia exclusiva)"
	}
	return name
}

// windowPID devolve o processo dono da janela (usado no áudio por aplicativo).
// Apps da Loja ficam dentro do ApplicationFrameHost: nesse caso procura a
// janela filha "Windows.UI.Core.CoreWindow", que pertence ao app de verdade.
func windowPID(hwnd uintptr) uint32 {
	var pid uint32
	procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if !strings.EqualFold(filepath.Base(processPath(pid)), "ApplicationFrameHost.exe") {
		return pid
	}
	real := pid
	cb := syscall.NewCallback(func(child, _ uintptr) uintptr {
		buf := make([]uint16, 64)
		n, _, _ := procGetClassNameW.Call(child, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if windows.UTF16ToString(buf[:n]) == "Windows.UI.Core.CoreWindow" {
			var p uint32
			procGetWindowThreadPID.Call(child, uintptr(unsafe.Pointer(&p)))
			if p != 0 && p != pid {
				real = p
				return 0
			}
		}
		return 1
	})
	procEnumChildWindows.Call(hwnd, cb, 0)
	return real
}
