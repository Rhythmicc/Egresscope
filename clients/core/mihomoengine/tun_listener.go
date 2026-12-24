package mihomoengine

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/metacubex/mihomo/adapter/inbound"
	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/iface"
	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
	LC "github.com/metacubex/mihomo/listener/config"
	"github.com/metacubex/mihomo/listener/sing"
	"github.com/metacubex/mihomo/listener/sing_tun"
	"github.com/metacubex/mihomo/log"

	tun "github.com/metacubex/sing-tun"
	"github.com/metacubex/sing/common"
	"github.com/metacubex/sing/common/control"
	E "github.com/metacubex/sing/common/exceptions"
	M "github.com/metacubex/sing/common/metadata"
	N "github.com/metacubex/sing/common/network"
)

type icmpAwareHandler struct {
	*sing_tun.ListenerHandler
	ctx     context.Context
	icmpFwd ICMPForwarder
}

func (h *icmpAwareHandler) PrepareConnection(
	network string,
	source M.Socksaddr,
	destination M.Socksaddr,
	routeContext tun.DirectRouteContext,
	timeout time.Duration,
) (tun.DirectRouteDestination, error) {
	if network == N.NetworkICMP && h.icmpFwd != nil && h.icmpFwd.ShouldHandleICMP(destination.Addr) {
		log.Debugln("[ICMP] %s %s --> %s using Tailscale", network, source, destination)
		return newTSNetICMPDestination(h.ctx, h.icmpFwd, destination.Addr, routeContext, timeout), nil
	}
	return h.ListenerHandler.PrepareConnection(network, source, destination, routeContext, timeout)
}

type managedDialerInterfaceFinder struct {
	tunName                 string
	defaultInterfaceMonitor tun.DefaultInterfaceMonitor
}

func (d *managedDialerInterfaceFinder) defaultInterfaceName(destination netip.Addr) string {
	if netInterface, _ := sing_tun.DefaultInterfaceFinder.ByAddr(destination); netInterface != nil {
		return netInterface.Name
	}
	if netInterface := d.defaultInterfaceMonitor.DefaultInterface(); netInterface != nil {
		return netInterface.Name
	}
	return ""
}

func (d *managedDialerInterfaceFinder) FindInterfaceName(destination netip.Addr) string {
	for _, dest := range []netip.Addr{destination, netip.IPv4Unspecified(), netip.IPv6Unspecified()} {
		name := d.defaultInterfaceName(dest)
		if name == d.tunName {
			log.Warnln("[TUN] Auto detect interface for %s get same name with tun", destination.String())
		} else if name == "" || name == "<nil>" {
			log.Warnln("[TUN] Auto detect interface for %s get empty name.", destination.String())
		} else {
			log.Debugln("[TUN] Auto detect interface for %s --> %s", destination, name)
			return name
		}
	}
	log.Warnln("[TUN] Auto detect interface for %s failed, return '<invalid>' to avoid loopback", destination)
	return "<invalid>"
}

type managedTUN struct {
	ctx                     context.Context
	cancel                  context.CancelFunc
	conf                    LC.Tun
	deviceName              string
	addrStr                 string
	dnsServerIPs            []string
	tunIf                   tun.Tun
	tunStack                tun.Stack
	networkUpdateMonitor    tun.NetworkUpdateMonitor
	defaultInterfaceMonitor tun.DefaultInterfaceMonitor
	dialerFinder            dialer.InterfaceFinder
}

func validDarwinTunName(name string) bool {
	if runtime.GOOS != "darwin" {
		return name != ""
	}
	if len(name) <= 4 || name[:4] != "utun" {
		return false
	}
	_, err := strconv.ParseInt(name[4:], 10, 16)
	return err == nil
}

func newManagedTUN(options LC.Tun, tunnel C.Tunnel, icmpFwd ICMPForwarder) (l *managedTUN, err error) {
	options.Sort()
	ctx, cancel := context.WithCancel(context.Background())

	tunName := options.Device
	if options.FileDescriptor == 0 {
		if tunName == "" || !validDarwinTunName(tunName) {
			tunName = sing_tun.CalculateInterfaceName(sing_tun.InterfaceName)
			options.Device = tunName
		}
	} else if tunName == "" {
		tunName = fmt.Sprintf("tun-fd%d", options.FileDescriptor)
	}

	routeAddress := append([]netip.Prefix(nil), options.RouteAddress...)
	if len(options.Inet4RouteAddress) > 0 {
		routeAddress = append(routeAddress, options.Inet4RouteAddress...)
	}
	if len(options.Inet6RouteAddress) > 0 {
		routeAddress = append(routeAddress, options.Inet6RouteAddress...)
	}
	inet4RouteAddress := common.Filter(routeAddress, func(it netip.Prefix) bool { return it.Addr().Is4() })
	inet6RouteAddress := common.Filter(routeAddress, func(it netip.Prefix) bool { return it.Addr().Is6() })

	routeExcludeAddress := append([]netip.Prefix(nil), options.RouteExcludeAddress...)
	if len(options.Inet4RouteExcludeAddress) > 0 {
		routeExcludeAddress = append(routeExcludeAddress, options.Inet4RouteExcludeAddress...)
	}
	if len(options.Inet6RouteExcludeAddress) > 0 {
		routeExcludeAddress = append(routeExcludeAddress, options.Inet6RouteExcludeAddress...)
	}
	inet4RouteExcludeAddress := common.Filter(routeExcludeAddress, func(it netip.Prefix) bool { return it.Addr().Is4() })
	inet6RouteExcludeAddress := common.Filter(routeExcludeAddress, func(it netip.Prefix) bool { return it.Addr().Is6() })

	tunMTU := options.MTU
	if tunMTU == 0 {
		tunMTU = 9000
	}
	udpTimeout := sing.UDPTimeout
	if options.UDPTimeout != 0 {
		udpTimeout = time.Second * time.Duration(options.UDPTimeout)
	}
	icmpTimeout := sing.ICMPTimeout
	if options.ICMPTimeout != 0 {
		icmpTimeout = time.Second * time.Duration(options.ICMPTimeout)
	}
	tableIndex := options.IPRoute2TableIndex
	if tableIndex == 0 {
		tableIndex = tun.DefaultIPRoute2TableIndex
	}
	ruleIndex := options.IPRoute2RuleIndex
	if ruleIndex == 0 {
		ruleIndex = tun.DefaultIPRoute2RuleIndex
	}

	var dnsAdds []netip.AddrPort
	for _, d := range options.DNSHijack {
		if _, after, ok := strings.Cut(d, "://"); ok {
			d = after
		}
		d = strings.Replace(d, "any", "0.0.0.0", 1)
		addrPort, parseErr := netip.ParseAddrPort(d)
		if parseErr != nil {
			cancel()
			return nil, fmt.Errorf("parse dns-hijack url error: %w", parseErr)
		}
		dnsAdds = append(dnsAdds, addrPort)
	}

	var dnsServerIPs []string
	for _, a := range options.Inet4Address {
		addrPort := netip.AddrPortFrom(a.Addr().Next(), 53)
		dnsServerIPs = append(dnsServerIPs, a.Addr().Next().String())
		dnsAdds = append(dnsAdds, addrPort)
	}
	for _, a := range options.Inet6Address {
		addrPort := netip.AddrPortFrom(a.Addr().Next(), 53)
		dnsServerIPs = append(dnsServerIPs, a.Addr().Next().String())
		dnsAdds = append(dnsAdds, addrPort)
	}

	baseHandler, err := sing.NewListenerHandler(sing.ListenerConfig{
		Tunnel: tunnel,
		Type:   C.TUN,
		Additions: []inbound.Addition{
			inbound.WithInName("DEFAULT-TUN"),
			inbound.WithSpecialRules(""),
		},
	})
	if err != nil {
		cancel()
		return nil, err
	}

	handler := &icmpAwareHandler{
		ListenerHandler: &sing_tun.ListenerHandler{
			ListenerHandler:       baseHandler,
			DnsAddrPorts:          dnsAdds,
			Inet4Address:          options.Inet4Address,
			Inet6Address:          options.Inet6Address,
			DisableICMPForwarding: options.DisableICMPForwarding,
		},
		ctx:     ctx,
		icmpFwd: icmpFwd,
	}

	l = &managedTUN{
		ctx:        ctx,
		cancel:     cancel,
		conf:       options,
		deviceName: tunName,
	}
	defer func() {
		if err != nil {
			_ = l.Close()
			l = nil
		}
	}()

	interfaceFinder := sing_tun.DefaultInterfaceFinder
	if options.FileDescriptor == 0 && (options.AutoRoute || options.AutoDetectInterface) {
		l.networkUpdateMonitor, err = tun.NewNetworkUpdateMonitor(log.SingLogger)
		if err != nil {
			err = E.Cause(err, "create NetworkUpdateMonitor")
			return
		}
		if err = l.networkUpdateMonitor.Start(); err != nil {
			err = E.Cause(err, "start NetworkUpdateMonitor")
			return
		}

		overrideAndroidVPN := true
		if disable, pErr := strconv.ParseBool(os.Getenv("DISABLE_OVERRIDE_ANDROID_VPN")); pErr == nil && disable {
			overrideAndroidVPN = false
		}
		l.defaultInterfaceMonitor, err = tun.NewDefaultInterfaceMonitor(
			l.networkUpdateMonitor,
			log.SingLogger,
			tun.DefaultInterfaceMonitorOptions{
				InterfaceFinder:    interfaceFinder,
				OverrideAndroidVPN: overrideAndroidVPN,
			},
		)
		if err != nil {
			err = E.Cause(err, "create DefaultInterfaceMonitor")
			return
		}
		l.defaultInterfaceMonitor.RegisterCallback(func(defaultInterface *control.Interface, event int) {
			if defaultInterface != nil {
				log.Warnln("[TUN] default interface changed by monitor, => %s", defaultInterface.Name)
			} else {
				log.Errorln("[TUN] default interface lost by monitor")
			}
			iface.FlushCache()
			resolver.ResetConnection()
		})
		if err = l.defaultInterfaceMonitor.Start(); err != nil {
			err = E.Cause(err, "start DefaultInterfaceMonitor")
			return
		}

		if options.AutoDetectInterface {
			finder := &managedDialerInterfaceFinder{
				tunName:                 tunName,
				defaultInterfaceMonitor: l.defaultInterfaceMonitor,
			}
			l.dialerFinder = finder
			dialer.DefaultInterfaceFinder.Store(finder)
		}
	}

	tunOptions := tun.Options{
		Name:                     tunName,
		MTU:                      tunMTU,
		GSO:                      options.GSO,
		Inet4Address:             options.Inet4Address,
		Inet6Address:             options.Inet6Address,
		DNSMode:                  options.DNSMode,
		AutoRoute:                options.AutoRoute,
		IPRoute2TableIndex:       tableIndex,
		IPRoute2RuleIndex:        ruleIndex,
		Inet4LoopbackAddress:     common.Filter(options.LoopbackAddress, netip.Addr.Is4),
		Inet6LoopbackAddress:     common.Filter(options.LoopbackAddress, netip.Addr.Is6),
		StrictRoute:              options.StrictRoute,
		Inet4RouteAddress:        inet4RouteAddress,
		Inet6RouteAddress:        inet6RouteAddress,
		Inet4RouteExcludeAddress: inet4RouteExcludeAddress,
		Inet6RouteExcludeAddress: inet6RouteExcludeAddress,
		IncludeInterface:         options.IncludeInterface,
		ExcludeInterface:         options.ExcludeInterface,
		FileDescriptor:           options.FileDescriptor,
		InterfaceMonitor:         l.defaultInterfaceMonitor,
		EXP_RecvMsgX:             options.RecvMsgX,
		EXP_SendMsgX:             options.SendMsgX,
		EXP_ProcessorsPerChannel: options.ProcessorsPerChannel,
	}

	l.tunIf, err = tun.New(tunOptions)
	if err != nil {
		err = E.Cause(err, "configure tun interface")
		return
	}

	l.dnsServerIPs = dnsServerIPs
	resolver.AddSystemDnsBlacklist(dnsServerIPs...)

	stackOptions := tun.StackOptions{
		Context:                ctx,
		Tun:                    l.tunIf,
		TunOptions:             tunOptions,
		EndpointIndependentNat: options.EndpointIndependentNat,
		UDPTimeout:             udpTimeout,
		ICMPTimeout:            icmpTimeout,
		Handler:                handler,
		Logger:                 log.SingLogger,
		InterfaceFinder:        interfaceFinder,
		TCPCongestionControl:   options.CongestionController,
		EnforceBindInterface:   sing_tun.EnforceBindInterface,
	}
	l.tunStack, err = tun.NewStack(strings.ToLower(options.Stack.String()), stackOptions)
	if err != nil {
		return
	}
	if err = l.tunStack.Start(); err != nil {
		return
	}

	if !options.AutoDetectInterface {
		resolver.ResetConnection()
	}

	displayName := tunName
	if options.FileDescriptor != 0 {
		displayName = fmt.Sprintf("%s(fd=%d)", tunName, options.FileDescriptor)
	}
	l.addrStr = fmt.Sprintf("%s(%s,%s), mtu: %d, auto route: %v, ip stack: %s",
		displayName, tunOptions.Inet4Address, tunOptions.Inet6Address, tunMTU, options.AutoRoute, options.Stack)
	return l, nil
}

func (l *managedTUN) OnReload() {
	if l == nil {
		return
	}
	if l.dialerFinder != nil {
		dialer.DefaultInterfaceFinder.CompareAndSwap(nil, l.dialerFinder)
	}
}

func (l *managedTUN) DeviceName() string {
	if l == nil {
		return ""
	}
	return l.deviceName
}

func (l *managedTUN) Address() string {
	if l == nil {
		return ""
	}
	return l.addrStr
}

func (l *managedTUN) Close() error {
	if l == nil {
		return nil
	}
	l.cancel()
	if len(l.dnsServerIPs) > 0 {
		resolver.RemoveSystemDnsBlacklist(l.dnsServerIPs...)
	}
	if l.dialerFinder != nil {
		dialer.DefaultInterfaceFinder.CompareAndSwap(l.dialerFinder, nil)
	}
	return common.Close(
		l.tunStack,
		l.tunIf,
		l.defaultInterfaceMonitor,
		l.networkUpdateMonitor,
	)
}
