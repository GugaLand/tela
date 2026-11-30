package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	dwmapi                    = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")
	procIsWindow              = user32.NewProc("IsWindow")
	procIsIconic              = user32.NewProc("IsIconic")
	procGetWindowThreadPID    = user32.NewProc("GetWindowThreadProcessId")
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

// windowSize devolve o tamanho visível da janela em pixels físicos.
func windowSize(hwnd uintptr) (int, int, bool) {
	var r rect
	hr, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r))
	if hr != 0 {
		return 0, 0, false
	}
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	return w, h, w > 0 && h > 0
}

// windowPID devolve o processo dono da janela (usado no áudio por aplicativo).
func windowPID(hwnd uintptr) uint32 {
	var pid uint32
	procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}
