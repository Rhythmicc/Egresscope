package core

import (
	"context"
	"testing"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

func TestDeviceTrackerDiscoveryRatesAndAutoFollow(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	dt := newDeviceTracker()
	dt.nowFn = func() time.Time { return now }
	dt.selfIPsFn = func() map[string]bool {
		return map[string]bool{
			"127.0.0.1":      true,
			"192.168.31.236": true,
		}
	}
	dt.discoverARP = func(_ context.Context) []arpNeighbor {
		return []arpNeighbor{
			{IP: "192.168.31.120", MAC: "a4:5e:60:01:02:03", Interface: "en0"},
			{IP: "192.168.31.130", MAC: "28:0d:fc:aa:bb:cc", Interface: "en0"},
		}
	}
	dt.resolveNames = func(_ context.Context, _ []arpNeighbor, _ bool) map[string]resolvedDeviceIdentity {
		return map[string]resolvedDeviceIdentity{
			"192.168.31.130": {
				FriendlyName: "PS5 客厅",
				Hostname:     "playstation5",
			},
		}
	}

	st := config.DefaultState()
	st.Settings.ProxyEnabled = true
	st.Settings.TUNEnabled = true
	st.Settings.GatewayMode = true
	st.Settings.Mode = "rule"
	st.Devices = []config.GatewayDevice{
		{
			ID:     "mac:a4:5e:60:01:02:03",
			MAC:    "a4:5e:60:01:02:03",
			IP:     "192.168.31.99", // old DHCP IP -> should auto-follow to 192.168.31.120!
			Name:   "客厅 Apple TV",
			Policy: "🇯🇵 日本",
		},
	}

	conns1 := []Connection{
		// Host local traffic must be filtered out.
		{ID: "self-1", Metadata: ConnectionMetadata{SourceIP: "198.18.0.1", Host: "apple.com"}, Upload: 100, Download: 200},
		{ID: "self-2", Metadata: ConnectionMetadata{SourceIP: "192.168.31.236", Host: "apple.com"}, Upload: 100, Download: 200},
		// Real LAN client traffic.
		{ID: "c1", Metadata: ConnectionMetadata{SourceIP: "192.168.31.120", Host: "youtube.com"}, Upload: 1000, Download: 5000, Chains: []string{"🇯🇵 Tokyo 01", "🇯🇵 日本"}},
	}

	proxies := map[string]ProxyNode{
		"GLOBAL":  {Name: "GLOBAL", Type: "Selector", Now: "🇺🇸 美国", All: []string{"🇺🇸 美国", "🇯🇵 日本"}},
		"🚀 节点选择": {Name: "🚀 节点选择", Type: "Selector", Now: "🇺🇸 美国", All: []string{"🇺🇸 美国", "🇯🇵 日本"}},
		"🇯🇵 日本":  {Name: "🇯🇵 日本", Type: "Selector", Now: "🇯🇵 Tokyo 01", All: []string{"🇯🇵 Tokyo 01"}},
	}

	snap1, migrated := dt.buildSnapshot(context.Background(), st, RuntimeStatus{Running: true, ProxyRunning: true, GatewayActive: true}, conns1, proxies, "🇺🇸 美国")
	if !migrated {
		t.Fatal("expected MAC-to-IP auto-follow migration to be detected")
	}
	if len(snap1.Devices) != 2 {
		t.Fatalf("expected 2 LAN client devices (excluding self IPs), got %d: %+v", len(snap1.Devices), snap1.Devices)
	}
	if snap1.Devices[0].IP != "192.168.31.120" || snap1.Devices[0].Name != "客厅 Apple TV" || snap1.Devices[0].EffectivePolicy != "🇯🇵 日本" {
		t.Fatalf("unexpected primary device snapshot: %+v", snap1.Devices[0])
	}
	if len(snap1.Devices[0].TopHosts) != 1 || snap1.Devices[0].TopHosts[0] != "youtube.com" {
		t.Fatalf("unexpected topHosts: %+v", snap1.Devices[0].TopHosts)
	}

	// Advance clock by 2 seconds with more bytes transferred -> verify live rate calculation.
	now = now.Add(2 * time.Second)
	conns2 := []Connection{
		{ID: "c1", Metadata: ConnectionMetadata{SourceIP: "192.168.31.120", Host: "youtube.com"}, Upload: 3000, Download: 15000, Chains: []string{"🇯🇵 Tokyo 01"}},
	}
	snap2, _ := dt.buildSnapshot(context.Background(), st, RuntimeStatus{Running: true, ProxyRunning: true, GatewayActive: true}, conns2, proxies, "🇺🇸 美国")
	if snap2.Devices[0].UploadRate != 1000 || snap2.Devices[0].DownloadRate != 5000 {
		t.Fatalf("expected upRate=1000 downRate=5000, got up=%d down=%d", snap2.Devices[0].UploadRate, snap2.Devices[0].DownloadRate)
	}

	// Work-mode sync: switch App mode to "global" and "direct" -> EffectivePolicy updates cleanly.
	st.Settings.Mode = "global"
	snapGlobal, _ := dt.buildSnapshot(context.Background(), st, RuntimeStatus{Running: true, ProxyRunning: true, GatewayActive: true}, conns2, proxies, "🇺🇸 美国")
	if snapGlobal.Devices[0].EffectivePolicy != "全局模式 (🇺🇸 美国)" {
		t.Fatalf("expected synced global effective policy, got %q", snapGlobal.Devices[0].EffectivePolicy)
	}
	st.Settings.Mode = "direct"
	snapDirect, _ := dt.buildSnapshot(context.Background(), st, RuntimeStatus{Running: true, ProxyRunning: true, GatewayActive: true}, conns2, proxies, "🇺🇸 美国")
	if snapDirect.Devices[0].EffectivePolicy != "直连模式 (DIRECT)" {
		t.Fatalf("expected synced direct effective policy, got %q", snapDirect.Devices[0].EffectivePolicy)
	}
}
