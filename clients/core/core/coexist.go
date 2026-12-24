package core

import (
	"net"
	"net/netip"
	"strings"
)

var externalTailscaleCGNAT = netip.MustParsePrefix("100.64.0.0/10")

type ifaceSummary struct {
	Name  string
	Flags net.Flags
	Addrs []netip.Addr
}

// DetectExternalTailscaleInterface inspects active OS network interfaces for a standalone
// Tailscale client interface (e.g. utun5 / tailscale0 carrying an IPv4 in 100.64.0.0/10).
func DetectExternalTailscaleInterface() (string, bool) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", false
	}
	summaries := make([]ifaceSummary, 0, len(ifaces))
	for _, ifc := range ifaces {
		addrs, aErr := ifc.Addrs()
		if aErr != nil {
			continue
		}
		parsed := make([]netip.Addr, 0, len(addrs))
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			if addr, ok := netip.AddrFromSlice(ip); ok {
				parsed = append(parsed, addr.Unmap())
			}
		}
		summaries = append(summaries, ifaceSummary{
			Name:  ifc.Name,
			Flags: ifc.Flags,
			Addrs: parsed,
		})
	}
	return detectExternalTailscaleFromInterfaces(summaries)
}

func detectExternalTailscaleFromInterfaces(ifaces []ifaceSummary) (string, bool) {
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(ifc.Name))
		if !strings.HasPrefix(lower, "utun") && !strings.HasPrefix(lower, "tailscale") {
			continue
		}
		for _, addr := range ifc.Addrs {
			if addr.Is4() && externalTailscaleCGNAT.Contains(addr) {
				return ifc.Name, true
			}
		}
	}
	return "", false
}
