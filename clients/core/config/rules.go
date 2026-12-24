package config

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// CustomRule represents one user-defined Mihomo rule entry.
type CustomRule struct {
	ID        string `json:"id"`
	Enabled   bool   `json:"enabled"`
	Content   string `json:"content"`
	Placement string `json:"placement"` // "before" (above rule-sets) or "after" (below rule-sets)
	Note      string `json:"note,omitempty"`
}

// CurrentRuleCatalogVersion tracks the schema/content version of the built-in default rule-set catalog.
const CurrentRuleCatalogVersion = 3

// RuleSet represents an ordered remote HTTP rule-provider entry.
type RuleSet struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Policy    string `json:"policy"`
	Enabled   bool   `json:"enabled"`
	Interval  int    `json:"interval"`
	Behavior  string `json:"behavior"` // "classical" | "domain" | "ipcidr"
	Format    string `json:"format"`   // "text" | "yaml" | "mrs"
	NoResolve bool   `json:"noResolve,omitempty"`
}

// RulesConfig persists user-maintained custom rules and ordered rule-sets.
type RulesConfig struct {
	Initialized    bool         `json:"initialized"`
	CatalogVersion int          `json:"catalogVersion,omitempty"`
	CustomRules    []CustomRule `json:"customRules"`
	RuleSets       []RuleSet    `json:"ruleSets"`
}

// ParsedRule holds the structured fields extracted from a Mihomo rule expression.
type ParsedRule struct {
	Type      string `json:"type"`
	Payload   string `json:"payload"`
	Policy    string `json:"policy"`
	NoResolve bool   `json:"noResolve"`
	Valid     bool   `json:"valid"`
}

// RulesSummary provides lightweight counts for the daemon status payload and sidebar badges.
type RulesSummary struct {
	CustomCount         int `json:"customCount"`
	EnabledCustomCount  int `json:"enabledCustomCount"`
	RuleSetCount        int `json:"ruleSetCount"`
	EnabledRuleSetCount int `json:"enabledRuleSetCount"`
}

var allowedCustomRuleTypes = map[string]bool{
	"DOMAIN":         true,
	"DOMAIN-SUFFIX":  true,
	"DOMAIN-KEYWORD": true,
	"DOMAIN-REGEX":   true,
	"GEOSITE":        true,
	"IP-CIDR":        true,
	"IP-CIDR6":       true,
	"SRC-IP-CIDR":    true,
	"GEOIP":          true,
	"DST-PORT":       true,
	"SRC-PORT":       true,
	"PROCESS-NAME":   true,
	"PROCESS-PATH":   true,
	"NETWORK":        true,
}

var builtinRulePolicies = map[string]bool{
	"DIRECT":      true,
	"REJECT":      true,
	"REJECT-DROP": true,
	"PASS":        true,
}

// DefaultRuleSets returns a fresh copy of the embedded default rule-set catalog.
func DefaultRuleSets() []RuleSet {
	out := make([]RuleSet, 0, len(defaultRuleSets))
	for _, spec := range defaultRuleSets {
		interval := spec.Interval
		if interval < 300 {
			interval = 86400
		}
		behavior := strings.TrimSpace(spec.Behavior)
		if behavior == "" {
			behavior = "classical"
		}
		format := strings.TrimSpace(spec.Format)
		if format == "" {
			format = "text"
		}
		enabled := true
		if spec.Enabled != nil {
			enabled = *spec.Enabled
		}
		out = append(out, RuleSet{
			ID:        strings.TrimSpace(spec.ID),
			Name:      strings.TrimSpace(spec.Name),
			URL:       strings.TrimSpace(spec.URL),
			Policy:    strings.TrimSpace(spec.Policy),
			Enabled:   enabled,
			Interval:  interval,
			Behavior:  behavior,
			Format:    format,
			NoResolve: spec.NoResolve,
		})
	}
	return out
}

// DefaultRulesConfig returns an initialized default RulesConfig seeded with built-in rule-sets.
func DefaultRulesConfig() RulesConfig {
	return RulesConfig{
		Initialized:    true,
		CatalogVersion: CurrentRuleCatalogVersion,
		CustomRules:    []CustomRule{},
		RuleSets:       DefaultRuleSets(),
	}
}

// IsUnmodifiedLegacyV1RuleSets reports whether sets consists solely of non-empty legacy v1 default entries.
func IsUnmodifiedLegacyV1RuleSets(sets []RuleSet) bool {
	if len(sets) == 0 {
		return false
	}
	for _, rs := range sets {
		if !strings.HasPrefix(strings.TrimSpace(rs.ID), "legacy-") {
			return false
		}
	}
	return true
}

// IsUnmodifiedManagedRuleSets reports whether sets consists solely of non-empty built-in managed entries
// (legacy v1 or v2 defaults) so catalog upgrades can safely refresh unmodified installations.
func IsUnmodifiedManagedRuleSets(sets []RuleSet) bool {
	if len(sets) == 0 {
		return false
	}
	for _, rs := range sets {
		id := strings.TrimSpace(rs.ID)
		if !strings.HasPrefix(id, "legacy-") && !strings.HasPrefix(id, "v2-") {
			return false
		}
	}
	return true
}

// CloneRulesConfig returns a deep copy of rc with non-nil slices.
func CloneRulesConfig(rc RulesConfig) RulesConfig {
	out := RulesConfig{
		Initialized:    rc.Initialized,
		CatalogVersion: rc.CatalogVersion,
		CustomRules:    make([]CustomRule, len(rc.CustomRules)),
		RuleSets:       make([]RuleSet, len(rc.RuleSets)),
	}
	copy(out.CustomRules, rc.CustomRules)
	copy(out.RuleSets, rc.RuleSets)
	return out
}

// SummarizeRules computes lightweight counts for status responses.
func SummarizeRules(rc RulesConfig) RulesSummary {
	s := RulesSummary{
		CustomCount:  len(rc.CustomRules),
		RuleSetCount: len(rc.RuleSets),
	}
	for _, r := range rc.CustomRules {
		if r.Enabled {
			s.EnabledCustomCount++
		}
	}
	for _, rs := range rc.RuleSets {
		if rs.Enabled {
			s.EnabledRuleSetCount++
		}
	}
	return s
}

// RuleProviderID computes the deterministic Mihomo rule-provider key for a rule-set.
func RuleProviderID(rs RuleSet) string {
	idSrc := strings.TrimSpace(rs.ID)
	if idSrc == "" {
		idSrc = strings.TrimSpace(rs.URL)
	}
	sum := sha1.Sum([]byte(idSrc))
	return "egresscope-" + hex.EncodeToString(sum[:])[:12]
}

// ParseRuleContent parses a single Mihomo rule expression into structured fields.
func ParseRuleContent(raw string) ParsedRule {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChar(trimmed) {
		return ParsedRule{}
	}
	parts := strings.Split(trimmed, ",")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		cleaned = append(cleaned, strings.TrimSpace(p))
	}
	if len(cleaned) < 2 {
		return ParsedRule{}
	}
	ruleType := strings.ToUpper(cleaned[0])
	if ruleType == "MATCH" {
		return ParsedRule{
			Type:   "MATCH",
			Policy: cleaned[1],
			Valid:  cleaned[1] != "",
		}
	}
	if len(cleaned) < 3 {
		return ParsedRule{Type: ruleType}
	}
	payload := cleaned[1]
	policy := cleaned[2]
	noResolve := false
	for _, opt := range cleaned[3:] {
		if strings.EqualFold(opt, "no-resolve") {
			noResolve = true
		}
	}
	return ParsedRule{
		Type:      ruleType,
		Payload:   payload,
		Policy:    policy,
		NoResolve: noResolve,
		Valid:     ruleType != "" && payload != "" && policy != "",
	}
}

// ValidateCustomRule validates and normalizes a user-defined custom rule.
func ValidateCustomRule(r CustomRule) (CustomRule, error) {
	r.ID = strings.TrimSpace(r.ID)
	r.Content = strings.TrimSpace(r.Content)
	r.Note = strings.TrimSpace(r.Note)
	r.Placement = strings.ToLower(strings.TrimSpace(r.Placement))
	if r.Placement == "" {
		r.Placement = "before"
	}
	if r.Placement != "before" && r.Placement != "after" {
		return CustomRule{}, fmt.Errorf("无效的规则位置 %q：仅支持 before 或 after", r.Placement)
	}
	if r.Content == "" {
		return CustomRule{}, errors.New("规则内容不能为空")
	}
	if hasControlChar(r.Content) || hasControlChar(r.Note) {
		return CustomRule{}, errors.New("规则内容或备注包含非法控制字符")
	}

	parts := strings.Split(r.Content, ",")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		cleaned = append(cleaned, strings.TrimSpace(p))
	}
	if len(cleaned) < 3 {
		return CustomRule{}, errors.New("规则格式不完整，需为「类型,匹配内容,目标策略」，例如 DOMAIN-SUFFIX,example.com,DIRECT")
	}
	ruleType := strings.ToUpper(cleaned[0])
	if ruleType == "MATCH" {
		return CustomRule{}, errors.New("自定义规则不能使用 MATCH，否则会遮蔽后续规则")
	}
	if ruleType == "RULE-SET" {
		return CustomRule{}, errors.New("远程规则集请在「规则集」标签页中管理")
	}
	if !allowedCustomRuleTypes[ruleType] {
		return CustomRule{}, fmt.Errorf("不支持的规则类型 %q", ruleType)
	}

	payload := cleaned[1]
	policy := cleaned[2]
	if payload == "" {
		return CustomRule{}, errors.New("匹配内容不能为空")
	}
	if policy == "" {
		return CustomRule{}, errors.New("目标策略不能为空")
	}

	switch ruleType {
	case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR":
		if _, ipNet, err := net.ParseCIDR(payload); err == nil && ipNet != nil {
			if ruleType == "IP-CIDR" && strings.Contains(payload, ":") {
				return CustomRule{}, fmt.Errorf("IP-CIDR 需填写 IPv4 网段：%q（IPv6 请使用 IP-CIDR6）", payload)
			}
			if ruleType == "IP-CIDR6" && !strings.Contains(payload, ":") {
				return CustomRule{}, fmt.Errorf("IP-CIDR6 需填写 IPv6 网段：%q", payload)
			}
		} else if ip := net.ParseIP(payload); ip != nil {
			if v4 := ip.To4(); v4 != nil {
				if ruleType == "IP-CIDR6" {
					return CustomRule{}, fmt.Errorf("IP-CIDR6 需填写 IPv6 地址：%q", payload)
				}
				payload = v4.String() + "/32"
			} else {
				if ruleType == "IP-CIDR" {
					return CustomRule{}, fmt.Errorf("IP-CIDR 需填写 IPv4 地址：%q（IPv6 请使用 IP-CIDR6）", payload)
				}
				payload = ip.String() + "/128"
			}
		} else {
			return CustomRule{}, fmt.Errorf("无效的 IP 或 CIDR：%q", payload)
		}
	case "DST-PORT", "SRC-PORT":
		if err := validatePortSpec(payload); err != nil {
			return CustomRule{}, err
		}
	}

	extras := make([]string, 0, len(cleaned)-3)
	seenExtra := make(map[string]bool)
	for _, opt := range cleaned[3:] {
		if opt == "" {
			continue
		}
		lower := strings.ToLower(opt)
		if lower != "no-resolve" && lower != "src" {
			return CustomRule{}, fmt.Errorf("不支持的规则附加参数 %q（仅支持 no-resolve 或 src）", opt)
		}
		if !seenExtra[lower] {
			seenExtra[lower] = true
			extras = append(extras, lower)
		}
	}

	rebuilt := append([]string{ruleType, payload, policy}, extras...)
	r.Content = strings.Join(rebuilt, ",")
	return r, nil
}

func validatePortSpec(spec string) error {
	for _, seg := range strings.Split(spec, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			return fmt.Errorf("无效端口规格 %q", spec)
		}
		if strings.Contains(seg, "-") {
			bounds := strings.Split(seg, "-")
			if len(bounds) != 2 {
				return fmt.Errorf("无效端口范围 %q", seg)
			}
			a, errA := strconv.Atoi(strings.TrimSpace(bounds[0]))
			b, errB := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if errA != nil || errB != nil || a < 1 || b < 1 || a > 65535 || b > 65535 || a > b {
				return fmt.Errorf("无效端口范围 %q", seg)
			}
		} else {
			p, err := strconv.Atoi(seg)
			if err != nil || p < 1 || p > 65535 {
				return fmt.Errorf("无效端口号 %q", seg)
			}
		}
	}
	return nil
}

// ValidateRuleSet validates and normalizes a remote HTTP rule-set entry.
func ValidateRuleSet(rs RuleSet) (RuleSet, error) {
	rs.ID = strings.TrimSpace(rs.ID)
	rs.Name = strings.TrimSpace(rs.Name)
	rs.URL = strings.TrimSpace(rs.URL)
	rs.Policy = strings.TrimSpace(rs.Policy)
	rs.Behavior = strings.ToLower(strings.TrimSpace(rs.Behavior))
	rs.Format = strings.ToLower(strings.TrimSpace(rs.Format))

	if rs.Name == "" {
		return RuleSet{}, errors.New("规则集名称不能为空")
	}
	if hasControlChar(rs.Name) || hasControlChar(rs.URL) || hasControlChar(rs.Policy) {
		return RuleSet{}, errors.New("规则集字段包含非法控制字符")
	}
	parsed, err := url.Parse(rs.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return RuleSet{}, fmt.Errorf("规则集远程地址无效：%q（仅支持 http:// 或 https://）", rs.URL)
	}
	if rs.Policy == "" {
		return RuleSet{}, errors.New("规则集目标策略不能为空")
	}
	if rs.Interval == 0 {
		rs.Interval = 86400
	}
	if rs.Interval < 300 {
		return RuleSet{}, errors.New("更新周期不能少于 300 秒")
	}
	if rs.Behavior == "" {
		rs.Behavior = "classical"
	}
	if rs.Behavior != "classical" && rs.Behavior != "domain" && rs.Behavior != "ipcidr" {
		return RuleSet{}, fmt.Errorf("无效的规则集类型 %q（支持 classical / domain / ipcidr）", rs.Behavior)
	}
	if rs.Format == "" {
		rs.Format = "text"
	}
	if rs.Format != "text" && rs.Format != "yaml" && rs.Format != "mrs" {
		return RuleSet{}, fmt.Errorf("无效的规则集格式 %q（支持 text / yaml / mrs）", rs.Format)
	}
	if rs.Format == "mrs" && rs.Behavior == "classical" {
		return RuleSet{}, errors.New("MRS 格式不支持 classical 类型，请改为 domain 或 ipcidr")
	}
	return rs, nil
}

// AvailablePolicies returns the ordered list of selectable target policies for rules and rule-sets.
func AvailablePolicies(profileYAML []byte, settings Settings) []string {
	var nodes []map[string]any
	if trimmed := bytes.TrimSpace(profileYAML); len(trimmed) > 0 {
		if extracted, err := ExtractProxyNodes(trimmed); err == nil {
			nodes = extracted
		}
	}
	return AvailablePoliciesFromNodes(nodes, settings)
}

// AvailablePoliciesForProfiles returns selectable target policies across one or more active profiles.
func AvailablePoliciesForProfiles(entries []NamedProfileYAML, settings Settings) []string {
	nodes, err := ExtractMergedProxyNodes(entries)
	if err != nil {
		nodes = nil
	}
	return AvailablePoliciesFromNodes(nodes, settings)
}

// AvailablePoliciesFromNodes returns the ordered list of selectable target policies for the supplied nodes.
func AvailablePoliciesFromNodes(nodes []map[string]any, settings Settings) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, 32)
	add := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}

	if len(nodes) > 0 {
		add(MainPolicy)
		add(DirectPolicy)
		add(RejectPolicy)
		add(ManualPolicy)
		if settings.Tailscale.Enabled {
			add(TailscalePolicy)
		}
		buckets := groupNodesByRegion(nodes)
		for _, b := range buckets {
			add(RegionPolicyName(b.region))
		}
		for _, svc := range ServicePolicies {
			add(svc)
		}
		add(CleanPolicy)
		add(FinalPolicy)
	} else if settings.Tailscale.Enabled {
		add(TailscalePolicy)
	}

	add("DIRECT")
	add("REJECT")
	return out
}

// ValidateRulesAgainstConfig verifies that enabled custom rules and rule-sets reference valid policies
// given the current active profile and Tailscale settings.
func ValidateRulesAgainstConfig(rules RulesConfig, profileYAML []byte, settings Settings) error {
	var nodes []map[string]any
	if trimmed := bytes.TrimSpace(profileYAML); len(trimmed) > 0 {
		if extracted, err := ExtractProxyNodes(trimmed); err == nil {
			nodes = extracted
		}
	}
	return ValidateRulesAgainstNodes(rules, nodes, settings)
}

// ValidateRulesAgainstProfiles verifies enabled custom rules and rule-sets against one or more active profiles.
func ValidateRulesAgainstProfiles(rules RulesConfig, entries []NamedProfileYAML, settings Settings) error {
	nodes, err := ExtractMergedProxyNodes(entries)
	if err != nil {
		nodes = nil
	}
	return ValidateRulesAgainstNodes(rules, nodes, settings)
}

// ValidateRulesAgainstNodes verifies that enabled custom rules and rule-sets reference valid policies
// given the current merged proxy nodes and Tailscale settings.
func ValidateRulesAgainstNodes(rules RulesConfig, nodes []map[string]any, settings Settings) error {
	validPolicies := make(map[string]bool, len(builtinRulePolicies)+64)
	for k := range builtinRulePolicies {
		validPolicies[k] = true
	}
	if settings.Tailscale.Enabled {
		validPolicies[TailscalePolicy] = true
		validPolicies[TailscaleProxyName] = true
	}

	hasNodes := len(nodes) > 0
	if hasNodes {
		for _, name := range []string{MainPolicy, ManualPolicy, DirectPolicy, RejectPolicy, CleanPolicy, FinalPolicy} {
			validPolicies[name] = true
		}
		for _, svc := range ServicePolicies {
			validPolicies[svc] = true
		}
		for _, b := range groupNodesByRegion(nodes) {
			pol := RegionPolicyName(b.region)
			validPolicies[pol] = true
			validPolicies[pol+"智能"] = true
			validPolicies[pol+"最佳"] = true
			validPolicies[pol+"均衡"] = true
		}
		for _, n := range nodes {
			if name := strings.TrimSpace(stringField(n["name"])); name != "" {
				validPolicies[name] = true
			}
		}
	} else {
		// Allow canonical template group names to be saved even before a subscription is imported.
		for _, name := range []string{MainPolicy, ManualPolicy, DirectPolicy, RejectPolicy, CleanPolicy, FinalPolicy} {
			validPolicies[name] = true
		}
		for _, svc := range ServicePolicies {
			validPolicies[svc] = true
		}
		for rp := range allRegionalNames {
			validPolicies[rp] = true
		}
	}

	for _, cr := range rules.CustomRules {
		norm, err := ValidateCustomRule(cr)
		if err != nil {
			return err
		}
		if !norm.Enabled {
			continue
		}
		parsed := ParseRuleContent(norm.Content)
		if !validPolicies[parsed.Policy] {
			return fmt.Errorf("自定义规则 %q 引用了不存在的目标策略 %q", norm.Content, parsed.Policy)
		}
	}

	for _, rs := range rules.RuleSets {
		norm, err := ValidateRuleSet(rs)
		if err != nil {
			return err
		}
		if !norm.Enabled {
			continue
		}
		// Regional policy names safely fall back to MainPolicy when absent in a profile.
		if !validPolicies[norm.Policy] && !allRegionalNames[norm.Policy] {
			return fmt.Errorf("规则集「%s」引用了不存在的目标策略 %q", norm.Name, norm.Policy)
		}
	}
	return nil
}
