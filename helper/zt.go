package main

import (
	"net"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ZTAddr é um endereço IPv4 de uma interface ZeroTier.
type ZTAddr struct {
	IfName string // nome amigável da interface (é o nome que net.Interfaces() devolve no Windows)
	IP     net.IP
	Net    *net.IPNet
}

// Broadcast devolve o endereço de broadcast da sub-rede.
func (z ZTAddr) Broadcast() net.IP {
	ip := z.Net.IP.To4()
	mask := z.Net.Mask
	b := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		b[i] = ip[i] | ^mask[i]
	}
	return b
}

// findZeroTier procura adaptadores "ZeroTier" ativos e devolve seus IPv4.
func findZeroTier() ([]ZTAddr, error) {
	return findAdapters(isZeroTier)
}

func isZeroTier(a *windows.IpAdapterAddresses) bool {
	desc := windows.UTF16PtrToString(a.Description)
	name := windows.UTF16PtrToString(a.FriendlyName)
	return strings.Contains(strings.ToLower(desc+" "+name), "zerotier")
}

// findLAN devolve os IPv4 da rede de casa (cabo ou Wi-Fi): endereço particular
// e com roteador. Placas virtuais (WSL, Hyper-V, VirtualBox) não têm roteador.
func findLAN() ([]ZTAddr, error) {
	all, err := findAdapters(func(a *windows.IpAdapterAddresses) bool {
		return !isZeroTier(a) && a.FirstGatewayAddress != nil
	})
	var out []ZTAddr
	for _, z := range all {
		if z.IP.IsPrivate() {
			out = append(out, z)
		}
	}
	return out, err
}

// findAdapters devolve os IPv4 dos adaptadores ativos que passam em keep.
func findAdapters(keep func(*windows.IpAdapterAddresses) bool) ([]ZTAddr, error) {
	size := uint32(16 * 1024)
	var buf []byte
	for i := 0; i < 4; i++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_INET,
			windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER|windows.GAA_FLAG_INCLUDE_GATEWAYS,
			0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil, err
		}
	}
	var out []ZTAddr
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		name := windows.UTF16PtrToString(a.FriendlyName)
		if !keep(a) {
			continue
		}
		if a.OperStatus != windows.IfOperStatusUp {
			continue
		}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			ip := u.Address.IP().To4()
			if ip == nil {
				continue
			}
			mask := net.CIDRMask(int(u.OnLinkPrefixLength), 32)
			out = append(out, ZTAddr{IfName: name, IP: ip, Net: &net.IPNet{IP: ip.Mask(mask), Mask: mask}})
		}
	}
	return out, nil
}

// manualZT cria um ZTAddr a partir de um IP informado manualmente (fallback).
func manualZT(ipStr string) []ZTAddr {
	ip := net.ParseIP(ipStr).To4()
	if ip == nil {
		return nil
	}
	ifs, _ := net.Interfaces()
	for _, itf := range ifs {
		addrs, _ := itf.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
				return []ZTAddr{{IfName: itf.Name, IP: ip, Net: &net.IPNet{IP: ip.Mask(n.Mask), Mask: n.Mask}}}
			}
		}
	}
	return nil
}
