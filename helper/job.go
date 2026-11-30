package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// killChildrenWithMe coloca o processo num Job Object com KILL_ON_JOB_CLOSE:
// se o helper morrer (ou o Electron matar o helper), o ffmpeg morre junto.
func killChildrenWithMe() {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return
	}
	windows.AssignProcessToJobObject(job, windows.CurrentProcess())
	// O handle fica aberto até o processo terminar, de propósito.
}
