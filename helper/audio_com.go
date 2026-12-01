package main

// Chamadas COM "na mão" (sem cgo) para o sistema de áudio do Windows (WASAPI).
// Um objeto COM é um ponteiro para uma struct cujo primeiro campo aponta para a
// tabela de métodos (vtable). Os índices abaixo seguem a ordem dos headers do SDK.

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")

	mmdevapi                        = windows.NewLazySystemDLL("mmdevapi.dll")
	procActivateAudioInterfaceAsync = mmdevapi.NewProc("ActivateAudioInterfaceAsync")
)

func mustGUID(s string) windows.GUID {
	g, err := windows.GUIDFromString(s)
	if err != nil {
		panic(err)
	}
	return g
}

var (
	clsidMMDeviceEnumerator  = mustGUID("{BCDE0395-E52F-467C-8E3D-C4579291692E}")
	iidIMMDeviceEnumerator   = mustGUID("{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	iidIAudioSessionManager2 = mustGUID("{77AA99A0-1BD6-484F-8BC7-2C654C9A9B6F}")
	iidIAudioSessionControl2 = mustGUID("{BFB7FF88-7239-4FC9-8FA2-07C950BE9C6D}")
	iidIAudioClient          = mustGUID("{1CB9AD4C-DBFA-4C32-B178-C2F568A703B2}")
	iidIAudioCaptureClient   = mustGUID("{C8ADBD64-E71E-48A0-A4DE-185C395CD317}")
	iidIUnknown              = mustGUID("{00000000-0000-0000-C000-000000000046}")
	iidIAgileObject          = mustGUID("{94EA2B94-E9CC-49E0-C0FF-EE64CA8F5B90}")
	iidIActivateCompletion   = mustGUID("{41D949AB-9862-444A-80F6-C261334DA5EB}")
)

const (
	clsctxAll         = 0x17
	coinitMultithread = 0x0
)

// comObj é um objeto COM: o primeiro campo aponta para a vtable.
type comObj struct {
	vtbl *[32]uintptr
}

// eNoPointer é devolvido (sem chamar nada) quando o objeto é nulo: o Windows
// às vezes responde "ok" com ponteiro vazio, por exemplo quando um app fecha o
// som bem no meio da consulta. Antes isso derrubava o helper.
const eNoPointer int32 = -2147467261 // E_POINTER

func (o *comObj) call(method int, args ...uintptr) int32 {
	if o == nil || o.vtbl == nil {
		return eNoPointer
	}
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(unsafe.Pointer(o)))
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(o.vtbl[method], all...)
	return int32(r)
}

func (o *comObj) Release() {
	if o != nil {
		o.call(2)
	}
}

func (o *comObj) QueryInterface(iid *windows.GUID) (*comObj, error) {
	var out *comObj
	if hr := o.call(0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))); hr < 0 {
		return nil, hrErr("QueryInterface", hr)
	}
	if out == nil {
		return nil, hrErr("QueryInterface (vazio)", eNoPointer)
	}
	return out, nil
}

func hrErr(what string, hr int32) error {
	return fmt.Errorf("%s: HRESULT 0x%08X", what, uint32(hr))
}

// coInit coloca a thread atual no apartamento multithread do COM.
// Quem chama deve ter feito runtime.LockOSThread().
func coInit() {
	procCoInitializeEx.Call(0, coinitMultithread)
}

func newDeviceEnumerator() (*comObj, error) {
	var enum *comObj
	r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum)))
	if int32(r) < 0 {
		return nil, hrErr("CoCreateInstance(MMDeviceEnumerator)", int32(r))
	}
	return enum, nil
}

// ---- Handler de conclusão do ActivateAudioInterfaceAsync ----
// Um objeto COM mínimo implementado em Go: IUnknown + ActivateCompleted.
// Ele é global (não se move na memória) e responde também a IAgileObject,
// como o Windows exige.

type completionHandler struct {
	vtbl *[4]uintptr
}

var (
	handlerVtbl   [4]uintptr
	handlerObj    completionHandler
	activateDone  = make(chan struct{}, 1)
	handlerInited bool
)

func initCompletionHandler() {
	if handlerInited {
		return
	}
	handlerInited = true
	handlerVtbl[0] = syscall.NewCallback(func(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
		if *riid == iidIUnknown || *riid == iidIAgileObject || *riid == iidIActivateCompletion {
			*ppv = uintptr(unsafe.Pointer(&handlerObj))
			return 0 // S_OK
		}
		*ppv = 0
		return 0x80004002 // E_NOINTERFACE
	})
	handlerVtbl[1] = syscall.NewCallback(func(this uintptr) uintptr { return 1 }) // AddRef
	handlerVtbl[2] = syscall.NewCallback(func(this uintptr) uintptr { return 1 }) // Release
	handlerVtbl[3] = syscall.NewCallback(func(this uintptr, op uintptr) uintptr { // ActivateCompleted
		select {
		case activateDone <- struct{}{}:
		default:
		}
		return 0
	})
	handlerObj.vtbl = &handlerVtbl
}

// Estruturas usadas na ativação do process loopback.
type audioClientActivationParams struct {
	ActivationType      uint32 // 1 = AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK
	TargetProcessID     uint32
	ProcessLoopbackMode uint32 // 0 = incluir a árvore do processo, 1 = excluir
}

type propVariantBlob struct {
	vt        uint16
	r1, r2    uint16
	r3        uint16
	cbSize    uint32
	_         uint32
	pBlobData *audioClientActivationParams
}

const vtBlob = 65

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	CbSize         uint16
}
