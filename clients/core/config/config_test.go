package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestStoreLifecycleAndRuntime(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	st := store.GetState()
	if st.Settings.Mode != "rule" || st.Settings.MixedPort != 7890 || st.Settings.TUNStack != "mixed" || !st.Settings.GeoAutoUpdate || st.Settings.GeoUpdateInterval != 24 {
		t.Fatalf("unexpected default settings: %+v", st.Settings)
	}
	if st.ControllerSecret == "" {
		t.Fatal("expected generated ControllerSecret")
	}

	if _, err := store.SaveProfileYAML("../escape", []byte("mixed-port: 7890\n")); err == nil {
		t.Fatal("expected error for path traversal profile id")
	}

	rawFile, err := store.SaveProfileYAML("prof-1", []byte("proxies: []\nrules:\n  - MATCH,DIRECT\n"))
	if err != nil {
		t.Fatalf("SaveProfileYAML failed: %v", err)
	}
	if rawFile != "prof-1.yaml" {
		t.Fatalf("unexpected rawFile: %q", rawFile)
	}

	_, err = store.Update(func(s *AppState) error {
		s.ActiveProfileID = "prof-1"
		s.Settings.Mode = "global"
		s.Settings.MixedPort = 17890
		return nil
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	reloaded, err := NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("reload store failed: %v", err)
	}
	got := reloaded.GetState()
	if got.ActiveProfileID != "prof-1" || got.Settings.Mode != "global" || got.Settings.MixedPort != 17890 {
		t.Fatalf("reloaded state mismatch: %+v", got)
	}

	info := RuntimeInfo{
		PID:        os.Getpid(),
		IPCAddr:    "127.0.0.1:19098",
		IPCToken:   "tok-123",
		Mode:       "user",
		Privileged: false,
	}
	if err := store.WriteRuntime(info); err != nil {
		t.Fatalf("WriteRuntime failed: %v", err)
	}
	rt, err := ReadRuntime(dir)
	if err != nil {
		t.Fatalf("ReadRuntime failed: %v", err)
	}
	if rt.IPCToken != "tok-123" || rt.IPCAddr != "127.0.0.1:19098" {
		t.Fatalf("runtime mismatch: %+v", rt)
	}

	store.RemoveRuntime()
	if _, err := os.Stat(filepath.Join(dir, "runtime.json")); !os.IsNotExist(err) {
		t.Fatalf("expected runtime.json removed, got err=%v", err)
	}
}

func TestRenderMihomoConfigFallbackAndTUN(t *testing.T) {
	fallbackYAML, err := RenderMihomoConfig(nil, DefaultSettings(), "secret-abc")
	if err != nil {
		t.Fatalf("fallback RenderMihomoConfig failed: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(fallbackYAML, &parsed); err != nil {
		t.Fatalf("parse rendered fallback failed: %v", err)
	}
	if parsed["mixed-port"] != 7890 || parsed["external-controller"] != "127.0.0.1:9090" {
		t.Fatalf("unexpected ports/controller in fallback: %+v", parsed)
	}
	tunMap, ok := parsed["tun"].(map[string]any)
	if !ok || tunMap["enable"] != false {
		t.Fatalf("expected tun.enable=false in fallback, got %+v", parsed["tun"])
	}

	profileInput := `
mixed-port: 9999
mode: direct
tun:
  enable: true
  stack: gvisor
dns:
  enable: false
  nameserver:
    - 9.9.9.11
proxies:
  - name: NodeA
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-128-gcm
    password: pass
proxy-groups:
  - name: UpstreamJunkGroup
    type: select
    proxies: [NodeA]
rules:
  - MATCH,UpstreamJunkGroup
`
	settings := Settings{
		Mode:           "rule",
		MixedPort:      17890,
		AllowLAN:       true,
		TUNEnabled:     true,
		TUNStack:       "system",
		LogLevel:       "debug",
		ControllerAddr: "127.0.0.1:19090",
	}
	rendered, err := RenderMihomoConfig([]byte(profileInput), settings, "secret-xyz")
	if err != nil {
		t.Fatalf("RenderMihomoConfig with profile failed: %v", err)
	}
	var out map[string]any
	if err := yaml.Unmarshal(rendered, &out); err != nil {
		t.Fatalf("parse rendered profile failed: %v", err)
	}
	if out["mixed-port"] != 17890 || out["mode"] != "rule" || out["allow-lan"] != true || out["log-level"] != "debug" {
		t.Fatalf("override fields mismatch: %+v", out)
	}
	if out["secret"] != "secret-xyz" || out["external-controller"] != "127.0.0.1:19090" {
		t.Fatalf("controller settings mismatch: %+v", out)
	}
	if out["geo-auto-update"] != false || out["geo-update-interval"] != 24 {
		t.Fatalf("expected geo-auto-update=false and geo-update-interval=24, got auto=%v interval=%v", out["geo-auto-update"], out["geo-update-interval"])
	}
	tunOut := out["tun"].(map[string]any)
	if tunOut["enable"] != true || tunOut["stack"] != "system" || tunOut["auto-route"] != true {
		t.Fatalf("expected enabled TUN block, got %+v", tunOut)
	}
	dnsOut := out["dns"].(map[string]any)
	if dnsOut["enable"] != true || dnsOut["enhanced-mode"] != "fake-ip" {
		t.Fatalf("expected DNS fake-ip enabled for TUN, got %+v", dnsOut)
	}
	if strings.Contains(string(rendered), "9.9.9.11") || strings.Contains(string(rendered), "UpstreamJunkGroup") {
		t.Fatalf("expected upstream dns/groups/rules discarded, got:\n%s", string(rendered))
	}

	// Verify TUN disabled overrides even when profile has tun.enable=true.
	settings.TUNEnabled = false
	renderedNoTUN, err := RenderMihomoConfig([]byte(profileInput), settings, "secret-xyz")
	if err != nil {
		t.Fatalf("RenderMihomoConfig TUN=false failed: %v", err)
	}
	var outNoTUN map[string]any
	if err := yaml.Unmarshal(renderedNoTUN, &outNoTUN); err != nil {
		t.Fatalf("parse rendered TUN=false failed: %v", err)
	}
	if outNoTUN["tun"].(map[string]any)["enable"] != false {
		t.Fatalf("expected tun.enable=false when disabled, got %+v", outNoTUN["tun"])
	}
}

func TestRenderMihomoConfigAppliesEgresscopeTemplateAndRegions(t *testing.T) {
	noUSSub := `
proxies:
  - name: "Tokyo-01"
    type: anytls
    server: 198.51.100.10
    port: 443
    password: p1
  - name: "🇸🇬 新加坡 02"
    type: ss
    server: 198.51.100.11
    port: 8388
    cipher: aes-128-gcm
    password: p2
  - name: "My-Custom-Exit"
    type: trojan
    server: 198.51.100.12
    port: 443
    password: p3
proxy-groups:
  - name: UpstreamJunkGroup
    type: select
    proxies: ["Tokyo-01"]
rules:
  - DOMAIN,example.com,UpstreamJunkGroup
  - MATCH,UpstreamJunkGroup
dns:
  nameserver:
    - 9.9.9.11
`
	rendered, err := RenderMihomoConfig([]byte(noUSSub), DefaultSettings(), "sec")
	if err != nil {
		t.Fatalf("RenderMihomoConfig failed: %v", err)
	}
	if strings.Contains(string(rendered), "UpstreamJunkGroup") || strings.Contains(string(rendered), "9.9.9.11") {
		t.Fatalf("unexpected upstream group or dns in rendered config")
	}

	var parsed struct {
		GeoAutoUpdate     bool                      `yaml:"geo-auto-update"`
		GeoUpdateInterval int                       `yaml:"geo-update-interval"`
		DNS               map[string]any            `yaml:"dns"`
		Proxies           []map[string]any          `yaml:"proxies"`
		ProxyGroups       []struct {
			Name    string   `yaml:"name"`
			Type    string   `yaml:"type"`
			Proxies []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
		RuleProviders map[string]map[string]any `yaml:"rule-providers"`
		Rules         []string                  `yaml:"rules"`
	}
	if err := yaml.Unmarshal(rendered, &parsed); err != nil {
		t.Fatalf("unmarshal rendered template failed: %v", err)
	}
	if !parsed.GeoAutoUpdate || parsed.GeoUpdateInterval != 24 {
		t.Fatalf("expected geo-auto-update=true and geo-update-interval=24, got auto=%v interval=%v", parsed.GeoAutoUpdate, parsed.GeoUpdateInterval)
	}
	if !strings.Contains(string(rendered), "system") || parsed.DNS["proxy-server-nameserver"] == nil {
		t.Fatalf("expected system DNS & proxy-server-nameserver in rendered dns: %+v", parsed.DNS)
	}

	if len(parsed.Proxies) != 3 {
		t.Fatalf("expected 3 extracted proxies, got %d", len(parsed.Proxies))
	}

	groupMap := make(map[string]struct {
		typ     string
		proxies []string
	})
	for _, g := range parsed.ProxyGroups {
		groupMap[g.Name] = struct {
			typ     string
			proxies []string
		}{typ: g.Type, proxies: g.Proxies}
	}

	for _, required := range append([]string{MainPolicy, ManualPolicy, DirectPolicy, RejectPolicy, CleanPolicy, FinalPolicy, "🇯🇵 日本", "🇯🇵 日本智能", "🇯🇵 日本最佳", "🇯🇵 日本均衡", "🇸🇬 新加坡", "🇸🇬 新加坡智能", "🇸🇬 新加坡最佳", "🇸🇬 新加坡均衡", "🌐 其他"}, ServicePolicies...) {
		if _, ok := groupMap[required]; !ok {
			t.Fatalf("missing required template group %q", required)
		}
	}
	if got := groupMap["🇯🇵 日本"].proxies; len(got) < 4 || got[0] != "🇯🇵 日本智能" || got[1] != "🇯🇵 日本最佳" || got[2] != "🇯🇵 日本均衡" {
		t.Fatalf("expected 🇯🇵 日本 to default to 智能 -> 最佳 -> 均衡, got %v", got)
	}
	for _, directSvc := range []string{"🌏 国内媒体", "📺 哔哩哔哩", "🍎 苹果服务", "Ⓜ️ 微软服务", "📢 谷歌FCM"} {
		if got := groupMap[directSvc].proxies; len(got) == 0 || got[0] != DirectPolicy {
			t.Fatalf("expected %s to default to %s first, got %v", directSvc, DirectPolicy, got)
		}
	}
	for _, proxySvc := range []string{"🌍 国外媒体", "💬 Ai平台", "🐙 GitHub", "🎵 TikTok", "🎬 Disney+", "🎞️ HBO", "🎓 学术资源", "🪙 加密货币", "🔍 谷歌服务", "📹 油管视频", "📲 电报信息"} {
		if got := groupMap[proxySvc].proxies; len(got) == 0 || got[0] != MainPolicy {
			t.Fatalf("expected %s to default to %s first, got %v", proxySvc, MainPolicy, got)
		}
	}
	if !slices.Contains(groupMap["🇯🇵 日本最佳"].proxies, "Tokyo-01") {
		t.Fatalf("expected Tokyo-01 in 🇯🇵 日本最佳, got %v", groupMap["🇯🇵 日本最佳"].proxies)
	}
	if !slices.Contains(groupMap["🇸🇬 新加坡最佳"].proxies, "🇸🇬 新加坡 02") {
		t.Fatalf("expected 🇸🇬 新加坡 02 in 🇸🇬 新加坡最佳, got %v", groupMap["🇸🇬 新加坡 02"].proxies)
	}
	if !slices.Contains(groupMap["🌐 其他最佳"].proxies, "My-Custom-Exit") {
		t.Fatalf("expected My-Custom-Exit in 🌐 其他最佳, got %v", groupMap["🌐 其他最佳"].proxies)
	}
	if len(parsed.RuleProviders) != 30 {
		t.Fatalf("expected 30 MetaCubeX MRS rule-providers from default_rule_sets.json v3, got %d", len(parsed.RuleProviders))
	}
	for id, provider := range parsed.RuleProviders {
		if provider["format"] != "mrs" {
			t.Fatalf("expected provider %s format=mrs, got %v", id, provider["format"])
		}
		pathStr, _ := provider["path"].(string)
		if !strings.HasSuffix(pathStr, ".mrs") {
			t.Fatalf("expected MRS provider %s path to end with .mrs, got %q", id, pathStr)
		}
	}
	firstRuleSetIdx := -1
	for i, r := range parsed.Rules {
		if strings.HasPrefix(r, "RULE-SET,") {
			firstRuleSetIdx = i
			break
		}
	}
	if firstRuleSetIdx != 10 {
		t.Fatalf("expected 10 slim built-in direct fast-path rules before RULE-SET entries, firstRuleSetIdx=%d", firstRuleSetIdx)
	}
	for _, fastRule := range []string{
		"IP-CIDR,192.168.0.0/16," + DirectPolicy + ",no-resolve",
		"DOMAIN-SUFFIX,douyin.com," + DirectPolicy,
		"DOMAIN-SUFFIX,douyinvod.com," + DirectPolicy,
		"DOMAIN-SUFFIX,snssdk.com," + DirectPolicy,
		"DOMAIN-SUFFIX,toutiaopage.com," + DirectPolicy,
	} {
		idx := slices.Index(parsed.Rules, fastRule)
		if idx < 0 || idx >= firstRuleSetIdx {
			t.Fatalf("expected fast-path rule %q before RULE-SET (%d), got idx=%d", fastRule, firstRuleSetIdx, idx)
		}
	}
	n := len(parsed.Rules)
	if n < 2 || parsed.Rules[n-2] != "GEOIP,CN,🎯 全球直连" || parsed.Rules[n-1] != "MATCH,🐟 漏网之鱼" {
		t.Fatalf("unexpected tail rules: %v", parsed.Rules[max(0, n-3):])
	}

	// Verify v3 default catalog contains NO hardcoded US/JP regional routing rules.
	for _, r := range parsed.Rules {
		if strings.HasSuffix(r, ",🇺🇸 美国") || strings.HasSuffix(r, ",🇯🇵 日本") {
			t.Fatalf("default v3 rule catalog should not hardcode regional policy in rule %q", r)
		}
	}

	// Verify key semantic bindings, no-resolve on early IP-CIDR sets, and hot-path precedence.
	pid := func(id string) string { return RuleProviderID(RuleSet{ID: id}) }
	for _, want := range []string{
		"RULE-SET," + pid("v2-private-ip") + "," + DirectPolicy + ",no-resolve",
		"RULE-SET," + pid("v2-telegram-ip") + ",📲 电报信息,no-resolve",
		"RULE-SET," + pid("v2-ai") + ",💬 Ai平台",
		"RULE-SET," + pid("v2-github") + ",🐙 GitHub",
		"RULE-SET," + pid("v2-tiktok") + ",🎵 TikTok",
		"RULE-SET," + pid("v2-scholar") + ",🎓 学术资源",
		"RULE-SET," + pid("v2-cn-ip") + "," + DirectPolicy,
	} {
		if !slices.Contains(parsed.Rules, want) {
			t.Fatalf("expected rule %q in compiled v3 rules", want)
		}
	}
	if slices.Contains(parsed.Rules, "RULE-SET,"+pid("v2-cn-ip")+","+DirectPolicy+",no-resolve") {
		t.Fatalf("v2-cn-ip must NOT use no-resolve so unmatched domains resolve and match CN IPs")
	}
	idxAI := slices.Index(parsed.Rules, "RULE-SET,"+pid("v2-ai")+",💬 Ai平台")
	idxBili := slices.Index(parsed.Rules, "RULE-SET,"+pid("v2-bilibili")+",📺 哔哩哔哩")
	idxTikTok := slices.Index(parsed.Rules, "RULE-SET,"+pid("v2-tiktok")+",🎵 TikTok")
	idxCN := slices.Index(parsed.Rules, "RULE-SET,"+pid("v2-cn")+","+DirectPolicy)
	idxNetflix := slices.Index(parsed.Rules, "RULE-SET,"+pid("v2-netflix")+",🎥 奈飞视频")
	idxGFW := slices.Index(parsed.Rules, "RULE-SET,"+pid("v2-gfw")+","+MainPolicy)
	idxNonCN := slices.Index(parsed.Rules, "RULE-SET,"+pid("v2-non-cn")+","+MainPolicy)
	if !(idxAI >= 0 && idxAI < idxCN && idxBili < idxCN && idxTikTok < idxCN && idxCN < idxNetflix && idxNetflix < idxGFW && idxGFW < idxNonCN) {
		t.Fatalf("unexpected hot-path rule order (ai=%d bili=%d tiktok=%d cn=%d netflix=%d gfw=%d non-cn=%d)",
			idxAI, idxBili, idxTikTok, idxCN, idxNetflix, idxGFW, idxNonCN)
	}

	// Verify a user-defined regional rule falls back to MainPolicy when absent, and routes to 🇺🇸 美国 when present.
	usRuleCfg := RulesConfig{
		Initialized: true,
		CustomRules: []CustomRule{
			{ID: "u1", Enabled: true, Content: "DOMAIN-SUFFIX,us-only.example.com,🇺🇸 美国", Placement: "before"},
		},
		RuleSets: DefaultRuleSets(),
	}
	renderedNoUS, err := RenderMihomoConfigWithState([]byte(noUSSub), nil, DefaultSettings(), usRuleCfg, "sec", TailscaleRenderOpts{})
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithState (no US) failed: %v", err)
	}
	var parsedNoUS struct {
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(renderedNoUS, &parsedNoUS); err != nil {
		t.Fatalf("unmarshal renderedNoUS failed: %v", err)
	}
	if !slices.Contains(parsedNoUS.Rules, "DOMAIN-SUFFIX,us-only.example.com,"+MainPolicy) {
		t.Fatalf("expected regional custom rule to fall back to %s when no US node exists", MainPolicy)
	}

	withUSSub := noUSSub[:strings.Index(noUSSub, "proxy-groups:")] + "  - name: \"🇺🇸 LAX-01\"\n    type: vless\n    server: 198.51.100.13\n    port: 443\n    uuid: 00000000-0000-0000-0000-000000000001\n"
	renderedUS, err := RenderMihomoConfigWithState([]byte(withUSSub), nil, DefaultSettings(), usRuleCfg, "sec", TailscaleRenderOpts{})
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithState with US node failed: %v", err)
	}
	var parsedUS struct {
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(renderedUS, &parsedUS); err != nil {
		t.Fatalf("unmarshal renderedUS failed: %v", err)
	}
	if !slices.Contains(parsedUS.Rules, "DOMAIN-SUFFIX,us-only.example.com,🇺🇸 美国") {
		t.Fatalf("expected US custom rule policy when US node is present, got rules: %v", parsedUS.Rules)
	}

	// Verify unambiguous short region codes & false-positive word boundary protection.
	if got := ClassifyNodeRegion("SG-SS"); got != "新加坡" {
		t.Fatalf("expected SG-SS -> 新加坡, got %q", got)
	}
	if got := ClassifyNodeRegion("HK-VLESS"); got != "香港" {
		t.Fatalf("expected HK-VLESS -> 香港, got %q", got)
	}
	if got := ClassifyNodeRegion("US-West-03"); got != "美国" {
		t.Fatalf("expected US-West-03 -> 美国, got %q", got)
	}
	if got := ClassifyNodeRegion("research-node"); got != "" {
		t.Fatalf("expected research-node -> empty (其他), got %q", got)
	}
}

func TestLegacyStateMigrationAndPlaceholderNodeFiltering(t *testing.T) {
	dir := t.TempDir()
	legacyJSON := `{
  "activeProfileId": "",
  "profiles": [],
  "settings": {
    "mode": "rule",
    "mixedPort": 7890,
    "allowLan": false,
    "systemProxy": false,
    "tunEnabled": false,
    "tunStack": "mixed",
    "logLevel": "info",
    "controllerAddr": "127.0.0.1:9090"
  },
  "controllerSecret": "legacy-sec"
}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore on legacy state.json failed: %v", err)
	}
	st := store.GetState()
	if !st.Settings.GeoAutoUpdate || st.Settings.GeoUpdateInterval != 24 {
		t.Fatalf("expected legacy state.json to inherit GeoAutoUpdate=true and GeoUpdateInterval=24, got %+v", st.Settings)
	}

	if _, err := store.Update(func(s *AppState) error {
		s.Settings.GeoAutoUpdate = false
		s.Settings.GeoUpdateInterval = 72
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(dir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.GetState().Settings.GeoAutoUpdate || reloaded.GetState().Settings.GeoUpdateInterval != 72 {
		t.Fatalf("expected explicit GeoAutoUpdate=false & GeoUpdateInterval=72 preserved, got %+v", reloaded.GetState().Settings)
	}

	subYAML := `proxies:
  - {name: "83.70 G | 500.00 G", server: 212.87.192.24, port: 7801, type: anytls, password: p1}
  - {name: "当前流量：1.48G / 300.00G", server: 77.67.126.12, port: 20300, type: anytls, password: p2}
  - {name: "Traffic Reset：0 Days Left", server: 212.87.192.24, port: 7801, type: anytls, password: p1}
  - {name: "Expire Date：2027/03/24", server: 212.87.192.24, port: 7801, type: anytls, password: p1}
  - {name: "到期时间：2027-02-22", server: 77.67.126.12, port: 20300, type: anytls, password: p2}
  - {name: "🇭🇰 Hong Kong 20 [Premium]", server: 9.9.9.9, port: 1, type: anytls, password: p1}
  - {name: "🇭🇰 Hong Kong 01", server: 212.87.192.24, port: 7801, type: anytls, password: p1}
  - {name: "🇯🇵 Tokyo-01", server: 198.51.100.10, port: 443, type: anytls, password: p1}
`
	nodes, err := ExtractProxyNodes([]byte(subYAML))
	if err != nil {
		t.Fatalf("ExtractProxyNodes failed: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("expected 2 real nodes after filtering placeholders, got %d: %+v", len(nodes), nodes)
	}

	// If every entry looks like an info node, keep unfiltered entries instead of returning empty.
	allDummy := `proxies:
  - {name: "🇭🇰 Dummy Node", server: 9.9.9.9, port: 1, type: anytls, password: p1}
`
	fallbackNodes, err := ExtractProxyNodes([]byte(allDummy))
	if err != nil {
		t.Fatalf("ExtractProxyNodes all-dummy fallback failed: %v", err)
	}
	if len(fallbackNodes) != 1 {
		t.Fatalf("expected 1 fallback node when all nodes filtered, got %d", len(fallbackNodes))
	}
}

func TestRenderTailscaleConfigAndMihomoValidation(t *testing.T) {
	subYAML := `proxies:
  - {name: "🇯🇵 Tokyo-01", type: anytls, server: 198.51.100.10, port: 443, password: p1}
  - {name: "🇺🇸 US-01", type: vless, server: 198.51.100.11, port: 443, uuid: 00000000-0000-0000-0000-000000000001}
  - {name: "Tailscale", type: ss, server: 198.51.100.12, port: 8388, cipher: aes-128-gcm, password: p2}
`
	settings := DefaultSettings()
	settings.Tailscale = TailscaleConfig{
		Enabled:         true,
		Hostname:        "my-mac",
		AuthKey:         "tskey-auth-secret-123",
		AcceptRoutes:    true,
		AcceptDNS:       true,
		DefaultUpstream: MainPolicy,
		ExtraRoutes:     []string{"10.20.0.0/16", "corp.internal"},
	}

	// Verify RedactSettings removes authKey while preserving authKeyConfigured.
	redacted := RedactSettings(settings)
	if redacted.Tailscale.AuthKey != "" || !redacted.Tailscale.AuthKeyConfigured {
		t.Fatalf("expected authKey redacted with authKeyConfigured=true, got %+v", redacted.Tailscale)
	}
	if settings.Tailscale.AuthKey != "tskey-auth-secret-123" {
		t.Fatalf("expected original settings authKey untouched")
	}

	// Global upstream targeting a regional group.
	regionalSettings := settings
	regionalSettings.Tailscale.DefaultUpstream = "🇺🇸 美国"
	rendered, err := RenderMihomoConfigWithProfile([]byte(subYAML), nil, regionalSettings, "sec")
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithProfile failed: %v", err)
	}

	var parsed struct {
		DNS         map[string]any   `yaml:"dns"`
		Proxies     []map[string]any `yaml:"proxies"`
		ProxyGroups []struct {
			Name    string   `yaml:"name"`
			Type    string   `yaml:"type"`
			Proxies []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(rendered, &parsed); err != nil {
		t.Fatalf("unmarshal rendered tailscale config failed: %v", err)
	}

	var tsProxy map[string]any
	tsCount := 0
	for _, p := range parsed.Proxies {
		if p["name"] == TailscaleProxyName {
			tsProxy = p
			tsCount++
		}
	}
	if tsCount != 1 || tsProxy == nil {
		t.Fatalf("expected exactly 1 Tailscale proxy (colliding node renamed), got count=%d", tsCount)
	}
	if tsProxy["type"] != "tailscale" || tsProxy["state-dir"] != "tailscale" {
		t.Fatalf("unexpected tailscale proxy fields: %+v", tsProxy)
	}
	if tsProxy["dialer-proxy"] != "🇺🇸 美国" {
		t.Fatalf("expected dialer-proxy=🇺🇸 美国, got %v", tsProxy["dialer-proxy"])
	}

	// Check 🌐 Tailscale group exists and Tailscale is NOT inside MainPolicy or ManualPolicy.
	foundTSGroup := false
	for _, g := range parsed.ProxyGroups {
		if g.Name == TailscalePolicy {
			foundTSGroup = true
			if !slices.Contains(g.Proxies, TailscaleProxyName) {
				t.Fatalf("expected Tailscale proxy inside %s group: %v", TailscalePolicy, g.Proxies)
			}
		}
		if g.Name == MainPolicy || g.Name == ManualPolicy {
			if slices.Contains(g.Proxies, TailscaleProxyName) {
				t.Fatalf("Tailscale proxy must not be inside %s (cycle risk): %v", g.Name, g.Proxies)
			}
		}
	}
	if !foundTSGroup {
		t.Fatalf("missing %s group", TailscalePolicy)
	}

	// Rules must be prepended at top.
	if len(parsed.Rules) < 5 ||
		parsed.Rules[0] != "DOMAIN-SUFFIX,ts.net,"+TailscalePolicy ||
		parsed.Rules[1] != "IP-CIDR,100.64.0.0/10,"+TailscalePolicy+",no-resolve" ||
		parsed.Rules[2] != "IP-CIDR6,fd7a:115c:a1e0::/48,"+TailscalePolicy+",no-resolve" ||
		parsed.Rules[3] != "IP-CIDR,10.20.0.0/16,"+TailscalePolicy+",no-resolve" ||
		parsed.Rules[4] != "DOMAIN-SUFFIX,corp.internal,"+TailscalePolicy {
		t.Fatalf("unexpected leading tailscale rules: %v", parsed.Rules[:min(6, len(parsed.Rules))])
	}

	// MagicDNS nameserver-policy wired when DNS enabled.
	nsp, _ := parsed.DNS["nameserver-policy"].(map[string]any)
	if nsp["+.ts.net"] != "100.100.100.100" {
		t.Fatalf("expected +.ts.net -> 100.100.100.100 in nameserver-policy, got %+v", parsed.DNS)
	}

	// DIRECT upstream omits dialer-proxy.
	directSettings := settings
	directSettings.Tailscale.DefaultUpstream = "DIRECT"
	directRendered, err := RenderMihomoConfigWithProfile([]byte(subYAML), nil, directSettings, "sec")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(directRendered), "dialer-proxy:") {
		t.Fatalf("expected dialer-proxy omitted when DIRECT")
	}

	// Unknown upstream safely falls back to MainPolicy.
	fallbackSettings := settings
	fallbackSettings.Tailscale.DefaultUpstream = "NonExistentNode"
	fallbackRendered, err := RenderMihomoConfigWithProfile([]byte(subYAML), nil, fallbackSettings, "sec")
	if err != nil {
		t.Fatal(err)
	}
	var parsedFallback struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(fallbackRendered, &parsedFallback); err != nil {
		t.Fatal(err)
	}
	var gotFallbackDialer any
	for _, p := range parsedFallback.Proxies {
		if p["name"] == TailscaleProxyName {
			gotFallbackDialer = p["dialer-proxy"]
		}
	}
	if gotFallbackDialer != MainPolicy {
		t.Fatalf("expected unknown upstream to fall back to %s, got %v", MainPolicy, gotFallbackDialer)
	}

	// Zero-profile Tailscale-only config still renders cleanly without dialer-proxy.
	zeroRendered, err := RenderMihomoConfigWithProfile(nil, nil, settings, "sec")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(zeroRendered), "type: tailscale") || strings.Contains(string(zeroRendered), "dialer-proxy:") {
		t.Fatalf("unexpected zero-profile tailscale config:\n%s", string(zeroRendered))
	}

	// Bridge mode (in-process tsnet SOCKS5 bridge + upstream listener + MagicDNS forwarder + peer routes).
	bridgeOpts := TailscaleRenderOpts{
		BridgePort:   19196,
		DNSPort:      19153,
		UpstreamPort: 19197,
		PeerRoutes:   []string{"192.168.50.0/24", "10.20.0.0/16", "fd00:1234::/48"},
	}
	bridgeRendered, err := RenderMihomoConfigWithOptions([]byte(subYAML), nil, regionalSettings, "sec", bridgeOpts)
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithOptions bridge mode failed: %v", err)
	}
	var parsedBridge struct {
		DNS       map[string]any   `yaml:"dns"`
		Listeners []map[string]any `yaml:"listeners"`
		Proxies   []map[string]any `yaml:"proxies"`
		Rules     []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal(bridgeRendered, &parsedBridge); err != nil {
		t.Fatalf("unmarshal bridge config failed: %v", err)
	}
	var bridgeProxy map[string]any
	for _, p := range parsedBridge.Proxies {
		if p["name"] == TailscaleProxyName {
			bridgeProxy = p
		}
	}
	if bridgeProxy == nil || bridgeProxy["type"] != "socks5" || bridgeProxy["server"] != "127.0.0.1" || bridgeProxy["port"] != 19196 || bridgeProxy["udp"] != true {
		t.Fatalf("unexpected bridge Tailscale proxy: %+v", bridgeProxy)
	}
	if len(parsedBridge.Listeners) != 1 ||
		parsedBridge.Listeners[0]["name"] != "egresscope-ts-upstream" ||
		parsedBridge.Listeners[0]["type"] != "socks" ||
		parsedBridge.Listeners[0]["listen"] != "127.0.0.1" ||
		parsedBridge.Listeners[0]["port"] != 19197 ||
		parsedBridge.Listeners[0]["proxy"] != "🇺🇸 美国" {
		t.Fatalf("unexpected bridge listeners: %+v", parsedBridge.Listeners)
	}
	// Verify 10.20.0.0/16 (present in both PeerRoutes and ExtraRoutes) is deduplicated.
	if len(parsedBridge.Rules) < 7 ||
		parsedBridge.Rules[3] != "IP-CIDR,192.168.50.0/24,"+TailscalePolicy+",no-resolve" ||
		parsedBridge.Rules[4] != "IP-CIDR,10.20.0.0/16,"+TailscalePolicy+",no-resolve" ||
		parsedBridge.Rules[5] != "IP-CIDR6,fd00:1234::/48,"+TailscalePolicy+",no-resolve" ||
		parsedBridge.Rules[6] != "DOMAIN-SUFFIX,corp.internal,"+TailscalePolicy {
		t.Fatalf("unexpected deduplicated bridge rules: %v", parsedBridge.Rules[:min(8, len(parsedBridge.Rules))])
	}
	bridgeNSP, _ := parsedBridge.DNS["nameserver-policy"].(map[string]any)
	if bridgeNSP["+.ts.net"] != "127.0.0.1:19153" {
		t.Fatalf("expected +.ts.net -> 127.0.0.1:19153, got %+v", bridgeNSP)
	}

	// Real mihomo -t validation if bundled binary exists.
	mihomoBin, err := filepath.Abs(filepath.Join("..", "..", "..", "build", "core", "mihomo"))
	if err == nil {
		if info, statErr := os.Stat(mihomoBin); statErr == nil && !info.IsDir() {
			for name, payload := range map[string][]byte{"legacy": rendered, "bridge": bridgeRendered} {
				tmpDir := t.TempDir()
				cfgFile := filepath.Join(tmpDir, "config.yaml")
				if writeErr := os.WriteFile(cfgFile, payload, 0o600); writeErr != nil {
					t.Fatal(writeErr)
				}
				out, runErr := exec.Command(mihomoBin, "-t", "-d", tmpDir, "-f", cfgFile).CombinedOutput()
				if runErr != nil {
					t.Fatalf("mihomo -t (%s) failed: %v\noutput:\n%s", name, runErr, string(out))
				}
			}
		}
	}
}

func TestRenderTailscaleCustomMagicDNSAndControlURL(t *testing.T) {
	settings := DefaultSettings()
	settings.TUNEnabled = true
	settings.Tailscale = TailscaleConfig{
		Enabled:      true,
		Hostname:     "client-box",
		ControlURL:   "https://headscale.example.com",
		AcceptRoutes: true,
		AcceptDNS:    true,
	}

	rendered, err := RenderMihomoConfigWithOptions(
		nil,
		nil,
		settings,
		"sec",
		TailscaleRenderOpts{
			BridgePort:     18080,
			DNSPort:        18053,
			MagicDNSSuffix: "corp.example.internal.",
		},
	)
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithOptions failed: %v", err)
	}

	var parsed struct {
		DNS struct {
			Enable           bool              `yaml:"enable"`
			NameserverPolicy map[string]string `yaml:"nameserver-policy"`
			FakeIPFilter     []string          `yaml:"fake-ip-filter"`
		} `yaml:"dns"`
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(rendered, &parsed); err != nil {
		t.Fatalf("unmarshal rendered config failed: %v", err)
	}

	wantRule := "DOMAIN-SUFFIX,corp.example.internal," + TailscalePolicy
	if !slices.Contains(parsed.Rules, wantRule) {
		t.Fatalf("expected rule %q in %v", wantRule, parsed.Rules)
	}
	if got := parsed.DNS.NameserverPolicy["+.corp.example.internal"]; got != "127.0.0.1:18053" {
		t.Fatalf("unexpected nameserver-policy for custom MagicDNS: got %q want %q", got, "127.0.0.1:18053")
	}
	if got := parsed.DNS.NameserverPolicy["+.ts.net"]; got != "127.0.0.1:18053" {
		t.Fatalf("unexpected nameserver-policy for ts.net: got %q want %q", got, "127.0.0.1:18053")
	}
	for _, want := range []string{"*.ts.net", "*.corp.example.internal", "headscale.example.com"} {
		if !slices.Contains(parsed.DNS.FakeIPFilter, want) {
			t.Fatalf("expected %q in fake-ip-filter %v", want, parsed.DNS.FakeIPFilter)
		}
	}
}

func TestCustomRulesAndRuleSetsCompilationOrder(t *testing.T) {
	profileYAML := []byte(`
proxies:
  - name: "US-West-01"
    type: ss
    server: 198.51.100.10
    port: 443
    cipher: aes-256-gcm
    password: secret
`)
	settings := DefaultSettings()
	settings.Tailscale.Enabled = true

	rulesCfg := RulesConfig{
		Initialized: true,
		CustomRules: []CustomRule{
			{ID: "c1", Enabled: true, Content: "DOMAIN-SUFFIX,before.example.com,DIRECT", Placement: "before", Note: "direct override"},
			{ID: "c2", Enabled: false, Content: "DOMAIN-SUFFIX,disabled.example.com,REJECT", Placement: "before"},
			{ID: "c3", Enabled: true, Content: "PROCESS-NAME,BackupTool,DIRECT", Placement: "after"},
		},
		RuleSets: []RuleSet{
			{ID: "rs-enabled", Name: "Custom List", URL: "https://rules.example.com/list.txt", Policy: MainPolicy, Enabled: true, Interval: 3600, Behavior: "classical", Format: "text"},
			{ID: "rs-disabled", Name: "Disabled List", URL: "https://rules.example.com/off.txt", Policy: RejectPolicy, Enabled: false, Interval: 3600, Behavior: "classical", Format: "text"},
		},
	}

	rendered, err := RenderMihomoConfigWithState(profileYAML, nil, settings, rulesCfg, "sec", TailscaleRenderOpts{
		BridgePort:     18080,
		DNSPort:        18053,
		MagicDNSSuffix: "corp.example.internal",
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithState failed: %v", err)
	}

	var parsed struct {
		RuleProviders map[string]map[string]any `yaml:"rule-providers"`
		Rules         []string                  `yaml:"rules"`
	}
	if err := yaml.Unmarshal(rendered, &parsed); err != nil {
		t.Fatalf("unmarshal rendered config failed: %v", err)
	}

	enabledProvider := RuleProviderID(rulesCfg.RuleSets[0])
	disabledProvider := RuleProviderID(rulesCfg.RuleSets[1])
	if _, ok := parsed.RuleProviders[enabledProvider]; !ok {
		t.Fatalf("expected enabled provider %s in rule-providers", enabledProvider)
	}
	if _, ok := parsed.RuleProviders[disabledProvider]; ok {
		t.Fatalf("did not expect disabled provider %s in rule-providers", disabledProvider)
	}

	idxTS := slices.Index(parsed.Rules, "DOMAIN-SUFFIX,corp.example.internal,"+TailscalePolicy)
	idxBefore := slices.Index(parsed.Rules, "DOMAIN-SUFFIX,before.example.com,DIRECT")
	idxFastDirect := slices.Index(parsed.Rules, "DOMAIN-SUFFIX,douyin.com,"+DirectPolicy)
	idxSet := slices.Index(parsed.Rules, "RULE-SET,"+enabledProvider+","+MainPolicy)
	idxAfter := slices.Index(parsed.Rules, "PROCESS-NAME,BackupTool,DIRECT")
	idxGeo := slices.Index(parsed.Rules, "GEOIP,CN,"+DirectPolicy)
	idxMatch := slices.Index(parsed.Rules, "MATCH,"+FinalPolicy)

	if idxTS < 0 || idxBefore < 0 || idxFastDirect < 0 || idxSet < 0 || idxAfter < 0 || idxGeo < 0 || idxMatch < 0 {
		t.Fatalf("missing expected rules in compiled output: %v", parsed.Rules)
	}
	if !(idxTS < idxBefore && idxBefore < idxFastDirect && idxFastDirect < idxSet && idxSet < idxAfter && idxAfter < idxGeo && idxGeo < idxMatch) {
		t.Fatalf("unexpected rule compilation order (ts=%d before=%d fast=%d set=%d after=%d geo=%d match=%d): %v",
			idxTS, idxBefore, idxFastDirect, idxSet, idxAfter, idxGeo, idxMatch, parsed.Rules)
	}
	if slices.Contains(parsed.Rules, "DOMAIN-SUFFIX,disabled.example.com,REJECT") {
		t.Fatalf("disabled custom rule must not appear in rendered rules")
	}

	if mihomoBin := filepath.Join("..", "..", "build", "core", "mihomo"); fileExistsForTest(mihomoBin) {
		tmpDir := t.TempDir()
		cfgFile := filepath.Join(tmpDir, "config.yaml")
		if err := os.WriteFile(cfgFile, rendered, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, runErr := exec.Command(mihomoBin, "-t", "-d", tmpDir, "-f", cfgFile).CombinedOutput(); runErr != nil {
			t.Fatalf("mihomo -t failed: %v\noutput:\n%s", runErr, string(out))
		}
	}
}

func TestRulesValidationAndMigration(t *testing.T) {
	if _, err := ValidateCustomRule(CustomRule{Content: "MATCH,DIRECT"}); err == nil {
		t.Fatalf("expected MATCH to be rejected in custom rules")
	}
	if _, err := ValidateCustomRule(CustomRule{Content: "RULE-SET,foo,DIRECT"}); err == nil {
		t.Fatalf("expected RULE-SET to be rejected in custom rules")
	}
	if _, err := ValidateCustomRule(CustomRule{Content: "IP-CIDR,not-an-ip,DIRECT"}); err == nil {
		t.Fatalf("expected invalid IP-CIDR to fail validation")
	}
	normIP, err := ValidateCustomRule(CustomRule{Content: "ip-cidr,192.0.2.10,DIRECT,no-resolve"})
	if err != nil || normIP.Content != "IP-CIDR,192.0.2.10/32,DIRECT,no-resolve" {
		t.Fatalf("unexpected normalized IP rule: %+v err=%v", normIP, err)
	}
	if _, err := ValidateRuleSet(RuleSet{
		Name: "Bad MRS", URL: "https://rules.example.com/a.mrs", Policy: "DIRECT",
		Enabled: true, Interval: 3600, Behavior: "classical", Format: "mrs",
	}); err == nil {
		t.Fatalf("expected classical+mrs rule-set to be rejected")
	}

	// Legacy state.json without "rules" should auto-seed default rule-sets.
	dir := t.TempDir()
	legacy := `{"activeProfileId":"","profiles":[],"settings":{"mode":"rule","mixedPort":7890,"tunStack":"mixed","logLevel":"info","controllerAddr":"127.0.0.1:9090"},"controllerSecret":"abc123"}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	st := store.GetState()
	if !st.Rules.Initialized || len(st.Rules.RuleSets) == 0 {
		t.Fatalf("expected legacy migration to initialize default rule-sets, got %+v", st.Rules)
	}

	// Intentionally emptying RuleSets with Initialized=true must stay empty across reload.
	if _, err := store.Update(func(s *AppState) error {
		s.Rules.RuleSets = []RuleSet{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(dir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.GetState().Rules.Initialized || len(reloaded.GetState().Rules.RuleSets) != 0 {
		t.Fatalf("expected intentionally empty RuleSets to stay empty on reload, got %d", len(reloaded.GetState().Rules.RuleSets))
	}

	// Unmodified legacy v1 state.json (all legacy-* IDs, catalogVersion=0) auto-migrates to v3 catalog.
	dirV1 := t.TempDir()
	v1State := `{"activeProfileId":"","profiles":[],"settings":{"mode":"rule","mixedPort":7890,"tunStack":"mixed","logLevel":"info","controllerAddr":"127.0.0.1:9090"},"rules":{"initialized":true,"customRules":[],"ruleSets":[{"id":"legacy-us","name":"美国域名","url":"https://example.com/us.list","policy":"🇺🇸 美国","enabled":true,"interval":86400,"behavior":"classical","format":"text"}]},"controllerSecret":"abc123"}`
	if err := os.WriteFile(filepath.Join(dirV1, "state.json"), []byte(v1State), 0o600); err != nil {
		t.Fatal(err)
	}
	storeV1, err := NewStore(dirV1, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	stV1 := storeV1.GetState()
	if stV1.Rules.CatalogVersion != CurrentRuleCatalogVersion || len(stV1.Rules.RuleSets) != 30 || stV1.Rules.RuleSets[0].ID != "v2-private-ip" {
		t.Fatalf("expected unmodified legacy v1 state to auto-migrate to v3 catalog (30 sets), got ver=%d len=%d", stV1.Rules.CatalogVersion, len(stV1.Rules.RuleSets))
	}

	// Unmodified v2 state.json (all v2-* IDs, catalogVersion=2) auto-migrates to v3 catalog.
	dirV2 := t.TempDir()
	v2State := `{"activeProfileId":"","profiles":[],"settings":{"mode":"rule","mixedPort":7890,"tunStack":"mixed","logLevel":"info","controllerAddr":"127.0.0.1:9090"},"rules":{"initialized":true,"catalogVersion":2,"customRules":[],"ruleSets":[{"id":"v2-private-domain","name":"局域网域名","url":"https://example.com/private.mrs","policy":"🎯 全球直连","enabled":true,"interval":86400,"behavior":"domain","format":"mrs"}]},"controllerSecret":"abc123"}`
	if err := os.WriteFile(filepath.Join(dirV2, "state.json"), []byte(v2State), 0o600); err != nil {
		t.Fatal(err)
	}
	storeV2, err := NewStore(dirV2, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	stV2 := storeV2.GetState()
	if stV2.Rules.CatalogVersion != CurrentRuleCatalogVersion || len(stV2.Rules.RuleSets) != 30 || stV2.Rules.RuleSets[0].ID != "v2-private-ip" {
		t.Fatalf("expected unmodified v2 state to auto-migrate to v3 catalog (30 sets), got ver=%d len=%d", stV2.Rules.CatalogVersion, len(stV2.Rules.RuleSets))
	}

	// User-customized state.json (contains non-managed rule-set ID) must NOT be overwritten during v3 migration.
	dirCustom := t.TempDir()
	customState := `{"activeProfileId":"","profiles":[],"settings":{"mode":"rule","mixedPort":7890,"tunStack":"mixed","logLevel":"info","controllerAddr":"127.0.0.1:9090"},"rules":{"initialized":true,"catalogVersion":2,"customRules":[],"ruleSets":[{"id":"rs-custom1","name":"My Custom","url":"https://example.com/custom.list","policy":"DIRECT","enabled":true,"interval":3600,"behavior":"classical","format":"text"}]},"controllerSecret":"abc123"}`
	if err := os.WriteFile(filepath.Join(dirCustom, "state.json"), []byte(customState), 0o600); err != nil {
		t.Fatal(err)
	}
	storeCustom, err := NewStore(dirCustom, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	stCustom := storeCustom.GetState()
	if stCustom.Rules.CatalogVersion != CurrentRuleCatalogVersion || len(stCustom.Rules.RuleSets) != 1 || stCustom.Rules.RuleSets[0].ID != "rs-custom1" {
		t.Fatalf("expected user-customized rule-sets preserved on v3 migration, got %+v", stCustom.Rules)
	}
}

func fileExistsForTest(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func TestAndroidTUNFileDescriptorAndNonSystemDNS(t *testing.T) {
	settings := DefaultSettings()
	settings.TUNEnabled = true
	settings.TUNStack = "mixed"

	rendered, err := RenderMihomoConfigWithOptions(nil, nil, settings, "secret", TailscaleRenderOpts{
		TUNFD:       42,
		AndroidMode: true,
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithOptions failed: %v", err)
	}

	var parsed struct {
		TUN struct {
			Enable              bool     `yaml:"enable"`
			Stack               string   `yaml:"stack"`
			FileDescriptor      int      `yaml:"file-descriptor"`
			AutoRoute           bool     `yaml:"auto-route"`
			AutoDetectInterface bool     `yaml:"auto-detect-interface"`
			StrictRoute         bool     `yaml:"strict-route"`
			DNSHijack           []string `yaml:"dns-hijack"`
		} `yaml:"tun"`
		DNS struct {
			Enable                bool     `yaml:"enable"`
			Nameserver            []string `yaml:"nameserver"`
			ProxyServerNameserver []string `yaml:"proxy-server-nameserver"`
		} `yaml:"dns"`
	}
	if err := yaml.Unmarshal(rendered, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if !parsed.TUN.Enable || parsed.TUN.FileDescriptor != 42 || parsed.TUN.AutoRoute || parsed.TUN.AutoDetectInterface || parsed.TUN.StrictRoute {
		t.Fatalf("unexpected Android TUN config: %+v", parsed.TUN)
	}
	if slices.Contains(parsed.DNS.Nameserver, "system") || slices.Contains(parsed.DNS.ProxyServerNameserver, "system") {
		t.Fatalf("Android DNS config must not include 'system': ns=%v proxyNs=%v", parsed.DNS.Nameserver, parsed.DNS.ProxyServerNameserver)
	}

	// When AndroidMode is true and TUNFD == 0, TUN stays disabled so proxy-only startup works without root.
	renderedNoFD, err := RenderMihomoConfigWithOptions(nil, nil, settings, "secret", TailscaleRenderOpts{
		TUNFD:       0,
		AndroidMode: true,
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithOptions (no fd) failed: %v", err)
	}
	var parsedNoFD struct {
		TUN struct {
			Enable bool `yaml:"enable"`
		} `yaml:"tun"`
	}
	if err := yaml.Unmarshal(renderedNoFD, &parsedNoFD); err != nil {
		t.Fatalf("unmarshal no-fd failed: %v", err)
	}
	if parsedNoFD.TUN.Enable {
		t.Fatalf("expected TUN disabled on Android when TUNFD == 0")
	}

	// Non-empty subscription profile on Android with TUNFD + custom Tailscale MagicDNS suffix:
	// must strip "system" from all Android DNS lists and emit sniffer with custom skip-domain.
	subYAML := []byte("proxies:\n  - {name: US-Test, type: socks5, server: 198.51.100.10, port: 1080}\n")
	settingsWithTS := settings
	settingsWithTS.Tailscale.Enabled = true
	renderedSub, err := RenderMihomoConfigWithOptions(subYAML, nil, settingsWithTS, "secret", TailscaleRenderOpts{
		TUNFD:          42,
		AndroidMode:    true,
		MagicDNSSuffix: "lan.example.test",
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithOptions (non-empty profile) failed: %v", err)
	}
	var parsedSub struct {
		FindProcessMode string `yaml:"find-process-mode"`
		DNS             struct {
			Nameserver            []string `yaml:"nameserver"`
			ProxyServerNameserver []string `yaml:"proxy-server-nameserver"`
			DefaultNameserver     []string `yaml:"default-nameserver"`
			DirectNameserver      []string `yaml:"direct-nameserver"`
			FakeIPFilter          []string `yaml:"fake-ip-filter"`
		} `yaml:"dns"`
		Sniffer struct {
			Enable              bool                      `yaml:"enable"`
			ForceDNSMapping     bool                      `yaml:"force-dns-mapping"`
			ParsePureIP         bool                      `yaml:"parse-pure-ip"`
			OverrideDestination bool                      `yaml:"override-destination"`
			SkipDomain          []string                  `yaml:"skip-domain"`
			Sniff               map[string]map[string]any `yaml:"sniff"`
		} `yaml:"sniffer"`
	}
	if err := yaml.Unmarshal(renderedSub, &parsedSub); err != nil {
		t.Fatalf("unmarshal non-empty Android config failed: %v", err)
	}
	if parsedSub.FindProcessMode != "off" {
		t.Fatalf("expected Android find-process-mode=off, got %q", parsedSub.FindProcessMode)
	}
	if slices.Contains(parsedSub.DNS.Nameserver, "system") ||
		slices.Contains(parsedSub.DNS.ProxyServerNameserver, "system") ||
		slices.Contains(parsedSub.DNS.DefaultNameserver, "system") ||
		slices.Contains(parsedSub.DNS.DirectNameserver, "system") {
		t.Fatalf("Android DNS must strip 'system' even with active subscription: %+v", parsedSub.DNS)
	}
	if slices.Contains(parsedSub.DNS.Nameserver, "https://dns.alidns.com/dns-query") {
		t.Fatalf("Android primary nameserver should use fast CN UDP DNS without DoH: %v", parsedSub.DNS.Nameserver)
	}
	for _, wantDNS := range []string{"223.5.5.5", "119.29.29.29"} {
		if !slices.Contains(parsedSub.DNS.DirectNameserver, wantDNS) {
			t.Fatalf("expected %q in dns.direct-nameserver, got %v", wantDNS, parsedSub.DNS.DirectNameserver)
		}
	}
	for _, wantFilter := range []string{"*.lan", "+.msftconnecttest.com", "*.ts.net", "*.lan.example.test"} {
		if !slices.Contains(parsedSub.DNS.FakeIPFilter, wantFilter) {
			t.Fatalf("expected %q in dns.fake-ip-filter, got %v", wantFilter, parsedSub.DNS.FakeIPFilter)
		}
	}
	if !parsedSub.Sniffer.Enable || !parsedSub.Sniffer.ParsePureIP || !parsedSub.Sniffer.OverrideDestination || !parsedSub.Sniffer.ForceDNSMapping {
		t.Fatalf("expected sniffer enabled with parse-pure-ip and override-destination: %+v", parsedSub.Sniffer)
	}
	for _, proto := range []string{"HTTP", "TLS"} {
		if _, ok := parsedSub.Sniffer.Sniff[proto]; !ok {
			t.Fatalf("expected sniffer.sniff[%s], got %+v", proto, parsedSub.Sniffer.Sniff)
		}
	}
	if _, hasQUIC := parsedSub.Sniffer.Sniff["QUIC"]; hasQUIC {
		t.Fatalf("sniffer must not sniff QUIC (prevents Douyin/HTTP3 stalls), got %+v", parsedSub.Sniffer.Sniff)
	}
	for _, wantSkip := range []string{"+.douyin.com", "+.ts.net", "+.lan.example.test"} {
		if !slices.Contains(parsedSub.Sniffer.SkipDomain, wantSkip) {
			t.Fatalf("expected %q in sniffer.skip-domain, got %v", wantSkip, parsedSub.Sniffer.SkipDomain)
		}
	}
}

func TestRenderExternalTailscaleCoexistence(t *testing.T) {
	subYAML := `proxies:
  - name: "🇺🇸 US-01"
    type: ss
    server: 198.51.100.10
    port: 443
    cipher: aes-128-gcm
    password: secret
`
	settings := DefaultSettings()
	settings.TUNEnabled = true
	settings.Tailscale.Enabled = false

	rendered, err := RenderMihomoConfigWithOptions([]byte(subYAML), nil, settings, "sec", TailscaleRenderOpts{
		ExternalTailscaleCoexist: true,
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithOptions failed: %v", err)
	}

	var parsed struct {
		Tun   map[string]any `yaml:"tun"`
		DNS   map[string]any `yaml:"dns"`
		Rules []string       `yaml:"rules"`
	}
	if err := yaml.Unmarshal(rendered, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	excludes := toStringSlice(parsed.Tun["route-exclude-address"])
	if !slices.Contains(excludes, "100.64.0.0/10") || !slices.Contains(excludes, "100.100.100.100/32") {
		t.Fatalf("expected Tailscale CIDRs in route-exclude-address, got %v", excludes)
	}
	if len(parsed.Rules) < 3 ||
		parsed.Rules[0] != "IP-CIDR,100.64.0.0/10,DIRECT,no-resolve" ||
		parsed.Rules[2] != "IP-CIDR,100.100.100.100/32,DIRECT,no-resolve" {
		t.Fatalf("expected leading coexistence DIRECT rules, got %v", parsed.Rules[:min(4, len(parsed.Rules))])
	}

	// When built-in Tailscale IS enabled, route-exclude-address must NOT exclude 100.64.0.0/10.
	settings.Tailscale.Enabled = true
	renderedBuiltIn, err := RenderMihomoConfigWithOptions([]byte(subYAML), nil, settings, "sec", TailscaleRenderOpts{
		BridgePort:               12345,
		DNSPort:                  12346,
		ExternalTailscaleCoexist: true,
	})
	if err != nil {
		t.Fatalf("RenderMihomoConfigWithOptions built-in failed: %v", err)
	}
	var parsedBuiltIn struct {
		Tun map[string]any `yaml:"tun"`
	}
	if err := yaml.Unmarshal(renderedBuiltIn, &parsedBuiltIn); err != nil {
		t.Fatal(err)
	}
	if len(toStringSlice(parsedBuiltIn.Tun["route-exclude-address"])) != 0 {
		t.Fatalf("built-in Tailscale must not exclude 100.64.0.0/10, got %v", parsedBuiltIn.Tun["route-exclude-address"])
	}
}

func TestMultiProfileMergeAndLegacyMigration(t *testing.T) {
	subA := []byte(`proxies:
  - {name: "🇺🇸 Los Angeles 01", type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: "🇭🇰 Hong Kong 01", type: ss, server: 198.51.100.2, port: 443, cipher: aes-128-gcm, password: p1}
`)
	subB := []byte(`proxies:
  - {name: "🇺🇸 Los Angeles 01", type: ss, server: 198.51.100.3, port: 443, cipher: aes-128-gcm, password: p2}
  - {name: "🇯🇵 Tokyo 01", type: ss, server: 198.51.100.4, port: 443, cipher: aes-128-gcm, password: p2}
`)

	// Single profile preserves original names verbatim.
	singleNodes, err := ExtractMergedProxyNodes([]NamedProfileYAML{
		{Profile: Profile{ID: "aaa111", Name: "Alpha"}, RawYAML: subA},
	})
	if err != nil {
		t.Fatalf("single ExtractMergedProxyNodes failed: %v", err)
	}
	if len(singleNodes) != 2 || singleNodes[0]["name"] != "🇺🇸 Los Angeles 01" {
		t.Fatalf("expected verbatim single profile node names, got %+v", singleNodes)
	}

	// Two profiles get flag-preserving [Provider] prefixes and region grouping.
	entries := []NamedProfileYAML{
		{Profile: Profile{ID: "aaa111", Name: "Alpha"}, RawYAML: subA},
		{Profile: Profile{ID: "bbb222", Name: "Beta"}, RawYAML: subB},
	}
	mergedYAML, err := RenderMihomoConfigForProfiles(entries, DefaultSettings(), RulesConfig{}, "sec", TailscaleRenderOpts{})
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles failed: %v", err)
	}
	var parsed struct {
		Proxies     []map[string]any `yaml:"proxies"`
		ProxyGroups []map[string]any `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(mergedYAML, &parsed); err != nil {
		t.Fatalf("unmarshal merged YAML failed: %v", err)
	}
	if len(parsed.Proxies) != 4 {
		t.Fatalf("expected 4 merged proxies, got %d", len(parsed.Proxies))
	}
	names := make([]string, 0, 4)
	for _, p := range parsed.Proxies {
		names = append(names, stringField(p["name"]))
	}
	for _, want := range []string{
		"🇺🇸 [Alpha] Los Angeles 01",
		"🇭🇰 [Alpha] Hong Kong 01",
		"🇺🇸 [Beta] Los Angeles 01",
		"🇯🇵 [Beta] Tokyo 01",
	} {
		if !slices.Contains(names, want) {
			t.Fatalf("expected %q in merged proxies %v", want, names)
		}
	}

	// Duplicate display names are disambiguated with ID prefix, and cross-profile collisions get #2.
	dupNodes, err := ExtractMergedProxyNodes([]NamedProfileYAML{
		{Profile: Profile{ID: "111aaa", Name: "Same"}, RawYAML: []byte("proxies:\n  - {name: '🇺🇸 US', type: ss, server: 1.1.1.1, port: 443}\n")},
		{Profile: Profile{ID: "222bbb", Name: "Same"}, RawYAML: []byte("proxies:\n  - {name: '🇺🇸 US', type: ss, server: 2.2.2.1, port: 443}\n")},
		{Profile: Profile{ID: "111aaa", Name: "Same"}, RawYAML: []byte("proxies:\n  - {name: '🇺🇸 US', type: ss, server: 3.3.3.1, port: 443}\n")},
	})
	if err != nil {
		t.Fatalf("dup ExtractMergedProxyNodes failed: %v", err)
	}
	if len(dupNodes) != 3 {
		t.Fatalf("expected 3 dup nodes, got %d: %+v", len(dupNodes), dupNodes)
	}
	dupNames := []string{stringField(dupNodes[0]["name"]), stringField(dupNodes[1]["name"]), stringField(dupNodes[2]["name"])}
	if !slices.Contains(dupNames, "🇺🇸 [Same·111aaa] US") ||
		!slices.Contains(dupNames, "🇺🇸 [Same·111aaa] US #2") ||
		!slices.Contains(dupNames, "🇺🇸 [Same·222bbb] US") {
		t.Fatalf("unexpected disambiguated names: %v", dupNames)
	}

	// Legacy state.json migration: activeProfileId -> activeProfileIds.
	dir := t.TempDir()
	legacyJSON := `{
  "activeProfileId": "p1",
  "profiles": [
    {"id": "p1", "name": "One", "rawFile": "p1.yaml"},
    {"id": "p2", "name": "Two", "rawFile": "p2.yaml"}
  ]
}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore legacy failed: %v", err)
	}
	st := store.GetState()
	if !slices.Equal(st.EffectiveActiveProfileIDs(), []string{"p1"}) || st.ActiveProfileID != "p1" {
		t.Fatalf("expected legacy migration to [p1], got ids=%v id=%s", st.EffectiveActiveProfileIDs(), st.ActiveProfileID)
	}
}

func TestScopedTailscaleTUNOrthogonalAndSurgeSafe(t *testing.T) {
	settings := DefaultSettings()
	settings.TUNEnabled = false
	settings.Mode = "direct"
	settings.Tailscale.Enabled = true
	settings.Tailscale.AcceptDNS = true
	settings.Tailscale.ExtraRoutes = []string{"10.20.0.0/16", "0.0.0.0/0", "::/0", "internal.example"}

	opts := TailscaleRenderOpts{
		BridgePort:              12345,
		DNSPort:                 12346,
		PeerRoutes:              []string{"192.168.31.0/24"},
		MagicDNSSuffix:          "tail.example.ts.net",
		AllowScopedTailscaleTUN: true,
	}

	if got := ResolveTUNScope(settings, false, true, opts); got != TUNScopeTailscale {
		t.Fatalf("expected tunScope=tailscale, got %q", got)
	}

	rendered, err := RenderMihomoConfigForProfiles(nil, settings, RulesConfig{}, "sec", opts)
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles scoped failed: %v", err)
	}
	var parsed struct {
		Mode  string         `yaml:"mode"`
		Tun   map[string]any `yaml:"tun"`
		DNS   map[string]any `yaml:"dns"`
		Rules []string       `yaml:"rules"`
	}
	if err := yaml.Unmarshal(rendered, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed.Mode != "rule" {
		t.Fatalf("expected mode=rule when Tailscale is ON with direct mode, got %q", parsed.Mode)
	}
	if len(parsed.Rules) == 0 || parsed.Rules[len(parsed.Rules)-1] != "MATCH,DIRECT" {
		t.Fatalf("expected trailing MATCH,DIRECT rule, got %v", parsed.Rules)
	}
	if parsed.Tun["enable"] != true || parsed.Tun["strict-route"] != false {
		t.Fatalf("unexpected tun flags: %+v", parsed.Tun)
	}
	hijack := toStringSlice(parsed.Tun["dns-hijack"])
	if slices.Contains(hijack, "any:53") || !slices.Contains(hijack, "100.100.100.100:53") {
		t.Fatalf("unexpected scoped dns-hijack: %v", hijack)
	}
	if parsed.DNS["enhanced-mode"] != "redir-host" || parsed.DNS["fake-ip-range"] != ScopedTailscaleTUNRange {
		t.Fatalf("expected redir-host and disjoint fake-ip-range %s, got %+v", ScopedTailscaleTUNRange, parsed.DNS)
	}
	routes := toStringSlice(parsed.Tun["route-address"])
	for _, want := range []string{"100.64.0.0/10", "100.100.100.100/32", "fd7a:115c:a1e0::/48", "192.168.31.0/24", "10.20.0.0/16"} {
		if !slices.Contains(routes, want) {
			t.Fatalf("missing %q in scoped route-address %v", want, routes)
		}
	}
	for _, forbid := range []string{"0.0.0.0/0", "::/0", "internal.example"} {
		if slices.Contains(routes, forbid) {
			t.Fatalf("unexpected %q in scoped route-address %v", forbid, routes)
		}
	}

	// Upgrading to TUNEnabled=true + proxy nodes selects full TUN scope.
	settings.TUNEnabled = true
	if got := ResolveTUNScope(settings, true, true, opts); got != TUNScopeFull {
		t.Fatalf("expected tunScope=full when proxy TUN + nodes are active, got %q", got)
	}
	// Turning proxy nodes off gracefully keeps scoped Tailscale TUN active.
	if got := ResolveTUNScope(settings, false, true, opts); got != TUNScopeTailscale {
		t.Fatalf("expected tunScope=tailscale when 0 proxy nodes are active, got %q", got)
	}
	// Turning Tailscale off with TUNEnabled=false and 0 proxy nodes selects none.
	settings.TUNEnabled = false
	if got := ResolveTUNScope(settings, false, false, opts); got != TUNScopeNone {
		t.Fatalf("expected tunScope=none when neither proxy nodes nor Tailscale are active, got %q", got)
	}
}

func TestRenderProxyDisabledTailscaleOnlyOmitsMixedPortAndNodes(t *testing.T) {
	subA := []byte(`proxies:
  - {name: "🇺🇸 US-1", type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: p1}
`)
	settings := DefaultSettings()
	settings.MixedPort = 7890
	settings.AllowLAN = true
	settings.TUNEnabled = true
	settings.SystemProxy = true
	settings.Tailscale.Enabled = true
	settings.Tailscale.AcceptDNS = true

	opts := TailscaleRenderOpts{
		BridgePort:              12345,
		DNSPort:                 12346,
		AllowScopedTailscaleTUN: true,
		ProxyDisabled:           true,
	}
	rendered, err := RenderMihomoConfigForProfiles(
		[]NamedProfileYAML{{Profile: Profile{ID: "p1", Name: "SubA"}, RawYAML: subA}},
		settings,
		RulesConfig{},
		"sec",
		opts,
	)
	if err != nil {
		t.Fatalf("RenderMihomoConfigForProfiles ProxyDisabled failed: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(rendered, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if _, hasMixedPort := parsed["mixed-port"]; hasMixedPort {
		t.Fatalf("expected mixed-port to be omitted when ProxyDisabled=true, got %v", parsed["mixed-port"])
	}
	if parsed["allow-lan"] != false {
		t.Fatalf("expected allow-lan=false when ProxyDisabled=true, got %v", parsed["allow-lan"])
	}
	// Only the Tailscale bridge proxy should be present, zero subscription nodes.
	proxies, _ := parsed["proxies"].([]any)
	for _, item := range proxies {
		m, _ := item.(map[string]any)
		if name := stringField(m["name"]); name == "🇺🇸 US-1" {
			t.Fatalf("subscription proxy node must not be loaded when ProxyDisabled=true")
		}
	}
	tunMap, _ := parsed["tun"].(map[string]any)
	if tunMap["enable"] != true || tunMap["strict-route"] != false {
		t.Fatalf("expected scoped Tailscale TUN when ProxyDisabled=true, got %+v", tunMap)
	}
	dnsMap, _ := parsed["dns"].(map[string]any)
	if dnsMap["fake-ip-range"] != ScopedTailscaleTUNRange {
		t.Fatalf("expected Surge-disjoint fake-ip-range %s, got %v", ScopedTailscaleTUNRange, dnsMap["fake-ip-range"])
	}
}

func TestWriteRuntimeUsesMode0600(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	if err := store.WriteRuntime(RuntimeInfo{
		PID:      1234,
		IPCAddr:  "127.0.0.1:19098",
		IPCToken: "secret-token",
		Mode:     "service",
	}); err != nil {
		t.Fatalf("WriteRuntime failed: %v", err)
	}
	info, err := os.Stat(store.RuntimePath())
	if err != nil {
		t.Fatalf("stat runtime.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected runtime.json mode 0600, got %o", info.Mode().Perm())
	}
}

func TestDefaultRuleSetsMatchesSharedCatalog(t *testing.T) {
	goCatalog, err := os.ReadFile("default_rule_sets.json")
	if err != nil {
		t.Fatalf("read default_rule_sets.json: %v", err)
	}
	for _, rel := range []string{
		filepath.Join("..", "..", "..", "shared", "default-rule-sets.json"),
		filepath.Join("..", "gatewaypanel", "default-rule-sets.json"),
		filepath.Join("..", "..", "docker", "server", "default-rule-sets.json"),
	} {
		other, err := os.ReadFile(rel)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(goCatalog) != string(other) {
			t.Fatalf("default rule-sets catalog drifted between clients/core/config/default_rule_sets.json and %s", rel)
		}
	}
}

func TestNormalizeAnyTLSIdleSessionDefaults(t *testing.T) {
	raw := []byte(`
proxies:
  - { name: "AnyTLS-30", type: anytls, server: a.example.com, port: 443, password: p1, idle-session-check-interval: 30, idle-session-timeout: 30, min-idle-session: 2 }
  - { name: "AnyTLS-0", type: anytls, server: b.example.com, port: 443, password: p2 }
  - { name: "AnyTLS-NoReuse", type: anytls, server: c.example.com, port: 443, password: p3, disable-reuse: true, idle-session-timeout: 30 }
  - { name: "SS-Normal", type: ss, server: d.example.com, port: 443, cipher: aes-128-gcm, password: p4 }
`)
	nodes, err := ExtractProxyNodes(raw)
	if err != nil {
		t.Fatalf("ExtractProxyNodes: %v", err)
	}
	if len(nodes) != 4 {
		t.Fatalf("expected 4 nodes, got %d", len(nodes))
	}
	for _, name := range []string{"AnyTLS-30", "AnyTLS-0"} {
		var n map[string]any
		for _, cand := range nodes {
			if cand["name"] == name {
				n = cand
			}
		}
		if n["idle-session-check-interval"] != 6 || n["idle-session-timeout"] != 8 || n["min-idle-session"] != 0 {
			t.Fatalf("%s not clamped properly: %+v", name, n)
		}
	}
	if nodes[2]["idle-session-timeout"] != 30 {
		t.Fatalf("disable-reuse node should be untouched, got %+v", nodes[2])
	}
	if _, exists := nodes[3]["idle-session-timeout"]; exists {
		t.Fatalf("non-anytls node should not receive anytls fields: %+v", nodes[3])
	}
}
