package main

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Descoberta "Ao vivo agora":
//   - quem ASSISTE envia "TELA?1" em broadcast para cada sub-rede ZeroTier;
//   - quem TRANSMITE responde em unicast com um JSON descrevendo a transmissão.
//
// Como a resposta chega logo depois de um broadcast enviado pelo próprio PC, o
// firewall do Windows já a permite por padrão: quem só assiste não precisa de
// nenhuma regra no firewall.
const (
	discoveryPort  = 47801
	discoveryQuery = "TELA?1"
)

// Announcement é o que quem transmite responde.
type Announcement struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Title   string `json:"title"`
	IP      string `json:"ip"`
	Port    int    `json:"port"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	FPS     int    `json:"fps"`
	Viewers int    `json:"viewers"`
	Self    bool   `json:"self,omitempty"`
	// Bye: "parei de transmitir" (enviado ao encerrar de propósito).
	Bye bool `json:"bye,omitempty"`
	// IPs alternativos (quando os dois PCs estão em mais de uma rede ZeroTier).
	IPs []string `json:"ips,omitempty"`
}

func broadcastSock(network, address string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		h := windows.Handle(fd)
		serr = windows.SetsockoptInt(h, windows.SOL_SOCKET, windows.SO_REUSEADDR, 1)
		if serr == nil {
			serr = windows.SetsockoptInt(h, windows.SOL_SOCKET, windows.SO_BROADCAST, 1)
		}
	})
	if err != nil {
		return err
	}
	return serr
}

func ztFor(zt []ZTAddr, ip net.IP) *ZTAddr {
	for i := range zt {
		if zt[i].Net.Contains(ip) {
			return &zt[i]
		}
	}
	return nil
}

// runResponder responde às perguntas de descoberta enquanto ctx estiver ativo.
// Devolve sayBye: ao parar a transmissão de propósito, avisa direto quem
// perguntou nos últimos segundos, para o cartão sumir da lista deles na hora.
func runResponder(ctx context.Context, zt []ZTAddr, info func() Announcement) (sayBye func(), err error) {
	lc := net.ListenConfig{Control: broadcastSock}
	pc, err := lc.ListenPacket(ctx, "udp4", "0.0.0.0:"+strconv.Itoa(discoveryPort))
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	askers := map[string]*net.UDPAddr{} // quem perguntou recentemente
	askedAt := map[string]time.Time{}
	closed := false
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("descoberta: erro inesperado ao responder: %v", r)
			}
		}()
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				continue
			}
			src, ok := from.(*net.UDPAddr)
			if !ok || string(buf[:n]) != discoveryQuery {
				continue
			}
			local := ztFor(zt, src.IP)
			if local == nil {
				continue // só respondemos a quem está numa rede ZeroTier
			}
			a := info()
			a.IP = local.IP.String()
			b, _ := json.Marshal(a)
			pc.WriteTo(b, src)
			mu.Lock()
			askers[src.String()] = src
			askedAt[src.String()] = time.Now()
			mu.Unlock()
		}
	}()
	sayBye = func() {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		closed = true
		a := info()
		a.Bye = true
		b, _ := json.Marshal(a)
		for k, addr := range askers {
			if time.Since(askedAt[k]) < 15*time.Second {
				pc.WriteTo(b, addr)
			}
		}
		pc.Close()
	}
	go func() { <-ctx.Done(); time.Sleep(2 * time.Second); sayBye() }() // garantia
	return sayBye, nil
}

// runDiscover pergunta periodicamente quem está ao vivo e escreve no stdout
// um evento {"event":"live","list":[...]} sempre que a lista muda.
//
// Resistente a perdas: com a conexão carregada (por exemplo, transmitindo e
// assistindo ao mesmo tempo), algumas respostas se perdem. Por isso:
//   - uma transmissão só some da lista depois de 15 s sem nenhuma resposta;
//   - além do broadcast, pergunta direto (unicast) a quem já respondeu antes;
//   - refaz a detecção do ZeroTier a cada 15 s (rede reconectada, IP novo).
func runDiscover(ctx context.Context, zt []ZTAddr, extraIPs []string) error {
	lc := net.ListenConfig{Control: broadcastSock}
	pc, err := lc.ListenPacket(ctx, "udp4", "0.0.0.0:0")
	if err != nil {
		return err
	}
	defer pc.Close()

	const (
		expireAfter = 15 * time.Second
		rememberIP  = 2 * time.Minute
	)
	type entry struct {
		a    Announcement
		seen time.Time
	}
	entries := map[string]*entry{}
	known := map[string]time.Time{} // IPs que já responderam (para perguntar direto)
	replies := make(chan Announcement, 64)

	var ztMu sync.Mutex
	isSelf := func(ip net.IP) bool {
		ztMu.Lock()
		defer ztMu.Unlock()
		for _, z := range zt {
			if z.IP.Equal(ip) {
				return true
			}
		}
		return false
	}

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("descoberta: erro inesperado ao ler respostas: %v", r)
			}
		}()
		buf := make([]byte, 2048)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				continue
			}
			var a Announcement
			if json.Unmarshal(buf[:n], &a) != nil || a.ID == "" {
				continue
			}
			if src, ok := from.(*net.UDPAddr); ok {
				a.IP = src.IP.String()
				a.Self = isSelf(src.IP)
			}
			select {
			case replies <- a:
			case <-ctx.Done():
				return
			}
		}
	}()

	var manual []*net.UDPAddr
	for _, s := range extraIPs {
		if ip := net.ParseIP(strings.TrimSpace(s)).To4(); ip != nil {
			manual = append(manual, &net.UDPAddr{IP: ip, Port: discoveryPort})
		}
	}
	sendErrAt := map[string]time.Time{}
	ask := func() {
		ztMu.Lock()
		targets := make([]*net.UDPAddr, 0, len(zt)+len(manual)+len(known))
		for _, z := range zt {
			targets = append(targets, &net.UDPAddr{IP: z.Broadcast(), Port: discoveryPort})
		}
		ztMu.Unlock()
		targets = append(targets, manual...)
		for ip, t := range known {
			if time.Since(t) > rememberIP {
				delete(known, ip)
				continue
			}
			targets = append(targets, &net.UDPAddr{IP: net.ParseIP(ip), Port: discoveryPort})
		}
		for _, t := range targets {
			if _, err := pc.WriteTo([]byte(discoveryQuery), t); err != nil {
				// No registro no máximo uma vez por minuto por destino.
				k := t.IP.String()
				if time.Since(sendErrAt[k]) > time.Minute {
					sendErrAt[k] = time.Now()
					log.Printf("descoberta: falha ao perguntar a %s: %v", k, err)
				}
			}
		}
	}

	lastSig := ""
	publish := func() {
		list := []Announcement{}
		now := time.Now()
		for k, e := range entries {
			if now.Sub(e.seen) > expireAfter {
				log.Printf("descoberta: %s sumiu da lista (%.0f s sem resposta de %s)", label(e.a), now.Sub(e.seen).Seconds(), strings.Join(e.a.IPs, ", "))
				delete(entries, k)
				continue
			}
			list = append(list, e.a)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Name+list[i].ID < list[j].Name+list[j].ID })
		b, _ := json.Marshal(list)
		if sig := string(b); sig != lastSig {
			lastSig = sig
			emit("live", map[string]any{"list": list})
		}
	}

	ask()
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	ztMissing := false
	rezt := time.NewTicker(15 * time.Second)
	defer rezt.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case a := <-replies:
			if a.Bye {
				if _, ok := entries[a.ID]; ok {
					log.Printf("descoberta: %s parou de transmitir (avisou)", label(a))
				}
				delete(entries, a.ID)
				publish()
				continue
			}
			known[a.IP] = time.Now()
			if old, ok := entries[a.ID]; ok {
				// Mantém o primeiro IP como principal (lista estável) e acumula os outros.
				ips := old.a.IPs
				if !slices.Contains(ips, a.IP) {
					ips = append(ips, a.IP)
				}
				a.IP, a.IPs = old.a.IP, ips
			} else {
				a.IPs = []string{a.IP}
				log.Printf("descoberta: %s ao vivo (%s, %dx%d@%d, %d assistindo)", label(a), a.IP, a.Width, a.Height, a.FPS, a.Viewers)
			}
			entries[a.ID] = &entry{a: a, seen: time.Now()}
			publish()
		case <-tick.C:
			ask()
			publish()
		case <-rezt.C:
			fresh, err := findZeroTier()
			if err == nil && len(fresh) > 0 {
				ztMu.Lock()
				if ztSig(fresh) != ztSig(zt) {
					log.Printf("descoberta: redes ZeroTier mudaram: %s -> %s", ztSig(zt), ztSig(fresh))
				}
				zt = fresh
				ztMu.Unlock()
			} else if !ztMissing {
				log.Printf("descoberta: ZeroTier não encontrado agora (%v); continuo com %s", err, ztSig(zt))
			}
			ztMissing = err != nil || len(fresh) == 0
		}
	}
}

// label: nome de quem transmite para o registro ("(você)" quando é este PC).
func label(a Announcement) string {
	n := a.Name
	if n == "" {
		n = a.ID
	}
	if a.Self {
		n += " (você)"
	}
	return n
}

func ztSig(zt []ZTAddr) string {
	var parts []string
	for _, z := range zt {
		parts = append(parts, z.IP.String())
	}
	if len(parts) == 0 {
		return "nenhuma"
	}
	return strings.Join(parts, " ")
}
