//go:build darwin && !ios

package core

import (
	"context"
	"net"
	"os/exec"
	"strings"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

type arpNeighbor struct {
	IP        string
	MAC       string
	Interface string
}

type primaryLANInfo struct {
	IfaceName string
	LocalIP   string
	Subnet    *net.IPNet
}

type lanNetworkContext struct {
	Iface     *net.Interface
	IfaceName string
	LocalIP   string
	RouterIP  string
	Subnet    *net.IPNet
}

func detectLANNetworkContext(ctx context.Context) lanNetworkContext {
	lan := detectPrimaryLANInfo()
	var iface *net.Interface
	if lan.IfaceName != "" {
		if found, err := net.InterfaceByName(lan.IfaceName); err == nil {
			iface = found
		}
	}
	return lanNetworkContext{
		Iface:     iface,
		IfaceName: lan.IfaceName,
		LocalIP:   lan.LocalIP,
		RouterIP:  detectDefaultGatewayIP(ctx),
		Subnet:    lan.Subnet,
	}
}

func detectPrimaryLANInfo() primaryLANInfo {
	ifaces, err := net.Interfaces()
	if err != nil {
		return primaryLANInfo{}
	}
	bestScore := -1
	var best primaryLANInfo
	var fallback primaryLANInfo

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		if strings.HasPrefix(name, "utun") ||
			strings.HasPrefix(name, "awdl") ||
			strings.HasPrefix(name, "llw") ||
			strings.HasPrefix(name, "lo") ||
			strings.HasPrefix(name, "bridge") ||
			strings.HasPrefix(name, "ap") ||
			strings.HasPrefix(name, "gif") ||
			strings.HasPrefix(name, "stf") ||
			strings.HasPrefix(name, "feth") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		score := 1
		if name == "en0" {
			score = 10
		} else if name == "en1" {
			score = 8
		} else if strings.HasPrefix(name, "en") {
			score = 5
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || linkLocalNet.Contains(ip4) || cgnatNet.Contains(ip4) {
				continue
			}
			info := primaryLANInfo{
				IfaceName: iface.Name,
				LocalIP:   ip4.String(),
				Subnet:    &net.IPNet{IP: ip4.Mask(ipNet.Mask), Mask: ipNet.Mask},
			}
			if ip4.IsPrivate() {
				if score > bestScore {
					bestScore = score
					best = info
				}
			} else if fallback.LocalIP == "" {
				fallback = info
			}
		}
	}
	if best.LocalIP != "" {
		return best
	}
	return fallback
}

func detectDefaultGatewayIP(ctx context.Context) string {
	rCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(rCtx, "/sbin/route", "-n", "get", "default").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "gateway:") {
			gw := strings.TrimSpace(strings.TrimPrefix(trimmed, "gateway:"))
			if ip := net.ParseIP(gw); ip != nil && ip.To4() != nil {
				return ip.String()
			}
		}
	}
	return ""
}

func discoverLANARPNeighbors(ctx context.Context) []arpNeighbor {
	lan := detectPrimaryLANInfo()
	if lan.IfaceName == "" {
		return nil
	}
	aCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(aCtx, "/usr/sbin/arp", "-an", "-i", lan.IfaceName).Output()
	if err != nil {
		return nil
	}
	routerIP := detectDefaultGatewayIP(ctx)
	return parseDarwinARPOutput(string(out), lan.IfaceName, lan.LocalIP, routerIP, lan.Subnet)
}

func parseDarwinARPOutput(raw, ifaceName, localIP, routerIP string, subnet *net.IPNet) []arpNeighbor {
	lines := strings.Split(raw, "\n")
	out := make([]arpNeighbor, 0, len(lines))
	seen := make(map[string]bool, len(lines))

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "(incomplete)") {
			continue
		}
		// Format: ? (192.168.31.120) at a4:5e:60:1:2:3 on en0 ifscope [ethernet]
		openIdx := strings.IndexByte(line, '(')
		closeIdx := strings.IndexByte(line, ')')
		if openIdx < 0 || closeIdx <= openIdx+1 {
			continue
		}
		ipStr := strings.TrimSpace(line[openIdx+1 : closeIdx])
		parsedIP := net.ParseIP(ipStr)
		if parsedIP == nil {
			continue
		}
		ip4 := parsedIP.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsMulticast() || ip4.IsUnspecified() || linkLocalNet.Contains(ip4) {
			continue
		}
		canonIP := ip4.String()
		if canonIP == localIP || (routerIP != "" && canonIP == routerIP) {
			continue
		}
		// Exclude subnet network & broadcast addresses when subnet mask is known.
		if subnet != nil {
			if !subnet.Contains(ip4) {
				continue
			}
			if isIPv4Broadcast(ip4, subnet) {
				continue
			}
		}

		rest := line[closeIdx+1:]
		atIdx := strings.Index(rest, " at ")
		if atIdx < 0 {
			continue
		}
		afterAt := strings.TrimSpace(rest[atIdx+4:])
		fields := strings.Fields(afterAt)
		if len(fields) == 0 {
			continue
		}
		normMAC := config.NormalizeMAC(fields[0])
		if normMAC == "" {
			continue
		}

		iface := ifaceName
		for i := 1; i+1 < len(fields); i++ {
			if fields[i] == "on" {
				iface = fields[i+1]
				break
			}
		}
		if ifaceName != "" && iface != ifaceName {
			continue
		}
		if seen[canonIP] {
			continue
		}
		seen[canonIP] = true
		out = append(out, arpNeighbor{
			IP:        canonIP,
			MAC:       normMAC,
			Interface: iface,
		})
	}
	return out
}

func isIPv4Broadcast(ip4 net.IP, subnet *net.IPNet) bool {
	if subnet == nil || len(subnet.Mask) != 4 || len(ip4) != 4 {
		return false
	}
	isBroadcast := true
	isNetwork := true
	for i := 0; i < 4; i++ {
		hostBits := ^subnet.Mask[i]
		if ip4[i]&hostBits != hostBits {
			isBroadcast = false
		}
		if ip4[i]&hostBits != 0 {
			isNetwork = false
		}
	}
	return isBroadcast || isNetwork
}
