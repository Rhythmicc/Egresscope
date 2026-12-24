//go:build !darwin

package tailscale

import (
	"context"
	"net"
	"net/netip"

	"github.com/metacubex/mihomo/component/dialer"
)

func listenPacketDirectBypassTUN(ctx context.Context, network, address string) (net.PacketConn, error) {
	return dialer.ListenPacket(ctx, network, address, netip.AddrPort{})
}
