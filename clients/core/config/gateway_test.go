package config

import (
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRenderMihomoConfigGatewayMode(t *testing.T) {
	sampleYAML := []byte(`
proxies:
  - name: "US-1"
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: "test-password"
dns:
  listen: 127.0.0.1:1053
`)
	entries := []NamedProfileYAML{
		{
			Profile: Profile{ID: "p1", Name: "Sub1"},
			RawYAML: sampleYAML,
		},
	}

	// 1. GatewayMode enabled on desktop full TUN:
	//    - dns.listen = 0.0.0.0:53
	//    - "system" stripped from nameservers (prevents self-recursion & stale LAN DNS timeouts)
	//    - allow-lan = true, bind-address = "*"
	//    - tun.strict-route = false, tun.mtu = 1500, tun.endpoint-independent-nat = true
	gwSettings := DefaultSettings()
	gwSettings.ProxyEnabled = true
	gwSettings.TUNEnabled = true
	gwSettings.GatewayMode = true
	gwSettings.AllowLAN = false

	rendered, err := RenderMihomoConfigForProfiles(entries, gwSettings, DefaultRulesConfig(), "sec", TailscaleRenderOpts{})
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles(gateway=true) failed: %v", err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(rendered, &root); err != nil {
		t.Fatalf("unmarshal rendered YAML: %v", err)
	}
	if root["allow-lan"] != true {
		t.Fatalf("expected allow-lan=true in gateway mode, got %#v", root["allow-lan"])
	}
	if root["bind-address"] != "*" {
		t.Fatalf("expected bind-address=\"*\" in gateway mode, got %#v", root["bind-address"])
	}
	dnsMap, _ := root["dns"].(map[string]any)
	if dnsMap["listen"] != "0.0.0.0:53" {
		t.Fatalf("expected dns.listen=0.0.0.0:53 in gateway mode, got %#v", dnsMap["listen"])
	}
	for _, field := range []string{"default-nameserver", "proxy-server-nameserver", "direct-nameserver", "nameserver"} {
		list := toStringSlice(dnsMap[field])
		if slices.Contains(list, "system") {
			t.Fatalf("expected %s not to contain 'system' in gateway mode, got %v", field, list)
		}
	}
	tunMap, _ := root["tun"].(map[string]any)
	if tunMap["strict-route"] != false {
		t.Fatalf("expected tun.strict-route=false in gateway mode, got %#v", tunMap["strict-route"])
	}
	if tunMap["mtu"] != 1500 {
		t.Fatalf("expected tun.mtu=1500 in gateway mode, got %#v", tunMap["mtu"])
	}
	if tunMap["endpoint-independent-nat"] != true {
		t.Fatalf("expected tun.endpoint-independent-nat=true in gateway mode, got %#v", tunMap["endpoint-independent-nat"])
	}

	// 2. GatewayMode disabled: dns.listen must be stripped and strict-route restored to true.
	normalSettings := gwSettings
	normalSettings.GatewayMode = false
	renderedOff, err := RenderMihomoConfigForProfiles(entries, normalSettings, DefaultRulesConfig(), "sec", TailscaleRenderOpts{})
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles(gateway=false) failed: %v", err)
	}
	var rootOff map[string]any
	if err := yaml.Unmarshal(renderedOff, &rootOff); err != nil {
		t.Fatalf("unmarshal renderedOff YAML: %v", err)
	}
	dnsOff, _ := rootOff["dns"].(map[string]any)
	if _, exists := dnsOff["listen"]; exists {
		t.Fatalf("expected dns.listen to be absent when gatewayMode=false, got %#v", dnsOff["listen"])
	}
	tunOff, _ := rootOff["tun"].(map[string]any)
	if tunOff["strict-route"] != true {
		t.Fatalf("expected tun.strict-route=true when gatewayMode=false, got %#v", tunOff["strict-route"])
	}

	// 3. ProxyDisabled (Tailscale-only scoped TUN) must disable GatewayMode & dns.listen.
	tsOnly := gwSettings
	tsOnly.Tailscale.Enabled = true
	renderedScoped, err := RenderMihomoConfigForProfiles(nil, tsOnly, DefaultRulesConfig(), "sec", TailscaleRenderOpts{
		BridgePort:              19001,
		DNSPort:                 19002,
		AllowScopedTailscaleTUN: true,
		ProxyDisabled:           true,
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles(scoped) failed: %v", err)
	}
	var rootScoped map[string]any
	if err := yaml.Unmarshal(renderedScoped, &rootScoped); err != nil {
		t.Fatalf("unmarshal renderedScoped YAML: %v", err)
	}
	if rootScoped["allow-lan"] != false {
		t.Fatalf("expected allow-lan=false when proxy disabled, got %#v", rootScoped["allow-lan"])
	}
	dnsScoped, _ := rootScoped["dns"].(map[string]any)
	if _, exists := dnsScoped["listen"]; exists {
		t.Fatalf("expected dns.listen absent in scoped tailscale TUN, got %#v", dnsScoped["listen"])
	}
}

func TestGatewayDeviceNormalizationAndWorkModeSync(t *testing.T) {
	// 1. macOS arp single-digit octet normalization & multicast/broadcast rejection.
	if got := NormalizeMAC("2e:5:1c:a9:a:6f"); got != "2e:05:1c:a9:0a:6f" {
		t.Fatalf("expected zero-padded MAC, got %q", got)
	}
	if got := NormalizeMAC("ff:ff:ff:ff:ff:ff"); got != "" {
		t.Fatalf("expected broadcast MAC rejected, got %q", got)
	}
	if got := NormalizeMAC("01:00:5e:00:00:fb"); got != "" {
		t.Fatalf("expected multicast MAC rejected, got %q", got)
	}
	if v := LookupOUIVendor("d0:11:e5:e2:53:2e"); v != "Apple" {
		t.Fatalf("expected Apple vendor for d0:11:e5, got %q", v)
	}

	dev, err := ValidateGatewayDevice(GatewayDevice{
		IP:     "192.168.31.120",
		MAC:    "a4:5e:60:1:2:3",
		Name:   "客厅 Apple TV",
		Policy: "🇺🇸 美国",
	})
	if err != nil {
		t.Fatalf("ValidateGatewayDevice failed: %v", err)
	}
	if dev.ID != "mac:a4:5e:60:01:02:03" || dev.Vendor != "Apple" {
		t.Fatalf("unexpected normalized device: %+v", dev)
	}

	sampleYAML := []byte(`
proxies:
  - name: "US-1"
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: "test-password"
`)
	entries := []NamedProfileYAML{{Profile: Profile{ID: "p1", Name: "Sub1"}, RawYAML: sampleYAML}}
	devices := []GatewayDevice{
		dev,
		{ID: "ip:192.168.31.121", IP: "192.168.31.121", Policy: "🇯🇵 日本"}, // unavailable region -> fallback MainPolicy
		{ID: "ip:192.168.31.122", IP: "192.168.31.122", Policy: ""},         // follow default -> no SRC-IP-CIDR
	}

	// 2. In "rule" mode with Tailscale enabled:
	//    Order must be: Tailscale rules -> LAN private direct guards -> SRC-IP-CIDR device rules -> regular rules.
	ruleSettings := DefaultSettings()
	ruleSettings.ProxyEnabled = true
	ruleSettings.TUNEnabled = true
	ruleSettings.GatewayMode = true
	ruleSettings.Mode = "rule"
	ruleSettings.Tailscale.Enabled = true
	renderedRule, err := RenderMihomoConfigForProfiles(entries, ruleSettings, DefaultRulesConfig(), "sec", TailscaleRenderOpts{
		BridgePort:     19001,
		DNSPort:        19002,
		GatewayDevices: devices,
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles(rule): %v", err)
	}
	var rootRule map[string]any
	if err := yaml.Unmarshal(renderedRule, &rootRule); err != nil {
		t.Fatalf("unmarshal rule YAML: %v", err)
	}
	rules := toStringSlice(rootRule["rules"])
	idxTS := slices.Index(rules, "IP-CIDR,100.64.0.0/10,"+TailscalePolicy+",no-resolve")
	idxLAN := slices.Index(rules, "IP-CIDR,192.168.0.0/16,DIRECT,no-resolve")
	idxUS := slices.Index(rules, "SRC-IP-CIDR,192.168.31.120/32,🇺🇸 美国")
	idxFallback := slices.Index(rules, "SRC-IP-CIDR,192.168.31.121/32,"+MainPolicy)
	if idxTS < 0 || idxLAN < 0 || idxUS < 0 || idxFallback < 0 {
		t.Fatalf("missing expected rules: ts=%d lan=%d us=%d fallback=%d rules=%v", idxTS, idxLAN, idxUS, idxFallback, rules[:min(15, len(rules))])
	}
	if !(idxTS < idxLAN && idxLAN < idxUS && idxUS < idxFallback) {
		t.Fatalf("wrong rule precedence: ts=%d lan=%d us=%d fallback=%d", idxTS, idxLAN, idxUS, idxFallback)
	}
	for _, r := range rules {
		if r == "SRC-IP-CIDR,192.168.31.122/32," {
			t.Fatalf("empty policy device should not emit SRC-IP-CIDR rule")
		}
	}

	// 3. In "direct" or "global" mode, per-device routing overrides must NOT be injected (sync with App work mode).
	for _, mode := range []string{"direct", "global"} {
		s := ruleSettings
		s.Mode = mode
		raw, err := RenderMihomoConfigForProfiles(entries, s, DefaultRulesConfig(), "sec", TailscaleRenderOpts{
			BridgePort:     19001,
			DNSPort:        19002,
			GatewayDevices: devices,
		})
		if err != nil {
			t.Fatalf("RenderMihomoConfigForProfiles(%s): %v", mode, err)
		}
		var root map[string]any
		if err := yaml.Unmarshal(raw, &root); err != nil {
			t.Fatalf("unmarshal %s YAML: %v", mode, err)
		}
		for _, r := range toStringSlice(root["rules"]) {
			if len(r) >= 12 && r[:12] == "SRC-IP-CIDR," {
				t.Fatalf("expected no SRC-IP-CIDR device rule in %s mode, got %q", mode, r)
			}
		}
	}
}
