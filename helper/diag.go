package main

import (
	"log"
	"os"
	"runtime"

	"golang.org/x/sys/windows"
)

// logSystem registra o básico para diagnosticar problemas no PC dos amigos:
// versão do Windows e se o ffmpeg está lá (antivírus às vezes apaga).
func logSystem(ff string) {
	v := windows.RtlGetVersion()
	log.Printf("sistema: Windows %d.%d build %d, %d núcleos", v.MajorVersion, v.MinorVersion, v.BuildNumber, runtime.NumCPU())
	if st, err := os.Stat(ff); err != nil {
		log.Printf("ffmpeg NÃO encontrado em %s: %v", ff, err)
	} else {
		log.Printf("ffmpeg: %s (%d MB)", ff, st.Size()>>20)
	}
}

func ffmpegExists(ff string) bool {
	st, err := os.Stat(ff)
	return err == nil && !st.IsDir() && st.Size() > 0
}
