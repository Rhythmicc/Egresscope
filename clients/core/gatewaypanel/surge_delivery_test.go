package gatewaypanel

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	P "github.com/metacubex/mihomo/constant/provider"
	"github.com/metacubex/mihomo/rules/provider"
	"gopkg.in/yaml.v3"
)

func buildTestMRSBytes(t *testing.T, behavior P.RuleBehavior, textLines string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := provider.ConvertToMrs([]byte(textLines), behavior, P.TextRule, &buf); err != nil {
		t.Fatalf("ConvertToMrs(%v): %v", behavior, err)
	}
	return buf.Bytes()
}

func testMixedProtocolNodes() []map[string]any {
	return []map[string]any{
		{
			"name":                       "🇺🇸 [G94] US-AnyTLS",
			"type":                       "anytls",
			"server":                     "198.51.100.10",
			"port":                       443,
			"password":                   "anytls-pass",
			"sni":                        "edge.example.com",
			"skip-cert-verify":           false,
			"idle-session-check-interval": 30,
			"idle-session-timeout":       30,
		},
		{
			"name":     "🇭🇰 HK-SS-Obfs",
			"type":     "ss",
			"server":   "198.51.100.11",
			"port":     8388,
			"cipher":   "aes-256-gcm",
			"password": "ss-password",
			"udp":      true,
			"sni":      "should-not-appear-on-ss.example.com",
			"plugin":   "obfs",
			"plugin-opts": map[string]any{
				"mode": "tls",
				"host": "bing.com",
			},
		},
		{
			"name":     "🇯🇵 JP-SS-2022",
			"type":     "ss",
			"server":   "198.51.100.12",
			"port":     8389,
			"cipher":   "2022-blake3-aes-256-gcm",
			"password": "w6uP8Tcg6K2QR905Rms8iXTlksL6OD1KOWBxTK7wxPI=",
			"udp":      true,
		},
		{
			"name":       "🇸🇬 SG-Trojan-WS",
			"type":       "trojan",
			"server":     "198.51.100.13",
			"port":       443,
			"password":   "trojan-pass",
			"sni":        "sg.example.com",
			"network":    "ws",
			"ws-opts": map[string]any{
				"path": "/trojan-ws",
				"headers": map[string]any{
					"Host": "sg.example.com",
				},
			},
		},
		{
			"name":       "🇬🇧 UK-VMess-Auto",
			"type":       "vmess",
			"server":     "198.51.100.14",
			"port":       443,
			"uuid":       "0233d11c-15a4-47d3-ade3-48ffca0ce119",
			"alterId":    0,
			"cipher":     "auto",
			"tls":        true,
			"servername": "uk.example.com",
			"network":    "ws",
			"ws-opts": map[string]any{
				"path": "/vmess",
				"headers": map[string]any{
					"Host": "uk.example.com",
				},
			},
		},
		{
			"name":    "🇩🇪 DE-VMess-ChaCha",
			"type":    "vmess",
			"server":  "198.51.100.15",
			"port":    443,
			"uuid":    "0233d11c-15a4-47d3-ade3-48ffca0ce119",
			"alterId": 0,
			"cipher":  "chacha20-poly1305",
			"tls":     true,
		},
		{
			"name":          "🇹🇼 TW-Hy2",
			"type":          "hysteria2",
			"server":        "198.51.100.16",
			"port":          443,
			"password":      "hy2-pass",
			"sni":           "tw.example.com",
			"down":          "200 Mbps",
			"ports":         "20000-40000",
			"obfs":          "salamander",
			"obfs-password": "salamander-secret",
		},
		{
			"name":     "🇰🇷 KR-TUIC-v5",
			"type":     "tuic",
			"server":   "198.51.100.17",
			"port":     443,
			"uuid":     "0233d11c-15a4-47d3-ade3-48ffca0ce119",
			"password": "tuic-pass",
			"sni":      "kr.example.com",
		},
		{
			"name":     "🇺🇸 US-HTTPS",
			"type":     "http",
			"server":   "198.51.100.18",
			"port":     443,
			"username": "u1",
			"password": "p1",
			"tls":      true,
			"sni":      "https-proxy.example.com",
		},
		{
			"name":     "🇺🇸 US-SOCKS5-TLS",
			"type":     "socks5",
			"server":   "198.51.100.19",
			"port":     1080,
			"username": "u2",
			"password": "p2",
			"tls":      true,
			"udp":      true,
			"sni":      "socks-proxy.example.com",
		},
	}
}

func runSurgeCLICheckIfAvailable(t *testing.T, label, conf string) {
	t.Helper()
	surgeCLI := "/Applications/Surge.app/Contents/Applications/surge-cli"
	if _, err := os.Stat(surgeCLI); err != nil {
		return
	}
	p := filepath.Join(t.TempDir(), label+".conf")
	if err := os.WriteFile(p, []byte(conf), 0o600); err != nil {
		t.Fatalf("write temp surge conf: %v", err)
	}
	out, err := exec.Command(surgeCLI, "--check", p).CombinedOutput()
	if err != nil {
		t.Fatalf("surge-cli --check (%s) failed: %v\noutput: %s", label, err, string(out))
	}
	if !strings.Contains(string(out), "OK") {
		t.Fatalf("surge-cli --check (%s) unexpected output: %s", label, string(out))
	}
}

func TestRenderSurgeAndClashDeliveryV3PoliciesAndProtocols(t *testing.T) {
	ruleSets, err := dlvDefaultDeliveryRuleSets(Settings{})
	if err != nil {
		t.Fatalf("dlvDefaultDeliveryRuleSets: %v", err)
	}
	if len(ruleSets) != 30 {
		t.Fatalf("expected 30 default rule-sets, got %d", len(ruleSets))
	}
	// Append a legacy/unknown policy rule-set to verify defensive fallback to dlvMainPolicy.
	ruleSetsWithLegacy := append(append([]map[string]any(nil), ruleSets...), map[string]any{
		"id":       "legacy-custom",
		"name":     "Legacy Test",
		"url":      "https://example.com/custom.list",
		"policy":   "Ⓜ️ 微软云盘",
		"enabled":  true,
		"interval": 86400,
		"behavior": "classical",
		"format":   "text",
	})

	nodes := testMixedProtocolNodes()

	// 1. Private/Tailscale origin (e.g. NAS 100.64.0.7:2086) -> canonical public GitHub Raw Surge rulesets.
	privateManagedURL := "http://100.64.0.7:2086/sub/gateway/test-token/surge.conf"
	surgePrivate, err := RenderSurgeDelivery("Gateway Pool", nodes, ruleSetsWithLegacy, privateManagedURL)
	if err != nil {
		t.Fatalf("RenderSurgeDelivery(private): %v", err)
	}

	if !strings.Contains(surgePrivate, "#!MANAGED-CONFIG "+privateManagedURL+" interval=86400 strict=false") {
		t.Fatalf("expected strict=false MANAGED-CONFIG header, got first line: %s", strings.SplitN(surgePrivate, "\n", 2)[0])
	}
	if strings.Contains(surgePrivate, ".mrs") {
		t.Fatalf("RenderSurgeDelivery must never emit binary .mrs URLs")
	}
	if strings.Contains(surgePrivate, "encrypt-method=auto") {
		t.Fatalf("RenderSurgeDelivery must never emit invalid vmess encrypt-method=auto")
	}
	if strings.Contains(surgePrivate, "should-not-appear-on-ss.example.com") {
		t.Fatalf("RenderSurgeDelivery must not emit sni= on ss nodes")
	}

	// Verify key protocol renderings.
	for _, want := range []string{
		"obfs=tls, obfs-host=bing.com",
		"ws=true, ws-path=/trojan-ws, ws-headers=Host:sg.example.com",
		"vmess-aead=true, tls=true, ws=true, ws-path=/vmess, ws-headers=Host:uk.example.com, sni=uk.example.com",
		"encrypt-method=chacha20-ietf-poly1305",
		"download-bandwidth=200, port-hopping=20000-40000, salamander-password=salamander-secret",
		"🇰🇷 KR-TUIC-v5 = tuic-v5,",
		"🇺🇸 US-HTTPS = https,",
		"🇺🇸 US-SOCKS5-TLS = socks5-tls,",
	} {
		if !strings.Contains(surgePrivate, want) {
			t.Fatalf("expected Surge proxy config to contain %q", want)
		}
	}

	// Parse [Proxy Group] and [Rule] sections and confirm every referenced policy exists.
	definedGroups := make(map[string]bool)
	directFirstGroups := make(map[string]string)
	section := ""
	var ruleLines []string
	for _, rawLine := range strings.Split(surgePrivate, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line
			continue
		}
		switch section {
		case "[Proxy Group]":
			name, rhs, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			gName := strings.TrimSpace(name)
			definedGroups[gName] = true
			parts := strings.Split(rhs, ",")
			if len(parts) >= 2 {
				directFirstGroups[gName] = strings.TrimSpace(parts[1])
			}
		case "[Rule]":
			ruleLines = append(ruleLines, line)
		}
	}

	for _, svc := range dlvServicePolicies {
		if !definedGroups[svc] {
			t.Fatalf("missing canonical v3 service policy group %q in Surge [Proxy Group]", svc)
		}
		if dlvDirectFirstServicePolicies[svc] {
			if got := directFirstGroups[svc]; got != dlvDirectPolicy {
				t.Fatalf("expected direct-first group %q to start with %q, got %q", svc, dlvDirectPolicy, got)
			}
		}
	}

	for _, rLine := range ruleLines {
		parts := strings.Split(rLine, ",")
		var pol string
		if parts[0] == "FINAL" {
			pol = parts[1]
		} else if len(parts) >= 3 {
			pol = parts[2]
		}
		if pol != "DIRECT" && pol != "REJECT" && !definedGroups[pol] {
			t.Fatalf("Surge [Rule] references undefined policy %q in line: %s", pol, rLine)
		}
	}

	for _, wantRule := range []string{
		"RULE-SET,LAN,🎯 全球直连,no-resolve",
		"DOMAIN-SUFFIX,githubusercontent.com,🐙 GitHub",
		"RULE-SET,https://raw.githubusercontent.com/Rhythmicc/Egresscope/main/shared/surge-rulesets/v2-private-ip.list,🎯 全球直连,no-resolve,update-interval=86400",
		"DOMAIN-SET,https://raw.githubusercontent.com/Rhythmicc/Egresscope/main/shared/surge-rulesets/v2-github.list,🐙 GitHub,update-interval=86400",
		"RULE-SET,https://raw.githubusercontent.com/Rhythmicc/Egresscope/main/shared/surge-rulesets/v2-telegram-ip.list,📲 电报信息,no-resolve,update-interval=86400",
		"RULE-SET,https://raw.githubusercontent.com/Rhythmicc/Egresscope/main/shared/surge-rulesets/v2-cn-ip.list,🎯 全球直连,update-interval=86400",
		"RULE-SET,https://example.com/custom.list,🚀 节点选择,update-interval=86400",
		"FINAL,🐟 漏网之鱼,dns-failed",
	} {
		if !strings.Contains(surgePrivate, wantRule) {
			t.Fatalf("missing expected Surge rule line: %s", wantRule)
		}
	}
	if strings.Contains(surgePrivate, "v2-cn-ip.list,🎯 全球直连,no-resolve") {
		t.Fatalf("v2-cn-ip must not have no-resolve")
	}

	// 2. Public origin -> self-hosted /sub/ruleset/{id}.list endpoints.
	publicManagedURL := "https://egress.example.com/sub/gateway/test-token/surge.conf"
	surgePublic, err := RenderSurgeDelivery("Gateway Pool", nodes, ruleSets, publicManagedURL)
	if err != nil {
		t.Fatalf("RenderSurgeDelivery(public): %v", err)
	}
	if !strings.Contains(surgePublic, "DOMAIN-SET,https://egress.example.com/sub/ruleset/v2-github.list,🐙 GitHub,update-interval=86400") {
		t.Fatalf("expected public origin to emit self-hosted /sub/ruleset/v2-github.list")
	}
	if !strings.Contains(surgePublic, "RULE-SET,https://egress.example.com/sub/ruleset/v2-private-ip.list,🎯 全球直连,no-resolve,update-interval=86400") {
		t.Fatalf("expected public origin to emit self-hosted /sub/ruleset/v2-private-ip.list with no-resolve")
	}

	// Validate both rendered profiles against official surge-cli --check when installed.
	runSurgeCLICheckIfAvailable(t, "surge-private", surgePrivate)
	runSurgeCLICheckIfAvailable(t, "surge-public", surgePublic)

	// 3. Verify RenderClashDelivery also includes all 19 v3 policies, direct-first defaults, and zero dangling policy refs.
	clashYAML, err := RenderClashDelivery("Gateway Pool", nodes, ruleSetsWithLegacy)
	if err != nil {
		t.Fatalf("RenderClashDelivery: %v", err)
	}
	var parsedClash struct {
		ProxyGroups []struct {
			Name    string   `yaml:"name"`
			Proxies []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(clashYAML), &parsedClash); err != nil {
		t.Fatalf("unmarshal clash YAML: %v", err)
	}
	clashGroups := make(map[string][]string, len(parsedClash.ProxyGroups))
	for _, g := range parsedClash.ProxyGroups {
		clashGroups[g.Name] = g.Proxies
	}
	for _, svc := range dlvServicePolicies {
		members, ok := clashGroups[svc]
		if !ok {
			t.Fatalf("missing canonical v3 service policy %q in Clash proxy-groups", svc)
		}
		if dlvDirectFirstServicePolicies[svc] && (len(members) == 0 || members[0] != dlvDirectPolicy) {
			t.Fatalf("expected Clash direct-first group %q to start with %q, got %v", svc, dlvDirectPolicy, members)
		}
	}
	for _, rule := range parsedClash.Rules {
		parts := strings.Split(rule, ",")
		var pol string
		if parts[0] == "MATCH" {
			pol = parts[1]
		} else if len(parts) >= 3 {
			pol = parts[2]
		}
		if pol != "DIRECT" && pol != "REJECT" {
			if _, ok := clashGroups[pol]; !ok {
				t.Fatalf("Clash rule references undefined policy %q: %s", pol, rule)
			}
		}
	}
}

func TestConvertRuleSetToSurgeFormats(t *testing.T) {
	// 1. Domain MRS -> DOMAIN-SET with leading-dot deduplication.
	domainMRS := buildTestMRSBytes(t, P.Domain, "+.github.com\ngithub.com\napi.github.com\n.githubusercontent.com\n")
	kind, body, err := ConvertRuleSetToSurge(domainMRS, "domain", "mrs")
	if err != nil {
		t.Fatalf("ConvertRuleSetToSurge(domain/mrs): %v", err)
	}
	if kind != "DOMAIN-SET" {
		t.Fatalf("expected DOMAIN-SET, got %s", kind)
	}
	if strings.Contains(body, "+.") {
		t.Fatalf("DOMAIN-SET output must not contain Clash +. prefix:\n%s", body)
	}
	if !strings.Contains(body, ".github.com\n") || !strings.Contains(body, ".githubusercontent.com\n") {
		t.Fatalf("unexpected DOMAIN-SET output:\n%s", body)
	}

	// 2. IPCIDR MRS -> RULE-SET with IP-CIDR / IP-CIDR6 + no-resolve.
	ipMRS := buildTestMRSBytes(t, P.IPCIDR, "192.168.0.0/16\n10.0.0.0/8\nfe80::/10\n")
	kind, body, err = ConvertRuleSetToSurge(ipMRS, "ipcidr", "mrs")
	if err != nil {
		t.Fatalf("ConvertRuleSetToSurge(ipcidr/mrs): %v", err)
	}
	if kind != "RULE-SET" {
		t.Fatalf("expected RULE-SET, got %s", kind)
	}
	for _, want := range []string{"IP-CIDR,10.0.0.0/8,no-resolve", "IP-CIDR,192.168.0.0/16,no-resolve", "IP-CIDR6,fe80::/10,no-resolve"} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in ipcidr RULE-SET output:\n%s", want, body)
		}
	}

	// 3. Classical YAML -> strips Clash-only DOMAIN-REGEX and maps DST-PORT/SRC-IP-CIDR.
	classicalYAML := `payload:
  - DOMAIN-SUFFIX,openai.com
  - DOMAIN-REGEX,^chatgpt-async.*\.azure\.com$
  - DST-PORT,443
  - SRC-IP-CIDR,192.168.1.0/24
  - IP-CIDR,91.108.4.0/22,no-resolve
`
	kind, body, err = ConvertRuleSetToSurge([]byte(classicalYAML), "classical", "yaml")
	if err != nil {
		t.Fatalf("ConvertRuleSetToSurge(classical/yaml): %v", err)
	}
	if kind != "RULE-SET" {
		t.Fatalf("expected RULE-SET, got %s", kind)
	}
	if strings.Contains(body, "DOMAIN-REGEX") {
		t.Fatalf("classical converter must strip unsupported DOMAIN-REGEX:\n%s", body)
	}
	for _, want := range []string{
		"DOMAIN-SUFFIX,openai.com",
		"DEST-PORT,443",
		"SRC-IP,192.168.1.0/24",
		"IP-CIDR,91.108.4.0/22,no-resolve",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in classical RULE-SET output:\n%s", want, body)
		}
	}
}

func TestSurgeRuleSetHTTPEndpointAndForwardedRequestURL(t *testing.T) {
	controller, smartSidecar := newMockMihomoServers(t)
	settings := newTestSettings(t, controller.URL, smartSidecar.URL)

	// Seed local .mrs provider files in MihomoHomeDir/ruleset/ for v2-github and v2-private-ip.
	rsDir := filepath.Join(settings.MihomoHomeDir, "ruleset")
	if err := os.MkdirAll(rsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seedMRS := func(id string, behavior P.RuleBehavior, lines string) {
		sum := sha1.Sum([]byte(id))
		name := "egresscope-" + hex.EncodeToString(sum[:])[:12] + ".mrs"
		raw := buildTestMRSBytes(t, behavior, lines)
		if err := os.WriteFile(filepath.Join(rsDir, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	seedMRS("v2-github", P.Domain, "+.github.com\n+.githubassets.com\n")
	seedMRS("v2-private-ip", P.IPCIDR, "10.0.0.0/8\n192.168.0.0/16\n")

	srv, err := NewServer(settings)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()
	h := srv.Handler()

	// 1. /sub/ruleset/v2-github.list returns Surge DOMAIN-SET lines.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sub/ruleset/v2-github.list", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sub/ruleset/v2-github.list status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), ".github.com\n") || strings.Contains(rec.Body.String(), "+.") {
		t.Fatalf("unexpected v2-github.list body: %q", rec.Body.String())
	}

	// 2. /sub/ruleset/v2-private-ip.list returns Surge IP-CIDR RULE-SET lines.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sub/ruleset/v2-private-ip.list", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sub/ruleset/v2-private-ip.list status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "IP-CIDR,192.168.0.0/16,no-resolve\n") {
		t.Fatalf("unexpected v2-private-ip.list body: %q", rec.Body.String())
	}

	// 3. Unknown rule-set ID returns 404 (no SSRF).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sub/ruleset/unknown-id.list", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown ruleset, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. Nonexistent subscription token returns 404 without conflicting with /sub/ruleset/{id}.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sub/nonexistent-token/surge.conf", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown sub token, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 5. subRequestURL reverse proxy header parsing.
	req := httptest.NewRequest(http.MethodGet, "/sub/gateway/tok/surge.conf", nil)
	req.Host = "127.0.0.1:2086"
	req.Header.Set("X-Forwarded-Proto", "https, http")
	req.Header.Set("X-Forwarded-Host", "panel.example.com, internal.local")
	if got := subRequestURL(req); got != "https://panel.example.com/sub/gateway/tok/surge.conf" {
		t.Fatalf("subRequestURL mismatch: got %q", got)
	}
	if origin, pub := IsPublicDeliveryOrigin("http://100.64.0.7:2086/sub/gateway/tok/surge.conf"); pub || origin != "http://100.64.0.7:2086" {
		t.Fatalf("Tailscale CGNAT origin must not be classified as public: origin=%q pub=%v", origin, pub)
	}
	if origin, pub := IsPublicDeliveryOrigin("https://panel.example.com/sub/gateway/tok/surge.conf"); !pub || origin != "https://panel.example.com" {
		t.Fatalf("public HTTPS domain should be classified as public: origin=%q pub=%v", origin, pub)
	}
}
