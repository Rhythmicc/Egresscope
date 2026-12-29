package mihomoengine

import (
	"context"
	"strings"
	"testing"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"

	"github.com/metacubex/mihomo/hub"
	"github.com/metacubex/mihomo/hub/executor"
)

func TestTraceRouteDryRunDoesNotMutateSmartDecisions(t *testing.T) {
	subYAML := []byte(`proxies:
  - {name: "🇺🇸 US-01", type: ss, server: 198.51.100.10, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: "🇯🇵 JP-01", type: ss, server: 198.51.100.12, port: 443, cipher: aes-128-gcm, password: p2}
`)
	settings := config.DefaultSettings()
	settings.Mode = "rule"
	rulesCfg := config.RulesConfig{
		Initialized: true,
		CustomRules: []config.CustomRule{
			{ID: "cr-2", Content: "SRC-IP-CIDR,192.168.31.148/32,DIRECT,no-resolve", Placement: "before", Enabled: true},
			{ID: "cr-1", Content: "DOMAIN-SUFFIX,chatgpt.com,🇺🇸 美国", Placement: "before", Enabled: true},
			{ID: "cr-3", Content: "IP-CIDR,100.64.0.0/10,DIRECT,no-resolve", Placement: "before", Enabled: true},
		},
	}
	rendered, err := config.RenderMihomoConfigForProfiles(
		[]config.NamedProfileYAML{{Profile: config.Profile{ID: "p1", Name: "Test"}, RawYAML: subYAML}},
		settings,
		rulesCfg,
		"secret",
		config.TailscaleRenderOpts{},
	)
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles failed: %v", err)
	}
	// Strip GEOIP rules so the unit test stays offline-deterministic.
	var lines []string
	for _, line := range strings.Split(string(rendered), "\n") {
		if strings.Contains(line, "GEOIP,") {
			continue
		}
		lines = append(lines, line)
	}
	cfg, err := executor.ParseWithBytes([]byte(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatalf("ParseWithBytes failed: %v", err)
	}

	smartEng := smart.NewEngine(smart.EngineOptions{RandSeed: 7})
	defer smartEng.Close()
	WrapSmartGroups(cfg, smartEng)
	hub.ApplyConfig(cfg)

	eng := New(Options{SmartEngine: smartEng})
	defer func() { _ = eng.Stop() }()

	// 1. Domain rule trace unwraps through 🇺🇸 美国 -> 🇺🇸 美国智能 -> 🇺🇸 US-01.
	res, err := eng.TraceRoute(context.Background(), TraceRequest{Target: "https://chatgpt.com/c/123"}, "ts.example", nil)
	if err != nil {
		t.Fatalf("TraceRoute domain failed: %v", err)
	}
	if res.Policy != "🇺🇸 美国" || res.RuleType != "DomainSuffix" || res.FinalOutbound != "🇺🇸 US-01" {
		t.Fatalf("unexpected domain trace result: %+v", res)
	}
	if len(res.Chains) < 3 || res.Chains[0] != "🇺🇸 美国" || res.Chains[1] != "🇺🇸 美国智能" {
		t.Fatalf("expected unwrapped SmartGroup chain, got %+v", res.Chains)
	}
	if smartEng.Snapshot().TotalDecisions != 0 {
		t.Fatalf("dry-run TraceRoute must NOT increment Smart decision counter, got %d", smartEng.Snapshot().TotalDecisions)
	}

	// 2. SourceIP LAN device override trace.
	devRes, err := eng.TraceRoute(context.Background(), TraceRequest{Target: "https://chatgpt.com", SourceIP: "192.168.31.148"}, "ts.example", nil)
	if err != nil {
		t.Fatalf("TraceRoute src-ip failed: %v", err)
	}
	if devRes.Policy != "DIRECT" || devRes.FinalOutbound != "DIRECT" {
		t.Fatalf("expected SRC-IP-CIDR override to route DIRECT, got %+v", devRes)
	}

	// 3. IP literal trace.
	ipRes, err := eng.TraceRoute(context.Background(), TraceRequest{Target: "100.64.0.2"}, "ts.example", nil)
	if err != nil {
		t.Fatalf("TraceRoute IP failed: %v", err)
	}
	if ipRes.DNSMode != "ip-literal" || ipRes.ResolvedIP != "100.64.0.2" || ipRes.Policy != "DIRECT" {
		t.Fatalf("unexpected IP trace result: %+v", ipRes)
	}
}
