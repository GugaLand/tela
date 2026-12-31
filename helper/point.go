package main

import (
	"log"
	"math"
	"time"
)

// Apontar: quem assiste clica no vídeo e aparece uma marquinha com o nome dele
// na tela de quem transmite (o app desenha, por cima de tudo, sem entrar no
// vídeo) e no Tela de quem mais estiver assistindo. Quem transmite pode desligar.

const pointEvery = 120 * time.Millisecond // por espectador

// SetPointing liga ou desliga e avisa quem está assistindo (o botão some).
func (b *Broadcaster) SetPointing(on bool) {
	if b.pointing.Swap(on) == on {
		return
	}
	log.Printf("apontar na tela: %v", on)
	b.tell(nil, map[string]any{"type": "pointing", "on": on})
}

// tell manda uma mensagem a todos os espectadores de verdade, menos um.
func (b *Broadcaster) tell(except *viewer, msg any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for v := range b.viewers {
		if v != except && !v.preview {
			go v.send(msg)
		}
	}
}

func (b *Broadcaster) point(v *viewer, x, y float64, now time.Time) {
	if v.preview || !b.pointing.Load() || !(x >= 0 && x <= 1 && y >= 0 && y <= 1) || now.Sub(v.pointAt) < pointEvery {
		return
	}
	v.pointAt = now
	b.tell(v, map[string]any{"type": "point", "name": v.name, "x": x, "y": y})
	if b.onPoint != nil {
		b.onPoint(v.name, x, y)
	}
}

// pointToScreen leva um ponto do vídeo (0 a 1) para a tela, em pixels físicos.
// Se a janela mudou de formato durante a transmissão, o ffmpeg encosta a imagem
// no canto de cima à esquerda e completa com preto; no preto não há o que apontar.
func pointToScreen(x, y float64, outW, outH int, src rect) (int, int, bool) {
	w, h := float64(src.Right-src.Left), float64(src.Bottom-src.Top)
	if w <= 0 || h <= 0 || outW <= 0 || outH <= 0 {
		return 0, 0, false
	}
	scale := math.Min(float64(outW)/w, float64(outH)/h)
	px, py := x*float64(outW)/scale, y*float64(outH)/scale
	if px > w+1 || py > h+1 {
		return 0, 0, false
	}
	return int(src.Left) + int(math.Min(px, w-1)), int(src.Top) + int(math.Min(py, h-1)), true
}

// sourceRect: onde a tela ou janela transmitida está agora.
func sourceRect(s CaptureSource) (rect, bool) {
	if s.HWND != 0 {
		if isMinimized(s.HWND) {
			return rect{}, false
		}
		return windowRect(s.HWND)
	}
	for _, m := range listMonitors() {
		if m.Handle == s.HMonitor {
			return rect{int32(m.X), int32(m.Y), int32(m.X + m.Width), int32(m.Y + m.Height)}, true
		}
	}
	return rect{}, false
}
