package main

import (
	"fmt"
	"log"
	"runtime/debug"
)

// safe roda fn e, se ela entrar em pânico (bug), registra no log em vez de
// derrubar o helper inteiro — um problema no áudio, por exemplo, não pode
// encerrar a transmissão.
func safe(what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("erro inesperado em %s (a transmissão continua): %v\n%s", what, r, debug.Stack())
		}
	}()
	fn()
}

// safeErr é como safe, mas devolve o pânico como erro.
func safeErr(what string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("erro inesperado em %s: %v\n%s", what, r, debug.Stack())
			err = fmt.Errorf("erro inesperado em %s: %v", what, r)
		}
	}()
	return fn()
}
