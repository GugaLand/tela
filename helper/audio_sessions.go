package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// AudioApp é um aplicativo com sessão de áudio ativa (tocando som agora).
type AudioApp struct {
	Exe  string   `json:"exe"`  // nome do executável em minúsculas (ex.: "spotify.exe")
	Name string   `json:"name"` // nome amigável (ex.: "Spotify")
	Path string   `json:"path"` // caminho completo (para o ícone)
	PIDs []uint32 `json:"pids"`
}

// activeAudioPIDs devolve os processos com sessão de áudio ATIVA em qualquer
// saída de som (exceto os "sons do sistema").
func activeAudioPIDs() ([]uint32, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	coInit()

	enum, err := newDeviceEnumerator()
	if err != nil {
		return nil, err
	}
	defer enum.Release()

	var coll *comObj
	// EnumAudioEndpoints(eRender=0, DEVICE_STATE_ACTIVE=1)
	if hr := enum.call(3, 0, 1, uintptr(unsafe.Pointer(&coll))); hr < 0 || coll == nil {
		return nil, hrErr("EnumAudioEndpoints", hr)
	}
	defer coll.Release()
	var nDev uint32
	coll.call(3, uintptr(unsafe.Pointer(&nDev)))

	seen := map[uint32]bool{}
	var out []uint32
	for i := uint32(0); i < nDev; i++ {
		var dev *comObj
		if coll.call(4, uintptr(i), uintptr(unsafe.Pointer(&dev))) < 0 || dev == nil {
			continue
		}
		var mgr *comObj
		hr := dev.call(3, uintptr(unsafe.Pointer(&iidIAudioSessionManager2)), clsctxAll, 0, uintptr(unsafe.Pointer(&mgr)))
		dev.Release()
		if hr < 0 || mgr == nil {
			continue
		}
		var senum *comObj
		hr = mgr.call(5, uintptr(unsafe.Pointer(&senum))) // GetSessionEnumerator
		mgr.Release()
		if hr < 0 || senum == nil {
			continue
		}
		var count int32
		senum.call(3, uintptr(unsafe.Pointer(&count)))
		for j := int32(0); j < count; j++ {
			var ctl *comObj
			if senum.call(4, uintptr(j), uintptr(unsafe.Pointer(&ctl))) < 0 || ctl == nil {
				continue // a sessão sumiu entre contar e pegar (app fechou o som)
			}
			ctl2, err := ctl.QueryInterface(&iidIAudioSessionControl2)
			ctl.Release()
			if err != nil {
				continue
			}
			var state int32
			ctl2.call(3, uintptr(unsafe.Pointer(&state))) // GetState: 1 = ativa
			var pid uint32
			ctl2.call(14, uintptr(unsafe.Pointer(&pid))) // GetProcessId
			isSystem := ctl2.call(15) == 0               // IsSystemSoundsSession: S_OK = sim
			ctl2.Release()
			if state == 1 && !isSystem && pid != 0 && !seen[pid] {
				seen[pid] = true
				out = append(out, pid)
			}
		}
		senum.Release()
	}
	return out, nil
}

// processTree devolve pid -> pid do pai, para todos os processos.
func processTree() map[uint32]uint32 {
	tree := map[uint32]uint32{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return tree
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		tree[pe.ProcessID] = pe.ParentProcessID
	}
	return tree
}

// descendsFrom diz se pid é root ou descende de root.
func descendsFrom(tree map[uint32]uint32, pid, root uint32) bool {
	for i := 0; i < 64 && pid != 0; i++ {
		if pid == root {
			return true
		}
		parent, ok := tree[pid]
		if !ok || parent == pid {
			return false
		}
		pid = parent
	}
	return false
}

func processPath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func processAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// fileDescription lê a "Descrição do arquivo" do executável (ex.: "Spotify").
func fileDescription(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return ""
	}
	data := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&data[0])) != nil {
		return ""
	}
	var trans unsafe.Pointer
	var tlen uint32
	if windows.VerQueryValue(unsafe.Pointer(&data[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&trans), &tlen) != nil || tlen < 4 {
		return ""
	}
	lang := *(*uint16)(trans)
	cp := *(*uint16)(unsafe.Add(trans, 2))
	key := `\StringFileInfo\` + strings.ToUpper(hex4(lang)+hex4(cp)) + `\FileDescription`
	var val unsafe.Pointer
	var vlen uint32
	if windows.VerQueryValue(unsafe.Pointer(&data[0]), key, unsafe.Pointer(&val), &vlen) != nil || vlen == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16PtrToString((*uint16)(val)))
}

func hex4(v uint16) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[v>>12&0xf], digits[v>>8&0xf], digits[v>>4&0xf], digits[v&0xf]})
}

// listAudioApps agrupa as sessões ativas por executável, ignorando o próprio
// Tela (helper e o app que o chamou, com todos os processos filhos).
func listAudioApps(ignoreRoots []uint32) []AudioApp {
	pids, err := activeAudioPIDs()
	if err != nil {
		return nil
	}
	tree := processTree()
	byExe := map[string]*AudioApp{}
	var order []string
	for _, pid := range pids {
		skip := false
		for _, root := range ignoreRoots {
			if root != 0 && descendsFrom(tree, pid, root) {
				skip = true
			}
		}
		if skip {
			continue
		}
		path := processPath(pid)
		if path == "" {
			continue
		}
		exe := strings.ToLower(filepath.Base(path))
		app, ok := byExe[exe]
		if !ok {
			name := fileDescription(path)
			if name == "" {
				name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			}
			app = &AudioApp{Exe: exe, Name: name, Path: path}
			byExe[exe] = app
			order = append(order, exe)
		}
		app.PIDs = append(app.PIDs, pid)
	}
	out := make([]AudioApp, 0, len(order))
	for _, k := range order {
		out = append(out, *byExe[k])
	}
	return out
}
