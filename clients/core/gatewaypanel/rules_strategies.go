package gatewaypanel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
	"gopkg.in/yaml.v3"
)

// ============================================================================
// Rule Parser (rp* — parity with clients/docker/server/rule_parser.py)
// ============================================================================

var rpRuleOptions = map[string]bool{
	"no-resolve": true,
}

var rpRuleTypeAliases = map[string]string{
	"RULESET":       "RULE-SET",
	"DOMAIN":        "DOMAIN",
	"DOMAINSUFFIX":  "DOMAIN-SUFFIX",
	"DOMAINKEYWORD": "DOMAIN-KEYWORD",
	"DOMAINREGEX":   "DOMAIN-REGEX",
	"GEOSITE":       "GEOSITE",
	"GEOIP":         "GEOIP",
	"IPCIDR":        "IP-CIDR",
	"IPCIDR6":       "IP-CIDR6",
	"SRCIPCIDR":     "SRC-IP-CIDR",
	"DSTPORT":       "DST-PORT",
	"SRCPORT":       "SRC-PORT",
	"PROCESSNAME":   "PROCESS-NAME",
	"PROCESSPATH":   "PROCESS-PATH",
	"NETWORK":       "NETWORK",
	"MATCH":         "MATCH",
	"AND":           "AND",
	"OR":            "OR",
	"NOT":           "NOT",
}

var rpRuleTypeLabels = map[string]string{
	"RULE-SET":       "规则集",
	"DOMAIN":         "域名",
	"DOMAIN-SUFFIX":  "域名后缀",
	"DOMAIN-KEYWORD": "域名关键词",
	"DOMAIN-REGEX":   "域名正则",
	"GEOSITE":        "GeoSite",
	"GEOIP":          "GeoIP",
	"IP-CIDR":        "目标网段",
	"IP-CIDR6":       "IPv6 网段",
	"SRC-IP-CIDR":    "来源网段",
	"DST-PORT":       "目标端口",
	"SRC-PORT":       "来源端口",
	"PROCESS-NAME":   "进程名称",
	"PROCESS-PATH":   "进程路径",
	"NETWORK":        "网络类型",
	"MATCH":          "最终匹配",
}

var rpNonAlnumRe = regexp.MustCompile(`[^A-Za-z0-9]+`)

type rpParsedRule struct {
	Type    string   `json:"type"`
	Matcher string   `json:"matcher"`
	Policy  string   `json:"policy"`
	Options []string `json:"options"`
}

// rpRuleParts splits a Mihomo rule without breaking commas inside logical expressions or quotes.
func rpRuleParts(content string) []string {
	parts := make([]string, 0, 4)
	start := 0
	depth := 0
	var quoteChar byte
	escaped := false

	for i := 0; i < len(content); i++ {
		ch := content[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if quoteChar != 0 {
			if ch == quoteChar {
				quoteChar = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quoteChar = ch
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(content[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(content[start:]))
	return parts
}

func rpParseRule(content string) rpParsedRule {
	parts := rpRuleParts(content)
	ruleType := "UNKNOWN"
	if len(parts) > 0 && parts[0] != "" {
		ruleType = strings.ToUpper(parts[0])
	}
	optionStart := len(parts)
	for optionStart > 1 && rpRuleOptions[strings.ToLower(parts[optionStart-1])] {
		optionStart--
	}
	policyIndex := optionStart - 1
	policy := ""
	if policyIndex >= 1 {
		policy = parts[policyIndex]
	}
	matcher := ""
	if policyIndex > 1 {
		matcher = strings.Join(parts[1:policyIndex], ",")
	}
	options := make([]string, 0, len(parts)-optionStart)
	if optionStart < len(parts) {
		options = append(options, parts[optionStart:]...)
	}
	return rpParsedRule{
		Type:    ruleType,
		Matcher: matcher,
		Policy:  policy,
		Options: options,
	}
}

func rpCanonicalRuleType(value string) string {
	raw := strings.ToUpper(rpNonAlnumRe.ReplaceAllString(value, ""))
	if alias, ok := rpRuleTypeAliases[raw]; ok {
		return alias
	}
	if strings.TrimSpace(value) == "" {
		return "UNKNOWN"
	}
	return strings.ToUpper(value)
}

// ============================================================================
// RuleWorkspace (rw* — parity with RuleWorkspace in clients/docker/server/main.py)
// ============================================================================

var rwBuiltinPolicies = map[string]bool{
	"DIRECT":      true,
	"REJECT":      true,
	"REJECT-DROP": true,
	"PASS":        true,
}

var rwFakeIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("fc00::/7"),
}

type rwValidationError struct {
	msg string
}

func (e *rwValidationError) Error() string { return e.msg }

type rwNotFoundError struct {
	msg string
}

func (e *rwNotFoundError) Error() string { return e.msg }

type rwRuleSet struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Policy    string `json:"policy"`
	Enabled   bool   `json:"enabled"`
	Interval  int    `json:"interval"`
	Behavior  string `json:"behavior"`
	Format    string `json:"format"`
	NoResolve bool   `json:"noResolve,omitempty"`
}

func (r *rwRuleSet) UnmarshalJSON(data []byte) error {
	type alias rwRuleSet
	aux := struct {
		*alias
		Enabled  *bool   `json:"enabled"`
		Interval *int    `json:"interval"`
		Behavior *string `json:"behavior"`
		Format   *string `json:"format"`
	}{
		alias: (*alias)(r),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.Enabled != nil {
		r.Enabled = *aux.Enabled
	} else {
		r.Enabled = true
	}
	if aux.Interval != nil && *aux.Interval > 0 {
		r.Interval = *aux.Interval
	} else {
		r.Interval = 86400
	}
	if aux.Behavior != nil && strings.TrimSpace(*aux.Behavior) != "" {
		r.Behavior = strings.TrimSpace(*aux.Behavior)
	} else {
		r.Behavior = "classical"
	}
	if aux.Format != nil && strings.TrimSpace(*aux.Format) != "" {
		r.Format = strings.TrimSpace(*aux.Format)
	} else {
		r.Format = "text"
	}
	return nil
}

func (r rwRuleSet) toMap(includeProviderID bool, providerID string) map[string]any {
	m := map[string]any{
		"id":       r.ID,
		"name":     r.Name,
		"url":      r.URL,
		"policy":   r.Policy,
		"enabled":  r.Enabled,
		"interval": r.Interval,
		"behavior": r.Behavior,
		"format":   r.Format,
	}
	if r.NoResolve {
		m["noResolve"] = true
	}
	if includeProviderID {
		m["providerId"] = providerID
	}
	return m
}

type rwCustomRule struct {
	ID        string `json:"id"`
	Enabled   bool   `json:"enabled"`
	Content   string `json:"content"`
	Placement string `json:"placement"`
	Note      string `json:"note"`
}

func (c *rwCustomRule) UnmarshalJSON(data []byte) error {
	type alias rwCustomRule
	aux := struct {
		*alias
		Enabled   *bool   `json:"enabled"`
		Placement *string `json:"placement"`
	}{
		alias: (*alias)(c),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.Enabled != nil {
		c.Enabled = *aux.Enabled
	} else {
		c.Enabled = true
	}
	if aux.Placement != nil && *aux.Placement == "after" {
		c.Placement = "after"
	} else {
		c.Placement = "before"
	}
	return nil
}

func (c rwCustomRule) toParsedMap(index int, includeIndex bool) map[string]any {
	parsed := rpParseRule(c.Content)
	placement := c.Placement
	if placement != "after" {
		placement = "before"
	}
	m := map[string]any{
		"id":        c.ID,
		"enabled":   c.Enabled,
		"content":   c.Content,
		"placement": placement,
		"note":      c.Note,
		"type":      parsed.Type,
		"matcher":   parsed.Matcher,
		"policy":    parsed.Policy,
		"options":   parsed.Options,
	}
	if includeIndex {
		m["index"] = index
	}
	return m
}

type rwWorkspaceDoc struct {
	Version         int            `json:"version"`
	Revision        int            `json:"revision"`
	AppliedRevision int            `json:"appliedRevision"`
	AppliedAt       *int64         `json:"appliedAt,omitempty"`
	CreatedAt       int64          `json:"createdAt"`
	UpdatedAt       int64          `json:"updatedAt"`
	RuleSets        []rwRuleSet    `json:"ruleSets"`
	CustomRules     []rwCustomRule `json:"customRules"`
	FallbackRules   []string       `json:"fallbackRules"`
}

type rwMatchKey struct {
	ruleType string
	matcher  string
}

// RuleMatchEntry stores classification metadata for one managed or fallback rule.
type RuleMatchEntry struct {
	Label       string
	Source      string
	SourceID    string
	SourceLabel string
	Detail      string
}

// RuleMatchCatalog caches compiled rule lookup tables for fast connection attribution.
type RuleMatchCatalog struct {
	Providers map[string]RuleMatchEntry
	Custom    map[rwMatchKey]RuleMatchEntry
	Fallback  map[rwMatchKey]RuleMatchEntry
}

// RuleWorkspace manages managed-rules.json, compiles mihomo-managed.yaml, and hot-reloads Mihomo.
type RuleWorkspace struct {
	settings   Settings
	db         *DB
	bridge     *CoreBridge
	nodeSource GatewayNodeSource
	health     HealthProber

	path                string
	appliedSnapshotPath string

	applyMu    sync.Mutex
	mutationMu sync.Mutex
	depsMu     sync.RWMutex
	errMu      sync.RWMutex
	lastError  *string
}

var _ RuleWorkspaceHooks = (*RuleWorkspace)(nil)

// NewRuleWorkspace creates a persistent RuleWorkspace bound to Settings.DataDir.
func NewRuleWorkspace(settings Settings, db *DB, bridge *CoreBridge, nodeSource GatewayNodeSource, health HealthProber) *RuleWorkspace {
	rulesPath := filepath.Join(settings.DataDir, "managed-rules.json")
	return &RuleWorkspace{
		settings:            settings,
		db:                  db,
		bridge:              bridge,
		nodeSource:          nodeSource,
		health:              health,
		path:                rulesPath,
		appliedSnapshotPath: filepath.Join(settings.DataDir, "managed-rules.applied.json"),
	}
}

// SetNodeSource wires or replaces the active subscription/combo node overlay source.
func (w *RuleWorkspace) SetNodeSource(src GatewayNodeSource) {
	w.depsMu.Lock()
	w.nodeSource = src
	w.depsMu.Unlock()
}

// SetHealthProber wires or replaces the gateway connectivity prober used for AI Agent auto-rollback.
func (w *RuleWorkspace) SetHealthProber(prober HealthProber) {
	w.depsMu.Lock()
	w.health = prober
	w.depsMu.Unlock()
}

func (w *RuleWorkspace) getNodeSource() GatewayNodeSource {
	w.depsMu.RLock()
	defer w.depsMu.RUnlock()
	return w.nodeSource
}

func (w *RuleWorkspace) getHealthProber() HealthProber {
	w.depsMu.RLock()
	defer w.depsMu.RUnlock()
	return w.health
}

func (w *RuleWorkspace) setLastError(msg string) {
	w.errMu.Lock()
	if msg == "" {
		w.lastError = nil
	} else {
		copied := msg
		w.lastError = &copied
	}
	w.errMu.Unlock()
}

func (w *RuleWorkspace) getLastError() any {
	w.errMu.RLock()
	defer w.errMu.RUnlock()
	if w.lastError == nil {
		return nil
	}
	return *w.lastError
}

func rwRandomHex(byteLen int) string {
	buf := make([]byte, byteLen)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func rwRuleProviderExt(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "mrs":
		return ".mrs"
	case "yaml":
		return ".yaml"
	default:
		return ".txt"
	}
}

// ProviderID hashes a managed rule-set ID into Mihomo's provider identifier (exact SHA-1 parity with Python).
func (w *RuleWorkspace) ProviderID(ruleSetID string) string {
	sum := sha1.Sum([]byte(ruleSetID))
	return "ssslab-" + hex.EncodeToString(sum[:])[:12]
}

func (w *RuleWorkspace) loadBaseConfig() (map[string]any, error) {
	raw, err := os.ReadFile(w.settings.ConfigPath)
	if err != nil {
		if os.IsPermission(err) {
			return nil, &rwValidationError{msg: "面板只能只读访问 mihomo 配置，但当前文件权限不允许读取"}
		}
		return nil, &rwValidationError{msg: "无法读取 mihomo 基础配置"}
	}
	var parsed any
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return nil, &rwValidationError{msg: "无法读取 mihomo 基础配置"}
	}
	var doc map[string]any
	if parsed == nil {
		doc = make(map[string]any)
	} else {
		var ok bool
		doc, ok = parsed.(map[string]any)
		if !ok {
			return nil, &rwValidationError{msg: "mihomo 基础配置格式不正确"}
		}
	}

	if src := w.getNodeSource(); src != nil {
		nodes, err := src.ResolveActiveNodes()
		if err != nil {
			return nil, &rwValidationError{msg: err.Error()}
		}
		if len(nodes) > 0 {
			if overlaid := src.OverlayNodes(doc, nodes); overlaid != nil {
				doc = overlaid
			}
		}
	}
	return doc, nil
}

func (w *RuleWorkspace) newWorkspaceLocked() (*rwWorkspaceDoc, error) {
	cfg, err := w.loadBaseConfig()
	if err != nil {
		return nil, err
	}
	var defaults struct {
		RuleSets []rwRuleSet `json:"ruleSets"`
	}
	if err := json.Unmarshal(w.settings.ReadDefaultRuleSetsBytes(), &defaults); err != nil {
		return nil, &rwValidationError{msg: "无法读取内置规则集目录"}
	}
	if defaults.RuleSets == nil {
		defaults.RuleSets = []rwRuleSet{}
	}

	baseRules := rwToStringSlice(cfg["rules"])
	fallback := make([]string, 0, 2)
	for _, item := range baseRules {
		t := rpParseRule(item).Type
		if t == "GEOIP" || t == "MATCH" {
			fallback = append(fallback, item)
		}
	}
	if len(fallback) > 2 {
		fallback = fallback[len(fallback)-2:]
	}
	if len(fallback) == 0 || rpParseRule(fallback[len(fallback)-1]).Type != "MATCH" {
		fallback = []string{"MATCH,DIRECT"}
	}

	now := time.Now().Unix()
	return &rwWorkspaceDoc{
		Version:         2,
		Revision:        1,
		AppliedRevision: 0,
		CreatedAt:       now,
		UpdatedAt:       now,
		RuleSets:        defaults.RuleSets,
		CustomRules:     []rwCustomRule{},
		FallbackRules:   fallback,
	}, nil
}

func (w *RuleWorkspace) loadLocked(create bool) (*rwWorkspaceDoc, error) {
	raw, err := os.ReadFile(w.path)
	if err != nil {
		if os.IsNotExist(err) {
			if !create {
				return nil, nil
			}
			ws, nerr := w.newWorkspaceLocked()
			if nerr != nil {
				return nil, nerr
			}
			if serr := w.saveLocked(ws); serr != nil {
				return nil, serr
			}
			return ws, nil
		}
		return nil, &rwValidationError{msg: "规则工作区文件已损坏"}
	}
	var rawCheck map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawCheck); err != nil {
		return nil, &rwValidationError{msg: "规则工作区文件已损坏"}
	}
	if _, hasRuleSets := rawCheck["ruleSets"]; !hasRuleSets {
		return nil, &rwValidationError{msg: "规则工作区格式不正确"}
	}
	var ws rwWorkspaceDoc
	if err := json.Unmarshal(raw, &ws); err != nil {
		return nil, &rwValidationError{msg: "规则工作区文件已损坏"}
	}
	if ws.Version != 2 || ws.RuleSets == nil {
		return nil, &rwValidationError{msg: "规则工作区格式不正确"}
	}
	if ws.Revision == 0 {
		ws.Revision = 1
	}
	if ws.CustomRules == nil {
		ws.CustomRules = []rwCustomRule{}
	}
	if ws.FallbackRules == nil {
		ws.FallbackRules = []string{}
	}
	return &ws, nil
}

func (w *RuleWorkspace) saveLocked(ws *rwWorkspaceDoc) error {
	encoded, err := json.Marshal(ws)
	if err != nil {
		return err
	}
	return writeFileAtomic(w.settings.DataDir, w.path, encoded, 0o600)
}

func (w *RuleWorkspace) saveRenderedConfig(payload []byte) error {
	return writeFileAtomic(w.settings.DataDir, w.settings.ManagedConfigPath, payload, 0o600)
}

func (w *RuleWorkspace) commitAppliedSnapshotLocked(ws *rwWorkspaceDoc) error {
	if ws == nil {
		var err error
		ws, err = w.loadLocked(true)
		if err != nil || ws == nil {
			return err
		}
	}
	encoded, err := json.Marshal(ws)
	if err != nil {
		return err
	}
	return writeFileAtomic(w.settings.DataDir, w.appliedSnapshotPath, encoded, 0o600)
}

// EnsureAppliedSnapshot implements RuleWorkspaceHooks.
func (w *RuleWorkspace) EnsureAppliedSnapshot() {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	if _, err := os.Stat(w.appliedSnapshotPath); err == nil {
		return
	}
	ws, err := w.loadLocked(true)
	if err != nil || ws == nil {
		return
	}
	_ = w.commitAppliedSnapshotLocked(ws)
}

// CommitAppliedSnapshot persists the current workspace as the last known-good applied snapshot.
func (w *RuleWorkspace) CommitAppliedSnapshot() {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil || ws == nil {
		return
	}
	_ = w.commitAppliedSnapshotLocked(ws)
}

func (w *RuleWorkspace) restoreAppliedSnapshotFile() bool {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	raw, err := os.ReadFile(w.appliedSnapshotPath)
	if err != nil {
		return false
	}
	var ws rwWorkspaceDoc
	if err := json.Unmarshal(raw, &ws); err != nil || ws.Version != 2 || ws.RuleSets == nil {
		return false
	}
	if ws.CustomRules == nil {
		ws.CustomRules = []rwCustomRule{}
	}
	if ws.FallbackRules == nil {
		ws.FallbackRules = []string{}
	}
	return w.saveLocked(&ws) == nil
}

// RollbackToAppliedSnapshot implements RuleWorkspaceHooks.
func (w *RuleWorkspace) RollbackToAppliedSnapshot(ctx context.Context) bool {
	if !w.restoreAppliedSnapshotFile() {
		return false
	}
	_, err := w.ApplyWithOptions(ctx, true, true)
	return err == nil
}

func rwTouch(ws *rwWorkspaceDoc) {
	ws.Revision++
	ws.UpdatedAt = time.Now().Unix()
}

// MatchCatalog builds a rule lookup catalog from the current managed workspace.
func (w *RuleWorkspace) MatchCatalog() (*RuleMatchCatalog, error) {
	w.mutationMu.Lock()
	ws, err := w.loadLocked(true)
	w.mutationMu.Unlock()
	if err != nil {
		return nil, err
	}
	cat := &RuleMatchCatalog{
		Providers: make(map[string]RuleMatchEntry, len(ws.RuleSets)),
		Custom:    make(map[rwMatchKey]RuleMatchEntry, len(ws.CustomRules)),
		Fallback:  make(map[rwMatchKey]RuleMatchEntry, len(ws.FallbackRules)),
	}
	for i, item := range ws.RuleSets {
		label := strings.TrimSpace(item.Name)
		if label == "" {
			label = fmt.Sprintf("规则集 %d", i+1)
		}
		cat.Providers[w.ProviderID(item.ID)] = RuleMatchEntry{
			Label:       label,
			Source:      "rule-set",
			SourceID:    item.ID,
			SourceLabel: "规则集",
			Detail:      fmt.Sprintf("规则集 #%02d", i+1),
		}
	}
	for i, item := range ws.CustomRules {
		if !item.Enabled {
			continue
		}
		parsed := rpParseRule(item.Content)
		key := rwMatchKey{
			ruleType: rpCanonicalRuleType(parsed.Type),
			matcher:  strings.ToLower(parsed.Matcher),
		}
		label := strings.TrimSpace(item.Note)
		if label == "" {
			label = fmt.Sprintf("自定义规则 %d", i+1)
		}
		cat.Custom[key] = RuleMatchEntry{
			Label:       label,
			Source:      "custom",
			SourceID:    item.ID,
			SourceLabel: "自定义规则",
			Detail:      item.Content,
		}
	}
	for i, content := range ws.FallbackRules {
		parsed := rpParseRule(content)
		rType := rpCanonicalRuleType(parsed.Type)
		matcher := parsed.Matcher
		var label string
		switch {
		case rType == "MATCH":
			label = "最终兜底"
		case rType == "GEOIP" && strings.EqualFold(matcher, "cn"):
			label = "国内 IP 兜底"
		default:
			label = fmt.Sprintf("安全兜底 %d", i+1)
		}
		key := rwMatchKey{
			ruleType: rType,
			matcher:  strings.ToLower(matcher),
		}
		cat.Fallback[key] = RuleMatchEntry{
			Label:       label,
			Source:      "fallback",
			SourceID:    fmt.Sprintf("fallback-%d", i),
			SourceLabel: "安全兜底",
			Detail:      content,
		}
	}
	return cat, nil
}

// ResolveMatch maps a Mihomo connection's (ruleType, rulePayload) to its rich display metadata.
func (w *RuleWorkspace) ResolveMatch(ruleType, rulePayload string, catalog *RuleMatchCatalog, storedLabel string) map[string]string {
	if catalog == nil {
		if loaded, err := w.MatchCatalog(); err == nil {
			catalog = loaded
		} else {
			catalog = &RuleMatchCatalog{}
		}
	}
	rawType := strings.TrimSpace(ruleType)
	payload := strings.TrimSpace(rulePayload)
	canonical := ""
	if rawType != "" {
		canonical = rpCanonicalRuleType(rawType)
	}

	var matched *RuleMatchEntry
	if canonical == "RULE-SET" {
		if e, ok := catalog.Providers[payload]; ok {
			matched = &e
		}
	}
	if matched == nil && canonical != "" {
		key := rwMatchKey{ruleType: canonical, matcher: strings.ToLower(payload)}
		if e, ok := catalog.Custom[key]; ok {
			matched = &e
		} else if e, ok := catalog.Fallback[key]; ok {
			matched = &e
		}
	}
	if matched != nil {
		return map[string]string{
			"label":       matched.Label,
			"source":      matched.Source,
			"sourceId":    matched.SourceID,
			"sourceLabel": matched.SourceLabel,
			"detail":      matched.Detail,
			"type":        canonical,
			"payload":     payload,
		}
	}
	if canonical == "" {
		label := storedLabel
		if label == "" {
			label = payload
		}
		if label == "" {
			label = "未识别规则"
		}
		return map[string]string{
			"label":       label,
			"source":      "legacy",
			"sourceId":    "",
			"sourceLabel": "历史记录",
			"detail":      "",
			"type":        "",
			"payload":     payload,
		}
	}
	typeLabel, ok := rpRuleTypeLabels[canonical]
	if !ok {
		typeLabel = canonical
	}
	var label string
	switch canonical {
	case "RULE-SET":
		label = "未识别规则集"
	case "MATCH":
		label = "最终匹配"
	default:
		if payload != "" {
			label = typeLabel + " · " + payload
		} else {
			label = typeLabel
		}
	}
	detail := canonical
	if payload != "" {
		detail = canonical + "," + payload
	}
	return map[string]string{
		"label":       label,
		"source":      "unmanaged",
		"sourceId":    "",
		"sourceLabel": "未纳管规则",
		"detail":      detail,
		"type":        canonical,
		"payload":     payload,
	}
}

// ClassifyRule implements RuleWorkspaceHooks.
func (w *RuleWorkspace) ClassifyRule(ruleType, rulePayload string) (string, string, string) {
	resolved := w.ResolveMatch(ruleType, rulePayload, nil, "")
	return resolved["source"], resolved["sourceId"], resolved["label"]
}

// DeliveryRuleSets implements RuleWorkspaceHooks (shared credential-free catalog for Clash/Surge delivery).
func (w *RuleWorkspace) DeliveryRuleSets() []map[string]any {
	var parsed struct {
		RuleSets []map[string]any `json:"ruleSets"`
	}
	if err := json.Unmarshal(w.settings.ReadDefaultRuleSetsBytes(), &parsed); err != nil {
		return []map[string]any{}
	}
	result := make([]map[string]any, 0, len(parsed.RuleSets))
	for _, item := range parsed.RuleSets {
		if item == nil {
			continue
		}
		if en, ok := item["enabled"].(bool); ok && !en {
			continue
		}
		u := strings.TrimSpace(rwString(item["url"]))
		policy := strings.TrimSpace(rwString(item["policy"]))
		if (!strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://")) || policy == "" {
			continue
		}
		result = append(result, item)
	}
	return result
}

// ManagedRuleSetNames implements RuleWorkspaceHooks.
func (w *RuleWorkspace) ManagedRuleSetNames() map[string]string {
	out := make(map[string]string)
	w.mutationMu.Lock()
	ws, err := w.loadLocked(false)
	w.mutationMu.Unlock()
	if err == nil && ws != nil {
		for i, item := range ws.RuleSets {
			name := strings.TrimSpace(item.Name)
			if name == "" {
				name = fmt.Sprintf("规则集 %d", i+1)
			}
			out[w.ProviderID(item.ID)] = name
		}
		return out
	}
	var defaults struct {
		RuleSets []rwRuleSet `json:"ruleSets"`
	}
	if json.Unmarshal(w.settings.ReadDefaultRuleSetsBytes(), &defaults) == nil {
		for i, item := range defaults.RuleSets {
			name := strings.TrimSpace(item.Name)
			if name == "" {
				name = fmt.Sprintf("规则集 %d", i+1)
			}
			out[w.ProviderID(item.ID)] = name
		}
	}
	return out
}

// Summary builds the JSON response for GET /api/rules/workspace.
func (w *RuleWorkspace) Summary() (map[string]any, error) {
	w.mutationMu.Lock()
	ws, err := w.loadLocked(true)
	w.mutationMu.Unlock()
	if err != nil {
		return nil, err
	}
	cfg, err := w.loadBaseConfig()
	if err != nil {
		return nil, err
	}

	policies := rwGroupNamesFromConfig(cfg)

	ruleSetsOut := make([]map[string]any, 0, len(ws.RuleSets))
	enabledCount := 0
	for _, rs := range ws.RuleSets {
		if rs.Enabled {
			enabledCount++
		}
		ruleSetsOut = append(ruleSetsOut, rs.toMap(true, w.ProviderID(rs.ID)))
	}

	customOut := make([]map[string]any, 0, len(ws.CustomRules))
	for i, rule := range ws.CustomRules {
		customOut = append(customOut, rule.toParsedMap(i, true))
	}

	fallbackOut := make([]map[string]any, 0, len(ws.FallbackRules))
	for _, content := range ws.FallbackRules {
		parsed := rpParseRule(content)
		fallbackOut = append(fallbackOut, map[string]any{
			"content": content,
			"type":    parsed.Type,
			"matcher": parsed.Matcher,
			"policy":  parsed.Policy,
			"options": parsed.Options,
		})
	}

	return map[string]any{
		"revision":          ws.Revision,
		"appliedRevision":   ws.AppliedRevision,
		"dirty":             ws.Revision != ws.AppliedRevision,
		"updatedAt":         ws.UpdatedAt,
		"lastError":         w.getLastError(),
		"ruleSets":          ruleSetsOut,
		"customRules":       customOut,
		"fallbackRules":     fallbackOut,
		"availablePolicies": policies,
		"counts": map[string]any{
			"ruleSets":        len(ws.RuleSets),
			"enabledRuleSets": enabledCount,
			"customRules":     len(customOut),
		},
	}, nil
}

// Reset restores managed-rules.json to the default rule-set catalog and base fallback rules.
func (w *RuleWorkspace) Reset() error {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.newWorkspaceLocked()
	if err != nil {
		return err
	}
	if err := w.saveLocked(ws); err != nil {
		return err
	}
	w.setLastError("")
	return nil
}

func (w *RuleWorkspace) addRuleSet(rs rwRuleSet) (map[string]any, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return nil, err
	}
	rs.ID = rwRandomHex(8)
	ws.RuleSets = append(ws.RuleSets, rs)
	rwTouch(ws)
	if err := w.saveLocked(ws); err != nil {
		return nil, err
	}
	return rs.toMap(false, ""), nil
}

type rwRuleSetPatch struct {
	Name      *string
	URL       *string
	Policy    *string
	Enabled   *bool
	Interval  *int
	Behavior  *string
	Format    *string
	NoResolve *bool
}

func (w *RuleWorkspace) updateRuleSet(ruleSetID string, patch rwRuleSetPatch) (map[string]any, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return nil, err
	}
	idx := -1
	for i := range ws.RuleSets {
		if ws.RuleSets[i].ID == ruleSetID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, &rwNotFoundError{msg: "规则集不存在"}
	}
	rs := ws.RuleSets[idx]
	if patch.Name != nil {
		rs.Name = *patch.Name
	}
	if patch.URL != nil {
		rs.URL = *patch.URL
	}
	if patch.Policy != nil {
		rs.Policy = *patch.Policy
	}
	if patch.Enabled != nil {
		rs.Enabled = *patch.Enabled
	}
	if patch.Interval != nil {
		rs.Interval = *patch.Interval
	}
	if patch.Behavior != nil {
		rs.Behavior = *patch.Behavior
	}
	if patch.Format != nil {
		rs.Format = *patch.Format
	}
	if patch.NoResolve != nil {
		rs.NoResolve = *patch.NoResolve
	}
	ws.RuleSets[idx] = rs
	rwTouch(ws)
	if err := w.saveLocked(ws); err != nil {
		return nil, err
	}
	return rs.toMap(false, ""), nil
}

func (w *RuleWorkspace) deleteRuleSet(ruleSetID string) error {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return err
	}
	next := make([]rwRuleSet, 0, len(ws.RuleSets))
	found := false
	for _, item := range ws.RuleSets {
		if item.ID == ruleSetID {
			found = true
			continue
		}
		next = append(next, item)
	}
	if !found {
		return &rwNotFoundError{msg: "规则集不存在"}
	}
	ws.RuleSets = next
	rwTouch(ws)
	return w.saveLocked(ws)
}

func (w *RuleWorkspace) moveRuleSet(ruleSetID, direction string) (int, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return 0, err
	}
	idx := -1
	for i := range ws.RuleSets {
		if ws.RuleSets[i].ID == ruleSetID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, &rwNotFoundError{msg: "规则集不存在"}
	}
	target := idx + 1
	if direction == "up" {
		target = idx - 1
	}
	if target < 0 {
		target = 0
	}
	if target >= len(ws.RuleSets) {
		target = len(ws.RuleSets) - 1
	}
	if target != idx {
		ws.RuleSets[idx], ws.RuleSets[target] = ws.RuleSets[target], ws.RuleSets[idx]
		rwTouch(ws)
		if err := w.saveLocked(ws); err != nil {
			return 0, err
		}
	}
	return target, nil
}

func (w *RuleWorkspace) reorderRuleSets(orderedIDs []string) ([]string, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return nil, err
	}
	if len(orderedIDs) != len(ws.RuleSets) {
		return nil, &rwValidationError{msg: "规则集排序列表与当前规则集不匹配"}
	}
	byID := make(map[string]rwRuleSet, len(ws.RuleSets))
	for _, item := range ws.RuleSets {
		byID[item.ID] = item
	}
	seen := make(map[string]bool, len(orderedIDs))
	reordered := make([]rwRuleSet, 0, len(orderedIDs))
	changed := false
	for i, id := range orderedIDs {
		item, ok := byID[id]
		if !ok || seen[id] {
			return nil, &rwValidationError{msg: "规则集排序列表与当前规则集不匹配"}
		}
		seen[id] = true
		reordered = append(reordered, item)
		if ws.RuleSets[i].ID != id {
			changed = true
		}
	}
	if changed {
		ws.RuleSets = reordered
		rwTouch(ws)
		if err := w.saveLocked(ws); err != nil {
			return nil, err
		}
	}
	return orderedIDs, nil
}

func (w *RuleWorkspace) addCustomRule(content, placement, note string) (rwCustomRule, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return rwCustomRule{}, err
	}
	if placement != "after" {
		placement = "before"
	}
	rule := rwCustomRule{
		ID:        rwRandomHex(8),
		Enabled:   true,
		Content:   strings.TrimSpace(content),
		Placement: placement,
		Note:      strings.TrimSpace(note),
	}
	ws.CustomRules = append(ws.CustomRules, rule)
	rwTouch(ws)
	if err := w.saveLocked(ws); err != nil {
		return rwCustomRule{}, err
	}
	return rule, nil
}

type rwCustomRulePatch struct {
	Content   *string
	Placement *string
	Note      *string
	Enabled   *bool
}

func (w *RuleWorkspace) updateCustomRule(ruleID string, patch rwCustomRulePatch) (rwCustomRule, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return rwCustomRule{}, err
	}
	idx := -1
	for i := range ws.CustomRules {
		if ws.CustomRules[i].ID == ruleID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return rwCustomRule{}, &rwNotFoundError{msg: "自定义规则不存在"}
	}
	rule := ws.CustomRules[idx]
	if patch.Content != nil {
		rule.Content = *patch.Content
	}
	if patch.Placement != nil {
		if *patch.Placement == "after" {
			rule.Placement = "after"
		} else {
			rule.Placement = "before"
		}
	}
	if patch.Note != nil {
		rule.Note = *patch.Note
	}
	if patch.Enabled != nil {
		rule.Enabled = *patch.Enabled
	}
	ws.CustomRules[idx] = rule
	rwTouch(ws)
	if err := w.saveLocked(ws); err != nil {
		return rwCustomRule{}, err
	}
	return rule, nil
}

func (w *RuleWorkspace) deleteCustomRule(ruleID string) error {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return err
	}
	next := make([]rwCustomRule, 0, len(ws.CustomRules))
	found := false
	for _, item := range ws.CustomRules {
		if item.ID == ruleID {
			found = true
			continue
		}
		next = append(next, item)
	}
	if !found {
		return &rwNotFoundError{msg: "自定义规则不存在"}
	}
	ws.CustomRules = next
	rwTouch(ws)
	return w.saveLocked(ws)
}

func (w *RuleWorkspace) moveCustomRule(ruleID, direction string) (int, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return 0, err
	}
	idx := -1
	for i := range ws.CustomRules {
		if ws.CustomRules[i].ID == ruleID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, &rwNotFoundError{msg: "自定义规则不存在"}
	}
	placement := ws.CustomRules[idx].Placement
	if placement != "after" {
		placement = "before"
	}
	sameIndices := make([]int, 0, len(ws.CustomRules))
	pos := -1
	for i, item := range ws.CustomRules {
		p := item.Placement
		if p != "after" {
			p = "before"
		}
		if p == placement {
			if i == idx {
				pos = len(sameIndices)
			}
			sameIndices = append(sameIndices, i)
		}
	}
	targetPos := pos + 1
	if direction == "up" {
		targetPos = pos - 1
	}
	if targetPos < 0 {
		targetPos = 0
	}
	if targetPos >= len(sameIndices) {
		targetPos = len(sameIndices) - 1
	}
	targetIdx := sameIndices[targetPos]
	if targetIdx != idx {
		ws.CustomRules[idx], ws.CustomRules[targetIdx] = ws.CustomRules[targetIdx], ws.CustomRules[idx]
		rwTouch(ws)
		if err := w.saveLocked(ws); err != nil {
			return 0, err
		}
	}
	return targetPos, nil
}

func (w *RuleWorkspace) customRulesSnapshot() ([]rwCustomRule, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return nil, err
	}
	out := make([]rwCustomRule, len(ws.CustomRules))
	copy(out, ws.CustomRules)
	return out, nil
}

func (w *RuleWorkspace) replaceCustomRules(rules []rwCustomRule) (map[string]any, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	ws, err := w.loadLocked(true)
	if err != nil {
		return nil, err
	}
	if rules == nil {
		rules = []rwCustomRule{}
	}
	ws.CustomRules = rules
	rwTouch(ws)
	if err := w.saveLocked(ws); err != nil {
		return nil, err
	}
	return map[string]any{"customRules": len(rules)}, nil
}

// AddAnomalyCustomRule implements RuleWorkspaceHooks.
func (w *RuleWorkspace) AddAnomalyCustomRule(ctx context.Context, content, note string) (string, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return "", &rwValidationError{msg: "自定义规则内容不能为空"}
	}
	w.mutationMu.Lock()
	ws, err := w.loadLocked(true)
	if err != nil {
		w.mutationMu.Unlock()
		return "", err
	}
	for _, item := range ws.CustomRules {
		if item.Enabled && strings.EqualFold(strings.TrimSpace(item.Content), trimmed) {
			w.mutationMu.Unlock()
			return item.ID, nil
		}
	}
	rule := rwCustomRule{
		ID:        rwRandomHex(8),
		Enabled:   true,
		Content:   trimmed,
		Placement: "before",
		Note:      strings.TrimSpace(note),
	}
	ws.CustomRules = append(ws.CustomRules, rule)
	rwTouch(ws)
	err = w.saveLocked(ws)
	w.mutationMu.Unlock()
	if err != nil {
		return "", err
	}
	if _, err := w.Apply(ctx); err != nil {
		return "", err
	}
	return rule.ID, nil
}

// Compile renders the full Mihomo config map from managed-rules.json + base config + overlaid subscription nodes.
func (w *RuleWorkspace) Compile() (*rwWorkspaceDoc, map[string]any, []string, error) {
	w.mutationMu.Lock()
	defer w.mutationMu.Unlock()
	return w.compileLocked()
}

func (w *RuleWorkspace) compileLocked() (*rwWorkspaceDoc, map[string]any, []string, error) {
	ws, err := w.loadLocked(true)
	if err != nil {
		return nil, nil, nil, err
	}
	cfg, err := w.loadBaseConfig()
	if err != nil {
		return nil, nil, nil, err
	}

	policies := make(map[string]bool, len(rwBuiltinPolicies)+32)
	cleanPolicies := make(map[string]string, len(rwBuiltinPolicies)+32)
	for p := range rwBuiltinPolicies {
		policies[p] = true
		cleanPolicies[cleanName(p)] = p
	}
	for _, name := range rwGroupNamesFromConfig(cfg) {
		policies[name] = true
		cleanPolicies[cleanName(name)] = name
	}
	for _, name := range rwProxyNamesFromConfig(cfg) {
		policies[name] = true
		if _, exists := cleanPolicies[cleanName(name)]; !exists {
			cleanPolicies[cleanName(name)] = name
		}
	}

	providers := make(map[string]any)
	if existing, ok := cfg["rule-providers"].(map[string]any); ok {
		for k, v := range existing {
			if !strings.HasPrefix(k, "ssslab-") {
				providers[k] = v
			}
		}
	}

	enabled := make([]string, 0, len(ws.CustomRules)+len(ws.RuleSets)+len(ws.FallbackRules))
	for _, rule := range ws.CustomRules {
		if rule.Enabled && rule.Placement != "after" {
			enabled = append(enabled, strings.TrimSpace(rule.Content))
		}
	}

	downloadProxy := cleanPolicies["节点选择"]
	for _, item := range ws.RuleSets {
		if !item.Enabled {
			continue
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = "未命名"
		}
		u := strings.TrimSpace(item.URL)
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return nil, nil, nil, &rwValidationError{msg: fmt.Sprintf("规则集 %s 的 URL 无效", name)}
		}
		policy := strings.TrimSpace(item.Policy)
		resolvedPolicy := policy
		if !policies[resolvedPolicy] {
			if mapped, ok := cleanPolicies[cleanName(policy)]; ok {
				resolvedPolicy = mapped
			}
		}
		providerID := w.ProviderID(item.ID)
		if item.Format == "mrs" && item.Behavior == "classical" {
			return nil, nil, nil, &rwValidationError{msg: fmt.Sprintf("规则集 %s：MRS 不支持 classical 内容", name)}
		}
		fmtStr := strings.TrimSpace(item.Format)
		if fmtStr == "" {
			fmtStr = "text"
		}
		behavior := strings.TrimSpace(item.Behavior)
		if behavior == "" {
			behavior = "classical"
		}
		interval := item.Interval
		if interval == 0 {
			interval = 86400
		}
		if interval < 300 {
			interval = 300
		}
		provider := map[string]any{
			"type":     "http",
			"url":      u,
			"path":     fmt.Sprintf("./ruleset/%s%s", providerID, rwRuleProviderExt(fmtStr)),
			"interval": interval,
			"behavior": behavior,
			"format":   fmtStr,
		}
		if downloadProxy != "" {
			provider["proxy"] = downloadProxy
		}
		providers[providerID] = provider

		ruleLine := fmt.Sprintf("RULE-SET,%s,%s", providerID, resolvedPolicy)
		if item.NoResolve {
			ruleLine += ",no-resolve"
		}
		enabled = append(enabled, ruleLine)
	}

	for _, rule := range ws.CustomRules {
		if rule.Enabled && rule.Placement == "after" {
			enabled = append(enabled, strings.TrimSpace(rule.Content))
		}
	}
	for _, fb := range ws.FallbackRules {
		enabled = append(enabled, fb)
	}

	validationErrors := make([]string, 0, 8)
	for i, content := range enabled {
		parsed := rpParseRule(content)
		switch {
		case content == "" || parsed.Type == "UNKNOWN" || parsed.Policy == "":
			validationErrors = append(validationErrors, fmt.Sprintf("第 %d 条规则格式不完整", i+1))
		case !policies[parsed.Policy]:
			validationErrors = append(validationErrors, fmt.Sprintf("第 %d 条规则引用了不存在的策略：%s", i+1, parsed.Policy))
		case parsed.Type == "MATCH" && i != len(enabled)-1:
			validationErrors = append(validationErrors, fmt.Sprintf("第 %d 条 MATCH 会遮蔽后续规则", i+1))
		case parsed.Type == "RULE-SET":
			if _, ok := providers[parsed.Matcher]; !ok {
				validationErrors = append(validationErrors, fmt.Sprintf("第 %d 条规则引用了不存在的规则集：%s", i+1, parsed.Matcher))
			}
		}
		if len(validationErrors) >= 8 {
			break
		}
	}
	if len(enabled) == 0 || rpParseRule(enabled[len(enabled)-1]).Type != "MATCH" {
		validationErrors = append(validationErrors, "最后一条启用规则必须是 MATCH，避免请求绕过规则链")
	}
	if len(validationErrors) > 0 {
		return nil, nil, nil, &rwValidationError{msg: strings.Join(validationErrors, "；")}
	}

	cfg["rule-providers"] = providers
	cfg["rules"] = enabled
	return ws, cfg, enabled, nil
}

// Apply implements RuleWorkspaceHooks.
func (w *RuleWorkspace) Apply(ctx context.Context) (map[string]any, error) {
	return w.ApplyWithOptions(ctx, false, true)
}

// ApplyWithOptions compiles managed-rules.json, writes mihomo-managed.yaml, and hot-reloads Mihomo.
func (w *RuleWorkspace) ApplyWithOptions(ctx context.Context, restoring bool, saveAppliedSnapshot bool) (map[string]any, error) {
	w.applyMu.Lock()
	defer w.applyMu.Unlock()

	ws, cfg, enabled, err := w.Compile()
	if err != nil {
		w.setLastError(err.Error())
		return nil, err
	}
	yamlBytes, err := yaml.Marshal(cfg)
	if err != nil {
		w.setLastError(err.Error())
		return nil, err
	}
	if err := w.saveRenderedConfig(yamlBytes); err != nil {
		w.setLastError(err.Error())
		return nil, err
	}
	if err := w.bridge.ReloadConfig(ctx, string(yamlBytes), w.settings.ManagedConfigPath); err != nil {
		w.setLastError(err.Error())
		return nil, err
	}

	now := time.Now().Unix()
	w.mutationMu.Lock()
	cur, loadErr := w.loadLocked(false)
	if loadErr == nil && cur != nil {
		cur.AppliedRevision = ws.Revision
		cur.AppliedAt = &now
		if saveErr := w.saveLocked(cur); saveErr != nil {
			w.mutationMu.Unlock()
			w.setLastError(saveErr.Error())
			return nil, saveErr
		}
		if saveAppliedSnapshot {
			_ = w.commitAppliedSnapshotLocked(cur)
		}
	} else {
		ws.AppliedRevision = ws.Revision
		ws.AppliedAt = &now
		if saveErr := w.saveLocked(ws); saveErr != nil {
			w.mutationMu.Unlock()
			w.setLastError(saveErr.Error())
			return nil, saveErr
		}
		if saveAppliedSnapshot {
			_ = w.commitAppliedSnapshotLocked(ws)
		}
	}
	w.mutationMu.Unlock()

	w.setLastError("")
	return map[string]any{
		"ok":       true,
		"revision": ws.Revision,
		"rules":    len(enabled),
		"restored": restoring,
	}, nil
}

// PrepareManagedConfig renders mihomo-managed.yaml on startup if an applied workspace exists,
// without forcing a live data-plane reload.
func (w *RuleWorkspace) PrepareManagedConfig(ctx context.Context) error {
	_ = ctx
	w.applyMu.Lock()
	defer w.applyMu.Unlock()

	w.mutationMu.Lock()
	ws, err := w.loadLocked(false)
	if err != nil || ws == nil || ws.AppliedRevision == 0 {
		w.mutationMu.Unlock()
		return err
	}
	_, cfg, _, cerr := w.compileLocked()
	w.mutationMu.Unlock()
	if cerr != nil {
		log.Printf("gatewaypanel: failed to prepare durable mihomo config: %v", cerr)
		return cerr
	}
	yamlBytes, merr := yaml.Marshal(cfg)
	if merr != nil {
		log.Printf("gatewaypanel: failed to marshal durable mihomo config: %v", merr)
		return merr
	}
	if serr := w.saveRenderedConfig(yamlBytes); serr != nil {
		log.Printf("gatewaypanel: failed to save durable mihomo config: %v", serr)
		return serr
	}
	return nil
}

func rwString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func rwToStringSlice(v any) []string {
	out := make([]string, 0)
	switch items := v.(type) {
	case []string:
		out = append(out, items...)
	case []any:
		for _, item := range items {
			out = append(out, rwString(item))
		}
	}
	return out
}

func rwGroupNamesFromConfig(cfg map[string]any) []string {
	out := make([]string, 0)
	switch items := cfg["proxy-groups"].(type) {
	case []any:
		for _, raw := range items {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if name := strings.TrimSpace(rwString(m["name"])); name != "" {
				out = append(out, name)
			}
		}
	case []map[string]any:
		for _, m := range items {
			if name := strings.TrimSpace(rwString(m["name"])); name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

func rwProxyNamesFromConfig(cfg map[string]any) []string {
	out := make([]string, 0)
	items, ok := cfg["proxies"].([]any)
	if !ok {
		if maps, ok2 := cfg["proxies"].([]map[string]any); ok2 {
			for _, m := range maps {
				if name := strings.TrimSpace(rwString(m["name"])); name != "" {
					out = append(out, name)
				}
			}
		}
		return out
	}
	for _, raw := range items {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if name := strings.TrimSpace(rwString(m["name"])); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func rwIsFakeIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, pfx := range rwFakeIPPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func rwValidateFakeIPHostname(ctx context.Context, hostname string) error {
	type dohResolver struct {
		endpoint string
		accept   string
	}
	resolvers := []dohResolver{
		{endpoint: "https://cloudflare-dns.com/dns-query", accept: "application/dns-json"},
		{endpoint: "https://dns.google/resolve", accept: ""},
	}
	client := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	for _, res := range resolvers {
		resolved := make([]netip.Addr, 0, 4)
		failed := false
		for _, recType := range []string{"A", "AAAA"} {
			q := url.Values{}
			q.Set("name", hostname)
			q.Set("type", recType)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, res.endpoint+"?"+q.Encode(), nil)
			if err != nil {
				failed = true
				break
			}
			req.Header.Set("User-Agent", "Egresscope/0.4")
			if res.accept != "" {
				req.Header.Set("Accept", res.accept)
			}
			resp, err := client.Do(req)
			if err != nil {
				failed = true
				break
			}
			var payload struct {
				Answer []struct {
					Data string `json:"data"`
				} `json:"Answer"`
			}
			status := resp.StatusCode
			decErr := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&payload)
			_ = resp.Body.Close()
			if status < 200 || status >= 300 || decErr != nil {
				failed = true
				break
			}
			for _, ans := range payload.Answer {
				raw := strings.TrimSuffix(strings.TrimSpace(ans.Data), ".")
				if addr, err := netip.ParseAddr(raw); err == nil {
					resolved = append(resolved, addr.Unmap())
				}
			}
		}
		if failed || len(resolved) == 0 {
			continue
		}
		for _, addr := range resolved {
			if !geoIsGlobalIP(addr) {
				return &rwValidationError{msg: "订阅地址的真实 DNS 记录指向局域网、回环或保留地址"}
			}
		}
		return nil
	}
	return &rwValidationError{msg: "订阅域名使用 Fake-IP，但公网 DNS 复核暂时失败"}
}

// rwValidateExternalURL enforces SSRF-safe public HTTP/HTTPS URL validation (parity with _validate_subscription_url).
func rwValidateExternalURL(ctx context.Context, rawURL string, allowedPorts map[int]bool) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return "", &rwValidationError{msg: "订阅地址必须是公开的 HTTP/HTTPS URL"}
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if p := u.Port(); p != "" {
		parsedPort, perr := strconv.Atoi(p)
		if perr != nil || parsedPort < 1 || parsedPort > 65535 {
			return "", &rwValidationError{msg: "订阅地址端口无效"}
		}
		port = parsedPort
	}
	if !allowedPorts[port] {
		return "", &rwValidationError{msg: fmt.Sprintf("订阅地址端口 %d 不在允许列表中", port)}
	}

	resolveCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(resolveCtx, u.Hostname())
	if err != nil || len(addrs) == 0 {
		return "", &rwValidationError{msg: "订阅域名无法解析"}
	}
	resolvedGlobal := 0
	sawFakeIP := false
	for _, ipAddr := range addrs {
		addr, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		if geoIsGlobalIP(addr) {
			resolvedGlobal++
		} else if rwIsFakeIP(addr) {
			sawFakeIP = true
		} else {
			return "", &rwValidationError{msg: "订阅地址不能指向局域网、回环或保留地址"}
		}
	}
	if sawFakeIP {
		if err := rwValidateFakeIPHostname(ctx, u.Hostname()); err != nil {
			return "", err
		}
		return trimmed, nil
	}
	if resolvedGlobal == 0 {
		return "", &rwValidationError{msg: "订阅域名没有可用的公网地址"}
	}
	return trimmed, nil
}

// --- RuleWorkspace HTTP Handlers (/api/rules/*) ---

type rwRuleSetCreateRequest struct {
	Name      string  `json:"name"`
	URL       string  `json:"url"`
	Policy    string  `json:"policy"`
	Enabled   *bool   `json:"enabled"`
	Interval  *int    `json:"interval"`
	Behavior  *string `json:"behavior"`
	Format    *string `json:"format"`
	NoResolve *bool   `json:"noResolve"`
}

type rwRuleSetUpdateRequest struct {
	Name      *string `json:"name"`
	URL       *string `json:"url"`
	Policy    *string `json:"policy"`
	Enabled   *bool   `json:"enabled"`
	Interval  *int    `json:"interval"`
	Behavior  *string `json:"behavior"`
	Format    *string `json:"format"`
	NoResolve *bool   `json:"noResolve"`
}

type rwRuleMoveRequest struct {
	Direction string `json:"direction"`
}

type rwRuleSetReorderRequest struct {
	IDs []string `json:"ids"`
}

type rwCustomRuleCreateRequest struct {
	Content   string  `json:"content"`
	Placement *string `json:"placement"`
	Note      *string `json:"note"`
}

type rwCustomRuleUpdateRequest struct {
	Content   *string `json:"content"`
	Placement *string `json:"placement"`
	Note      *string `json:"note"`
	Enabled   *bool   `json:"enabled"`
}

func rwValidBehavior(v string) bool {
	return v == "classical" || v == "domain" || v == "ipcidr"
}

func rwValidFormat(v string) bool {
	return v == "text" || v == "yaml" || v == "mrs"
}

// HandleGetWorkspace serves GET /api/rules/workspace.
func (w *RuleWorkspace) HandleGetWorkspace(resp http.ResponseWriter, req *http.Request) {
	summary, err := w.Summary()
	if err != nil {
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, summary)
}

// HandleResetWorkspace serves POST /api/rules/reset.
func (w *RuleWorkspace) HandleResetWorkspace(resp http.ResponseWriter, req *http.Request) {
	if err := w.Reset(); err != nil {
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	summary, err := w.Summary()
	if err != nil {
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, summary)
}

// HandleCreateRuleSet serves POST /api/rules/rule-sets (201 Created).
func (w *RuleWorkspace) HandleCreateRuleSet(resp http.ResponseWriter, req *http.Request) {
	var body rwRuleSetCreateRequest
	if err := decodeJSON(req, 256*1024, &body); err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	nameLen := utf8.RuneCountInString(body.Name)
	if nameLen < 1 || nameLen > 120 {
		writeError(resp, http.StatusUnprocessableEntity, "规则集名称长度必须在 1–120 个字符之间")
		return
	}
	if len(body.URL) < 8 || len(body.URL) > 2048 {
		writeError(resp, http.StatusUnprocessableEntity, "规则集 URL 长度无效")
		return
	}
	policyLen := utf8.RuneCountInString(body.Policy)
	if policyLen < 1 || policyLen > 300 {
		writeError(resp, http.StatusUnprocessableEntity, "策略名称长度必须在 1–300 个字符之间")
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	interval := 86400
	if body.Interval != nil {
		interval = *body.Interval
	}
	if interval < 300 || interval > 2592000 {
		writeError(resp, http.StatusUnprocessableEntity, "更新间隔必须在 300–2592000 秒之间")
		return
	}
	behavior := "classical"
	if body.Behavior != nil {
		behavior = *body.Behavior
	}
	if !rwValidBehavior(behavior) {
		writeError(resp, http.StatusUnprocessableEntity, "规则集类型必须是 classical、domain 或 ipcidr")
		return
	}
	format := "text"
	if body.Format != nil {
		format = *body.Format
	}
	if !rwValidFormat(format) {
		writeError(resp, http.StatusUnprocessableEntity, "规则集格式必须是 text、yaml 或 mrs")
		return
	}
	noResolve := false
	if body.NoResolve != nil {
		noResolve = *body.NoResolve
	}

	validatedURL, err := rwValidateExternalURL(req.Context(), body.URL, w.settings.AllowedSubPorts())
	if err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}

	rs, err := w.addRuleSet(rwRuleSet{
		Name:      body.Name,
		URL:       validatedURL,
		Policy:    body.Policy,
		Enabled:   enabled,
		Interval:  interval,
		Behavior:  behavior,
		Format:    format,
		NoResolve: noResolve,
	})
	if err != nil {
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusCreated, map[string]any{"ruleSet": rs})
}

// HandleUpdateRuleSet serves PATCH /api/rules/rule-sets/{id}.
func (w *RuleWorkspace) HandleUpdateRuleSet(resp http.ResponseWriter, req *http.Request, ruleSetID string) {
	if ruleSetID == "" {
		ruleSetID = req.PathValue("id")
	}
	var body rwRuleSetUpdateRequest
	if err := decodeJSON(req, 256*1024, &body); err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	patch := rwRuleSetPatch{
		Enabled:   body.Enabled,
		NoResolve: body.NoResolve,
	}
	if body.Name != nil {
		n := utf8.RuneCountInString(*body.Name)
		if n < 1 || n > 120 {
			writeError(resp, http.StatusUnprocessableEntity, "规则集名称长度必须在 1–120 个字符之间")
			return
		}
		patch.Name = body.Name
	}
	if body.URL != nil {
		if len(*body.URL) < 8 || len(*body.URL) > 2048 {
			writeError(resp, http.StatusUnprocessableEntity, "规则集 URL 长度无效")
			return
		}
		validatedURL, err := rwValidateExternalURL(req.Context(), *body.URL, w.settings.AllowedSubPorts())
		if err != nil {
			writeError(resp, http.StatusUnprocessableEntity, err.Error())
			return
		}
		patch.URL = &validatedURL
	}
	if body.Policy != nil {
		n := utf8.RuneCountInString(*body.Policy)
		if n < 1 || n > 300 {
			writeError(resp, http.StatusUnprocessableEntity, "策略名称长度必须在 1–300 个字符之间")
			return
		}
		patch.Policy = body.Policy
	}
	if body.Interval != nil {
		if *body.Interval < 300 || *body.Interval > 2592000 {
			writeError(resp, http.StatusUnprocessableEntity, "更新间隔必须在 300–2592000 秒之间")
			return
		}
		patch.Interval = body.Interval
	}
	if body.Behavior != nil {
		if !rwValidBehavior(*body.Behavior) {
			writeError(resp, http.StatusUnprocessableEntity, "规则集类型必须是 classical、domain 或 ipcidr")
			return
		}
		patch.Behavior = body.Behavior
	}
	if body.Format != nil {
		if !rwValidFormat(*body.Format) {
			writeError(resp, http.StatusUnprocessableEntity, "规则集格式必须是 text、yaml 或 mrs")
			return
		}
		patch.Format = body.Format
	}

	rs, err := w.updateRuleSet(ruleSetID, patch)
	if err != nil {
		var nf *rwNotFoundError
		if errors.As(err, &nf) {
			writeError(resp, http.StatusNotFound, nf.Error())
			return
		}
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, map[string]any{"ruleSet": rs})
}

// HandleDeleteRuleSet serves DELETE /api/rules/rule-sets/{id}.
func (w *RuleWorkspace) HandleDeleteRuleSet(resp http.ResponseWriter, req *http.Request, ruleSetID string) {
	if ruleSetID == "" {
		ruleSetID = req.PathValue("id")
	}
	if err := w.deleteRuleSet(ruleSetID); err != nil {
		var nf *rwNotFoundError
		if errors.As(err, &nf) {
			writeError(resp, http.StatusNotFound, nf.Error())
			return
		}
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, map[string]any{"ok": true})
}

// HandleReorderRuleSets serves POST /api/rules/rule-sets/reorder.
func (w *RuleWorkspace) HandleReorderRuleSets(resp http.ResponseWriter, req *http.Request) {
	var body rwRuleSetReorderRequest
	if err := decodeJSON(req, 256*1024, &body); err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if len(body.IDs) < 1 || len(body.IDs) > 500 {
		writeError(resp, http.StatusUnprocessableEntity, "规则集排序列表长度无效")
		return
	}
	ids, err := w.reorderRuleSets(body.IDs)
	if err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, map[string]any{"ok": true, "ids": ids})
}

// HandleMoveRuleSet serves POST /api/rules/rule-sets/{id}/move.
func (w *RuleWorkspace) HandleMoveRuleSet(resp http.ResponseWriter, req *http.Request, ruleSetID string) {
	if ruleSetID == "" {
		ruleSetID = req.PathValue("id")
	}
	var body rwRuleMoveRequest
	if err := decodeJSON(req, 64*1024, &body); err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if body.Direction != "up" && body.Direction != "down" {
		writeError(resp, http.StatusUnprocessableEntity, "direction 必须是 up 或 down")
		return
	}
	idx, err := w.moveRuleSet(ruleSetID, body.Direction)
	if err != nil {
		var nf *rwNotFoundError
		if errors.As(err, &nf) {
			writeError(resp, http.StatusNotFound, nf.Error())
			return
		}
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, map[string]any{"ok": true, "index": idx})
}

// HandleRefreshRuleSet serves POST /api/rules/rule-sets/{id}/refresh.
func (w *RuleWorkspace) HandleRefreshRuleSet(resp http.ResponseWriter, req *http.Request, ruleSetID string) {
	if ruleSetID == "" {
		ruleSetID = req.PathValue("id")
	}
	err := w.bridge.RefreshRuleProvider(req.Context(), w.ProviderID(ruleSetID))
	if err != nil {
		var statusErr *HTTPStatusError
		if (errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound) ||
			strings.Contains(err.Error(), "不存在") {
			writeError(resp, http.StatusConflict, "该规则集尚未应用到网关")
			return
		}
		writeError(resp, http.StatusBadGateway, "规则集刷新失败")
		return
	}
	writeJSON(resp, http.StatusOK, map[string]any{"ok": true})
}

// HandleCreateCustomRule serves POST /api/rules/custom (201 Created).
func (w *RuleWorkspace) HandleCreateCustomRule(resp http.ResponseWriter, req *http.Request) {
	var body rwCustomRuleCreateRequest
	if err := decodeJSON(req, 256*1024, &body); err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	contentLen := utf8.RuneCountInString(body.Content)
	if contentLen < 3 || contentLen > 4096 {
		writeError(resp, http.StatusUnprocessableEntity, "自定义规则内容长度必须在 3–4096 个字符之间")
		return
	}
	placement := "before"
	if body.Placement != nil {
		placement = *body.Placement
	}
	if placement != "before" && placement != "after" {
		writeError(resp, http.StatusUnprocessableEntity, "placement 必须是 before 或 after")
		return
	}
	note := ""
	if body.Note != nil {
		note = *body.Note
	}
	if utf8.RuneCountInString(note) > 300 {
		writeError(resp, http.StatusUnprocessableEntity, "备注最多 300 个字符")
		return
	}
	rule, err := w.addCustomRule(body.Content, placement, note)
	if err != nil {
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusCreated, map[string]any{"rule": rule.toParsedMap(0, false)})
}

// HandleUpdateCustomRule serves PATCH /api/rules/custom/{id}.
func (w *RuleWorkspace) HandleUpdateCustomRule(resp http.ResponseWriter, req *http.Request, ruleID string) {
	if ruleID == "" {
		ruleID = req.PathValue("id")
	}
	var body rwCustomRuleUpdateRequest
	if err := decodeJSON(req, 256*1024, &body); err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	patch := rwCustomRulePatch{Enabled: body.Enabled}
	if body.Content != nil {
		n := utf8.RuneCountInString(*body.Content)
		if n < 3 || n > 4096 {
			writeError(resp, http.StatusUnprocessableEntity, "自定义规则内容长度必须在 3–4096 个字符之间")
			return
		}
		patch.Content = body.Content
	}
	if body.Placement != nil {
		if *body.Placement != "before" && *body.Placement != "after" {
			writeError(resp, http.StatusUnprocessableEntity, "placement 必须是 before 或 after")
			return
		}
		patch.Placement = body.Placement
	}
	if body.Note != nil {
		if utf8.RuneCountInString(*body.Note) > 300 {
			writeError(resp, http.StatusUnprocessableEntity, "备注最多 300 个字符")
			return
		}
		patch.Note = body.Note
	}
	rule, err := w.updateCustomRule(ruleID, patch)
	if err != nil {
		var nf *rwNotFoundError
		if errors.As(err, &nf) {
			writeError(resp, http.StatusNotFound, nf.Error())
			return
		}
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, map[string]any{"rule": rule.toParsedMap(0, false)})
}

// HandleDeleteCustomRule serves DELETE /api/rules/custom/{id}.
func (w *RuleWorkspace) HandleDeleteCustomRule(resp http.ResponseWriter, req *http.Request, ruleID string) {
	if ruleID == "" {
		ruleID = req.PathValue("id")
	}
	if err := w.deleteCustomRule(ruleID); err != nil {
		var nf *rwNotFoundError
		if errors.As(err, &nf) {
			writeError(resp, http.StatusNotFound, nf.Error())
			return
		}
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, map[string]any{"ok": true})
}

// HandleMoveCustomRule serves POST /api/rules/custom/{id}/move.
func (w *RuleWorkspace) HandleMoveCustomRule(resp http.ResponseWriter, req *http.Request, ruleID string) {
	if ruleID == "" {
		ruleID = req.PathValue("id")
	}
	var body rwRuleMoveRequest
	if err := decodeJSON(req, 64*1024, &body); err != nil {
		writeError(resp, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if body.Direction != "up" && body.Direction != "down" {
		writeError(resp, http.StatusUnprocessableEntity, "direction 必须是 up 或 down")
		return
	}
	idx, err := w.moveCustomRule(ruleID, body.Direction)
	if err != nil {
		var nf *rwNotFoundError
		if errors.As(err, &nf) {
			writeError(resp, http.StatusNotFound, nf.Error())
			return
		}
		writeError(resp, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(resp, http.StatusOK, map[string]any{"ok": true, "index": idx})
}

// HandleApplyRules serves POST /api/rules/apply with AI Agent connectivity auto-rollback.
func (w *RuleWorkspace) HandleApplyRules(resp http.ResponseWriter, req *http.Request, admin *User) {
	guardRollback := ShouldAgentRollback(req, admin)
	healthProber := w.getHealthProber()
	preHealthy := false
	if guardRollback && healthProber != nil {
		preHealthy = healthProber.GatewayProxyHealthy(req.Context())
	}
	requireConn := strings.TrimSpace(req.Header.Get("X-Egresscope-Require-Connectivity")) == "1"

	result, err := w.ApplyWithOptions(req.Context(), false, !guardRollback)
	if err != nil {
		var valErr *rwValidationError
		if errors.As(err, &valErr) {
			writeError(resp, http.StatusUnprocessableEntity, valErr.Error())
			return
		}
		writeError(resp, http.StatusBadGateway, "mihomo 拒绝了新规则配置，现有配置保持不变")
		return
	}

	if guardRollback {
		if (preHealthy || requireConn) && healthProber != nil {
			if !healthProber.GatewayProxyHealthy(req.Context()) {
				rolledBack := w.RollbackToAppliedSnapshot(req.Context())
				msg := "规则应用后网关外网连通性自检失败，已自动回滚至变更前安全规则"
				if w.db != nil {
					w.db.RecordGatewayEvent(
						w.settings.EventRetentionDays,
						"warning",
						"rules",
						"AI Agent 规则变更触发断网自动回滚",
						msg,
						map[string]any{"rolledBack": rolledBack},
						nil,
					)
				}
				writeJSON(resp, http.StatusConflict, map[string]any{
					"code":       "connectivity_rollback",
					"detail":     msg,
					"error":      msg,
					"rolledBack": rolledBack,
				})
				return
			}
		}
		w.CommitAppliedSnapshot()
	}

	var actorID int64
	if admin != nil {
		actorID = admin.ID
	}
	if w.db != nil {
		w.db.RecordGatewayEvent(
			w.settings.EventRetentionDays,
			"info",
			"rules",
			"分流规则已应用",
			"新的规则顺序已热重载到 mihomo。",
			map[string]any{"actorId": actorID},
			nil,
		)
	}
	writeJSON(resp, http.StatusOK, result)
}

// ============================================================================
// GitHubSyncStore (ghs* — parity with GitHubSyncStore in clients/docker/server/main.py)
// ============================================================================

const (
	ghsMaxSyncBytes = 2 * 1024 * 1024
	ghsMaxRules     = 5000
	ghsAPIBaseURL   = "https://api.github.com"
)

var (
	ghsRepoRe          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	ghsInvalidBranchRe = regexp.MustCompile("[\x00-\x20~^:?*\\[\\\\]")
	ghsRuleIDRe        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

type ghsValidationError struct {
	msg string
}

func (e *ghsValidationError) Error() string { return e.msg }

type ghsAPIStatusError struct {
	StatusCode int
}

func (e *ghsAPIStatusError) Error() string {
	return fmt.Sprintf("GitHub API 返回 %d", e.StatusCode)
}

// GitHubSyncStore persists GitHub Contents API settings and syncs custom rules.
type GitHubSyncStore struct {
	db      *DB
	baseURL string
	client  *http.Client
}

// NewGitHubSyncStore constructs a GitHubSyncStore backed by SQLite github_sync_settings.
func NewGitHubSyncStore(db *DB) *GitHubSyncStore {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 8 * time.Second,
		}).DialContext,
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	return &GitHubSyncStore{
		db:      db,
		baseURL: ghsAPIBaseURL,
		client: &http.Client{
			Timeout:   20 * time.Second,
			Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func ghsValidatedTarget(repo, branch, path string) (string, string, string, error) {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	branch = strings.TrimSpace(branch)
	path = strings.Trim(strings.TrimSpace(path), "/")

	if !ghsRepoRe.MatchString(repo) {
		return "", "", "", &ghsValidationError{msg: "仓库必须填写为 owner/repository"}
	}
	for _, part := range strings.Split(repo, "/") {
		if part == "." || part == ".." {
			return "", "", "", &ghsValidationError{msg: "仓库必须填写为 owner/repository"}
		}
	}
	if branch != "" {
		if len(branch) > 200 ||
			ghsInvalidBranchRe.MatchString(branch) ||
			strings.HasPrefix(branch, "/") || strings.HasPrefix(branch, ".") ||
			strings.HasSuffix(branch, "/") || strings.HasSuffix(branch, ".") || strings.HasSuffix(branch, ".lock") ||
			strings.Contains(branch, "//") ||
			strings.Contains(branch, "..") ||
			strings.Contains(branch, "@{") {
			return "", "", "", &ghsValidationError{msg: "分支名称无效"}
		}
	}
	if path == "" {
		return "", "", "", &ghsValidationError{msg: "文件路径不能为空"}
	}
	if utf8.RuneCountInString(path) > 240 {
		return "", "", "", &ghsValidationError{msg: "文件路径最多 240 个字符"}
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return "", "", "", &ghsValidationError{msg: "文件路径无效"}
		}
	}
	for _, r := range path {
		if r < 32 || r == '\\' || r == '?' || r == '#' {
			return "", "", "", &ghsValidationError{msg: "文件路径无效"}
		}
	}
	return repo, branch, path, nil
}

func ghsEncodeContentsPath(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func ghsRulesFromPayload(raw map[string]any) ([]rwCustomRule, error) {
	if raw == nil {
		return nil, &ghsValidationError{msg: "远程文件不是 Egresscope 自定义规则格式"}
	}
	verNum, hasVer := ghsAsInt(raw["version"])
	kind, _ := raw["kind"].(string)
	rawList, hasList := raw["customRules"].([]any)
	if !hasVer || verNum != 1 || kind != "egresscope-custom-rules" || !hasList {
		return nil, &ghsValidationError{msg: "远程文件不是 Egresscope 自定义规则格式"}
	}
	if len(rawList) > ghsMaxRules {
		return nil, &ghsValidationError{msg: fmt.Sprintf("远程文件包含过多规则（上限 %d 条）", ghsMaxRules)}
	}
	rules := make([]rwCustomRule, 0, len(rawList))
	seenIDs := make(map[string]bool, len(rawList))
	for i, item := range rawList {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			return nil, &ghsValidationError{msg: fmt.Sprintf("远程文件第 %d 条规则格式无效", i+1)}
		}
		content := strings.TrimSpace(rwString(m["content"]))
		contentLen := utf8.RuneCountInString(content)
		if contentLen < 3 || contentLen > 4096 {
			return nil, &ghsValidationError{msg: fmt.Sprintf("远程文件第 %d 条规则内容长度无效", i+1)}
		}
		ruleID := strings.TrimSpace(rwString(m["id"]))
		if !ghsRuleIDRe.MatchString(ruleID) || seenIDs[ruleID] {
			ruleID = rwRandomHex(8)
		}
		seenIDs[ruleID] = true

		enabled := true
		if b, ok := m["enabled"].(bool); ok {
			enabled = b
		}
		placement := "before"
		if rwString(m["placement"]) == "after" {
			placement = "after"
		}
		note := truncateRunes(rwString(m["note"]), 300)
		rules = append(rules, rwCustomRule{
			ID:        ruleID,
			Content:   content,
			Placement: placement,
			Note:      note,
			Enabled:   enabled,
		})
	}
	return rules, nil
}

func ghsAsInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if float64(int(n)) == n {
			return int(n), true
		}
		return 0, false
	default:
		return 0, false
	}
}

// Get returns the public GitHub sync configuration without exposing the stored token.
func (s *GitHubSyncStore) Get() map[string]any {
	var repo, branch, path, token, lastError string
	var lastSyncAt sql.NullInt64
	var updatedAt sql.NullInt64
	err := s.db.SQL.QueryRow(
		"SELECT repo, branch, path, token, last_sync_at, last_error, updated_at FROM github_sync_settings WHERE id = 1",
	).Scan(&repo, &branch, &path, &token, &lastSyncAt, &lastError, &updatedAt)
	if err != nil {
		return map[string]any{
			"repo":            "",
			"branch":          "",
			"path":            "",
			"tokenConfigured": false,
			"lastSyncAt":      nil,
			"lastError":       "",
			"updatedAt":       nil,
		}
	}
	var lastSyncVal any
	if lastSyncAt.Valid {
		lastSyncVal = lastSyncAt.Int64
	}
	var updatedVal any
	if updatedAt.Valid {
		updatedVal = updatedAt.Int64
	}
	return map[string]any{
		"repo":            repo,
		"branch":          branch,
		"path":            path,
		"tokenConfigured": token != "",
		"lastSyncAt":      lastSyncVal,
		"lastError":       lastError,
		"updatedAt":       updatedVal,
	}
}

// Update validates and persists GitHub sync settings, preserving the existing token when token is omitted.
func (s *GitHubSyncStore) Update(repo, branch, path string, token *string) (map[string]any, error) {
	vRepo, vBranch, vPath, err := ghsValidatedTarget(repo, branch, path)
	if err != nil {
		return nil, err
	}
	var existingToken string
	_ = s.db.SQL.QueryRow("SELECT token FROM github_sync_settings WHERE id = 1").Scan(&existingToken)

	storedToken := existingToken
	if token != nil && strings.TrimSpace(*token) != "" {
		storedToken = strings.TrimSpace(*token)
	}
	now := time.Now().Unix()
	if _, err := s.db.SQL.Exec(
		`INSERT INTO github_sync_settings(id,repo,branch,path,token,last_sync_at,last_error,updated_at)
		 VALUES(1,?,?,?,?,NULL,'',?)
		 ON CONFLICT(id) DO UPDATE SET
			repo=excluded.repo,branch=excluded.branch,path=excluded.path,
			token=excluded.token,last_error='',updated_at=excluded.updated_at`,
		vRepo, vBranch, vPath, storedToken, now,
	); err != nil {
		return nil, err
	}
	return s.Get(), nil
}

// RecordError stores the last sync failure message.
func (s *GitHubSyncStore) RecordError(message string) {
	_, _ = s.db.SQL.Exec(
		"UPDATE github_sync_settings SET last_error=?, updated_at=? WHERE id=1",
		truncateRunes(message, 500), time.Now().Unix(),
	)
}

func (s *GitHubSyncStore) loadToken() (string, error) {
	var token string
	err := s.db.SQL.QueryRow("SELECT token FROM github_sync_settings WHERE id = 1").Scan(&token)
	if err != nil || token == "" {
		return "", &ghsValidationError{msg: "请先配置 GitHub Token"}
	}
	return token, nil
}

func (s *GitHubSyncStore) doRequest(ctx context.Context, method, relPath, token string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.baseURL, "/")+relPath, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Egresscope/0.2")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return s.client.Do(req)
}

func (s *GitHubSyncStore) resolveBranch(ctx context.Context, repo, configured, token string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	resp, err := s.doRequest(ctx, http.MethodGet, "/repos/"+repo, token, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &ghsAPIStatusError{StatusCode: resp.StatusCode}
	}
	var payload struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&payload); err != nil {
		return "", err
	}
	if strings.TrimSpace(payload.DefaultBranch) == "" {
		return "main", nil
	}
	return strings.TrimSpace(payload.DefaultBranch), nil
}

// Push serializes custom rules and commits them to GitHub via the Contents API.
func (s *GitHubSyncStore) Push(ctx context.Context, rules []rwCustomRule) (map[string]any, error) {
	cfg := s.Get()
	token, err := s.loadToken()
	if err != nil {
		return nil, err
	}
	repo := rwString(cfg["repo"])
	configuredBranch := rwString(cfg["branch"])
	filePath := rwString(cfg["path"])
	if repo == "" || filePath == "" {
		return nil, &ghsValidationError{msg: "请先配置 GitHub 仓库与文件路径"}
	}

	now := time.Now().Unix()
	customOut := make([]map[string]any, 0, len(rules))
	for _, r := range rules {
		placement := "before"
		if r.Placement == "after" {
			placement = "after"
		}
		customOut = append(customOut, map[string]any{
			"id":        r.ID,
			"content":   strings.TrimSpace(r.Content),
			"placement": placement,
			"note":      truncateRunes(r.Note, 300),
			"enabled":   r.Enabled,
		})
	}
	payload := map[string]any{
		"version":     1,
		"kind":        "egresscope-custom-rules",
		"updatedAt":   now,
		"customRules": customOut,
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if len(rawPayload) > ghsMaxSyncBytes {
		return nil, &ghsValidationError{msg: "自定义规则过大，无法同步（上限 2 MiB）"}
	}

	encoded := base64.StdEncoding.EncodeToString(rawPayload)
	encodedPath := ghsEncodeContentsPath(filePath)
	branch, err := s.resolveBranch(ctx, repo, configuredBranch, token)
	if err != nil {
		return nil, err
	}

	remoteSHA := ""
	q := url.Values{}
	q.Set("ref", branch)
	existingResp, err := s.doRequest(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/contents/%s?%s", repo, encodedPath, q.Encode()), token, nil)
	if err != nil {
		return nil, err
	}
	if existingResp.StatusCode >= 200 && existingResp.StatusCode < 300 {
		var existingData struct {
			SHA string `json:"sha"`
		}
		_ = json.NewDecoder(io.LimitReader(existingResp.Body, 4*1024*1024)).Decode(&existingData)
		remoteSHA = existingData.SHA
	} else if existingResp.StatusCode != http.StatusNotFound {
		_ = existingResp.Body.Close()
		return nil, &ghsAPIStatusError{StatusCode: existingResp.StatusCode}
	}
	_ = existingResp.Body.Close()

	body := map[string]any{
		"message": "Sync custom rules from Egresscope panel",
		"content": encoded,
		"branch":  branch,
	}
	if remoteSHA != "" {
		body["sha"] = remoteSHA
	}
	putResp, err := s.doRequest(ctx, http.MethodPut, fmt.Sprintf("/repos/%s/contents/%s", repo, encodedPath), token, body)
	if err != nil {
		return nil, err
	}
	defer putResp.Body.Close()
	if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
		return nil, &ghsAPIStatusError{StatusCode: putResp.StatusCode}
	}
	var putResult struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	_ = json.NewDecoder(io.LimitReader(putResp.Body, 1024*1024)).Decode(&putResult)
	commitSHA := putResult.Commit.SHA
	if len(commitSHA) > 12 {
		commitSHA = commitSHA[:12]
	}

	syncedAt := time.Now().Unix()
	_, _ = s.db.SQL.Exec("UPDATE github_sync_settings SET last_sync_at=?, last_error='' WHERE id=1", syncedAt)

	return map[string]any{
		"ok":        true,
		"branch":    branch,
		"commitSha": commitSHA,
		"count":     len(customOut),
		"syncedAt":  syncedAt,
	}, nil
}

// Pull downloads and validates custom rules from GitHub via the Contents API.
func (s *GitHubSyncStore) Pull(ctx context.Context) ([]rwCustomRule, error) {
	cfg := s.Get()
	token, err := s.loadToken()
	if err != nil {
		return nil, err
	}
	repo := rwString(cfg["repo"])
	configuredBranch := rwString(cfg["branch"])
	filePath := rwString(cfg["path"])
	if repo == "" || filePath == "" {
		return nil, &ghsValidationError{msg: "请先配置 GitHub 仓库与文件路径"}
	}

	encodedPath := ghsEncodeContentsPath(filePath)
	branch, err := s.resolveBranch(ctx, repo, configuredBranch, token)
	if err != nil {
		return nil, err
	}

	q := url.Values{}
	q.Set("ref", branch)
	resp, err := s.doRequest(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/contents/%s?%s", repo, encodedPath, q.Encode()), token, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, &ghsValidationError{msg: "远程路径下没有该文件，请先推送或检查路径"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &ghsAPIStatusError{StatusCode: resp.StatusCode}
	}

	var data struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&data); err != nil {
		return nil, &ghsValidationError{msg: "远程文件不是有效的 JSON 格式"}
	}
	if data.Encoding != "" && data.Encoding != "base64" {
		return nil, &ghsValidationError{msg: "远程文件编码不受支持"}
	}

	cleanedB64 := strings.Join(strings.Fields(data.Content), "")
	maxB64Len := ((ghsMaxSyncBytes + 2) / 3) * 4
	if len(cleanedB64) > maxB64Len {
		return nil, &ghsValidationError{msg: "远程文件过大，无法同步（上限 2 MiB）"}
	}
	rawContent, err := base64.StdEncoding.DecodeString(cleanedB64)
	if err != nil {
		return nil, &ghsValidationError{msg: "远程文件不是有效的文本内容"}
	}
	if len(rawContent) > ghsMaxSyncBytes {
		return nil, &ghsValidationError{msg: "远程文件过大，无法同步（上限 2 MiB）"}
	}
	if !utf8.Valid(rawContent) {
		return nil, &ghsValidationError{msg: "远程文件不是有效的文本内容"}
	}

	var parsed map[string]any
	if err := json.Unmarshal(rawContent, &parsed); err != nil {
		return nil, &ghsValidationError{msg: "远程文件不是有效的 JSON 格式"}
	}
	return ghsRulesFromPayload(parsed)
}

// --- GitHub Sync HTTP Handlers (/api/github-sync*) ---

type ghsUpdateRequest struct {
	Repo   string  `json:"repo"`
	Branch string  `json:"branch"`
	Path   string  `json:"path"`
	Token  *string `json:"token"`
}

// HandleGet serves GET /api/github-sync.
func (s *GitHubSyncStore) HandleGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Get())
}

// HandleUpdate serves PUT /api/github-sync.
func (s *GitHubSyncStore) HandleUpdate(w http.ResponseWriter, r *http.Request) {
	var body ghsUpdateRequest
	if err := decodeJSON(r, 64*1024, &body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if utf8.RuneCountInString(body.Repo) > 200 || utf8.RuneCountInString(body.Branch) > 200 || utf8.RuneCountInString(body.Path) > 500 {
		writeError(w, http.StatusUnprocessableEntity, "GitHub 同步参数超出长度限制")
		return
	}
	if body.Token != nil && len(*body.Token) > 512 {
		writeError(w, http.StatusUnprocessableEntity, "GitHub Token 长度不能超过 512 个字符")
		return
	}
	res, err := s.Update(body.Repo, body.Branch, body.Path, body.Token)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *GitHubSyncStore) writeSyncError(w http.ResponseWriter, err error) {
	var valErr *ghsValidationError
	if errors.As(err, &valErr) {
		s.RecordError(valErr.Error())
		writeError(w, http.StatusUnprocessableEntity, valErr.Error())
		return
	}
	var apiErr *ghsAPIStatusError
	if errors.As(err, &apiErr) {
		msg := fmt.Sprintf("GitHub API 返回 %d", apiErr.StatusCode)
		s.RecordError(msg)
		writeError(w, http.StatusBadGateway, msg)
		return
	}
	s.RecordError("GitHub API 暂时无法访问")
	writeError(w, http.StatusBadGateway, "GitHub API 暂时无法访问")
}

// HandlePush serves POST /api/github-sync/push.
func (s *GitHubSyncStore) HandlePush(w http.ResponseWriter, r *http.Request, workspace *RuleWorkspace) {
	rules, err := workspace.customRulesSnapshot()
	if err != nil {
		s.RecordError(err.Error())
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	res, err := s.Push(r.Context(), rules)
	if err != nil {
		s.writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// HandlePull serves POST /api/github-sync/pull.
func (s *GitHubSyncStore) HandlePull(w http.ResponseWriter, r *http.Request, workspace *RuleWorkspace) {
	rules, err := s.Pull(r.Context())
	if err != nil {
		s.writeSyncError(w, err)
		return
	}
	result, err := workspace.replaceCustomRules(rules)
	if err != nil {
		s.RecordError(err.Error())
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	out := map[string]any{"ok": true}
	for k, v := range result {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

// ============================================================================
// Strategies, Smart Routing & Route Trace (str* — parity with main.py)
// ============================================================================

const strDeliveryTestURL = "https://www.gstatic.com/generate_204"

var strRegions = []string{"美国", "香港", "日本", "台湾", "新加坡", "狮城", "英国"}

// StrategyService implements /api/strategies*, /api/smart*, and /api/rules/trace (/api/v1/diagnostics/trace).
type StrategyService struct {
	settings Settings
	db       *DB
	bridge   *CoreBridge
	health   HealthProber
	depsMu   sync.RWMutex
}

// NewStrategyService constructs a StrategyService backed by CoreBridge and optional HealthProber.
func NewStrategyService(settings Settings, db *DB, bridge *CoreBridge, health HealthProber) *StrategyService {
	return &StrategyService{
		settings: settings,
		db:       db,
		bridge:   bridge,
		health:   health,
	}
}

// SetHealthProber wires or replaces the gateway connectivity prober used for AI Agent auto-rollback.
func (s *StrategyService) SetHealthProber(prober HealthProber) {
	s.depsMu.Lock()
	s.health = prober
	s.depsMu.Unlock()
}

func (s *StrategyService) getHealthProber() HealthProber {
	s.depsMu.RLock()
	defer s.depsMu.RUnlock()
	return s.health
}

func strConfigGroupOrder(settings Settings) []string {
	for _, cfgPath := range []string{settings.ConfigPath, settings.ManagedConfigPath} {
		if strings.TrimSpace(cfgPath) == "" {
			continue
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			continue
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil || doc == nil {
			continue
		}
		if names := rwGroupNamesFromConfig(doc); len(names) > 0 {
			return names
		}
	}
	return nil
}

func strStringSlice(v any) ([]string, bool) {
	switch items := v.(type) {
	case []string:
		return items, true
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, rwString(item))
		}
		return out, true
	default:
		return nil, false
	}
}

func strPositiveInt(v any) int {
	switch n := v.(type) {
	case int:
		if n > 0 {
			return n
		}
	case int64:
		if n > 0 {
			return int(n)
		}
	case uint16:
		if n > 0 {
			return int(n)
		}
	case float64:
		if int(n) > 0 {
			return int(n)
		}
	}
	return 0
}

func strProxyAvailable(proxyMap map[string]map[string]any, name string, visited map[string]bool) bool {
	if visited[name] || name == "REJECT" || name == "REJECT-DROP" {
		return false
	}
	proxy := proxyMap[name]
	pType := rwString(proxy["type"])
	if pType == "Reject" || pType == "RejectDrop" {
		return false
	}
	if alive, ok := proxy["alive"].(bool); ok && !alive {
		return false
	}
	if members, hasAll := strStringSlice(proxy["all"]); hasAll {
		nextVisited := make(map[string]bool, len(visited)+1)
		for k := range visited {
			nextVisited[k] = true
		}
		nextVisited[name] = true
		for _, member := range members {
			if strProxyAvailable(proxyMap, member, nextVisited) {
				return true
			}
		}
		return false
	}
	return len(proxy) > 0 || name == "DIRECT"
}

func strLatestDelay(proxyMap map[string]map[string]any, name string, visited map[string]bool) int {
	if visited[name] {
		return 0
	}
	nextVisited := make(map[string]bool, len(visited)+1)
	for k := range visited {
		nextVisited[k] = true
	}
	nextVisited[name] = true

	proxy := proxyMap[name]
	if history, ok := proxy["history"].([]any); ok {
		for i := len(history) - 1; i >= 0; i-- {
			if entry, ok := history[i].(map[string]any); ok {
				if d := strPositiveInt(entry["delay"]); d > 0 {
					return d
				}
			}
		}
	}
	if selected := rwString(proxy["now"]); selected != "" {
		return strLatestDelay(proxyMap, selected, nextVisited)
	}
	if members, hasAll := strStringSlice(proxy["all"]); hasAll {
		best := 0
		for _, member := range members {
			if d := strLatestDelay(proxyMap, member, nextVisited); d > 0 && (best == 0 || d < best) {
				best = d
			}
		}
		return best
	}
	return 0
}

func strDisplayDelays(proxyMap map[string]map[string]any, name string, visited map[string]bool) []int {
	if visited[name] {
		return nil
	}
	nextVisited := make(map[string]bool, len(visited)+1)
	for k := range visited {
		nextVisited[k] = true
	}
	nextVisited[name] = true

	proxy := proxyMap[name]
	if rwString(proxy["type"]) == "LoadBalance" {
		members, _ := strStringSlice(proxy["all"])
		out := make([]int, 0, len(members))
		for _, m := range members {
			if d := strLatestDelay(proxyMap, m, nil); d > 0 {
				out = append(out, d)
			}
		}
		return out
	}
	if selected := rwString(proxy["now"]); selected != "" {
		return strDisplayDelays(proxyMap, selected, nextVisited)
	}
	if d := strLatestDelay(proxyMap, name, nil); d > 0 {
		return []int{d}
	}
	return nil
}

func strDelayLevel(delay int, alive bool) string {
	if !alive || delay <= 0 {
		return "unavailable"
	}
	if delay < 400 {
		return "good"
	}
	if delay < 800 {
		return "fair"
	}
	return "slow"
}

func strHasAnySuffixWord(name string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

func strModeLabel(groupType, groupName string) string {
	label := ""
	switch groupType {
	case "Selector":
		label = "手动选择"
	case "Smart":
		label = "智能选路"
	case "URLTest":
		label = "自动测速"
	case "LoadBalance":
		label = "自动均衡"
	case "Fallback":
		label = "故障转移"
	default:
		if groupType != "" {
			label = groupType
		} else {
			label = "自动策略"
		}
	}
	if groupType != "Smart" && strings.HasSuffix(groupName, "智能") {
		label = "智能选路"
	}
	return label
}

// StrategyPayload builds the exact strategy view model consumed by GET /api/strategies and StrategiesPage.
func (s *StrategyService) StrategyPayload(ctx context.Context) (map[string]any, error) {
	proxyMap, err := s.bridge.GetProxies(ctx)
	if err != nil {
		return nil, err
	}
	groups := make(map[string]map[string]any)
	for name, data := range proxyMap {
		if _, hasAll := strStringSlice(data["all"]); hasAll {
			groups[name] = data
		}
	}

	configOrder := strConfigGroupOrder(s.settings)
	inOrder := make(map[string]bool, len(configOrder))
	order := make([]string, 0, len(groups))
	for _, name := range configOrder {
		if _, ok := groups[name]; ok && !inOrder[name] {
			inOrder[name] = true
			order = append(order, name)
		}
	}
	extra := make([]string, 0)
	for name := range groups {
		if !inOrder[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	order = append(order, extra...)

	memberRecord := func(memberName, selected string) map[string]any {
		alive := strProxyAvailable(proxyMap, memberName, nil)
		delay := strLatestDelay(proxyMap, memberName, nil)
		var delayMs any
		if delay > 0 {
			delayMs = delay
		}
		delayText := "待测速"
		if !alive {
			delayText = "不可用"
		} else if delay > 0 {
			delayText = fmt.Sprintf("%d ms", delay)
		}
		memberLabel := displayName(memberName)
		if memberName == "REJECT" {
			memberLabel = "无可用节点（REJECT）"
		}
		return map[string]any{
			"id":         memberName,
			"name":       memberLabel,
			"alive":      alive,
			"selected":   memberName == selected,
			"delayMs":    delayMs,
			"delay":      delayText,
			"delayLevel": strDelayLevel(delay, alive),
		}
	}

	groupRecord := func(name string) map[string]any {
		group := groups[name]
		groupType := rwString(group["type"])
		selectable := groupType == "Selector"
		modeLabel := strModeLabel(groupType, name)
		now := rwString(group["now"])
		if now == "" {
			now = "自动均衡"
		}
		rawMembers, _ := strStringSlice(group["all"])
		members := make([]map[string]any, 0, len(rawMembers))
		available := 0
		for _, m := range rawMembers {
			rec := memberRecord(m, now)
			if alive, _ := rec["alive"].(bool); alive {
				available++
			}
			members = append(members, rec)
		}

		delayValues := strDisplayDelays(proxyMap, name, nil)
		minDelay, maxDelay := 0, 0
		for _, v := range delayValues {
			if minDelay == 0 || v < minDelay {
				minDelay = v
			}
			if v > maxDelay {
				maxDelay = v
			}
		}
		var delayMs any
		if minDelay > 0 {
			delayMs = minDelay
		}
		delayCopy := "待测速"
		if minDelay > 0 && maxDelay > 0 && minDelay != maxDelay {
			delayCopy = fmt.Sprintf("%d–%d ms", minDelay, maxDelay)
		} else if minDelay > 0 {
			delayCopy = fmt.Sprintf("%d ms", minDelay)
		}

		typeLabel := "入口策略"
		for _, region := range strRegions {
			if strings.Contains(name, region) {
				typeLabel = "地区策略"
				break
			}
		}

		return map[string]any{
			"id":         name,
			"name":       displayName(name),
			"type":       groupType,
			"typeLabel":  typeLabel,
			"modeLabel":  modeLabel,
			"selectable": selectable,
			"now":        displayName(now),
			"nowId":      now,
			"delayMs":    delayMs,
			"delay":      delayCopy,
			"delayLevel": strDelayLevel(maxDelay, available > 0),
			"health": map[string]any{
				"available": available,
				"total":     len(members),
			},
			"members":  members,
			"children": []map[string]any{},
		}
	}

	topNames := make([]string, 0, 7)
	hasTop := make(map[string]bool, 7)
	for _, kw := range []string{"节点选择", "手动切换", "手动选择"} {
		for _, name := range order {
			if strings.Contains(name, kw) && !hasTop[name] {
				topNames = append(topNames, name)
				hasTop[name] = true
				break
			}
		}
	}
	for _, region := range strRegions {
		if len(topNames) >= 7 {
			break
		}
		for _, name := range order {
			if strings.Contains(name, region) && !strHasAnySuffixWord(name, "最佳", "智能", "均衡") {
				if !hasTop[name] {
					topNames = append(topNames, name)
					hasTop[name] = true
				}
				break
			}
		}
		if len(topNames) >= 7 {
			break
		}
	}

	consumed := make(map[string]bool, len(topNames)*4)
	for _, name := range topNames {
		consumed[name] = true
	}

	primary := make([]map[string]any, 0, len(topNames))
	for _, name := range topNames {
		rec := groupRecord(name)
		if strings.Contains(name, "手动") {
			rec["typeLabel"] = "手动指定"
		}
		matchedRegion := ""
		for _, region := range strRegions {
			if strings.Contains(name, region) {
				matchedRegion = region
				break
			}
		}
		if matchedRegion != "" {
			children := make([]map[string]any, 0, 3)
			for _, child := range order {
				if child != name && strings.Contains(child, matchedRegion) && strHasAnySuffixWord(child, "最佳", "智能", "均衡") {
					children = append(children, groupRecord(child))
					consumed[child] = true
				}
			}
			rec["children"] = children
		}
		primary = append(primary, rec)
	}

	secondary := make([]map[string]any, 0)
	for _, name := range order {
		if !consumed[name] && name != "GLOBAL" {
			secondary = append(secondary, groupRecord(name))
		}
	}

	return map[string]any{
		"primary":        primary,
		"secondary":      secondary,
		"secondaryCount": len(secondary),
	}, nil
}

// HandleGetStrategies serves GET /api/strategies.
func (s *StrategyService) HandleGetStrategies(w http.ResponseWriter, r *http.Request) {
	payload, err := s.StrategyPayload(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "mihomo 策略接口当前不可用")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

type strSelectRequest struct {
	Name      string `json:"name"`
	Reconnect *bool  `json:"reconnect"`
}

func strAffectedConnectionIDs(snap LiveConnectionsSnapshot, groupName string) []string {
	ids := make([]string, 0)
	for _, conn := range snap.Connections {
		if conn.ID == "" {
			continue
		}
		for _, ch := range conn.Chains {
			if ch == groupName {
				ids = append(ids, conn.ID)
				break
			}
		}
	}
	return ids
}

// HandleSelectStrategy serves PUT /api/strategies/{group} with reconnect & AI Agent auto-rollback.
func (s *StrategyService) HandleSelectStrategy(w http.ResponseWriter, r *http.Request, groupName string, user *User) {
	if groupName == "" {
		groupName = r.PathValue("group")
	}
	if user == nil || user.Role != "admin" {
		writeError(w, http.StatusForbidden, "只有管理员可以切换策略")
		return
	}
	var body strSelectRequest
	if err := decodeJSON(r, 64*1024, &body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	nameLen := utf8.RuneCountInString(body.Name)
	if nameLen < 1 || nameLen > 300 {
		writeError(w, http.StatusUnprocessableEntity, "目标节点名称无效")
		return
	}
	reconnect := true
	if body.Reconnect != nil {
		reconnect = *body.Reconnect
	}

	started := time.Now()
	proxyMap, err := s.bridge.GetProxies(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "mihomo 策略接口当前不可用")
		return
	}
	group, exists := proxyMap[groupName]
	if !exists || group == nil {
		writeError(w, http.StatusNotFound, "策略组不存在")
		return
	}
	groupType := rwString(group["type"])
	if groupType != "Selector" {
		mode := "自动"
		switch groupType {
		case "Smart":
			mode = "智能选路"
		case "LoadBalance":
			mode = "自动均衡"
		case "URLTest":
			mode = "自动测速"
		case "Fallback":
			mode = "故障转移"
		}
		writeError(w, http.StatusConflict, fmt.Sprintf("%s是%s组，由 mihomo 自动选择节点，不能手动切换", displayName(groupName), mode))
		return
	}

	members, _ := strStringSlice(group["all"])
	memberSet := make(map[string]bool, len(members))
	for _, m := range members {
		memberSet[m] = true
	}
	if !memberSet[body.Name] {
		writeError(w, http.StatusUnprocessableEntity, "目标节点不属于该策略组，请刷新页面后重试")
		return
	}

	previousSelected := rwString(group["now"])
	guardRollback := ShouldAgentRollback(r, user)
	healthProber := s.getHealthProber()
	preHealthy := false
	if guardRollback && healthProber != nil {
		preHealthy = healthProber.GatewayProxyHealthy(r.Context())
	}
	requireConn := strings.TrimSpace(r.Header.Get("X-Egresscope-Require-Connectivity")) == "1"

	var affectedIDs []string
	snapshotAvailable := true
	if reconnect {
		snap, cerr := s.bridge.GetConnections(r.Context())
		if cerr != nil {
			snapshotAvailable = false
		} else {
			affectedIDs = strAffectedConnectionIDs(snap, groupName)
		}
	}

	if err := s.bridge.Select(r.Context(), groupName, body.Name); err != nil {
		writeError(w, http.StatusBadGateway, "策略切换失败")
		return
	}

	if guardRollback && (preHealthy || requireConn) && healthProber != nil {
		if !healthProber.GatewayProxyHealthy(r.Context()) {
			rolledBack := false
			if previousSelected != "" && memberSet[previousSelected] {
				if s.bridge.Select(r.Context(), groupName, previousSelected) == nil {
					rolledBack = true
				}
			}
			prevLabel := previousSelected
			if prevLabel == "" {
				prevLabel = "原节点"
			}
			msg := fmt.Sprintf("切换策略组 %s 后网关外网连通性自检失败，已自动回滚至 %s", displayName(groupName), displayName(prevLabel))
			writeJSON(w, http.StatusConflict, map[string]any{
				"code":       "connectivity_rollback",
				"detail":     msg,
				"error":      msg,
				"rolledBack": rolledBack,
			})
			return
		}
	}

	closed, failed := 0, 0
	if len(affectedIDs) > 0 {
		closed, failed = s.bridge.CloseConnections(r.Context(), affectedIDs)
	}
	if s.db != nil {
		s.db.RecordGatewayEvent(
			s.settings.EventRetentionDays,
			"info",
			"strategy",
			"策略已切换",
			fmt.Sprintf("%s 现在指向 %s", displayName(groupName), displayName(body.Name)),
			map[string]any{"group": groupName, "selected": body.Name, "closedConnections": closed},
			nil,
		)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"group":               groupName,
		"selected":            body.Name,
		"reconnect":           reconnect,
		"affectedConnections": len(affectedIDs),
		"closedConnections":   closed,
		"closeFailures":       failed,
		"snapshotAvailable":   snapshotAvailable,
		"elapsedMs":           time.Since(started).Milliseconds(),
	})
}

// HandleTestStrategyDelays serves POST /api/strategies/test-delay.
func (s *StrategyService) HandleTestStrategyDelays(w http.ResponseWriter, r *http.Request) {
	proxyMap, err := s.bridge.GetProxies(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "mihomo 策略接口当前不可用")
		return
	}
	groups := make([]string, 0, len(proxyMap))
	for name, data := range proxyMap {
		if _, hasAll := strStringSlice(data["all"]); hasAll {
			groups = append(groups, name)
		}
	}
	if len(groups) == 0 {
		fresh, _ := s.StrategyPayload(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"tested":     0,
			"updated":    0,
			"elapsedMs":  0,
			"strategies": fresh,
		})
		return
	}

	started := time.Now()
	sem := make(chan struct{}, 6)
	var mu sync.Mutex
	var wg sync.WaitGroup
	updated := 0

	for _, name := range groups {
		wg.Add(1)
		go func(groupName string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if delay, derr := s.bridge.TestDelay(r.Context(), groupName, strDeliveryTestURL, 5000); derr == nil && delay > 0 {
				mu.Lock()
				updated++
				mu.Unlock()
			}
		}(name)
	}
	wg.Wait()

	fresh, ferr := s.StrategyPayload(r.Context())
	var strategiesOut any = fresh
	if ferr != nil {
		strategiesOut = nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"tested":     len(groups),
		"updated":    updated,
		"elapsedMs":  time.Since(started).Milliseconds(),
		"strategies": strategiesOut,
	})
}

// HandleGetSmart serves GET /api/smart.
func (s *StrategyService) HandleGetSmart(w http.ResponseWriter, r *http.Request) {
	payload, err := s.bridge.SmartStatus(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"available":      false,
			"error":          "未检测到 Egresscope 智能内核侧车（127.0.0.1:9091），请确认已切换为 egresscope-mihomo 镜像。",
			"algorithm":      "",
			"totalDecisions": 0,
			"totalFailovers": 0,
			"trackedSites":   0,
			"telemetryCount": 0,
			"evaluation":     nil,
			"groups":         []any{},
		})
		return
	}
	out := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		out[k] = v
	}
	out["available"] = true
	writeJSON(w, http.StatusOK, out)
}

type strSmartResetRequest struct {
	Group string `json:"group"`
}

// HandleResetSmart serves POST /api/smart/reset.
func (s *StrategyService) HandleResetSmart(w http.ResponseWriter, r *http.Request) {
	group := ""
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if err == nil && len(bytes.TrimSpace(raw)) > 0 {
			var body strSmartResetRequest
			if jerr := json.Unmarshal(raw, &body); jerr != nil {
				writeError(w, http.StatusUnprocessableEntity, "无效的 JSON 请求体")
				return
			}
			if utf8.RuneCountInString(body.Group) > 300 {
				writeError(w, http.StatusUnprocessableEntity, "策略组名称过长")
				return
			}
			group = strings.TrimSpace(body.Group)
		}
	}

	result, err := s.bridge.SmartReset(r.Context(), group)
	if err != nil {
		writeError(w, http.StatusBadGateway, "智能选路引擎当前不可用")
		return
	}
	if s.db != nil {
		scope := "全部策略组"
		if group != "" {
			scope = "「" + group + "」"
		}
		s.db.RecordGatewayEvent(
			s.settings.EventRetentionDays,
			"info",
			"strategy",
			"已重置智能选路学习数据",
			fmt.Sprintf("已清空%s的在线学习统计与影子对照计数。", scope),
			map[string]any{"group": group},
			nil,
		)
	}
	out := make(map[string]any, len(result)+1)
	for k, v := range result {
		out[k] = v
	}
	out["ok"] = true
	writeJSON(w, http.StatusOK, out)
}

// HandleSmartTelemetry serves GET /api/smart/telemetry?format=jsonl|json.
func (s *StrategyService) HandleSmartTelemetry(w http.ResponseWriter, r *http.Request) {
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	if format == "" {
		format = "jsonl"
	}
	if format != "jsonl" && format != "json" {
		writeError(w, http.StatusUnprocessableEntity, "format 必须是 jsonl 或 json")
		return
	}
	body, mediaType, err := s.bridge.SmartTelemetry(r.Context(), format)
	if err != nil {
		writeError(w, http.StatusBadGateway, "智能选路遥测数据当前不可用")
		return
	}
	filename := "egresscope-smart-telemetry.jsonl"
	if format == "json" {
		filename = "egresscope-smart-telemetry.json"
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

type strRouteTraceRequest struct {
	Target   string `json:"target"`
	Network  string `json:"network"`
	Port     int    `json:"port"`
	SourceIP string `json:"sourceIp"`
	Process  string `json:"process"`
}

// HandleTraceRoute serves POST /api/rules/trace and POST /api/v1/diagnostics/trace.
func (s *StrategyService) HandleTraceRoute(w http.ResponseWriter, r *http.Request) {
	var body strRouteTraceRequest
	if err := decodeJSON(r, 64*1024, &body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	target := strings.TrimSpace(body.Target)
	if target == "" {
		writeError(w, http.StatusUnprocessableEntity, "请输入要诊断的域名、URL 或 IP")
		return
	}
	if len(target) > 512 {
		writeError(w, http.StatusUnprocessableEntity, "目标地址过长")
		return
	}
	if body.Port < 0 || body.Port > 65535 {
		writeError(w, http.StatusUnprocessableEntity, "端口范围必须是 0–65535")
		return
	}
	network := strings.ToLower(strings.TrimSpace(body.Network))
	if network == "" {
		network = "tcp"
	}
	if len(network) > 8 {
		writeError(w, http.StatusUnprocessableEntity, "无效的网络类型")
		return
	}
	sourceIP := strings.TrimSpace(body.SourceIP)
	if len(sourceIP) > 64 {
		writeError(w, http.StatusUnprocessableEntity, "无效的源 IP")
		return
	}
	if sourceIP != "" {
		if _, err := netip.ParseAddr(sourceIP); err != nil {
			writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("无效的源 IP：%q", sourceIP))
			return
		}
	}
	process := strings.TrimSpace(body.Process)
	if len(process) > 128 {
		writeError(w, http.StatusUnprocessableEntity, "进程名称过长")
		return
	}
	if _, _, _, err := mihomoengine.ParseTraceTarget(target, body.Port); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	traceReq := mihomoengine.TraceRequest{
		Target:   target,
		Network:  network,
		Port:     body.Port,
		SourceIP: sourceIP,
		Process:  process,
	}
	res, err := s.bridge.TraceRoute(r.Context(), traceReq)
	if err != nil {
		var badReq *TraceBadRequestError
		if errors.As(err, &badReq) {
			writeError(w, http.StatusUnprocessableEntity, badReq.Message)
			return
		}
		writeError(w, http.StatusBadGateway, "分流诊断侧车当前不可用，请确认已升级至最新 egresscope-mihomo 镜像")
		return
	}
	writeJSON(w, http.StatusOK, res)
}
