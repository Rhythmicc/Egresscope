//go:build !darwin || ios

package core

import (
	"context"
	"net"
	"strings"
)

type arpNeighbor struct {
	IP        string
	MAC       string
	Interface string
}

type lanNetworkContext struct {
	Iface     *net.Interface
	IfaceName string
	LocalIP   string
	RouterIP  string
	Subnet    *net.IPNet
}

func discoverLANARPNeighbors(_ context.Context) []arpNeighbor {
	return nil
}

func detectLANNetworkContext(_ context.Context) lanNetworkContext {
	ifaces, err := net.Interfaces()
	if err != nil {
		return lanNetworkContext{}
	}
	for i := range ifaces {
		iface := ifaces[i]
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		if strings.HasPrefix(name, "utun") || strings.HasPrefix(name, "tun") ||
			strings.HasPrefix(name, "lo") || strings.HasPrefix(name, "docker") ||
			strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "virbr") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || !ip4.IsPrivate() || ip4.IsLoopback() || linkLocalNet.Contains(ip4) || cgnatNet.Contains(ip4) {
				continue
			}
			cp := iface
			return lanNetworkContext{
				Iface:     &cp,
				IfaceName: iface.Name,
				LocalIP:   ip4.String(),
				Subnet:    &net.IPNet{IP: ip4.Mask(ipNet.Mask), Mask: ipNet.Mask},
			}
		}
	}
	return lanNetworkContext{}
}
