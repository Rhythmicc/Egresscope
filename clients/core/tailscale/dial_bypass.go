package tailscale

import (
	"context"
	"net"
	"net/netip"
	"strings"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/resolver"
)

// dialDirectBypassTUN dials outbound TCP/UDP connections through Mihomo's physical-interface dialer
// (IP_BOUND_IF on macOS, VpnService.protect on Android) so tsnet never loops back into Mihomo TUN.
func dialDirectBypassTUN(ctx context.Context, network, address string) (net.Conn, error) {
	return dialer.DialContext(ctx, network, address)
}

// lookupDirectBypassTUN resolves control-plane and DERP hostnames via Mihomo's non-fake-ip
// ProxyServerHostResolver when available, falling back to Go's default resolver otherwise.
func lookupDirectBypassTUN(ctx context.Context, host string) ([]netip.Addr, error) {
	if r := resolver.ProxyServerHostResolver; r != nil {
		if ips, err := resolver.LookupIPWithResolver(ctx, host, r); err == nil && len(ips) > 0 {
			return ips, nil
		}
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func isLoopbackListenAddr(address string) bool {
	trimmed := strings.TrimSpace(address)
	if trimmed == "" {
		return false
	}
	host, _, err := net.SplitHostPort(trimmed)
	if err != nil {
		host = trimmed
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().IsLoopback()
	}
	return false
}
