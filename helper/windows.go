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
