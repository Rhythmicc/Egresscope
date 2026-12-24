//go:build darwin

package tailscale

import (
	"context"
	"net"
	"net/netip"
	"syscall"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/iface"
	"golang.org/x/sys/unix"
)

var (
	darwinProbeIPv4 = netip.MustParseAddr("1.1.1.1")
	darwinProbeIPv6 = netip.MustParseAddr("2606:4700:4700::1111")
)

// listenPacketDirectBypassTUN binds tsnet's UDP sockets (including unconnected 0.0.0.0:0 / :0
// WireGuard magicsock listeners) to the physical default interface via IP_BOUND_IF/IPV6_BOUND_IF
// when Mihomo TUN is active on macOS, preventing WireGuard UDP from looping back into utun.
func listenPacketDirectBypassTUN(ctx context.Context, network, address string) (net.PacketConn, error) {
	pc, err := dialer.ListenPacket(ctx, network, address, netip.AddrPort{})
	if err != nil {
		return nil, err
	}
	if dialer.DefaultSocketHook != nil || isLoopbackListenAddr(address) {
		return pc, nil
	}

	probe := darwinProbeIPv4
	if network == "udp6" {
		probe = darwinProbeIPv6
	}
	ifName := dialer.DefaultInterface.Load()
	if ifName == "" {
		if finder := dialer.DefaultInterfaceFinder.Load(); finder != nil {
			ifName = finder.FindInterfaceName(probe)
		}
	}
	if ifName == "" || ifName == "<invalid>" {
		return pc, nil
	}
	ifObj, err := iface.ResolveInterface(ifName)
	if err != nil || ifObj == nil || ifObj.Index <= 0 {
		return pc, nil
	}

	sc, ok := pc.(syscall.Conn)
	if !ok {
		return pc, nil
	}
	rawConn, err := sc.SyscallConn()
	if err != nil {
		return pc, nil
	}

	isV6 := network == "udp6"
	if !isV6 && network == "udp" {
		if ua, ok := pc.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil && ua.IP.To4() == nil {
			isV6 = true
		}
	}
	_ = rawConn.Control(func(fd uintptr) {
		if isV6 {
			_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, ifObj.Index)
		} else {
			_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, ifObj.Index)
		}
	})
	return pc, nil
}
