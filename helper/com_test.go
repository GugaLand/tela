package main

import (
	"testing"
)

// O Windows às vezes responde "ok" com ponteiro vazio (por exemplo, quando um
// app fecha o som bem no meio da consulta). Isso derrubava o helper com
// "nil pointer dereference" e a transmissão parava. Agora vira só um erro.
func TestObjetoCOMVazioNaoDerruba(t *testing.T) {
	var o *comObj
	if hr := o.call(3); hr != eNoPointer {
		t.Fatalf("esperava E_POINTER, veio 0x%08X", uint32(hr))
	}
	if _, err := o.QueryInterface(&iidIAudioSessionControl2); err == nil {
		t.Fatal("QueryInterface num objeto vazio deveria dar erro")
	}
	o.Release() // não pode cair
}

func TestListaDeAppsComSomFuncionaRepetidamente(t *testing.T) {
	// consulta várias vezes seguidas, como o helper faz a cada 2 s
	for i := 0; i < 20; i++ {
		if _, err := activeAudioPIDs(); err != nil {
			t.Fatalf("consulta %d falhou: %v", i, err)
		}
	}
}

func TestSafeSegura(t *testing.T) {
	ok := false
	safe("teste", func() {
		var m map[string]int
		m["x"] = 1 // pânico de propósito
	})
	ok = true
	if !ok {
		t.Fatal("safe não segurou o pânico")
	}
	if err := safeErr("teste", func() error { panic("de propósito") }); err == nil {
		t.Fatal("safeErr deveria devolver o pânico como erro")
	}
}
