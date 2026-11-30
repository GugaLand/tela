package main

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"slices"
	"sort"
	"strconv"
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
func runResponder(ctx context.Context, zt []ZTAddr, info func() Announcement) error {
	lc := net.ListenConfig{Control: broadcastSock}
	pc, err := lc.ListenPacket(ctx, "udp4", "0.0.0.0:"+strconv.Itoa(discoveryPort))
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); pc.Close() }()
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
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
		}
	}()
	return nil
}

// runDiscover pergunta periodicamente quem está ao vivo e escreve no stdout
// um evento {"event":"live","list":[...]} sempre que a lista muda.
func runDiscover(ctx context.Context, zt []ZTAddr, extraIPs []string) error {
	lc := net.ListenConfig{Control: broadcastSock}
	pc, err := lc.ListenPacket(ctx, "udp4", "0.0.0.0:0")
	if err != nil {
		return err
	}
	defer pc.Close()

	type entry struct {
		a    Announcement
		seen time.Time
	}
	entries := map[string]*entry{}
	replies := make(chan Announcement, 64)

	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var a Announcement
			if json.Unmarshal(buf[:n], &a) != nil || a.ID == "" {
				continue
			}
			if src, ok := from.(*net.UDPAddr); ok {
				a.IP = src.IP.String()
				for _, z := range zt {
					if z.IP.Equal(src.IP) {
						a.Self = true
					}
				}
			}
			replies <- a
		}
	}()

	var targets []*net.UDPAddr
	for _, z := range zt {
		targets = append(targets, &net.UDPAddr{IP: z.Broadcast(), Port: discoveryPort})
	}
	// IPs digitados à mão (Configurações) também são consultados diretamente.
	for _, s := range extraIPs {
		if ip := net.ParseIP(s).To4(); ip != nil {
			targets = append(targets, &net.UDPAddr{IP: ip, Port: discoveryPort})
		}
	}
	ask := func() {
		for _, t := range targets {
			if _, err := pc.WriteTo([]byte(discoveryQuery), t); err != nil {
				log.Printf("descoberta %s: %v", t, err)
			}
		}
	}

	lastSig := ""
	publish := func() {
		list := []Announcement{}
		now := time.Now()
		for k, e := range entries {
			if now.Sub(e.seen) > 5*time.Second {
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
	for {
		select {
		case <-ctx.Done():
			return nil
		case a := <-replies:
			if old, ok := entries[a.ID]; ok {
				// Mantém o primeiro IP como principal (lista estável) e acumula os outros.
				ips := old.a.IPs
				if !slices.Contains(ips, a.IP) {
					ips = append(ips, a.IP)
				}
				a.IP, a.IPs = old.a.IP, ips
			} else {
				a.IPs = []string{a.IP}
			}
			entries[a.ID] = &entry{a: a, seen: time.Now()}
			publish()
		case <-tick.C:
			ask()
			publish()
		}
	}
}
