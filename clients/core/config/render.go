package config

import (
	"bytes"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// NormalizeMode validates and canonicalizes a Mihomo proxy mode ("rule", "global", "direct").
func NormalizeMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "rule":
		return "rule", nil
	case "global":
		return "global", nil
	case "direct":
		return "direct", nil
	default:
		return "", fmt.Errorf("invalid mode %q: expected rule, global, or direct", mode)
	}
}

// NormalizeTUNStack validates a macOS Mihomo TUN stack ("mixed", "system", "gvisor").
func NormalizeTUNStack(stack string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(stack)) {
	case "", "mixed":
		return "mixed", nil
	case "system":
		return "system", nil
	case "gvisor":
		return "gvisor", nil
	default:
		return "", fmt.Errorf("invalid tunStack %q: expected mixed, system, or gvisor", stack)
	}
}

// NormalizeLogLevel validates a Mihomo log level.
func NormalizeLogLevel(level string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "silent", "error", "warning", "info", "debug":
		return strings.ToLower(strings.TrimSpace(level)), nil
	default:
		return "", fmt.Errorf("invalid logLevel %q: expected silent, error, warning, info, or debug", level)
	}
}

// ValidateSettings checks settings fields and returns a normalized copy.
func ValidateSettings(s Settings) (Settings, error) {
	mode, err := NormalizeMode(s.Mode)
	if err != nil {
		return Settings{}, err
	}
	s.Mode = mode

	stack, err := NormalizeTUNStack(s.TUNStack)
	if err != nil {
		return Settings{}, err
	}
	s.TUNStack = stack

	level, err := NormalizeLogLevel(s.LogLevel)
	if err != nil {
		return Settings{}, err
	}
	s.LogLevel = level

	if s.MixedPort < 1 || s.MixedPort > 65535 {
		return Settings{}, fmt.Errorf("invalid mixedPort %d: expected 1..65535", s.MixedPort)
	}

	addr := strings.TrimSpace(s.ControllerAddr)
	if addr == "" {
		addr = "127.0.0.1:9090"
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return Settings{}, fmt.Errorf("invalid controllerAddr %q: %w", addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return Settings{}, fmt.Errorf("invalid controllerAddr port in %q", addr)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	s.ControllerAddr = net.JoinHostPort(host, strconv.Itoa(port))

	if s.GeoUpdateInterval == 0 {
		s.GeoUpdateInterval = 24
	}
	if s.GeoUpdateInterval < 1 || s.GeoUpdateInterval > 720 {
		return Settings{}, fmt.Errorf("invalid geoUpdateInterval %d: expected 1..720", s.GeoUpdateInterval)
	}

	ts, err := ValidateTailscaleConfig(s.Tailscale)
	if err != nil {
		return Settings{}, err
	}
	s.Tailscale = ts

	return s, nil
}

// ValidateTailscaleConfig trims and validates TailscaleConfig fields.
func ValidateTailscaleConfig(ts TailscaleConfig) (TailscaleConfig, error) {
	ts.Hostname = strings.TrimSpace(ts.Hostname)
	ts.AuthKey = strings.TrimSpace(ts.AuthKey)
	ts.AuthKeyConfigured = ts.AuthKey != ""
	ts.ControlURL = strings.TrimSpace(ts.ControlURL)
	ts.ExitNode = strings.TrimSpace(ts.ExitNode)
	ts.DefaultUpstream = strings.TrimSpace(ts.DefaultUpstream)

	if ts.ControlURL != "" {
		parsed, err := url.Parse(ts.ControlURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return TailscaleConfig{}, fmt.Errorf("invalid tailscale controlUrl %q: expected http:// or https:// URL", ts.ControlURL)
		}
	}
	if ts.Hostname != "" && hasControlChar(ts.Hostname) {
		return TailscaleConfig{}, fmt.Errorf("invalid tailscale hostname")
	}

	if len(ts.ExtraRoutes) > 0 {
		seen := make(map[string]bool, len(ts.ExtraRoutes))
		cleaned := make([]string, 0, len(ts.ExtraRoutes))
		for _, r := range ts.ExtraRoutes {
			item := strings.TrimSpace(r)
			if item == "" || hasControlChar(item) {
				continue
			}
			key := strings.ToLower(item)
			if seen[key] {
				continue
			}
			seen[key] = true
			cleaned = append(cleaned, item)
		}
		ts.ExtraRoutes = cleaned
	} else {
		ts.ExtraRoutes = nil
	}

	return ts, nil
}

var hostnameUnsafeRe = regexp.MustCompile(`[^a-zA-Z0-9-]+`)

// DefaultTailscaleHostname returns a sanitized hostname for the local device.
func DefaultTailscaleHostname() string {
	fallback := "egresscope-mac"
	if runtime.GOOS == "android" {
		fallback = "egresscope-android"
	}
	host, err := os.Hostname()
	if err != nil {
		return fallback
	}
	if idx := strings.IndexByte(host, '.'); idx > 0 {
		host = host[:idx]
	}
	host = strings.Trim(hostnameUnsafeRe.ReplaceAllString(strings.ToLower(host), "-"), "-")
	if host == "" || (runtime.GOOS == "android" && host == "localhost") {
		return fallback
	}
	if len(host) > 63 {
		host = strings.TrimRight(host[:63], "-")
	}
	return host
}

// ResolveTailscaleEffective computes whether Tailscale is enabled and the raw effective
// upstream ("DIRECT" when direct dialing, or a proxy/group name).
func ResolveTailscaleEffective(settings Settings) (enabled bool, upstream string) {
	if !settings.Tailscale.Enabled {
		return false, "DIRECT"
	}
	raw := strings.TrimSpace(settings.Tailscale.DefaultUpstream)
	if raw == "" || strings.EqualFold(raw, "DIRECT") {
		return true, "DIRECT"
	}
	if raw == TailscaleProxyName || raw == TailscalePolicy {
		return true, "DIRECT"
	}
	return true, raw
}

// RenderMihomoConfig extracts proxy nodes from the active profile YAML, builds Egresscope's
// canonical template and ruleset configuration, and merges local runtime settings on top.
func RenderMihomoConfig(profileYAML []byte, settings Settings, controllerSecret string) ([]byte, error) {
	return RenderMihomoConfigWithProfile(profileYAML, nil, settings, controllerSecret)
}

// TailscaleRenderOpts configures how Mihomo bridges to egresscoped's in-process tsnet service
// and optional Android/iOS TUN file descriptor, scoped Tailscale TUN, or external Tailscale coexistence handling.
type TailscaleRenderOpts struct {
	BridgePort               int
	DNSPort                  int
	UpstreamPort             int
	PeerRoutes               []string
	MagicDNSSuffix           string
	TUNFD                    int
	AndroidMode              bool
	ExternalTailscaleCoexist bool
	AllowScopedTailscaleTUN  bool
	ProxyDisabled            bool
	GatewayDevices           []GatewayDevice
}

const (
	// TUNScopeNone indicates no TUN interface is configured.
	TUNScopeNone = "none"
	// TUNScopeTailscale indicates a scoped TUN capturing only Tailscale & subnet routes (no default route / no global fake-ip).
	TUNScopeTailscale = "tailscale"
	// TUNScopeFull indicates full system proxy TUN takeover.
	TUNScopeFull = "full"

	// ScopedTailscaleTUNRange is disjoint from Surge's 198.18.0.0/16 so both can coexist peacefully.
	ScopedTailscaleTUNRange = "198.19.254.1/24"
	// ScopedTailscaleTUNIPv6 is the ULA point-to-point IPv6 prefix for scoped Tailscale TUN.
	ScopedTailscaleTUNIPv6 = "fd7a:115c:a1e0:fe::1/126"
)

// ResolveTUNScope derives the effective TUN scope ("none", "tailscale", or "full")
// strictly from orthogonal capability state (no special mode flag).
func ResolveTUNScope(settings Settings, hasProxyNodes bool, tsEnabled bool, tsOpts TailscaleRenderOpts) string {
	isMobile := tsOpts.AndroidMode || runtime.GOOS == "android" || runtime.GOOS == "ios"
	if settings.TUNEnabled && (!isMobile || tsOpts.TUNFD > 0) {
		// On desktop daemons that support scoped Tailscale TUN, if no proxy nodes are active
		// while Tailscale is enabled, narrow TUN to Tailscale routes so normal traffic stays direct.
		if !isMobile && tsOpts.AllowScopedTailscaleTUN && tsEnabled && !hasProxyNodes {
			return TUNScopeTailscale
		}
		return TUNScopeFull
	}
	if tsEnabled && (tsOpts.AllowScopedTailscaleTUN || (isMobile && tsOpts.TUNFD > 0)) {
		return TUNScopeTailscale
	}
	return TUNScopeNone
}

// TailscaleScopedRouteAddresses returns deduplicated Tailscale CIDRs plus valid peer/extra subnet routes
// for scoped TUN mode. Default routes (0.0.0.0/0, ::/0) and domain names are intentionally excluded.
func TailscaleScopedRouteAddresses(tsCfg TailscaleConfig, peerRoutes []string) []string {
	base := []string{
		"100.64.0.0/10",
		"100.100.100.100/32",
		"fd7a:115c:a1e0::/48",
	}
	seen := make(map[string]bool, len(base)+len(peerRoutes)+len(tsCfg.ExtraRoutes))
	out := make([]string, 0, len(base)+len(peerRoutes)+len(tsCfg.ExtraRoutes))
	add := func(cidr string) {
		key := strings.ToLower(cidr)
		if !seen[key] {
			seen[key] = true
			out = append(out, cidr)
		}
	}
	for _, b := range base {
		add(b)
	}
	for _, raw := range append(append([]string(nil), peerRoutes...), tsCfg.ExtraRoutes...) {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if _, ipNet, err := net.ParseCIDR(entry); err == nil && ipNet != nil {
			ones, _ := ipNet.Mask.Size()
			if ones == 0 {
				continue // Never let a peer route hijack default route inside scoped Tailscale TUN.
			}
			add(ipNet.String())
			continue
		}
		if ip := net.ParseIP(entry); ip != nil {
			if ip.To4() != nil {
				add(ip.String() + "/32")
			} else {
				add(ip.String() + "/128")
			}
		}
	}
	return out
}

// RenderMihomoConfigWithProfile renders a Mihomo config for a single profile with default render options.
func RenderMihomoConfigWithProfile(profileYAML []byte, profile *Profile, settings Settings, controllerSecret string) ([]byte, error) {
	return RenderMihomoConfigWithOptions(profileYAML, profile, settings, controllerSecret, TailscaleRenderOpts{})
}

// RenderMihomoConfigWithOptions renders a Mihomo config with optional in-process tsnet bridge ports, peer routes, and MagicDNS suffix.
func RenderMihomoConfigWithOptions(profileYAML []byte, profile *Profile, settings Settings, controllerSecret string, tsOpts TailscaleRenderOpts) ([]byte, error) {
	return RenderMihomoConfigWithState(profileYAML, profile, settings, RulesConfig{}, controllerSecret, tsOpts)
}

// NamedProfileYAML pairs a profile's metadata with its raw YAML payload.
type NamedProfileYAML struct {
	Profile Profile
	RawYAML []byte
}

const maxMergedNodeNameLen = 120

func isRegionalIndicator(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

func sanitizeMergedNodeName(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range strings.TrimSpace(value) {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return "Node"
	}
	runes := []rune(cleaned)
	if len(runes) > maxMergedNodeNameLen {
		return strings.TrimSpace(string(runes[:maxMergedNodeNameLen]))
	}
	return cleaned
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(runes[:maxLen]))
}

func formatPrefixedNodeName(provider, original string) string {
	trimmed := strings.TrimLeft(original, " \t\r\n")
	runes := []rune(trimmed)
	if len(runes) >= 2 && isRegionalIndicator(runes[0]) && isRegionalIndicator(runes[1]) {
		flag := string(runes[:2])
		rest := strings.TrimSpace(string(runes[2:]))
		if rest != "" {
			return sanitizeMergedNodeName(fmt.Sprintf("%s [%s] %s", flag, provider, rest))
		}
		return sanitizeMergedNodeName(fmt.Sprintf("%s [%s]", flag, provider))
	}
	return sanitizeMergedNodeName(fmt.Sprintf("[%s] %s", provider, trimmed))
}

func cloneProxyMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// ExtractMergedProxyNodes merges proxy nodes from one or more active profiles.
// When only one non-empty profile is supplied, node names are preserved verbatim.
// When two or more profiles are supplied, each node receives a flag-preserving
// `[Provider]` prefix and collision disambiguation (` #2`, ` #3`, ...).
func ExtractMergedProxyNodes(entries []NamedProfileYAML) ([]map[string]any, error) {
	nonEmpty := make([]NamedProfileYAML, 0, len(entries))
	for _, entry := range entries {
		if len(bytes.TrimSpace(entry.RawYAML)) > 0 {
			nonEmpty = append(nonEmpty, entry)
		}
	}
	if len(nonEmpty) == 0 {
		return nil, nil
	}
	if len(nonEmpty) == 1 {
		return ExtractProxyNodes(bytes.TrimSpace(nonEmpty[0].RawYAML))
	}

	rawLabels := make([]string, len(nonEmpty))
	counts := make(map[string]int, len(nonEmpty))
	for i, entry := range nonEmpty {
		label := strings.TrimSpace(entry.Profile.Name)
		if label == "" {
			id := strings.TrimSpace(entry.Profile.ID)
			if len(id) > 6 {
				id = id[:6]
			}
			if id == "" {
				id = fmt.Sprintf("sub-%d", i+1)
			}
			label = id
		}
		rawLabels[i] = label
		counts[label]++
	}
	providerLabels := make([]string, len(nonEmpty))
	for i, entry := range nonEmpty {
		if counts[rawLabels[i]] == 1 {
			providerLabels[i] = rawLabels[i]
			continue
		}
		id := strings.TrimSpace(entry.Profile.ID)
		if len(id) > 6 {
			id = id[:6]
		}
		if id == "" {
			id = fmt.Sprintf("%d", i+1)
		}
		providerLabels[i] = fmt.Sprintf("%s·%s", rawLabels[i], id)
	}

	used := map[string]bool{
		"DIRECT":           true,
		"REJECT":           true,
		MainPolicy:         true,
		ManualPolicy:       true,
		TailscaleProxyName: true,
		TailscalePolicy:    true,
		DirectPolicy:       true,
		RejectPolicy:       true,
		CleanPolicy:        true,
		FinalPolicy:        true,
	}
	for _, svc := range ServicePolicies {
		used[svc] = true
	}

	merged := make([]map[string]any, 0, len(nonEmpty)*16)
	for i, entry := range nonEmpty {
		nodes, err := ExtractProxyNodes(bytes.TrimSpace(entry.RawYAML))
		if err != nil {
			return nil, fmt.Errorf("profile %s: %w", providerLabels[i], err)
		}
		for _, node := range nodes {
			origName := sanitizeMergedNodeName(stringField(node["name"]))
			candidate := formatPrefixedNodeName(providerLabels[i], origName)
			finalName := candidate
			suffix := 2
			for used[finalName] {
				tail := fmt.Sprintf(" #%d", suffix)
				base := truncateRunes(candidate, maxMergedNodeNameLen-len([]rune(tail)))
				if base == "" {
					base = candidate
				}
				finalName = base + tail
				suffix++
			}
			used[finalName] = true
			cp := cloneProxyMap(node)
			cp["name"] = finalName
			merged = append(merged, cp)
		}
	}
	if len(merged) > MaxTemplateNodes {
		merged = merged[:MaxTemplateNodes]
	}
	return merged, nil
}

// RenderMihomoConfigWithState renders a Mihomo config using user-maintained rules and rule-sets when initialized.
func RenderMihomoConfigWithState(profileYAML []byte, profile *Profile, settings Settings, rulesCfg RulesConfig, controllerSecret string, tsOpts TailscaleRenderOpts) ([]byte, error) {
	var entries []NamedProfileYAML
	if len(bytes.TrimSpace(profileYAML)) > 0 {
		var p Profile
		if profile != nil {
			p = *profile
		}
		entries = []NamedProfileYAML{{Profile: p, RawYAML: profileYAML}}
	}
	return RenderMihomoConfigForProfiles(entries, settings, rulesCfg, controllerSecret, tsOpts)
}

// RenderMihomoConfigForProfiles renders a Mihomo config by merging all supplied active profiles.
func RenderMihomoConfigForProfiles(entries []NamedProfileYAML, settings Settings, rulesCfg RulesConfig, controllerSecret string, tsOpts TailscaleRenderOpts) ([]byte, error) {
	norm, err := ValidateSettings(settings)
	if err != nil {
		return nil, err
	}

	var rulesPtr *RulesConfig
	if rulesCfg.Initialized {
		cp := CloneRulesConfig(rulesCfg)
		rulesPtr = &cp
	}

	var nodes []map[string]any
	if tsOpts.ProxyDisabled {
		norm.TUNEnabled = false
		norm.GatewayMode = false
		norm.SystemProxy = false
		norm.AllowLAN = false
	} else {
		nodes, err = ExtractMergedProxyNodes(entries)
		if err != nil {
			return nil, err
		}
	}

	root := make(map[string]any)
	if len(nodes) > 0 {
		root = buildTemplateConfig(nodes, rulesPtr)
	} else {
		root["rules"] = emptyProfileRules(rulesPtr, norm)
	}

	if !tsOpts.ProxyDisabled && norm.MixedPort > 0 {
		root["mixed-port"] = norm.MixedPort
	}
	allowLAN := !tsOpts.ProxyDisabled && (norm.AllowLAN || norm.GatewayMode)
	root["allow-lan"] = allowLAN
	if allowLAN {
		root["bind-address"] = "*"
	}
	root["mode"] = norm.Mode
	root["log-level"] = norm.LogLevel
	root["external-controller"] = norm.ControllerAddr
	root["geo-auto-update"] = norm.GeoAutoUpdate
	root["geo-update-interval"] = norm.GeoUpdateInterval
	if controllerSecret != "" {
		root["secret"] = controllerSecret
	} else {
		delete(root, "secret")
	}

	if _, ok := root["unified-delay"]; !ok {
		root["unified-delay"] = true
	}
	if _, ok := root["tcp-concurrent"]; !ok {
		root["tcp-concurrent"] = true
	}
	if _, ok := root["find-process-mode"]; !ok {
		root["find-process-mode"] = "strict"
	}

	profileCfg := ensureStringMap(root["profile"])
	profileCfg["store-selected"] = true
	root["profile"] = profileCfg

	tsEnabled, _ := ResolveTailscaleEffective(norm)
	if tsEnabled && norm.Mode == "direct" {
		// Mihomo's `direct` mode bypasses all `rules:`, which would break Tailscale routing.
		// Render `rule` mode with MATCH,DIRECT so non-Tailscale traffic stays 100% direct.
		root["mode"] = "rule"
		root["rules"] = []string{"MATCH,DIRECT"}
	}

	isMobile := tsOpts.AndroidMode || runtime.GOOS == "android" || runtime.GOOS == "ios"
	if isMobile {
		root["find-process-mode"] = "off"
	}
	tunScope := ResolveTUNScope(norm, len(nodes) > 0, tsEnabled, tsOpts)
	enableFullTUN := tunScope == TUNScopeFull
	enableScopedTUN := tunScope == TUNScopeTailscale
	defaultAndroidBootstrapDNS := []string{"223.5.5.5", "119.29.29.29", "1.1.1.1"}
	defaultAndroidNameserver := append([]string(nil), defaultDirectNameservers...)
	if enableFullTUN {
		gatewayActive := norm.GatewayMode && !isMobile && tsOpts.TUNFD == 0
		dnsCfg := ensureStringMap(root["dns"])
		dnsCfg["enable"] = true
		if gatewayActive {
			dnsCfg["listen"] = "0.0.0.0:53"
		} else {
			delete(dnsCfg, "listen")
		}
		if _, ok := dnsCfg["enhanced-mode"]; !ok {
			dnsCfg["enhanced-mode"] = "fake-ip"
		}
		if _, ok := dnsCfg["fake-ip-range"]; !ok {
			dnsCfg["fake-ip-range"] = "198.18.0.1/16"
		}
		dnsCfg["fake-ip-filter"] = appendUniqueStrings(toStringSlice(dnsCfg["fake-ip-filter"]), defaultFakeIPFilter()...)
		if _, ok := dnsCfg["default-nameserver"]; !ok {
			dnsCfg["default-nameserver"] = defaultAndroidBootstrapDNS
		}
		if _, ok := dnsCfg["proxy-server-nameserver"]; !ok {
			if isMobile || gatewayActive {
				dnsCfg["proxy-server-nameserver"] = defaultAndroidBootstrapDNS
			} else {
				dnsCfg["proxy-server-nameserver"] = []string{"223.5.5.5", "119.29.29.29", "1.1.1.1", "system"}
			}
		}
		if _, ok := dnsCfg["direct-nameserver"]; !ok {
			dnsCfg["direct-nameserver"] = append([]string(nil), defaultDirectNameservers...)
		}
		if _, ok := dnsCfg["nameserver"]; !ok {
			if isMobile {
				dnsCfg["nameserver"] = append([]string(nil), defaultAndroidNameserver...)
			} else if gatewayActive {
				dnsCfg["nameserver"] = []string{"223.5.5.5", "119.29.29.29", "https://dns.alidns.com/dns-query"}
			} else {
				dnsCfg["nameserver"] = []string{"223.5.5.5", "119.29.29.29", "https://dns.alidns.com/dns-query", "system"}
			}
		}
		if isMobile || gatewayActive {
			dnsCfg["default-nameserver"] = stripSystemDNS(toStringSlice(dnsCfg["default-nameserver"]), defaultAndroidBootstrapDNS)
			dnsCfg["proxy-server-nameserver"] = stripSystemDNS(toStringSlice(dnsCfg["proxy-server-nameserver"]), defaultAndroidBootstrapDNS)
			dnsCfg["direct-nameserver"] = stripSystemDNS(toStringSlice(dnsCfg["direct-nameserver"]), defaultDirectNameservers)
			if isMobile {
				dnsCfg["nameserver"] = append([]string(nil), defaultAndroidNameserver...)
			} else {
				dnsCfg["nameserver"] = stripSystemDNS(toStringSlice(dnsCfg["nameserver"]), defaultDirectNameservers)
			}
		}
		root["dns"] = dnsCfg

		if tsOpts.TUNFD > 0 {
			mtu := 9000
			if runtime.GOOS == "ios" {
				mtu = 4096
			}
			root["tun"] = map[string]any{
				"enable":                true,
				"stack":                 norm.TUNStack,
				"mtu":                   mtu,
				"file-descriptor":       tsOpts.TUNFD,
				"dns-hijack":            []string{"any:53", "tcp://any:53"},
				"auto-route":            false,
				"auto-redirect":         false,
				"auto-detect-interface": false,
				"strict-route":          false,
			}
		} else {
			tunCfg := map[string]any{
				"enable":                true,
				"stack":                 norm.TUNStack,
				"dns-hijack":            []string{"any:53", "tcp://any:53"},
				"auto-route":            true,
				"auto-redirect":         false,
				"auto-detect-interface": true,
				"strict-route":          !gatewayActive,
			}
			if gatewayActive {
				tunCfg["mtu"] = 1500
				tunCfg["endpoint-independent-nat"] = true
			}
			if !isMobile && !tsEnabled && tsOpts.ExternalTailscaleCoexist {
				tunCfg["route-exclude-address"] = []string{
					"100.64.0.0/10",
					"fd7a:115c:a1e0::/48",
					"100.100.100.100/32",
				}
				dnsCfg["fake-ip-filter"] = appendUniqueStrings(toStringSlice(dnsCfg["fake-ip-filter"]), "*.ts.net", "+.ts.net")
				root["dns"] = dnsCfg
				coexistRules := []string{
					"IP-CIDR,100.64.0.0/10,DIRECT,no-resolve",
					"IP-CIDR6,fd7a:115c:a1e0::/48,DIRECT,no-resolve",
					"IP-CIDR,100.100.100.100/32,DIRECT,no-resolve",
				}
				existingRules := toStringSlice(root["rules"])
				if len(existingRules) == 0 {
					existingRules = []string{"MATCH,DIRECT"}
				}
				root["rules"] = append(coexistRules, existingRules...)
			}
			root["tun"] = tunCfg
		}
	} else if enableScopedTUN {
		// Scoped Tailscale TUN: route only Tailscale + subnet CIDRs, never hijack default route or global DNS.
		// Use redir-host + 198.19.254.1/24 so Mihomo's derived utun IPv4 address never collides with Surge (198.18.0.0/16).
		dnsCfg := ensureStringMap(root["dns"])
		delete(dnsCfg, "listen")
		dnsCfg["enable"] = true
		dnsCfg["enhanced-mode"] = "redir-host"
		if tsOpts.TUNFD > 0 {
			dnsCfg["fake-ip-range"] = "198.18.0.1/16"
		} else {
			dnsCfg["fake-ip-range"] = ScopedTailscaleTUNRange
		}
		dnsCfg["default-nameserver"] = append([]string(nil), defaultAndroidBootstrapDNS...)
		dnsCfg["direct-nameserver"] = append([]string(nil), defaultDirectNameservers...)
		dnsCfg["nameserver"] = append([]string(nil), defaultDirectNameservers...)
		root["dns"] = dnsCfg

		if tsOpts.TUNFD > 0 {
			mtu := 9000
			if runtime.GOOS == "ios" {
				mtu = 4096
			}
			root["tun"] = map[string]any{
				"enable":                true,
				"stack":                 norm.TUNStack,
				"mtu":                   mtu,
				"file-descriptor":       tsOpts.TUNFD,
				"dns-hijack":            []string{"any:53", "tcp://any:53"},
				"auto-route":            false,
				"auto-redirect":         false,
				"auto-detect-interface": false,
				"strict-route":          false,
			}
		} else {
			root["tun"] = map[string]any{
				"enable":                true,
				"stack":                 norm.TUNStack,
				"auto-route":            true,
				"auto-redirect":         false,
				"auto-detect-interface": true,
				"strict-route":          false,
				"inet6-address":         []string{ScopedTailscaleTUNIPv6},
				"route-address":         TailscaleScopedRouteAddresses(norm.Tailscale, tsOpts.PeerRoutes),
				"dns-hijack":            []string{"100.100.100.100:53", "tcp://100.100.100.100:53"},
			}
		}
	} else {
		// Always explicitly override any tun block carried by third-party subscriptions.
		root["tun"] = map[string]any{
			"enable": false,
		}
		if rawDNS, ok := root["dns"]; ok {
			dnsCfg := ensureStringMap(rawDNS)
			delete(dnsCfg, "listen")
			root["dns"] = dnsCfg
		}
		if isMobile {
			dnsCfg := ensureStringMap(root["dns"])
			dnsCfg["enable"] = true
			if _, ok := dnsCfg["enhanced-mode"]; !ok {
				dnsCfg["enhanced-mode"] = "fake-ip"
			}
			if _, ok := dnsCfg["fake-ip-range"]; !ok {
				dnsCfg["fake-ip-range"] = "198.18.0.1/16"
			}
			dnsCfg["fake-ip-filter"] = appendUniqueStrings(toStringSlice(dnsCfg["fake-ip-filter"]), defaultFakeIPFilter()...)
			dnsCfg["default-nameserver"] = stripSystemDNS(toStringSlice(dnsCfg["default-nameserver"]), defaultAndroidBootstrapDNS)
			dnsCfg["proxy-server-nameserver"] = stripSystemDNS(toStringSlice(dnsCfg["proxy-server-nameserver"]), defaultAndroidBootstrapDNS)
			dnsCfg["direct-nameserver"] = stripSystemDNS(toStringSlice(dnsCfg["direct-nameserver"]), defaultDirectNameservers)
			dnsCfg["nameserver"] = append([]string(nil), defaultAndroidNameserver...)
			root["dns"] = dnsCfg
		}
	}

	if enableFullTUN || isMobile {
		root["sniffer"] = map[string]any{
			"enable":               true,
			"force-dns-mapping":    true,
			"parse-pure-ip":        true,
			"override-destination": true,
			"sniff": map[string]any{
				"HTTP": map[string]any{
					"ports":                []string{"80", "8080-8880"},
					"override-destination": true,
				},
				"TLS": map[string]any{
					"ports": []string{"443", "8443"},
				},
			},
			"skip-domain": []string{
				"Mijia Cloud",
				"+.push.apple.com",
				"+.ts.net",
				"+.douyin.com",
				"+.douyinvod.com",
				"+.douyincdn.com",
				"+.douyinpic.com",
				"+.douyinliving.com",
				"+.amemv.com",
				"+.snssdk.com",
				"+.bytedance.com",
				"+.bytecdntp.com",
				"+.zjcdn.com",
				"+.toutiao.com",
				"+.weixin.qq.com",
				"+.qq.com",
			},
		}
	}

	injectGatewayDeviceRules(root, norm, tsOpts)
	injectTailscaleConfig(root, norm, tsOpts)

	out, err := yaml.Marshal(root)
	if err != nil {
		return nil, fmt.Errorf("marshal mihomo config: %w", err)
	}
	return out, nil
}

// injectGatewayDeviceRules prepends per-device SRC-IP-CIDR rules in strict synchronization
// with the App's outbound work mode (rule / global / direct) while protecting private LAN access.
// Tailscale rules are prepended afterward by injectTailscaleConfig so Tailscale always takes precedence.
func injectGatewayDeviceRules(root map[string]any, norm Settings, opts TailscaleRenderOpts) {
	if opts.ProxyDisabled || len(opts.GatewayDevices) == 0 {
		return
	}
	// Follow App work mode: only apply per-device routing overrides in "rule" mode.
	// In "global" or "direct" mode, all LAN devices stay synchronized with the App's work mode.
	if norm.Mode != "rule" {
		return
	}

	validPolicies := make(map[string]bool, len(builtinRulePolicies)+32)
	for k := range builtinRulePolicies {
		validPolicies[k] = true
	}
	hasMainPolicy := false
	for _, g := range toMapSlice(root["proxy-groups"]) {
		if name := strings.TrimSpace(stringField(g["name"])); name != "" {
			validPolicies[name] = true
			if name == MainPolicy {
				hasMainPolicy = true
			}
		}
	}
	for _, p := range toMapSlice(root["proxies"]) {
		if name := strings.TrimSpace(stringField(p["name"])); name != "" {
			validPolicies[name] = true
		}
	}

	deviceRules := make([]string, 0, len(opts.GatewayDevices))
	seenIP := make(map[string]bool, len(opts.GatewayDevices))
	for _, raw := range opts.GatewayDevices {
		policy := strings.TrimSpace(raw.Policy)
		if policy == "" || strings.EqualFold(policy, "default") {
			continue
		}
		ip := net.ParseIP(strings.TrimSpace(raw.IP))
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		ipKey := ip.String()
		if seenIP[ipKey] {
			continue
		}

		targetPolicy := policy
		if !validPolicies[targetPolicy] {
			if allRegionalNames[targetPolicy] && hasMainPolicy {
				targetPolicy = MainPolicy
			} else {
				continue
			}
		}

		seenIP[ipKey] = true
		if ip.To4() != nil {
			deviceRules = append(deviceRules, fmt.Sprintf("SRC-IP-CIDR,%s/32,%s", ipKey, targetPolicy))
		} else {
			deviceRules = append(deviceRules, fmt.Sprintf("SRC-IP-CIDR,%s/128,%s", ipKey, targetPolicy))
		}
	}
	if len(deviceRules) == 0 {
		return
	}

	// Keep local LAN destinations directly reachable even when a client device is pinned to a remote region or REJECT.
	lanGuardRules := []string{
		"IP-CIDR,127.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,172.16.0.0/12,DIRECT,no-resolve",
	}

	existing := toStringSlice(root["rules"])
	if len(existing) == 0 {
		existing = []string{"MATCH,DIRECT"}
	}
	combined := make([]string, 0, len(lanGuardRules)+len(deviceRules)+len(existing))
	combined = append(combined, lanGuardRules...)
	combined = append(combined, deviceRules...)
	combined = append(combined, existing...)
	root["rules"] = combined
}

func injectTailscaleConfig(root map[string]any, settings Settings, opts TailscaleRenderOpts) {
	enabled, rawUpstream := ResolveTailscaleEffective(settings)
	if !enabled {
		return
	}

	tsCfg := settings.Tailscale
	hostname := strings.TrimSpace(tsCfg.Hostname)
	if hostname == "" {
		hostname = DefaultTailscaleHostname()
	}

	// Collect existing proxy and proxy-group names so we can resolve dialer-proxy safely without loops.
	proxies := toMapSlice(root["proxies"])
	proxyGroups := toMapSlice(root["proxy-groups"])

	validTargets := make(map[string]bool, len(proxies)+len(proxyGroups))
	for _, p := range proxies {
		if name := strings.TrimSpace(stringField(p["name"])); name != "" && name != TailscaleProxyName && name != TailscalePolicy {
			validTargets[name] = true
		}
	}
	hasMainPolicy := false
	for _, g := range proxyGroups {
		if name := strings.TrimSpace(stringField(g["name"])); name != "" && name != TailscaleProxyName && name != TailscalePolicy {
			validTargets[name] = true
			if name == MainPolicy {
				hasMainPolicy = true
			}
		}
	}

	dialerProxy := ""
	if rawUpstream != "" && !strings.EqualFold(rawUpstream, "DIRECT") {
		if validTargets[rawUpstream] {
			dialerProxy = rawUpstream
		} else if hasMainPolicy {
			dialerProxy = MainPolicy
		}
	}

	var tsProxy map[string]any
	if opts.BridgePort > 0 {
		// Bridge mode: egresscoped runs tsnet in-process and exposes a loopback SOCKS5 bridge.
		tsProxy = map[string]any{
			"name":   TailscaleProxyName,
			"type":   "socks5",
			"server": "127.0.0.1",
			"port":   opts.BridgePort,
			"udp":    true,
		}
		if dialerProxy != "" && opts.UpstreamPort > 0 {
			listeners := toMapSlice(root["listeners"])
			listeners = append(listeners, map[string]any{
				"name":   "egresscope-ts-upstream",
				"type":   "socks",
				"port":   opts.UpstreamPort,
				"listen": "127.0.0.1",
				"proxy":  dialerProxy,
			})
			root["listeners"] = listeners
		}
	} else {
		tsProxy = map[string]any{
			"name":          TailscaleProxyName,
			"type":          "tailscale",
			"state-dir":     "tailscale", // Must stay relative to Mihomo's -d <dataDir>/core home dir.
			"udp":           true,
			"accept-routes": tsCfg.AcceptRoutes,
			"accept-dns":    tsCfg.AcceptDNS,
			"hostname":      hostname,
		}
		if tsCfg.AuthKey != "" {
			tsProxy["auth-key"] = tsCfg.AuthKey
		}
		if tsCfg.ControlURL != "" {
			tsProxy["control-url"] = tsCfg.ControlURL
		}
		if tsCfg.ExitNode != "" {
			tsProxy["exit-node"] = tsCfg.ExitNode
			if tsCfg.ExitNodeAllowLAN {
				tsProxy["exit-node-allow-lan-access"] = true
			}
		}
		if tsCfg.Ephemeral {
			tsProxy["ephemeral"] = true
		}
		if dialerProxy != "" {
			tsProxy["dialer-proxy"] = dialerProxy
		}
	}

	proxies = append(proxies, tsProxy)
	root["proxies"] = proxies

	tsGroup := map[string]any{
		"name":    TailscalePolicy,
		"type":    "select",
		"proxies": []string{TailscaleProxyName, "DIRECT"},
	}
	// Insert right after ManualPolicy when present, else prepend.
	inserted := false
	for i, g := range proxyGroups {
		if stringField(g["name"]) == ManualPolicy {
			next := make([]map[string]any, 0, len(proxyGroups)+1)
			next = append(next, proxyGroups[:i+1]...)
			next = append(next, tsGroup)
			next = append(next, proxyGroups[i+1:]...)
			proxyGroups = next
			inserted = true
			break
		}
	}
	if !inserted {
		proxyGroups = append([]map[string]any{tsGroup}, proxyGroups...)
	}
	root["proxy-groups"] = proxyGroups

	// Prepend Tailscale routing rules above regular rule-sets.
	tsRules := []string{
		"DOMAIN-SUFFIX,ts.net," + TailscalePolicy,
		"IP-CIDR,100.64.0.0/10," + TailscalePolicy + ",no-resolve",
		"IP-CIDR6,fd7a:115c:a1e0::/48," + TailscalePolicy + ",no-resolve",
	}
	seenRoute := map[string]bool{
		"ts.net":              true,
		"100.64.0.0/10":       true,
		"fd7a:115c:a1e0::/48": true,
	}
	magicSuffix := strings.ToLower(strings.Trim(strings.TrimSpace(opts.MagicDNSSuffix), "."))
	if magicSuffix != "" && !seenRoute[magicSuffix] {
		seenRoute[magicSuffix] = true
		tsRules = append(tsRules, "DOMAIN-SUFFIX,"+magicSuffix+","+TailscalePolicy)
	}
	for _, entry := range append(append([]string(nil), opts.PeerRoutes...), tsCfg.ExtraRoutes...) {
		key := strings.ToLower(strings.TrimSpace(entry))
		if key == "" || seenRoute[key] {
			continue
		}
		seenRoute[key] = true
		if rule := formatTailscaleRouteRule(entry); rule != "" {
			tsRules = append(tsRules, rule)
		}
	}
	existingRules := toStringSlice(root["rules"])
	if len(existingRules) == 0 {
		existingRules = []string{"MATCH,DIRECT"}
	}
	root["rules"] = append(tsRules, existingRules...)

	// Wire MagicDNS and Fake-IP exclusions into Mihomo DNS when DNS is enabled.
	if dnsRaw, ok := root["dns"]; ok {
		dnsCfg := ensureStringMap(dnsRaw)
		if enabledVal, ok := dnsCfg["enable"].(bool); ok && enabledVal {
			if tsCfg.AcceptDNS {
				policy := ensureStringMap(dnsCfg["nameserver-policy"])
				magicNS := "100.100.100.100"
				if opts.BridgePort > 0 && opts.DNSPort > 0 {
					magicNS = fmt.Sprintf("127.0.0.1:%d", opts.DNSPort)
				}
				policy["+.ts.net"] = magicNS
				if magicSuffix != "" && magicSuffix != "ts.net" {
					policy["+."+magicSuffix] = magicNS
				}
				dnsCfg["nameserver-policy"] = policy
			}

			fakeIPAdds := []string{"*.ts.net", "+.ts.net"}
			if magicSuffix != "" && magicSuffix != "ts.net" {
				fakeIPAdds = append(fakeIPAdds, "*."+magicSuffix, "+."+magicSuffix)
			}
			if tsCfg.ControlURL != "" {
				if parsed, err := url.Parse(tsCfg.ControlURL); err == nil {
					host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
					if host != "" && net.ParseIP(host) == nil {
						fakeIPAdds = append(fakeIPAdds, host)
					}
				}
			}
			dnsCfg["fake-ip-filter"] = appendUniqueStrings(toStringSlice(dnsCfg["fake-ip-filter"]), fakeIPAdds...)
			root["dns"] = dnsCfg
		}
	}

	if snifferRaw, ok := root["sniffer"]; ok && magicSuffix != "" && magicSuffix != "ts.net" {
		snifferCfg := ensureStringMap(snifferRaw)
		snifferCfg["skip-domain"] = appendUniqueStrings(toStringSlice(snifferCfg["skip-domain"]), "+."+magicSuffix)
		root["sniffer"] = snifferCfg
	}
}

func stripSystemDNS(entries, fallback []string) []string {
	out := make([]string, 0, len(entries))
	for _, item := range entries {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || strings.EqualFold(trimmed, "system") {
			continue
		}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		out = make([]string, len(fallback))
		copy(out, fallback)
	}
	return out
}

func appendUniqueStrings(existing []string, additions ...string) []string {
	seen := make(map[string]bool, len(existing)+len(additions))
	out := make([]string, 0, len(existing)+len(additions))
	for _, item := range existing {
		trimmed := strings.TrimSpace(item)
		key := strings.ToLower(trimmed)
		if trimmed == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	for _, item := range additions {
		trimmed := strings.TrimSpace(item)
		key := strings.ToLower(trimmed)
		if trimmed == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}

func formatTailscaleRouteRule(entry string) string {
	trimmed := strings.TrimSpace(entry)
	if trimmed == "" {
		return ""
	}
	if _, ipNet, err := net.ParseCIDR(trimmed); err == nil && ipNet != nil {
		if strings.Contains(trimmed, ":") {
			return "IP-CIDR6," + trimmed + "," + TailscalePolicy + ",no-resolve"
		}
		return "IP-CIDR," + trimmed + "," + TailscalePolicy + ",no-resolve"
	}
	if ip := net.ParseIP(trimmed); ip != nil {
		if ip.To4() != nil {
			return "IP-CIDR," + ip.String() + "/32," + TailscalePolicy + ",no-resolve"
		}
		return "IP-CIDR6," + ip.String() + "/128," + TailscalePolicy + ",no-resolve"
	}
	return "DOMAIN-SUFFIX," + trimmed + "," + TailscalePolicy
}

func emptyProfileRules(rulesCfg *RulesConfig, settings Settings) []string {
	if rulesCfg == nil || !rulesCfg.Initialized {
		return []string{"MATCH,DIRECT"}
	}
	var before, after []string
	for _, cr := range rulesCfg.CustomRules {
		if !cr.Enabled {
			continue
		}
		norm, err := ValidateCustomRule(cr)
		if err != nil {
			continue
		}
		parsed := ParseRuleContent(norm.Content)
		if !parsed.Valid {
			continue
		}
		allowed := builtinRulePolicies[parsed.Policy] || (settings.Tailscale.Enabled && parsed.Policy == TailscalePolicy)
		if !allowed {
			continue
		}
		if norm.Placement == "after" {
			after = append(after, norm.Content)
		} else {
			before = append(before, norm.Content)
		}
	}
	out := make([]string, 0, len(before)+len(after)+1)
	out = append(out, before...)
	out = append(out, after...)
	out = append(out, "MATCH,DIRECT")
	return out
}

func toMapSlice(v any) []map[string]any {
	switch s := v.(type) {
	case []map[string]any:
		out := make([]map[string]any, len(s))
		copy(out, s)
		return out
	case []any:
		out := make([]map[string]any, 0, len(s))
		for _, item := range s {
			if m := ensureStringMap(item); len(m) > 0 {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func toStringSlice(v any) []string {
	switch s := v.(type) {
	case []string:
		out := make([]string, len(s))
		copy(out, s)
		return out
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if str := strings.TrimSpace(stringField(item)); str != "" {
				out = append(out, str)
			}
		}
		return out
	default:
		return nil
	}
}

func ensureStringMap(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[fmt.Sprint(k)] = val
		}
		return out
	default:
		return make(map[string]any)
	}
}
