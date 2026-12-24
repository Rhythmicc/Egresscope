package mihomoengine

import (
	"net/netip"
	"testing"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/metacubex/mihomo/hub/executor"
	tun "github.com/metacubex/sing-tun"
)

func TestScopedTailscaleTUNBuildAutoRouteRangesDoesNotOverlapSurge(t *testing.T) {
	settings := config.DefaultSettings()
	settings.TUNEnabled = false
	settings.Tailscale.Enabled = true
	settings.Tailscale.AcceptDNS = true

	rendered, err := config.RenderMihomoConfigForProfiles(nil, settings, config.RulesConfig{}, "sec", config.TailscaleRenderOpts{
		BridgePort:              12345,
		DNSPort:                 12346,
		PeerRoutes:              []string{"192.168.31.0/24"},
		MagicDNSSuffix:          "tail.example.ts.net",
		AllowScopedTailscaleTUN: true,
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles failed: %v", err)
	}

	cfg, err := executor.ParseWithBytes(rendered)
	if err != nil {
		t.Fatalf("mihomo executor.ParseWithBytes rejected scoped Tailscale TUN config: %v\nYAML:\n%s", err, string(rendered))
	}

	rawTun := cfg.General.Tun
	rawTun.Sort()
	if !rawTun.Enable {
		t.Fatal("expected parsed tun.Enable=true")
	}
	var v4Routes, v6Routes []netip.Prefix
	for _, p := range rawTun.RouteAddress {
		if p.Addr().Is4() {
			v4Routes = append(v4Routes, p)
		} else {
			v6Routes = append(v6Routes, p)
		}
	}
	opts := tun.Options{
		AutoRoute:         rawTun.AutoRoute,
		Inet4Address:      rawTun.Inet4Address,
		Inet6Address:      rawTun.Inet6Address,
		Inet4RouteAddress: v4Routes,
		Inet6RouteAddress: v6Routes,
	}
	ranges, err := opts.BuildAutoRouteRanges(false)
	if err != nil {
		t.Fatalf("BuildAutoRouteRanges failed: %v", err)
	}

	surgeRange := netip.MustParsePrefix("198.18.0.0/16")
	for _, r := range ranges {
		if r.Bits() == 0 {
			t.Fatalf("scoped Tailscale TUN must never install default route, got %v", ranges)
		}
		if r.Overlaps(surgeRange) {
			t.Fatalf("scoped Tailscale TUN route %s overlaps Surge Fake-IP range %s (all routes: %v)", r, surgeRange, ranges)
		}
	}
}
