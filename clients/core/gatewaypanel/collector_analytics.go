package gatewaypanel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Compile-time interface satisfaction check.
var _ ActiveConnectionsLookup = (*TrafficCollector)(nil)

const (
	colConnectionSessionRetentionDays       = 32
	ldgSignificantBytes               int64 = 1024 * 1024
	ldgCacheTTLSeconds                      = 2.0
	ldgCacheMaxEntries                      = 64
	colDashboardCacheTTLSeconds             = 30.0
	colDashboardCacheMaxEntries             = 64
	colTimelineMaxPoints                    = 900
)

type colServiceDomainEntry struct {
	service string
	domains []string
}

var colServiceDomains = []colServiceDomainEntry{
	{"OpenAI", []string{"openai.com", "chatgpt.com", "oaistatic.com", "oaiusercontent.com", "chatgpt.livekit.cloud"}},
	{"Telegram", []string{"telegram.org", "telegram.me", "t.me", "telegra.ph"}},
	{"X (Twitter)", []string{"x.com", "twitter.com", "twimg.com", "t.co"}},
	{"GitHub", []string{"github.com", "githubusercontent.com", "githubassets.com", "githubcopilot.com"}},
	{"Microsoft", []string{"microsoft.com", "microsoftonline.com", "windows.com", "windowsupdate.com", "live.com", "office.com", "office365.com", "outlook.com", "azure.com"}},
	{"Apple", []string{"apple.com", "icloud.com", "mzstatic.com", "apple-dns.net"}},
	{"Google", []string{"google.com", "googleapis.com", "gstatic.com", "youtube.com", "ytimg.com"}},
	{"Cloudflare", []string{"cloudflare.com", "cloudflare-dns.com", "workers.dev"}},
}

var anaServiceIcons = map[string]string{
	"OpenAI":      "openai",
	"Telegram":    "telegram",
	"X (Twitter)": "x",
	"GitHub":      "github",
	"Microsoft":   "microsoft",
	"Apple":       "apple",
	"Google":      "google",
	"Cloudflare":  "cloudflare",
	"Direct IP":   "direct",
}

var colRegions = []string{"美国", "香港", "日本", "台湾", "新加坡", "狮城", "英国"}

var colRuleTypeAliases = map[string]string{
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

var colRuleTypeLabels = map[string]string{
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

var colNonAlnumRe = regexp.MustCompile(`[^A-Za-z0-9]`)

func colCanonicalRuleType(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	raw := strings.ToUpper(colNonAlnumRe.ReplaceAllString(trimmed, ""))
	if mapped, ok := colRuleTypeAliases[raw]; ok {
		return mapped
	}
	return strings.ToUpper(trimmed)
}

type colRuleMatch struct {
	Type        string
	Payload     string
	Source      string
	SourceID    string
	SourceLabel string
	Label       string
	Detail      string
}

func colRuleSourceLabel(source string) string {
	switch source {
	case "rule-set":
		return "规则集"
	case "custom":
		return "自定义规则"
	case "fallback":
		return "安全兜底"
	case "legacy":
		return "历史记录"
	default:
		return "未纳管规则"
	}
}

func colResolveRuleMatch(hooks RuleWorkspaceHooks, rawType, rawPayload, storedLabel string) colRuleMatch {
	rt := strings.TrimSpace(rawType)
	payload := strings.TrimSpace(rawPayload)
	canonical := colCanonicalRuleType(rt)

	if hooks != nil && canonical != "" {
		src, srcID, lbl := hooks.ClassifyRule(rt, payload)
		if lbl != "" && src != "" && src != "unmanaged" && src != "unknown" {
			detail := payload
			if src == "rule-set" {
				if detail == "" {
					detail = lbl
				}
			} else if canonical != "" && payload != "" {
				detail = canonical + "," + payload
			} else if canonical != "" {
				detail = canonical
			}
			return colRuleMatch{
				Type:        canonical,
				Payload:     payload,
				Source:      src,
				SourceID:    srcID,
				SourceLabel: colRuleSourceLabel(src),
				Label:       lbl,
				Detail:      detail,
			}
		}
		if canonical == "RULE-SET" && payload != "" {
			if names := hooks.ManagedRuleSetNames(); names != nil {
				if name, ok := names[payload]; ok && name != "" {
					return colRuleMatch{
						Type:        canonical,
						Payload:     payload,
						Source:      "rule-set",
						SourceID:    payload,
						SourceLabel: "规则集",
						Label:       name,
						Detail:      payload,
					}
				}
			}
		}
	}

	if canonical == "" {
		lbl := storedLabel
		if lbl == "" {
			lbl = payload
		}
		if lbl == "" {
			lbl = "未识别规则"
		}
		return colRuleMatch{
			Type:        "",
			Payload:     payload,
			Source:      "legacy",
			SourceID:    "",
			SourceLabel: "历史记录",
			Label:       lbl,
			Detail:      "",
		}
	}

	typeLabel := colRuleTypeLabels[canonical]
	if typeLabel == "" {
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
	return colRuleMatch{
		Type:        canonical,
		Payload:     payload,
		Source:      "unmanaged",
		SourceID:    "",
		SourceLabel: "未纳管规则",
		Label:       label,
		Detail:      detail,
	}
}

func colTitleWords(s string) string {
	words := strings.Fields(strings.ReplaceAll(s, "-", " "))
	for i, w := range words {
		if len(w) == 0 {
			continue
		}
		r := []rune(w)
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
		if len(r) > 1 {
			rest := []rune(strings.ToLower(string(r[1:])))
			r = append(r[:1], rest...)
		}
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

func colServiceFor(host, destinationIP string) (string, string) {
	raw := strings.TrimSpace(host)
	if raw == "" {
		raw = strings.TrimSpace(destinationIP)
	}
	if raw == "" {
		raw = "未知目标"
	}
	target := strings.TrimRight(strings.ToLower(raw), ".")
	if strings.TrimSpace(host) == "" {
		return "Direct IP", target
	}
	for _, entry := range colServiceDomains {
		for _, domain := range entry.domains {
			if target == domain || strings.HasSuffix(target, "."+domain) {
				return entry.service, target
			}
		}
	}
	parts := strings.Split(target, ".")
	if len(parts) >= 2 {
		return colTitleWords(parts[len(parts)-2]), target
	}
	return target, target
}

func colRound1(v float64) float64 {
	r := math.Round(v*10) / 10
	if r == 0 {
		return 0
	}
	return r
}

func colReadableDeviceScope(user User) map[string]bool {
	if user.Role == "admin" {
		return nil
	}
	out := make(map[string]bool)
	for _, addr := range user.AllowedDevices {
		trimmed := strings.TrimSpace(addr)
		if trimmed != "" {
			out[trimmed] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func colSortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func colPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	parts := make([]string, n)
	for i := range parts {
		parts[i] = "?"
	}
	return strings.Join(parts, ",")
}

func colParseChainJSON(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{"DIRECT"}
	}
	var parsed []string
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		out := make([]string, 0, len(parsed))
		for _, item := range parsed {
			if item != "" {
				out = append(out, item)
			}
		}
		if len(out) > 0 {
			return out
		}
		return []string{"DIRECT"}
	}
	var parsedAny []any
	if err := json.Unmarshal([]byte(trimmed), &parsedAny); err == nil {
		out := make([]string, 0, len(parsedAny))
		for _, item := range parsedAny {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
		return []string{"DIRECT"}
	}
	return []string{trimmed}
}

func colContainsString(list []string, needle string) bool {
	for _, s := range list {
		if s == needle {
			return true
		}
	}
	return false
}

func colRuntimeExitName(chain []string) string {
	cleaned := make([]string, 0, len(chain))
	for _, item := range chain {
		if item == "" {
			continue
		}
		cleaned = append(cleaned, cleanName(item))
	}
	if colContainsString(cleaned, "DIRECT") {
		return "DIRECT"
	}
	if len(cleaned) > 0 {
		return cleaned[len(cleaned)-1]
	}
	return "历史未细分"
}

func colFallbackRegion(nodeName string) string {
	lowered := strings.ToLower(cleanName(nodeName))
	for _, entry := range regionFlags {
		for _, kw := range entry.keywords {
			if strings.Contains(lowered, strings.ToLower(kw)) {
				return entry.keywords[0]
			}
		}
	}
	return ""
}

func colRegionOfNode(nodeSource GatewayNodeSource, geoIP GeoIPLookup, nodeName string) string {
	name := strings.TrimSpace(nodeName)
	country := ""
	if nodeSource != nil {
		country = strings.TrimSpace(nodeSource.SubscriptionRegion(name))
	}
	if country == "" {
		country = colFallbackRegion(name)
	}
	city := ""
	if geoIP != nil {
		city = strings.TrimSpace(geoIP.CityOf(name))
	}
	if country == "" && city == "" {
		return "未归类"
	}
	if city == "" || city == country {
		return country
	}
	return country + "-" + city
}

type colExitRow struct {
	chain string
	total int64
}

func colExclusiveExitUsage(nodeSource GatewayNodeSource, geoIP GeoIPLookup, rows []colExitRow, expectedTotal int64) []map[string]any {
	usage := make(map[string]int64)
	for _, row := range rows {
		chain := colParseChainJSON(row.chain)
		cleaned := make([]string, 0, len(chain))
		for _, item := range chain {
			if item != "" {
				cleaned = append(cleaned, cleanName(item))
			}
		}
		var exitMode string
		if colContainsString(cleaned, "DIRECT") {
			exitMode = "DIRECT"
		} else if colContainsString(cleaned, "出口探测") {
			exitMode = "出口探测"
		} else {
			leaf := ""
			if len(cleaned) > 0 {
				leaf = cleaned[len(cleaned)-1]
			}
			exitMode = colRegionOfNode(nodeSource, geoIP, leaf)
		}
		usage[exitMode] += row.total
	}

	var attributedTotal int64
	for _, v := range usage {
		attributedTotal += v
	}
	if expectedTotal > attributedTotal {
		usage["历史未细分"] += expectedTotal - attributedTotal
	}
	var denominator int64
	for _, v := range usage {
		denominator += v
	}
	if denominator <= 0 {
		denominator = 1
	}

	type kv struct {
		name  string
		value int64
	}
	items := make([]kv, 0, len(usage))
	for name, val := range usage {
		if val > 0 {
			items = append(items, kv{name: name, value: val})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].value != items[j].value {
			return items[i].value > items[j].value
		}
		return items[i].name < items[j].name
	})

	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"name":    item.name,
			"value":   item.value,
			"percent": colRound1(float64(item.value) / float64(denominator) * 100.0),
		})
	}
	return out
}

type colTimelineBucket struct {
	bucket int64
	up     int64
	down   int64
}

func colTrafficTimeline(loc *time.Location, rows []colTimelineBucket, timeFormat string) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"time": time.Unix(row.bucket, 0).In(loc).Format(timeFormat),
			"up":   row.up,
			"down": row.down,
		})
	}
	return out
}

func colTrafficSummary(rows []colTimelineBucket) map[string]any {
	var up, down int64
	for _, r := range rows {
		up += r.up
		down += r.down
	}
	return map[string]any{
		"up":      up,
		"down":    down,
		"traffic": up + down,
	}
}

type colFlowRow struct {
	rule  string
	chain string
	up    int64
	down  int64
}

func colUsageFlow(deviceName string, rows []colFlowRow) map[string]any {
	type nodeKey struct {
		stage int
		name  string
	}
	type linkKey struct {
		src int
		dst int
	}

	nodeIndexes := make(map[nodeKey]int)
	nodes := make([]map[string]any, 0)
	links := make(map[linkKey]int64)
	linkOrder := make([]linkKey, 0)

	getNode := func(stage int, name string) int {
		k := nodeKey{stage: stage, name: name}
		if idx, ok := nodeIndexes[k]; ok {
			return idx
		}
		idx := len(nodes)
		nodeIndexes[k] = idx
		nodes = append(nodes, map[string]any{"name": name, "stage": stage})
		return idx
	}
	addLink := func(src, dst int, val int64) {
		lk := linkKey{src: src, dst: dst}
		if _, exists := links[lk]; !exists {
			linkOrder = append(linkOrder, lk)
		}
		links[lk] += val
	}

	type parsedFlow struct {
		rule   string
		policy string
		exit   string
		value  int64
	}
	parsedRows := make([]parsedFlow, 0, len(rows))
	ruleTotals := make(map[string]int64)

	for _, row := range rows {
		val := row.up + row.down
		if val <= 0 {
			continue
		}
		chainLabels := colParseChainJSON(row.chain)
		ruleLabel := row.rule
		if ruleLabel == "" {
			ruleLabel = "未命名规则"
		}
		exitLabel := chainLabels[len(chainLabels)-1]
		var policyLabel string
		if len(chainLabels) >= 2 {
			groupsOnly := chainLabels[:len(chainLabels)-1]
			var regional, distinct []string
			for _, g := range groupsOnly {
				if g != ruleLabel && g != exitLabel {
					distinct = append(distinct, g)
					for _, r := range colRegions {
						if strings.Contains(g, r) {
							regional = append(regional, g)
							break
						}
					}
				}
			}
			if len(regional) > 0 {
				policyLabel = regional[0]
			} else if len(distinct) > 0 {
				policyLabel = distinct[0]
			} else {
				policyLabel = groupsOnly[0]
			}
		} else {
			if exitLabel == "DIRECT" {
				policyLabel = "直连"
			} else {
				policyLabel = exitLabel
			}
		}
		ruleTotals[ruleLabel] += val
		parsedRows = append(parsedRows, parsedFlow{
			rule:   ruleLabel,
			policy: policyLabel,
			exit:   exitLabel,
			value:  val,
		})
	}

	topRules := make(map[string]bool, len(ruleTotals))
	if len(ruleTotals) > 10 {
		type rk struct {
			name  string
			total int64
		}
		list := make([]rk, 0, len(ruleTotals))
		for k, v := range ruleTotals {
			list = append(list, rk{name: k, total: v})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].total != list[j].total {
				return list[i].total > list[j].total
			}
			return list[i].name < list[j].name
		})
		for i := 0; i < 9 && i < len(list); i++ {
			topRules[list[i].name] = true
		}
	} else {
		for k := range ruleTotals {
			topRules[k] = true
		}
	}

	for _, pr := range parsedRows {
		displayRule := "其他规则"
		if topRules[pr.rule] {
			displayRule = pr.rule
		}
		stages := [4]string{deviceName, displayRule, pr.policy, pr.exit}
		for s := 0; s < 3; s++ {
			addLink(getNode(s, stages[s]), getNode(s+1, stages[s+1]), pr.value)
		}
	}

	if len(links) == 0 {
		addLink(getNode(0, deviceName), getNode(1, "暂无流量记录"), 1)
	}

	linkList := make([]map[string]any, 0, len(linkOrder))
	for _, lk := range linkOrder {
		linkList = append(linkList, map[string]any{
			"source": lk.src,
			"target": lk.dst,
			"value":  links[lk],
		})
	}
	return map[string]any{
		"nodes": nodes,
		"links": linkList,
		"empty": len(rows) == 0,
	}
}

func colReconcileBytes(values []int64, target int64) ([]int64, int64) {
	var rawTotal int64
	for _, v := range values {
		rawTotal += v
	}
	if rawTotal <= target {
		cp := make([]int64, len(values))
		copy(cp, values)
		return cp, target - rawTotal
	}
	if rawTotal == 0 {
		return make([]int64, len(values)), target
	}
	scaled := make([]int64, len(values))
	var sumScaled int64
	for i, v := range values {
		// Use float/128-bit safe division to avoid int64 overflow for multi-GiB transfers.
		q := int64(math.Floor(float64(v) * float64(target) / float64(rawTotal)))
		if q < 0 {
			q = 0
		}
		scaled[i] = q
		sumScaled += q
	}
	remainder := target - sumScaled
	if remainder > 0 {
		indices := make([]int, len(values))
		for i := range indices {
			indices[i] = i
		}
		sort.Slice(indices, func(i, j int) bool {
			fi := float64(values[indices[i]])*float64(target)/float64(rawTotal) - float64(scaled[indices[i]])
			fj := float64(values[indices[j]])*float64(target)/float64(rawTotal) - float64(scaled[indices[j]])
			if fi != fj {
				return fi > fj
			}
			return indices[i] < indices[j]
		})
		for k := int64(0); k < remainder && int(k) < len(indices); k++ {
			scaled[indices[k]]++
		}
	}
	return scaled, 0
}

type colConnCursor struct {
	upload   int64
	download int64
	seenAt   float64
}

type colTotalsCursor struct {
	upload   int64
	download int64
	seenAt   float64
}

type colDetailKey struct {
	device   string
	service  string
	host     string
	exitMode string
}

type colDetailAccum struct {
	up          int64
	down        int64
	connections int64
}

type colFlowKey struct {
	device string
	rule   string
	chain  string
}

type colFlowAccum struct {
	up   int64
	down int64
}

type colDetailRow struct {
	ts          int64
	device      string
	service     string
	host        string
	exitMode    string
	up          int64
	down        int64
	connections int64
}

type colFlowInsertRow struct {
	ts     int64
	device string
	rule   string
	chain  string
	up     int64
	down   int64
}

type colCursorRow struct {
	id       string
	upload   int64
	download int64
	seenAt   int64
}

type colSessionRow struct {
	id           string
	device       string
	host         string
	dstIP        string
	dstPort      string
	network      string
	rule         string
	chainJSON    string
	startedAt    int64
	lastSeenAt   int64
	upload       int64
	download     int64
	ruleType     string
	rulePayload  string
	ruleSource   string
	ruleSourceID string
	ruleLabel    string
}

type colDashCacheData struct {
	currentTotal   int64
	previousTotal  int64
	todayTotal     int64
	yesterdayTotal int64
	deviceRows     []colDeviceTotalRow
	exitRows       []colExitRow
	timelineRows   []colTimelineBucket
}

type colDeviceTotalRow struct {
	device string
	total  int64
}

type colDashCacheEntry struct {
	at   time.Time
	data colDashCacheData
}

type ldgCacheEntry struct {
	at   time.Time
	data map[string]any
}

type colHealthSnapshotter interface {
	Snapshot() map[string]any
}

// TrafficCollector polls Mihomo connections, computes per-connection deltas, persists SQLite rollups,
// and serves dashboard, connections, ledger, analysis, devices, gateway runtime/events, and audit endpoints.
type TrafficCollector struct {
	settings Settings
	db       *DB
	bridge   *CoreBridge
	loc      *time.Location
	infraIPs map[string]bool

	depsMu         sync.RWMutex
	health         HealthProber
	ruleHooks      RuleWorkspaceHooks
	nodeSource     GatewayNodeSource
	geoIP          GeoIPLookup
	anomalyHandler TrafficAnomalyHandler

	sampleMu        sync.Mutex
	mu              sync.RWMutex
	online          bool
	lastErr         string
	version         string
	startedMono     time.Time
	startedAt       int64
	rawConnections  []LiveConnection
	connections     []map[string]any
	devices         []map[string]any
	chains          []map[string]any
	timeline        []map[string]any
	upRate          int64
	downRate        int64
	totalUp         int64
	totalDown       int64
	prevConnections map[string]colConnCursor
	prevTotals      *colTotalsCursor
	lastPersist     time.Time
	pendingTotalUp  int64
	pendingTotalDn  int64
	pendingInterval float64
	detailPending   map[colDetailKey]*colDetailAccum
	flowPending     map[colFlowKey]*colFlowAccum
	anomalyWindow   *TargetTrafficWindow
	lastVersionAt   time.Time

	dashCacheMu sync.Mutex
	dashCache   map[string]colDashCacheEntry

	ldgSem     chan struct{}
	ldgCacheMu sync.Mutex
	ldgCache   map[string]ldgCacheEntry
}

// NewTrafficCollector creates a TrafficCollector wired to Settings, DB, and CoreBridge.
func NewTrafficCollector(settings Settings, db *DB, bridge *CoreBridge) *TrafficCollector {
	now := time.Now()
	return &TrafficCollector{
		settings:        settings,
		db:              db,
		bridge:          bridge,
		loc:             settings.Location(),
		infraIPs:        settings.InfraIPSet(),
		version:         "unknown",
		startedMono:     now,
		startedAt:       now.Unix(),
		rawConnections:  make([]LiveConnection, 0),
		connections:     make([]map[string]any, 0),
		devices:         make([]map[string]any, 0),
		chains:          make([]map[string]any, 0),
		timeline:        make([]map[string]any, 0, colTimelineMaxPoints),
		prevConnections: make(map[string]colConnCursor),
		detailPending:   make(map[colDetailKey]*colDetailAccum),
		flowPending:     make(map[colFlowKey]*colFlowAccum),
		anomalyWindow:   NewTargetTrafficWindow(),
		dashCache:       make(map[string]colDashCacheEntry),
		ldgSem:          make(chan struct{}, 1),
		ldgCache:        make(map[string]ldgCacheEntry),
	}
}

// SetHealth wires the HealthProber dependency.
func (c *TrafficCollector) SetHealth(h HealthProber) {
	c.depsMu.Lock()
	c.health = h
	c.depsMu.Unlock()
}

// SetRuleHooks wires the RuleWorkspaceHooks dependency.
func (c *TrafficCollector) SetRuleHooks(hooks RuleWorkspaceHooks) {
	c.depsMu.Lock()
	c.ruleHooks = hooks
	c.depsMu.Unlock()
}

// SetNodeSource wires the GatewayNodeSource dependency.
func (c *TrafficCollector) SetNodeSource(nodes GatewayNodeSource) {
	c.depsMu.Lock()
	c.nodeSource = nodes
	c.depsMu.Unlock()
}

// SetGeoIP wires the GeoIPLookup dependency.
func (c *TrafficCollector) SetGeoIP(geo GeoIPLookup) {
	c.depsMu.Lock()
	c.geoIP = geo
	c.depsMu.Unlock()
}

// SetAnomalyHandler wires the TrafficAnomalyHandler dependency.
func (c *TrafficCollector) SetAnomalyHandler(h TrafficAnomalyHandler) {
	c.depsMu.Lock()
	c.anomalyHandler = h
	c.depsMu.Unlock()
}

func (c *TrafficCollector) getHealth() HealthProber {
	c.depsMu.RLock()
	h := c.health
	c.depsMu.RUnlock()
	return h
}

func (c *TrafficCollector) getRuleHooks() RuleWorkspaceHooks {
	c.depsMu.RLock()
	h := c.ruleHooks
	c.depsMu.RUnlock()
	return h
}

func (c *TrafficCollector) getNodeSource() GatewayNodeSource {
	c.depsMu.RLock()
	n := c.nodeSource
	c.depsMu.RUnlock()
	return n
}

func (c *TrafficCollector) getGeoIP() GeoIPLookup {
	c.depsMu.RLock()
	g := c.geoIP
	c.depsMu.RUnlock()
	return g
}

func (c *TrafficCollector) getAnomalyHandler() TrafficAnomalyHandler {
	c.depsMu.RLock()
	h := c.anomalyHandler
	c.depsMu.RUnlock()
	return h
}

func (c *TrafficCollector) isInfrastructureSource(ip string) bool {
	return c.infraIPs[ip]
}

// Online fulfills ActiveConnectionsLookup.
func (c *TrafficCollector) Online() bool {
	c.mu.RLock()
	ok := c.online
	c.mu.RUnlock()
	return ok
}

// Version returns the latest observed Mihomo core version string.
func (c *TrafficCollector) Version() string {
	c.mu.RLock()
	v := c.version
	c.mu.RUnlock()
	return v
}

// LatestConnections fulfills ActiveConnectionsLookup.
func (c *TrafficCollector) LatestConnections() []LiveConnection {
	c.mu.RLock()
	out := make([]LiveConnection, len(c.rawConnections))
	copy(out, c.rawConnections)
	c.mu.RUnlock()
	return out
}

// DeviceAliases fulfills ActiveConnectionsLookup by reading devices.json.
func (c *TrafficCollector) DeviceAliases() map[string]string {
	raw, err := os.ReadFile(c.settings.DeviceAliasesPath)
	if err != nil {
		return map[string]string{}
	}
	var parsed map[string]string
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed == nil {
		return map[string]string{}
	}
	return parsed
}

func (c *TrafficCollector) healthSnapshot() map[string]any {
	if h := c.getHealth(); h != nil {
		if snap, ok := h.(colHealthSnapshotter); ok {
			return snap.Snapshot()
		}
	}
	return AggregateGatewayHealth(
		c.Online(),
		c.Version(),
		map[string]any{"ok": nil, "delayMs": nil, "error": nil},
		map[string]any{"ok": nil, "delayMs": nil, "entryGroup": nil, "exitNode": nil, "chain": []string{}, "error": nil},
		c.db != nil && c.db.Ping(),
		nil,
		nil,
		false,
	)
}

// Initialize restores rate cursors, active connection cursors, recent timeline, and anomaly window from SQLite.
func (c *TrafficCollector) Initialize() error {
	c.sampleMu.Lock()
	defer c.sampleMu.Unlock()

	now := time.Now().Unix()

	state := make(map[string]struct {
		val       int64
		updatedAt int64
	})
	rows, err := c.db.SQL.Query("SELECT key, value, updated_at FROM collector_state")
	if err != nil {
		return err
	}
	for rows.Next() {
		var k string
		var v, ts int64
		if err := rows.Scan(&k, &v, &ts); err != nil {
			_ = rows.Close()
			return err
		}
		state[k] = struct {
			val       int64
			updatedAt int64
		}{val: v, updatedAt: ts}
	}
	_ = rows.Close()

	upState, hasUp := state["mihomo_upload_total"]
	dnState, hasDn := state["mihomo_download_total"]
	if hasUp && hasDn {
		seenAt := upState.updatedAt
		if dnState.updatedAt > seenAt {
			seenAt = dnState.updatedAt
		}
		c.prevTotals = &colTotalsCursor{upload: upState.val, download: dnState.val, seenAt: float64(seenAt)}
	}

	cursorRows, err := c.db.SQL.Query("SELECT id, upload_bytes, download_bytes, seen_at FROM connection_cursors")
	if err != nil {
		return err
	}
	cursors := make(map[string]colConnCursor)
	for cursorRows.Next() {
		var id string
		var up, dn, seen int64
		if err := cursorRows.Scan(&id, &up, &dn, &seen); err != nil {
			_ = cursorRows.Close()
			return err
		}
		cursors[id] = colConnCursor{upload: up, download: dn, seenAt: float64(seen)}
	}
	_ = cursorRows.Close()
	c.prevConnections = cursors

	histRows, err := c.db.SQL.Query(
		`SELECT ts, COALESCE(SUM(up_bytes), 0) up, COALESCE(SUM(down_bytes), 0) down, COALESCE(MAX(interval_seconds), 10) interval_seconds
		 FROM traffic_samples WHERE ts >= ? GROUP BY ts ORDER BY ts DESC LIMIT 900`,
		now-3600,
	)
	if err != nil {
		return err
	}
	type histRec struct {
		ts       int64
		up       int64
		down     int64
		interval int64
	}
	var history []histRec
	for histRows.Next() {
		var h histRec
		if err := histRows.Scan(&h.ts, &h.up, &h.down, &h.interval); err != nil {
			_ = histRows.Close()
			return err
		}
		history = append(history, h)
	}
	_ = histRows.Close()

	timeline := make([]map[string]any, 0, len(history))
	for i := len(history) - 1; i >= 0; i-- {
		h := history[i]
		elapsed := h.interval
		if elapsed < 1 {
			elapsed = 10
		}
		timeline = append(timeline, map[string]any{
			"time": time.Unix(h.ts, 0).In(c.loc).Format("15:04:05"),
			"up":   int64(math.RoundToEven(float64(h.up) / float64(elapsed))),
			"down": int64(math.RoundToEven(float64(h.down) / float64(elapsed))),
		})
	}
	c.mu.Lock()
	c.timeline = timeline
	c.mu.Unlock()

	anomRows, err := c.db.SQL.Query(
		`SELECT ts, device, host, COALESCE(SUM(up_bytes), 0) up, COALESCE(SUM(down_bytes), 0) down
		 FROM traffic_detail_samples
		 WHERE ts >= ? AND exit_mode = 'proxy'
		 GROUP BY ts, device, host
		 ORDER BY ts`,
		now-anomDefaultWindowSeconds,
	)
	if err == nil {
		for anomRows.Next() {
			var ts, up, dn int64
			var dev, host string
			if anomRows.Scan(&ts, &dev, &host, &up, &dn) == nil {
				c.anomalyWindow.Record(ts, dev, host, up, dn)
			}
		}
		_ = anomRows.Close()
	}
	return nil
}

// Run polls Mihomo connections at Settings.PollInterval until ctx is cancelled.
func (c *TrafficCollector) Run(ctx context.Context) {
	pollDur := time.Duration(c.settings.PollInterval * float64(time.Second))
	if pollDur < 200*time.Millisecond {
		pollDur = time.Second
	}
	for {
		if ctx.Err() != nil {
			return
		}
		before := time.Now()
		if err := c.Sample(ctx); err != nil {
			c.mu.Lock()
			wasOnline := c.online
			c.online = false
			c.lastErr = fmt.Sprintf("%T", err)
			c.mu.Unlock()
			if wasOnline {
				eventKey := fmt.Sprintf("gateway-offline:%d", time.Now().Unix()/60)
				c.db.RecordGatewayEvent(
					c.settings.EventRetentionDays,
					"error",
					"gateway",
					"网关连接中断",
					"控制面暂时无法读取 mihomo 状态，系统会继续自动重试。",
					map[string]any{"error": fmt.Sprintf("%T", err)},
					&eventKey,
				)
			}
			log.Printf("gatewaypanel: traffic collector sample failed: %v", err)
		}
		elapsed := time.Since(before)
		wait := pollDur - elapsed
		if wait < 200*time.Millisecond {
			wait = 200 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func colClassifyMihomoLog(level, message string) (string, string, bool) {
	lowered := strings.ToLower(message)
	normalized := "info"
	switch strings.ToLower(level) {
	case "error":
		normalized = "error"
	case "warning", "warn":
		normalized = "warning"
	}
	if normalized == "info" {
		meaningful := []string{
			"connection refused", "timeout", "timed out", "network is unreachable", "no route to host",
			"dns", "tun", "interface", "failed", "failure", "error", "fallback", "proxy changed",
		}
		matched := false
		for _, tok := range meaningful {
			if strings.Contains(lowered, tok) {
				matched = true
				break
			}
		}
		if !matched {
			return "", "", false
		}
	}
	var title string
	switch {
	case strings.Contains(lowered, "connection refused") || strings.Contains(lowered, "no route to host") || strings.Contains(lowered, "network is unreachable"):
		title = "节点连接失败"
	case strings.Contains(lowered, "timeout") || strings.Contains(lowered, "timed out"):
		title = "节点连接超时"
	case strings.Contains(lowered, "dns"):
		title = "DNS 状态变化"
	case strings.Contains(lowered, "tun") || strings.Contains(lowered, "interface"):
		title = "网络接口状态变化"
	default:
		if normalized != "info" {
			title = "mihomo 运行告警"
		} else {
			title = "mihomo 运行事件"
		}
	}
	return normalized, title, true
}

// RunMihomoEventLoop subscribes to Mihomo's in-process log stream (embedded mode) and records filtered gateway_events.
func (c *TrafficCollector) RunMihomoEventLoop(ctx context.Context) {
	if c.bridge == nil || !c.bridge.IsEmbedded() {
		return
	}
	c.bridge.SubscribeEmbeddedLogs(ctx, func(level, message string) {
		msg := strings.TrimSpace(message)
		if msg == "" {
			return
		}
		normLevel, title, ok := colClassifyMihomoLog(level, msg)
		if !ok {
			return
		}
		sum := sha256.Sum256([]byte(normLevel + ":" + msg))
		digest := hex.EncodeToString(sum[:])[:16]
		eventKey := fmt.Sprintf("mihomo:%s:%d", digest, time.Now().Unix()/30)
		c.db.RecordGatewayEvent(
			c.settings.EventRetentionDays,
			normLevel,
			"mihomo",
			title,
			msg,
			map[string]any{},
			&eventKey,
		)
	})
}

// Sample performs one polling cycle against CoreBridge, updating live metrics and persisting every 10s.
func (c *TrafficCollector) Sample(ctx context.Context) error {
	c.sampleMu.Lock()
	defer c.sampleMu.Unlock()

	if c.bridge == nil {
		return errors.New("core bridge not initialized")
	}

	c.mu.RLock()
	wasOnline := c.online
	curVersion := c.version
	c.mu.RUnlock()

	snap, err := c.bridge.GetConnections(ctx)
	if err != nil {
		return err
	}
	if curVersion == "unknown" || c.lastVersionAt.IsZero() || time.Since(c.lastVersionAt) >= 60*time.Second {
		if verMap, verr := c.bridge.GetVersion(ctx); verr == nil {
			if v := strings.TrimSpace(fmt.Sprint(verMap["version"])); v != "" && v != "<nil>" {
				curVersion = v
			}
			c.lastVersionAt = time.Now()
		}
	}

	sampledAt := time.Now()
	sampledWall := float64(sampledAt.UnixNano()) / 1e9
	wallTime := sampledAt.Unix()
	aliases := c.DeviceAliases()
	ruleHooks := c.getRuleHooks()

	current := make(map[string]colConnCursor, len(snap.Connections))
	transformed := make([]map[string]any, 0, len(snap.Connections))
	sessionRows := make([]colSessionRow, 0, len(snap.Connections))
	type anomDeltaKey struct {
		sourceIP string
		target   string
	}
	anomalyDeltas := make(map[anomDeltaKey][2]int64)

	type devAcc struct {
		name   string
		ip     string
		active int
		up     float64
		down   float64
		total  int64
	}
	deviceRollup := make(map[string]*devAcc)
	chainRollup := make(map[string]int64)

	for _, conn := range snap.Connections {
		connID := conn.ID
		upload := conn.Upload
		download := conn.Download
		prev, hasPrev := c.prevConnections[connID]
		deltaTime := 0.0
		if hasPrev {
			deltaTime = sampledWall - prev.seenAt
		}
		var upRate, downRate float64
		if hasPrev && deltaTime > 0 {
			if diff := upload - prev.upload; diff > 0 {
				upRate = float64(diff) / deltaTime
			}
			if diff := download - prev.download; diff > 0 {
				downRate = float64(diff) / deltaTime
			}
		}
		var connUpDelta, connDownDelta int64
		if hasPrev {
			if diff := upload - prev.upload; diff > 0 {
				connUpDelta = diff
			}
			if diff := download - prev.download; diff > 0 {
				connDownDelta = diff
			}
		} else if c.prevTotals != nil {
			if upload > 0 {
				connUpDelta = upload
			}
			if download > 0 {
				connDownDelta = download
			}
		}
		current[connID] = colConnCursor{upload: upload, download: download, seenAt: sampledWall}

		sourceIP := conn.Metadata.SourceIP
		if sourceIP == "" {
			sourceIP = "unknown"
		}
		dstIP := conn.Metadata.DestinationIP
		host := conn.Metadata.Host
		service, target := colServiceFor(host, dstIP)
		deviceName := aliases[sourceIP]
		if deviceName == "" {
			deviceName = sourceIP
		}

		// Mihomo returns chains in reverse order (leaf -> entry); reverse for display.
		displayChain := make([]string, len(conn.Chains))
		for i := range conn.Chains {
			displayChain[i] = conn.Chains[len(conn.Chains)-1-i]
		}
		if len(displayChain) == 0 {
			displayChain = []string{"DIRECT"}
		}
		exitMode := "proxy"
		if colContainsString(displayChain, "DIRECT") {
			exitMode = "direct"
		}

		detailKey := colDetailKey{device: sourceIP, service: service, host: target, exitMode: exitMode}
		det := c.detailPending[detailKey]
		if det == nil {
			det = &colDetailAccum{}
			c.detailPending[detailKey] = det
		}
		det.up += connUpDelta
		det.down += connDownDelta
		if !hasPrev {
			det.connections++
		}

		ruleMatch := colResolveRuleMatch(ruleHooks, conn.Rule, conn.RulePayload, "")
		ruleName := ruleMatch.Label
		chainJSONBytes, _ := json.Marshal(displayChain)
		chainJSON := string(chainJSONBytes)

		flowKey := colFlowKey{device: sourceIP, rule: ruleName, chain: chainJSON}
		fl := c.flowPending[flowKey]
		if fl == nil {
			fl = &colFlowAccum{}
			c.flowPending[flowKey] = fl
		}
		fl.up += connUpDelta
		fl.down += connDownDelta

		chainKey := displayChain[len(displayChain)-1]
		if len(displayChain) > 1 {
			chainKey = displayChain[len(displayChain)-2]
		}
		total := upload + download
		network := conn.Metadata.Network
		if network == "" {
			network = "tcp"
		}
		policyName := "DIRECT"
		nodeName := "DIRECT"
		if exitMode != "direct" {
			policyName = chainKey
			nodeName = displayChain[len(displayChain)-1]
		}

		upRateInt := int64(math.RoundToEven(upRate))
		downRateInt := int64(math.RoundToEven(downRate))

		row := map[string]any{
			"id":              connID,
			"device":          deviceName,
			"sourceIP":        sourceIP,
			"host":            host,
			"destinationIP":   dstIP,
			"destinationPort": conn.Metadata.DestinationPort,
			"network":         network,
			"rule":            ruleName,
			"ruleType":        ruleMatch.Type,
			"rulePayload":     ruleMatch.Payload,
			"ruleSource":      ruleMatch.Source,
			"ruleSourceId":    ruleMatch.SourceID,
			"ruleSourceLabel": ruleMatch.SourceLabel,
			"ruleDetail":      ruleMatch.Detail,
			"chain":           displayChain,
			"upRate":          upRateInt,
			"downRate":        downRateInt,
			"upload":          upload,
			"download":        download,
			"duration":        durationString(conn.Start),
			"service":         service,
			"route":           exitMode,
			"policy":          policyName,
			"node":            nodeName,
		}
		transformed = append(transformed, row)

		anomTarget := NormalizedAnomalyTarget(host, dstIP)
		if exitMode == "proxy" && anomTarget != "" && (connUpDelta > 0 || connDownDelta > 0) {
			dk := anomDeltaKey{sourceIP: sourceIP, target: anomTarget}
			cur := anomalyDeltas[dk]
			cur[0] += connUpDelta
			cur[1] += connDownDelta
			anomalyDeltas[dk] = cur
		}

		sessionRows = append(sessionRows, colSessionRow{
			id:           connID,
			device:       sourceIP,
			host:         host,
			dstIP:        dstIP,
			dstPort:      conn.Metadata.DestinationPort,
			network:      network,
			rule:         ruleName,
			chainJSON:    chainJSON,
			startedAt:    startTimestamp(conn.Start, wallTime),
			lastSeenAt:   wallTime,
			upload:       upload,
			download:     download,
			ruleType:     ruleMatch.Type,
			rulePayload:  ruleMatch.Payload,
			ruleSource:   ruleMatch.Source,
			ruleSourceID: ruleMatch.SourceID,
			ruleLabel:    ruleMatch.Label,
		})

		dev := deviceRollup[sourceIP]
		if dev == nil {
			dev = &devAcc{name: deviceName, ip: sourceIP}
			deviceRollup[sourceIP] = dev
		}
		dev.name = deviceName
		dev.active++
		dev.up += upRate
		dev.down += downRate
		dev.total += total
		chainRollup[chainKey] += total
	}

	totals := colTotalsCursor{upload: snap.UploadTotal, download: snap.DownloadTotal, seenAt: sampledWall}
	var upRateTotal, downRateTotal int64
	if c.prevTotals != nil {
		deltaTime := sampledWall - c.prevTotals.seenAt
		var deltaUp, deltaDown int64
		if diff := totals.upload - c.prevTotals.upload; diff > 0 {
			deltaUp = diff
		}
		if diff := totals.download - c.prevTotals.download; diff > 0 {
			deltaDown = diff
		}
		c.pendingTotalUp += deltaUp
		c.pendingTotalDn += deltaDown
		if deltaTime > 0 {
			c.pendingInterval += deltaTime
			upRateTotal = int64(math.RoundToEven(float64(deltaUp) / deltaTime))
			downRateTotal = int64(math.RoundToEven(float64(deltaDown) / deltaTime))
		}
	}
	c.prevTotals = &totals
	c.prevConnections = current

	sort.Slice(transformed, func(i, j int) bool {
		ri := transformed[i]["upRate"].(int64) + transformed[i]["downRate"].(int64)
		rj := transformed[j]["upRate"].(int64) + transformed[j]["downRate"].(int64)
		return ri > rj
	})

	devicesList := make([]map[string]any, 0, len(deviceRollup))
	activeByDevice := make(map[string]int, len(deviceRollup))
	for _, d := range deviceRollup {
		activeByDevice[d.ip] = d.active
		devicesList = append(devicesList, map[string]any{
			"name":   d.name,
			"ip":     d.ip,
			"active": d.active,
			"up":     d.up,
			"down":   d.down,
			"total":  d.total,
		})
	}
	sort.Slice(devicesList, func(i, j int) bool {
		return devicesList[i]["up"].(float64)+devicesList[i]["down"].(float64) >
			devicesList[j]["up"].(float64)+devicesList[j]["down"].(float64)
	})

	var chainTotal int64
	for _, v := range chainRollup {
		chainTotal += v
	}
	if chainTotal <= 0 {
		chainTotal = 1
	}
	type ck struct {
		name  string
		value int64
	}
	chainEntries := make([]ck, 0, len(chainRollup))
	for k, v := range chainRollup {
		chainEntries = append(chainEntries, ck{name: k, value: v})
	}
	sort.Slice(chainEntries, func(i, j int) bool {
		if chainEntries[i].value != chainEntries[j].value {
			return chainEntries[i].value > chainEntries[j].value
		}
		return chainEntries[i].name < chainEntries[j].name
	})
	if len(chainEntries) > 5 {
		chainEntries = chainEntries[:5]
	}
	chainsList := make([]map[string]any, 0, len(chainEntries))
	for _, ce := range chainEntries {
		chainsList = append(chainsList, map[string]any{
			"name":    ce.name,
			"value":   ce.value,
			"percent": colRound1(float64(ce.value) / float64(chainTotal) * 100.0),
		})
	}

	rawCopy := make([]LiveConnection, len(snap.Connections))
	copy(rawCopy, snap.Connections)

	c.mu.Lock()
	c.version = curVersion
	c.upRate = upRateTotal
	c.downRate = downRateTotal
	c.totalUp = totals.upload
	c.totalDown = totals.download
	c.rawConnections = rawCopy
	c.connections = transformed
	c.devices = devicesList
	c.chains = chainsList
	c.timeline = append(c.timeline, map[string]any{
		"time": sampledAt.In(c.loc).Format("15:04:05"),
		"up":   upRateTotal,
		"down": downRateTotal,
	})
	if len(c.timeline) > colTimelineMaxPoints {
		c.timeline = c.timeline[len(c.timeline)-colTimelineMaxPoints:]
	}
	c.online = true
	c.lastErr = ""
	c.mu.Unlock()

	if !wasOnline {
		eventKey := fmt.Sprintf("gateway-online:%d", time.Now().Unix()/60)
		c.db.RecordGatewayEvent(
			c.settings.EventRetentionDays,
			"info",
			"gateway",
			"网关已连接",
			"mihomo 控制面和流量采集均已恢复。",
			map[string]any{"version": curVersion},
			&eventKey,
		)
	}

	if c.lastPersist.IsZero() || sampledAt.Sub(c.lastPersist) >= 10*time.Second {
		detailRows := make([]colDetailRow, 0, len(c.detailPending))
		for k, v := range c.detailPending {
			detailRows = append(detailRows, colDetailRow{
				ts:          wallTime,
				device:      k.device,
				service:     k.service,
				host:        k.host,
				exitMode:    k.exitMode,
				up:          v.up,
				down:        v.down,
				connections: v.connections,
			})
		}
		flowRows := make([]colFlowInsertRow, 0, len(c.flowPending))
		for k, v := range c.flowPending {
			if v.up > 0 || v.down > 0 {
				flowRows = append(flowRows, colFlowInsertRow{
					ts:     wallTime,
					device: k.device,
					rule:   k.rule,
					chain:  k.chain,
					up:     v.up,
					down:   v.down,
				})
			}
		}
		cursorRows := make([]colCursorRow, 0, len(current))
		for cid, val := range current {
			cursorRows = append(cursorRows, colCursorRow{
				id:       cid,
				upload:   val.upload,
				download: val.download,
				seenAt:   wallTime,
			})
		}
		sampleInterval := int64(math.RoundToEven(c.pendingInterval))
		if sampleInterval < 1 {
			sampleInterval = 1
		}
		if err := c.persist(
			wallTime,
			c.pendingTotalUp,
			c.pendingTotalDn,
			sampleInterval,
			activeByDevice,
			detailRows,
			flowRows,
			cursorRows,
			sessionRows,
			totals.upload,
			totals.download,
		); err != nil {
			log.Printf("gatewaypanel: persist traffic samples failed: %v", err)
		} else {
			c.lastPersist = sampledAt
			c.pendingTotalUp = 0
			c.pendingTotalDn = 0
			c.pendingInterval = 0
			c.detailPending = make(map[colDetailKey]*colDetailAccum)
			c.flowPending = make(map[colFlowKey]*colFlowAccum)
			c.dashCacheMu.Lock()
			c.dashCache = make(map[string]colDashCacheEntry)
			c.dashCacheMu.Unlock()
		}
	}

	// Anomaly evaluation
	handler := c.getAnomalyHandler()
	if svc, ok := handler.(*TrafficAnomalyService); ok && svc != nil {
		anomalySettings := svc.Store.GetSettings()
		if enabled, _ := anomalySettings["enabled"].(bool); enabled {
			threshold, _ := hlthAsInt64(anomalySettings["thresholdBytes"])
			windowSeconds, _ := hlthAsInt(anomalySettings["windowSeconds"])
			if windowSeconds <= 0 {
				windowSeconds = anomDefaultWindowSeconds
			}
			protected := hlthCloneStringSlice(anomalySettings["protectedTargets"])
			c.anomalyWindow.Prune(wallTime, windowSeconds)
			for dk, delta := range anomalyDeltas {
				c.anomalyWindow.Record(wallTime, dk.sourceIP, dk.target, delta[0], delta[1])
				winUp, winDn, winTraffic := c.anomalyWindow.Usage(dk.sourceIP, dk.target, wallTime, windowSeconds)
				if winTraffic < threshold {
					continue
				}
				var matching []map[string]any
				for _, row := range transformed {
					if hlthAsString(row["route"]) == "proxy" &&
						hlthAsString(row["sourceIP"]) == dk.sourceIP &&
						NormalizedAnomalyTarget(hlthAsString(row["host"]), hlthAsString(row["destinationIP"])) == dk.target {
						matching = append(matching, row)
					}
				}
				if len(matching) == 0 {
					continue
				}
				rep := matching[0]
				repTotal := rep["upload"].(int64) + rep["download"].(int64)
				for _, m := range matching[1:] {
					if t := m["upload"].(int64) + m["download"].(int64); t > repTotal {
						rep = m
						repTotal = t
					}
				}
				if IsProtectedAnomalyTarget(hlthAsString(rep["host"]), hlthAsString(rep["destinationIP"]), protected) {
					continue
				}
				affectedIDs := make([]string, 0, len(matching))
				for _, m := range matching {
					if cid := hlthAsString(m["id"]); cid != "" {
						affectedIDs = append(affectedIDs, cid)
					}
				}
				candidate := make(map[string]any, len(rep)+6)
				for k, v := range rep {
					candidate[k] = v
				}
				candidate["windowTraffic"] = winTraffic
				candidate["windowUpload"] = winUp
				candidate["windowDownload"] = winDn
				candidate["windowSeconds"] = windowSeconds
				candidate["affectedConnectionIds"] = affectedIDs
				candidate["anomalyKey"] = fmt.Sprintf("%s:%s:%d", dk.sourceIP, dk.target, wallTime)
				svc.EvaluateWindowCandidate(ctx, candidate, anomalySettings)
			}
		}
	} else if handler != nil {
		// Generic TrafficAnomalyHandler fallback.
		c.anomalyWindow.Prune(wallTime, anomDefaultWindowSeconds)
		for dk, delta := range anomalyDeltas {
			c.anomalyWindow.Record(wallTime, dk.sourceIP, dk.target, delta[0], delta[1])
		}
		for i, conn := range rawCopy {
			if i >= len(transformed) {
				break
			}
			row := transformed[i]
			if hlthAsString(row["route"]) != "proxy" {
				continue
			}
			srcIP := hlthAsString(row["sourceIP"])
			tgt := NormalizedAnomalyTarget(conn.Metadata.Host, conn.Metadata.DestinationIP)
			_, _, winTraffic := c.anomalyWindow.Usage(srcIP, tgt, wallTime, anomDefaultWindowSeconds)
			if winTraffic >= anomDefaultThresholdBytes {
				handler.EvaluateConnection(
					ctx,
					conn,
					hlthAsString(row["device"]),
					"proxy",
					hlthAsString(row["rule"]),
					hlthAsString(row["policy"]),
					hlthAsString(row["node"]),
					winTraffic,
				)
			}
		}
	}

	return nil
}

func (c *TrafficCollector) persist(
	ts int64,
	deltaUp int64,
	deltaDown int64,
	sampleInterval int64,
	activeByDevice map[string]int,
	detailRows []colDetailRow,
	flowRows []colFlowInsertRow,
	cursorRows []colCursorRow,
	sessionRows []colSessionRow,
	coreUp int64,
	coreDown int64,
) error {
	type devLeafKey struct {
		device string
		leaf   string
	}
	grouped := make(map[devLeafKey][2]int64)
	for _, fr := range flowRows {
		chainItems := colParseChainJSON(fr.chain)
		var leaf string
		if colContainsString(chainItems, "DIRECT") {
			leaf = "DIRECT"
		} else if len(chainItems) > 1 {
			leaf = chainItems[len(chainItems)-2]
		} else if len(chainItems) == 1 {
			leaf = chainItems[0]
		} else {
			leaf = "UNKNOWN"
		}
		k := devLeafKey{device: fr.device, leaf: leaf}
		cur := grouped[k]
		cur[0] += fr.up
		cur[1] += fr.down
		grouped[k] = cur
	}

	entries := make([]devLeafKey, 0, len(grouped))
	for k := range grouped {
		entries = append(entries, k)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].device != entries[j].device {
			return entries[i].device < entries[j].device
		}
		return entries[i].leaf < entries[j].leaf
	})

	rawUps := make([]int64, len(entries))
	rawDns := make([]int64, len(entries))
	for i, k := range entries {
		v := grouped[k]
		rawUps[i] = v[0]
		rawDns[i] = v[1]
	}
	upValues, unknownUp := colReconcileBytes(rawUps, deltaUp)
	downValues, unknownDown := colReconcileBytes(rawDns, deltaDown)

	type sampleRow struct {
		ts       int64
		device   string
		chain    string
		up       int64
		down     int64
		active   int
		interval int64
	}
	rows := make([]sampleRow, 0, len(entries)+1)
	for i, k := range entries {
		if upValues[i] > 0 || downValues[i] > 0 {
			rows = append(rows, sampleRow{
				ts:       ts,
				device:   k.device,
				chain:    k.leaf,
				up:       upValues[i],
				down:     downValues[i],
				active:   activeByDevice[k.device],
				interval: sampleInterval,
			})
		}
	}
	if unknownUp > 0 || unknownDown > 0 {
		rows = append(rows, sampleRow{
			ts:       ts,
			device:   "unknown",
			chain:    "UNKNOWN",
			up:       unknownUp,
			down:     unknownDown,
			active:   0,
			interval: sampleInterval,
		})
	}

	retentionDays := c.settings.RetentionDays
	if retentionDays < 1 {
		retentionDays = 30
	}
	sessionRetention := retentionDays
	if sessionRetention < colConnectionSessionRetentionDays {
		sessionRetention = colConnectionSessionRetentionDays
	}
	cutoff := ts - int64(retentionDays)*86400
	connCutoff := ts - int64(sessionRetention)*86400
	dayStart := calendarStart(c.loc, "day", ts)

	type classKey struct {
		device     string
		routeClass string
	}
	classTotals := make(map[classKey][2]int64)
	for _, r := range rows {
		rc := "proxy"
		if r.chain == "DIRECT" {
			rc = "direct"
		} else if r.chain == "UNKNOWN" {
			rc = "unknown"
		}
		ck := classKey{device: r.device, routeClass: rc}
		cur := classTotals[ck]
		cur[0] += r.up
		cur[1] += r.down
		classTotals[ck] = cur
	}

	type peakKey struct {
		scope string
		key   string
	}
	peakUpdates := make(map[peakKey][2]float64)
	for _, r := range rows {
		iv := r.interval
		if iv < 1 {
			iv = 1
		}
		ur := float64(r.up) / float64(iv)
		dr := float64(r.down) / float64(iv)
		pk := peakKey{scope: "device", key: r.device}
		cur, exists := peakUpdates[pk]
		if !exists {
			peakUpdates[pk] = [2]float64{ur, dr}
		} else {
			if ur > cur[0] {
				cur[0] = ur
			}
			if dr > cur[1] {
				cur[1] = dr
			}
			peakUpdates[pk] = cur
		}
	}
	for _, fr := range flowRows {
		ur := float64(fr.up) / 10.0
		dr := float64(fr.down) / 10.0
		pk := peakKey{scope: "exit", key: fr.chain}
		cur, exists := peakUpdates[pk]
		if !exists {
			peakUpdates[pk] = [2]float64{ur, dr}
		} else {
			if ur > cur[0] {
				cur[0] = ur
			}
			if dr > cur[1] {
				cur[1] = dr
			}
			peakUpdates[pk] = cur
		}
	}

	return c.db.WithTx(func(tx *sql.Tx) error {
		if len(rows) > 0 {
			stmt, err := tx.Prepare("INSERT INTO traffic_samples(ts,device,chain,up_bytes,down_bytes,active,interval_seconds) VALUES(?,?,?,?,?,?,?)")
			if err != nil {
				return err
			}
			for _, r := range rows {
				if _, err := stmt.Exec(r.ts, r.device, r.chain, r.up, r.down, r.active, r.interval); err != nil {
					_ = stmt.Close()
					return err
				}
			}
			_ = stmt.Close()

			dStmt, err := tx.Prepare(`
				INSERT INTO traffic_daily_rollups(day_start,device,chain,up_bytes,down_bytes,active_peak,samples)
				VALUES(?,?,?,?,?,?,?)
				ON CONFLICT(day_start,device,chain) DO UPDATE SET
					up_bytes=up_bytes+excluded.up_bytes,
					down_bytes=down_bytes+excluded.down_bytes,
					active_peak=MAX(active_peak,excluded.active_peak),
					samples=samples+excluded.samples
			`)
			if err != nil {
				return err
			}
			for _, r := range rows {
				if _, err := dStmt.Exec(dayStart, r.device, r.chain, r.up, r.down, r.active, 1); err != nil {
					_ = dStmt.Close()
					return err
				}
			}
			_ = dStmt.Close()
		}

		if len(detailRows) > 0 {
			stmt, err := tx.Prepare("INSERT INTO traffic_detail_samples(ts,device,service,host,exit_mode,up_bytes,down_bytes,connections) VALUES(?,?,?,?,?,?,?,?)")
			if err != nil {
				return err
			}
			for _, d := range detailRows {
				if _, err := stmt.Exec(d.ts, d.device, d.service, d.host, d.exitMode, d.up, d.down, d.connections); err != nil {
					_ = stmt.Close()
					return err
				}
			}
			_ = stmt.Close()

			ddStmt, err := tx.Prepare(`
				INSERT INTO traffic_detail_daily_rollups(day_start,device,service,host,exit_mode,up_bytes,down_bytes,connections)
				VALUES(?,?,?,?,?,?,?,?)
				ON CONFLICT(day_start,device,service,host,exit_mode) DO UPDATE SET
					up_bytes=up_bytes+excluded.up_bytes,
					down_bytes=down_bytes+excluded.down_bytes,
					connections=connections+excluded.connections
			`)
			if err != nil {
				return err
			}
			for _, d := range detailRows {
				if _, err := ddStmt.Exec(dayStart, d.device, d.service, d.host, d.exitMode, d.up, d.down, d.connections); err != nil {
					_ = ddStmt.Close()
					return err
				}
			}
			_ = ddStmt.Close()
		}

		if len(flowRows) > 0 {
			stmt, err := tx.Prepare("INSERT INTO traffic_flow_samples(ts,device,rule,chain,up_bytes,down_bytes) VALUES(?,?,?,?,?,?)")
			if err != nil {
				return err
			}
			for _, fr := range flowRows {
				if _, err := stmt.Exec(fr.ts, fr.device, fr.rule, fr.chain, fr.up, fr.down); err != nil {
					_ = stmt.Close()
					return err
				}
			}
			_ = stmt.Close()

			dfStmt, err := tx.Prepare(`
				INSERT INTO traffic_flow_daily_rollups(day_start,device,rule,chain,up_bytes,down_bytes)
				VALUES(?,?,?,?,?,?)
				ON CONFLICT(day_start,device,rule,chain) DO UPDATE SET
					up_bytes=up_bytes+excluded.up_bytes,
					down_bytes=down_bytes+excluded.down_bytes
			`)
			if err != nil {
				return err
			}
			for _, fr := range flowRows {
				if _, err := dfStmt.Exec(dayStart, fr.device, fr.rule, fr.chain, fr.up, fr.down); err != nil {
					_ = dfStmt.Close()
					return err
				}
			}
			_ = dfStmt.Close()
		}

		if len(classTotals) > 0 {
			cStmt, err := tx.Prepare(`
				INSERT INTO traffic_class_daily_rollups(day_start,device,route_class,up_bytes,down_bytes)
				VALUES(?,?,?,?,?)
				ON CONFLICT(day_start,device,route_class) DO UPDATE SET
					up_bytes=up_bytes+excluded.up_bytes,
					down_bytes=down_bytes+excluded.down_bytes
			`)
			if err != nil {
				return err
			}
			for ck, v := range classTotals {
				if _, err := cStmt.Exec(dayStart, ck.device, ck.routeClass, v[0], v[1]); err != nil {
					_ = cStmt.Close()
					return err
				}
			}
			_ = cStmt.Close()
		}

		if len(peakUpdates) > 0 {
			pStmt, err := tx.Prepare(`
				INSERT INTO runtime_peak_rates(scope,key,peak_up_rate,peak_down_rate,updated_at)
				VALUES(?,?,?,?,?)
				ON CONFLICT(scope,key) DO UPDATE SET
					peak_up_rate=MAX(peak_up_rate,excluded.peak_up_rate),
					peak_down_rate=MAX(peak_down_rate,excluded.peak_down_rate),
					updated_at=excluded.updated_at
			`)
			if err != nil {
				return err
			}
			for pk, v := range peakUpdates {
				if _, err := pStmt.Exec(pk.scope, pk.key, v[0], v[1], ts); err != nil {
					_ = pStmt.Close()
					return err
				}
			}
			_ = pStmt.Close()
		}

		if len(sessionRows) > 0 {
			sStmt, err := tx.Prepare(`
				INSERT INTO connection_sessions(
					id,device,host,destination_ip,destination_port,network,rule,chain,
					started_at,last_seen_at,upload_bytes,download_bytes,
					rule_type,rule_payload,rule_source,rule_source_id,rule_label
				) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT(id) DO UPDATE SET
					device=excluded.device,
					host=excluded.host,
					destination_ip=excluded.destination_ip,
					destination_port=excluded.destination_port,
					network=excluded.network,
					rule=excluded.rule,
					chain=excluded.chain,
					last_seen_at=excluded.last_seen_at,
					ended_at=NULL,
					upload_bytes=excluded.upload_bytes,
					download_bytes=excluded.download_bytes,
					rule_type=excluded.rule_type,
					rule_payload=excluded.rule_payload,
					rule_source=excluded.rule_source,
					rule_source_id=excluded.rule_source_id,
					rule_label=excluded.rule_label
			`)
			if err != nil {
				return err
			}
			for _, sr := range sessionRows {
				if _, err := sStmt.Exec(
					sr.id, sr.device, sr.host, sr.dstIP, sr.dstPort, sr.network, sr.rule, sr.chainJSON,
					sr.startedAt, sr.lastSeenAt, sr.upload, sr.download,
					sr.ruleType, sr.rulePayload, sr.ruleSource, sr.ruleSourceID, sr.ruleLabel,
				); err != nil {
					_ = sStmt.Close()
					return err
				}
			}
			_ = sStmt.Close()
		}

		if _, err := tx.Exec("UPDATE connection_sessions SET ended_at = ? WHERE ended_at IS NULL AND last_seen_at < ?", ts, ts); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM connection_cursors"); err != nil {
			return err
		}
		if len(cursorRows) > 0 {
			curStmt, err := tx.Prepare("INSERT INTO connection_cursors(id,upload_bytes,download_bytes,seen_at) VALUES(?,?,?,?)")
			if err != nil {
				return err
			}
			for _, cr := range cursorRows {
				if _, err := curStmt.Exec(cr.id, cr.upload, cr.download, cr.seenAt); err != nil {
					_ = curStmt.Close()
					return err
				}
			}
			_ = curStmt.Close()
		}
		if _, err := tx.Exec(
			"INSERT INTO collector_state(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at",
			"mihomo_upload_total", coreUp, ts,
		); err != nil {
			return err
		}
		if _, err := tx.Exec(
			"INSERT INTO collector_state(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at",
			"mihomo_download_total", coreDown, ts,
		); err != nil {
			return err
		}

		if _, err := tx.Exec("DELETE FROM traffic_samples WHERE ts < ?", cutoff); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM traffic_detail_samples WHERE ts < ?", cutoff); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM traffic_flow_samples WHERE ts < ?", cutoff); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM connection_sessions WHERE last_seen_at < ?", connCutoff); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM traffic_detail_daily_rollups WHERE day_start < ?", dayStart-400*86400); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM traffic_flow_daily_rollups WHERE day_start < ?", dayStart-400*86400); err != nil {
			return err
		}
		return nil
	})
}

// LatestConnectionsFiltered returns active transformed connections scoped to user and excluding infra IPs.
func (c *TrafficCollector) LatestConnectionsFiltered(user User) []map[string]any {
	allowed := colReadableDeviceScope(user)
	c.mu.RLock()
	conns := c.connections
	c.mu.RUnlock()

	out := make([]map[string]any, 0, len(conns))
	for _, row := range conns {
		srcIP := fmt.Sprint(row["sourceIP"])
		if c.isInfrastructureSource(srcIP) {
			continue
		}
		if allowed != nil && !allowed[srcIP] {
			continue
		}
		out = append(out, row)
	}
	return out
}

// VisibleDevices returns active device rollups scoped to user and excluding infra IPs.
func (c *TrafficCollector) VisibleDevices(user User) []map[string]any {
	allowed := colReadableDeviceScope(user)
	c.mu.RLock()
	devs := c.devices
	c.mu.RUnlock()

	out := make([]map[string]any, 0, len(devs))
	for _, row := range devs {
		ip := fmt.Sprint(row["ip"])
		if c.isInfrastructureSource(ip) {
			continue
		}
		if allowed != nil && !allowed[ip] {
			continue
		}
		cp := make(map[string]any, len(row))
		for k, v := range row {
			cp[k] = v
		}
		out = append(out, cp)
	}
	return out
}

func (c *TrafficCollector) deviceAccessType(address string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(address))
	if err != nil {
		return "unknown"
	}
	pfx, err := netip.ParsePrefix(strings.TrimSpace(c.settings.LANNetwork))
	if err != nil {
		return "unknown"
	}
	if pfx.Contains(addr.Unmap()) {
		return "gateway"
	}
	return "proxy"
}

// SnapshotDashboard builds the GET /api/dashboard payload with 30s rollup caching.
func (c *TrafficCollector) SnapshotDashboard(user User, rangeKey string) (map[string]any, error) {
	now := time.Now().Unix()
	timelineStart, _, bucketSec, timeFmt, ok := rangeWindow(c.loc, rangeKey, now)
	if !ok {
		return nil, errors.New("不支持的时间范围")
	}

	connections := c.LatestConnectionsFiltered(user)
	allowed := colReadableDeviceScope(user)

	var scopeKey string
	if allowed == nil {
		scopeKey = "*"
	} else {
		scopeKey = strings.Join(colSortedKeys(allowed), ",")
	}
	cacheKey := rangeKey + "|" + scopeKey

	buildWhere := func(timeCol string, start int64, end *int64) (string, []any) {
		conds := []string{timeCol + " >= ?"}
		params := []any{start}
		if end != nil {
			conds = append(conds, timeCol+" < ?")
			params = append(params, *end)
		}
		if allowed != nil {
			if len(allowed) == 0 {
				conds = append(conds, "1 = 0")
			} else {
				sorted := colSortedKeys(allowed)
				conds = append(conds, fmt.Sprintf("device IN (%s)", colPlaceholders(len(sorted))))
				for _, ip := range sorted {
					params = append(params, ip)
				}
			}
		}
		return strings.Join(conds, " AND "), params
	}

	var data colDashCacheData
	c.dashCacheMu.Lock()
	if entry, exists := c.dashCache[cacheKey]; exists && time.Since(entry.at).Seconds() < colDashboardCacheTTLSeconds {
		data = entry.data
	} else {
		monthStart := calendarStart(c.loc, "month", now)
		prevMonthStart := calendarStart(c.loc, "month", monthStart-1)
		todayStart := calendarStart(c.loc, "day", now)
		yesterdayStart := calendarStart(c.loc, "day", todayStart-1)

		monthWhere, monthParams := buildWhere("day_start", monthStart, nil)
		prevMonthWhere, prevMonthParams := buildWhere("day_start", prevMonthStart, &monthStart)
		todayWhere, todayParams := buildWhere("day_start", todayStart, nil)
		yesterdayWhere, yesterdayParams := buildWhere("day_start", yesterdayStart, &todayStart)
		timelineWhere, timelineParams := buildWhere("ts", timelineStart, nil)

		var err error
		queryTotal := func(where string, params []any) (int64, error) {
			var v int64
			qerr := c.db.SQL.QueryRow(
				"SELECT COALESCE(SUM(up_bytes + down_bytes), 0) FROM traffic_daily_rollups WHERE "+where,
				params...,
			).Scan(&v)
			return v, qerr
		}

		if data.currentTotal, err = queryTotal(monthWhere, monthParams); err != nil {
			c.dashCacheMu.Unlock()
			return nil, err
		}
		if data.previousTotal, err = queryTotal(prevMonthWhere, prevMonthParams); err != nil {
			c.dashCacheMu.Unlock()
			return nil, err
		}
		if data.todayTotal, err = queryTotal(todayWhere, todayParams); err != nil {
			c.dashCacheMu.Unlock()
			return nil, err
		}
		if data.yesterdayTotal, err = queryTotal(yesterdayWhere, yesterdayParams); err != nil {
			c.dashCacheMu.Unlock()
			return nil, err
		}

		devRows, err := c.db.SQL.Query(
			"SELECT device, COALESCE(SUM(up_bytes + down_bytes), 0) total FROM traffic_daily_rollups WHERE "+monthWhere+" AND device != 'unknown' GROUP BY device ORDER BY total DESC",
			monthParams...,
		)
		if err != nil {
			c.dashCacheMu.Unlock()
			return nil, err
		}
		for devRows.Next() {
			var r colDeviceTotalRow
			if devRows.Scan(&r.device, &r.total) == nil {
				data.deviceRows = append(data.deviceRows, r)
			}
		}
		_ = devRows.Close()

		exRows, err := c.db.SQL.Query(
			"SELECT chain, COALESCE(SUM(up_bytes + down_bytes), 0) total FROM traffic_flow_daily_rollups WHERE "+monthWhere+" GROUP BY chain ORDER BY total DESC",
			monthParams...,
		)
		if err != nil {
			c.dashCacheMu.Unlock()
			return nil, err
		}
		for exRows.Next() {
			var r colExitRow
			if exRows.Scan(&r.chain, &r.total) == nil {
				data.exitRows = append(data.exitRows, r)
			}
		}
		_ = exRows.Close()

		var tRows *sql.Rows
		if rangeKey == "month" {
			mWhere, mParams := buildWhere("day_start", timelineStart, nil)
			tRows, err = c.db.SQL.Query(
				"SELECT day_start bucket, COALESCE(SUM(up_bytes), 0) up, COALESCE(SUM(down_bytes), 0) down FROM traffic_daily_rollups WHERE "+mWhere+" GROUP BY day_start ORDER BY day_start",
				mParams...,
			)
		} else {
			qParams := append([]any{bucketSec, bucketSec}, timelineParams...)
			tRows, err = c.db.SQL.Query(
				"SELECT (ts / ?) * ? bucket, COALESCE(SUM(up_bytes), 0) up, COALESCE(SUM(down_bytes), 0) down FROM traffic_samples WHERE "+timelineWhere+" GROUP BY bucket ORDER BY bucket",
				qParams...,
			)
		}
		if err != nil {
			c.dashCacheMu.Unlock()
			return nil, err
		}
		for tRows.Next() {
			var b colTimelineBucket
			if tRows.Scan(&b.bucket, &b.up, &b.down) == nil {
				data.timelineRows = append(data.timelineRows, b)
			}
		}
		_ = tRows.Close()

		if len(c.dashCache) >= colDashboardCacheMaxEntries {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range c.dashCache {
				if oldestKey == "" || v.at.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.at
				}
			}
			delete(c.dashCache, oldestKey)
		}
		c.dashCache[cacheKey] = colDashCacheEntry{at: time.Now(), data: data}
	}
	c.dashCacheMu.Unlock()

	aliases := c.DeviceAliases()
	devicesByIP := make(map[string]map[string]any)
	for _, dev := range c.VisibleDevices(user) {
		devicesByIP[fmt.Sprint(dev["ip"])] = dev
	}
	for _, dr := range data.deviceRows {
		if c.isInfrastructureSource(dr.device) {
			continue
		}
		dev, exists := devicesByIP[dr.device]
		if !exists {
			name := aliases[dr.device]
			if name == "" {
				name = dr.device
			}
			dev = map[string]any{
				"ip":     dr.device,
				"name":   name,
				"active": 0,
				"up":     float64(0),
				"down":   float64(0),
				"total":  int64(0),
			}
			devicesByIP[dr.device] = dev
		}
		dev["total"] = dr.total
	}
	devices := make([]map[string]any, 0, len(devicesByIP))
	for _, dev := range devicesByIP {
		devices = append(devices, dev)
	}
	sort.Slice(devices, func(i, j int) bool {
		ti, _ := hlthAsInt64(devices[i]["total"])
		tj, _ := hlthAsInt64(devices[j]["total"])
		if ti != tj {
			return ti > tj
		}
		ui, _ := hlthAsFloat64(devices[i]["up"])
		di, _ := hlthAsFloat64(devices[i]["down"])
		uj, _ := hlthAsFloat64(devices[j]["up"])
		dj, _ := hlthAsFloat64(devices[j]["down"])
		ri := ui + di
		rj := uj + dj
		if ri != rj {
			return ri > rj
		}
		return fmt.Sprint(devices[i]["ip"]) < fmt.Sprint(devices[j]["ip"])
	})

	chains := colExclusiveExitUsage(c.getNodeSource(), c.getGeoIP(), data.exitRows, data.currentTotal)
	timeline := colTrafficTimeline(c.loc, data.timelineRows, timeFmt)
	timelineSummary := colTrafficSummary(data.timelineRows)

	var monthChange, dayChange float64
	if data.previousTotal > 0 {
		monthChange = colRound1((float64(data.currentTotal)/float64(data.previousTotal) - 1.0) * 100.0)
	}
	if data.yesterdayTotal > 0 {
		dayChange = colRound1((float64(data.todayTotal)/float64(data.yesterdayTotal) - 1.0) * 100.0)
	}

	var sumUpRate, sumDownRate int64
	for _, conn := range connections {
		if v, ok := hlthAsInt64(conn["upRate"]); ok {
			sumUpRate += v
		}
		if v, ok := hlthAsInt64(conn["downRate"]); ok {
			sumDownRate += v
		}
	}

	uptime := int64(time.Since(c.startedMono).Seconds())
	if uptime < 0 {
		uptime = 0
	}

	return map[string]any{
		"status": map[string]any{
			"online":  c.Online(),
			"version": c.Version(),
			"uptime":  fmt.Sprintf("%d 天 %d 小时", uptime/86400, (uptime%86400)/3600),
			"health":  c.healthSnapshot(),
		},
		"totals": map[string]any{
			"active":        len(connections),
			"upRate":        sumUpRate,
			"downRate":      sumDownRate,
			"month":         data.currentTotal,
			"previousMonth": data.previousTotal,
			"monthChange":   monthChange,
			"today":         data.todayTotal,
			"dayChange":     dayChange,
		},
		"timeline":              timeline,
		"timelineRange":         rangeKey,
		"timelineBucketSeconds": bucketSec,
		"timelineSummary":       timelineSummary,
		"devices":               devices,
		"chains":                chains,
		"connections":           connections,
	}, nil
}

// KnownDevices merges live sources with retained audit inventory, respecting user scope.
func (c *TrafficCollector) KnownDevices(user User) ([]map[string]any, error) {
	allowed := colReadableDeviceScope(user)
	aliases := c.DeviceAliases()
	if allowed != nil && len(allowed) == 0 {
		return []map[string]any{}, nil
	}

	conds := []string{"device != 'unknown'"}
	params := make([]any, 0)
	if allowed != nil {
		sorted := colSortedKeys(allowed)
		conds = append(conds, fmt.Sprintf("device IN (%s)", colPlaceholders(len(sorted))))
		for _, ip := range sorted {
			params = append(params, ip)
		}
	}

	rows, err := c.db.SQL.Query(
		`SELECT device, MIN(day_start) first_seen, MAX(day_start) last_seen,
		        COALESCE(SUM(up_bytes + down_bytes), 0) historical_total, COALESCE(MAX(active_peak), 0) max_active
		 FROM traffic_daily_rollups
		 WHERE `+strings.Join(conds, " AND ")+`
		 GROUP BY device
		 ORDER BY last_seen DESC`,
		params...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	inventory := make(map[string]map[string]any)
	now := time.Now().Unix()
	for _, dev := range c.VisibleDevices(user) {
		ip := fmt.Sprint(dev["ip"])
		dev["lastSeen"] = now
		inventory[ip] = dev
	}

	for rows.Next() {
		var addr string
		var firstSeen, lastSeen, histTotal, maxActive int64
		if err := rows.Scan(&addr, &firstSeen, &lastSeen, &histTotal, &maxActive); err != nil {
			return nil, err
		}
		if c.isInfrastructureSource(addr) {
			continue
		}
		dev, exists := inventory[addr]
		if !exists {
			name := aliases[addr]
			if name == "" {
				name = addr
			}
			dev = map[string]any{
				"ip":     addr,
				"name":   name,
				"active": 0,
				"up":     float64(0),
				"down":   float64(0),
				"total":  int64(0),
			}
			inventory[addr] = dev
		}
		prevLast, _ := hlthAsInt64(dev["lastSeen"])
		if lastSeen > prevLast {
			prevLast = lastSeen
		}
		dev["firstSeen"] = firstSeen
		dev["lastSeen"] = prevLast
		dev["historicalTotal"] = histTotal
		dev["maxActive"] = maxActive
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if allowed == nil {
		for addr := range aliases {
			if c.isInfrastructureSource(addr) {
				continue
			}
			if _, exists := inventory[addr]; !exists {
				inventory[addr] = map[string]any{
					"ip":       addr,
					"name":     aliases[addr],
					"active":   0,
					"up":       float64(0),
					"down":     float64(0),
					"total":    int64(0),
					"lastSeen": nil,
				}
			}
		}
	} else {
		for addr := range allowed {
			if c.isInfrastructureSource(addr) {
				continue
			}
			if _, exists := inventory[addr]; !exists {
				name := aliases[addr]
				if name == "" {
					name = addr
				}
				inventory[addr] = map[string]any{
					"ip":       addr,
					"name":     name,
					"active":   0,
					"up":       float64(0),
					"down":     float64(0),
					"total":    int64(0),
					"lastSeen": nil,
				}
			}
		}
	}

	result := make([]map[string]any, 0, len(inventory))
	for addr, dev := range inventory {
		if label := aliases[addr]; label != "" {
			dev["name"] = label
		} else if fmt.Sprint(dev["name"]) == "" {
			dev["name"] = addr
		}
		dev["sourceType"] = c.deviceAccessType(addr)
		result = append(result, dev)
	}
	sort.Slice(result, func(i, j int) bool {
		ai, _ := hlthAsInt(result[i]["active"])
		aj, _ := hlthAsInt(result[j]["active"])
		if (ai > 0) != (aj > 0) {
			return ai > 0
		}
		li, _ := hlthAsInt64(result[i]["lastSeen"])
		lj, _ := hlthAsInt64(result[j]["lastSeen"])
		if li != lj {
			return li > lj
		}
		return fmt.Sprint(result[i]["ip"]) < fmt.Sprint(result[j]["ip"])
	})
	return result, nil
}

// ConnectionStatistics builds the GET /api/connection-statistics payload.
func (c *TrafficCollector) ConnectionStatistics(user User, rangeKey, status string, limit, offset int) (map[string]any, error) {
	span, ok := connectionHistoryRanges[rangeKey]
	if !ok {
		return nil, errors.New("不支持的时间范围")
	}
	now := time.Now().Unix()
	start := now - span
	allowed := colReadableDeviceScope(user)

	scopeConds := []string{"last_seen_at >= ?"}
	scopeParams := []any{start}
	if len(c.infraIPs) > 0 {
		sorted := colSortedKeys(c.infraIPs)
		scopeConds = append(scopeConds, fmt.Sprintf("device NOT IN (%s)", colPlaceholders(len(sorted))))
		for _, ip := range sorted {
			scopeParams = append(scopeParams, ip)
		}
	}
	if allowed != nil {
		if len(allowed) == 0 {
			scopeConds = append(scopeConds, "1 = 0")
		} else {
			sorted := colSortedKeys(allowed)
			scopeConds = append(scopeConds, fmt.Sprintf("device IN (%s)", colPlaceholders(len(sorted))))
			for _, ip := range sorted {
				scopeParams = append(scopeParams, ip)
			}
		}
	}
	scopeWhere := strings.Join(scopeConds, " AND ")
	statusCond := "1 = 1"
	if status == "active" {
		statusCond = "ended_at IS NULL"
	} else if status == "history" {
		statusCond = "ended_at IS NOT NULL"
	}

	var totalCount, activeCount, historyCount, devicesCount, trafficTotal int64
	if err := c.db.SQL.QueryRow(
		`SELECT COUNT(*),
		        COALESCE(SUM(CASE WHEN ended_at IS NULL THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN ended_at IS NOT NULL THEN 1 ELSE 0 END), 0),
		        COUNT(DISTINCT device),
		        COALESCE(SUM(upload_bytes + download_bytes), 0)
		 FROM connection_sessions WHERE `+scopeWhere,
		scopeParams...,
	).Scan(&totalCount, &activeCount, &historyCount, &devicesCount, &trafficTotal); err != nil {
		return nil, err
	}

	var matchedCount int64
	if err := c.db.SQL.QueryRow(
		"SELECT COUNT(*) FROM connection_sessions WHERE "+scopeWhere+" AND "+statusCond,
		scopeParams...,
	).Scan(&matchedCount); err != nil {
		return nil, err
	}

	queryParams := append(append([]any(nil), scopeParams...), limit, offset)
	rows, err := c.db.SQL.Query(
		`SELECT id,device,host,destination_ip,destination_port,network,rule,chain,
		        started_at,last_seen_at,ended_at,upload_bytes,download_bytes,termination_reason,
		        rule_type,rule_payload,rule_source,rule_source_id,rule_label
		 FROM connection_sessions
		 WHERE `+scopeWhere+` AND `+statusCond+`
		 ORDER BY CASE WHEN ended_at IS NULL THEN 0 ELSE 1 END, last_seen_at DESC
		 LIMIT ? OFFSET ?`,
		queryParams...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	aliases := c.DeviceAliases()
	liveByID := make(map[string]map[string]any)
	for _, row := range c.LatestConnectionsFiltered(user) {
		liveByID[fmt.Sprint(row["id"])] = row
	}
	ruleHooks := c.getRuleHooks()

	sessions := make([]map[string]any, 0)
	for rows.Next() {
		var (
			id, dev, host, dstIP, dstPort, network, ruleStr, chainStr string
			startedAt, lastSeenAt, upBytes, downBytes                 int64
			endedAt                                                   sql.NullInt64
			termReason                                                sql.NullString
			ruleType, rulePayload, ruleSource, ruleSourceID, ruleLbl  string
		)
		if err := rows.Scan(
			&id, &dev, &host, &dstIP, &dstPort, &network, &ruleStr, &chainStr,
			&startedAt, &lastSeenAt, &endedAt, &upBytes, &downBytes, &termReason,
			&ruleType, &rulePayload, &ruleSource, &ruleSourceID, &ruleLbl,
		); err != nil {
			return nil, err
		}
		if startedAt == 0 {
			if lastSeenAt > 0 {
				startedAt = lastSeenAt
			} else {
				startedAt = now
			}
		}
		if lastSeenAt == 0 {
			lastSeenAt = startedAt
		}
		chain := colParseChainJSON(chainStr)
		var endedVal any
		endRef := now
		sessStatus := "active"
		if endedAt.Valid {
			endedVal = endedAt.Int64
			endRef = endedAt.Int64
			sessStatus = "ended"
		}
		durSec := endRef - startedAt
		if durSec < 0 {
			durSec = 0
		}
		storedLabel := ruleLbl
		if storedLabel == "" {
			storedLabel = ruleStr
		}
		rm := colResolveRuleMatch(ruleHooks, ruleType, rulePayload, storedLabel)

		activeRow := liveByID[id]
		node := colRuntimeExitName(chain)
		var upRate, downRate int64
		if activeRow != nil {
			if n := hlthAsString(activeRow["node"]); n != "" {
				node = n
			}
			upRate, _ = hlthAsInt64(activeRow["upRate"])
			downRate, _ = hlthAsInt64(activeRow["downRate"])
		}
		deviceName := aliases[dev]
		if deviceName == "" {
			deviceName = dev
		}
		if network == "" {
			network = "tcp"
		}
		var termVal any
		if termReason.Valid {
			termVal = termReason.String
		}

		sessions = append(sessions, map[string]any{
			"id":                id,
			"device":            deviceName,
			"sourceIP":          dev,
			"host":              host,
			"destinationIP":     dstIP,
			"destinationPort":   dstPort,
			"network":           network,
			"rule":              rm.Label,
			"ruleType":          rm.Type,
			"rulePayload":       rm.Payload,
			"ruleSource":        rm.Source,
			"ruleSourceId":      rm.SourceID,
			"ruleSourceLabel":   rm.SourceLabel,
			"ruleDetail":        rm.Detail,
			"chain":             chain,
			"node":              node,
			"startedAt":         startedAt,
			"lastSeenAt":        lastSeenAt,
			"endedAt":           endedVal,
			"status":            sessStatus,
			"upload":            upBytes,
			"download":          downBytes,
			"upRate":            upRate,
			"downRate":          downRate,
			"durationSeconds":   durSec,
			"terminationReason": termVal,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	retentionDays := c.settings.RetentionDays
	if retentionDays < colConnectionSessionRetentionDays {
		retentionDays = colConnectionSessionRetentionDays
	}
	return map[string]any{
		"range":         rangeKey,
		"status":        status,
		"retentionDays": retentionDays,
		"summary": map[string]any{
			"active":  activeCount,
			"history": historyCount,
			"total":   totalCount,
			"devices": devicesCount,
			"traffic": trafficTotal,
			"matched": matchedCount,
		},
		"sessions": sessions,
	}, nil
}

func (c *TrafficCollector) ldgAvailablePolicyGroups(ctx context.Context) map[string]bool {
	groups := make(map[string]bool)
	if c.bridge != nil {
		if proxies, err := c.bridge.GetProxies(ctx); err == nil && len(proxies) > 0 {
			for name, data := range proxies {
				if hlthHasSliceAll(data) {
					groups[name] = true
				}
			}
			if len(groups) > 0 {
				return groups
			}
		}
	}
	for _, cfgPath := range []string{c.settings.ManagedConfigPath, c.settings.ConfigPath} {
		if strings.TrimSpace(cfgPath) == "" {
			continue
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			continue
		}
		var doc struct {
			ProxyGroups []struct {
				Name string `yaml:"name"`
			} `yaml:"proxy-groups"`
		}
		if yaml.Unmarshal(raw, &doc) == nil && len(doc.ProxyGroups) > 0 {
			for _, g := range doc.ProxyGroups {
				if g.Name != "" {
					groups[g.Name] = true
				}
			}
			return groups
		}
	}
	return groups
}

// TrafficLedger builds the GET /api/traffic-ledger payload with 2s TTL cache and single-flight concurrency gate.
func (c *TrafficCollector) TrafficLedger(
	ctx context.Context,
	user User,
	rangeKey, route, order, device, query string,
	limit, offset int,
	groupMode, visibility, target string,
) (map[string]any, error) {
	allowedList := colSortedKeys(colReadableDeviceScope(user))
	cacheKey := fmt.Sprintf("%d|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%d|%d",
		user.ID, user.Role, strings.Join(allowedList, ","),
		rangeKey, route, order, groupMode, visibility, device, query, target, limit, offset,
	)

	c.ldgCacheMu.Lock()
	if entry, ok := c.ldgCache[cacheKey]; ok && time.Since(entry.at).Seconds() <= ldgCacheTTLSeconds {
		res := entry.data
		c.ldgCacheMu.Unlock()
		return res, nil
	}
	c.ldgCacheMu.Unlock()

	select {
	case c.ldgSem <- struct{}{}:
		defer func() { <-c.ldgSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	c.ldgCacheMu.Lock()
	if entry, ok := c.ldgCache[cacheKey]; ok && time.Since(entry.at).Seconds() <= ldgCacheTTLSeconds {
		res := entry.data
		c.ldgCacheMu.Unlock()
		return res, nil
	}
	c.ldgCacheMu.Unlock()

	result, err := c.ldgQuery(ctx, user, rangeKey, route, order, device, query, limit, offset, groupMode, visibility, target)
	if err != nil {
		return nil, err
	}

	c.ldgCacheMu.Lock()
	if len(c.ldgCache) >= ldgCacheMaxEntries {
		c.ldgCache = make(map[string]ldgCacheEntry)
	}
	c.ldgCache[cacheKey] = ldgCacheEntry{at: time.Now(), data: result}
	c.ldgCacheMu.Unlock()
	return result, nil
}

func (c *TrafficCollector) ldgQuery(
	ctx context.Context,
	user User,
	rangeKey, route, order, device, query string,
	limit, offset int,
	groupMode, visibility, target string,
) (map[string]any, error) {
	span, ok := trafficLedgerRanges[rangeKey]
	if !ok {
		return nil, errors.New("不支持的时间范围")
	}
	now := time.Now().Unix()
	start := now - span
	if rangeKey == "month" {
		start = calendarStart(c.loc, "month", now)
	}
	allowed := colReadableDeviceScope(user)
	var minGroupTraffic int64
	if groupMode != "connection" && visibility == "significant" {
		minGroupTraffic = ldgSignificantBytes
	}

	targetExpr := "CASE WHEN trim(host) <> '' THEN lower(rtrim(trim(host), '.')) ELSE trim(destination_ip) END"
	routeExpr := "CASE WHEN instr(chain, 'DIRECT') > 0 THEN 'direct' ELSE 'proxy' END"

	conds := []string{"last_seen_at >= ?"}
	params := []any{start}
	if route == "proxy" {
		conds = append(conds, "instr(chain, 'DIRECT') = 0")
	} else if route == "direct" {
		conds = append(conds, "instr(chain, 'DIRECT') > 0")
	}
	if len(c.infraIPs) > 0 {
		sorted := colSortedKeys(c.infraIPs)
		conds = append(conds, fmt.Sprintf("device NOT IN (%s)", colPlaceholders(len(sorted))))
		for _, ip := range sorted {
			params = append(params, ip)
		}
	}
	if device != "" {
		if allowed != nil && !allowed[device] {
			return map[string]any{
				"range":      rangeKey,
				"route":      route,
				"visibility": visibility,
				"summary": map[string]any{
					"events":       0,
					"groups":       0,
					"allGroups":    0,
					"hiddenGroups": 0,
					"traffic":      0,
					"devices":      0,
				},
				"events": []map[string]any{},
			}, nil
		}
		conds = append(conds, "device = ?")
		params = append(params, device)
	} else if allowed != nil {
		if len(allowed) == 0 {
			conds = append(conds, "1 = 0")
		} else {
			sorted := colSortedKeys(allowed)
			conds = append(conds, fmt.Sprintf("device IN (%s)", colPlaceholders(len(sorted))))
			for _, ip := range sorted {
				params = append(params, ip)
			}
		}
	}
	if query != "" {
		pattern := "%" + strings.ToLower(query) + "%"
		conds = append(conds, "(lower(host) LIKE ? OR lower(destination_ip) LIKE ? OR lower(device) LIKE ? OR lower(rule) LIKE ? OR lower(chain) LIKE ?)")
		params = append(params, pattern, pattern, pattern, pattern, pattern)
	}
	if target != "" {
		normTarget := strings.ToLower(strings.TrimRight(strings.TrimSpace(target), "."))
		conds = append(conds, targetExpr+" = ?")
		params = append(params, normTarget)
	}
	where := strings.Join(conds, " AND ")

	var sumEvents, sumDevices, sumUpload, sumDownload int64
	if err := c.db.SQL.QueryRow(
		`SELECT COUNT(*), COUNT(DISTINCT device), COALESCE(SUM(upload_bytes), 0), COALESCE(SUM(download_bytes), 0)
		 FROM connection_sessions WHERE `+where,
		params...,
	).Scan(&sumEvents, &sumDevices, &sumUpload, &sumDownload); err != nil {
		return nil, err
	}

	type ldgRow struct {
		id                string
		device            string
		host              string
		dstIP             string
		dstPort           string
		network           string
		rule              string
		chain             string
		startedAt         int64
		lastSeenAt        int64
		endedAt           sql.NullInt64
		uploadBytes       int64
		downloadBytes     int64
		ruleType          string
		rulePayload       string
		ruleSource        string
		ruleSourceID      string
		ruleLabel         string
		connectionCount   int64
		activeConnections int64
		ruleVariants      int64
		pathVariants      int64
		firstStartedAt    int64
		groupLastSeenAt   int64
		durationSeconds   int64
		routeKey          string
		targetKey         string
	}

	var (
		allGroupCount int64
		groupCount    int64
		scannedRows   []ldgRow
	)

	if groupMode == "connection" {
		ordering := "last_seen_at DESC, upload_bytes + download_bytes DESC"
		if order == "traffic" {
			ordering = "upload_bytes + download_bytes DESC, last_seen_at DESC"
		}
		qParams := append(append([]any(nil), params...), limit, offset)
		rows, err := c.db.SQL.Query(
			fmt.Sprintf(`
				SELECT id,device,host,destination_ip,destination_port,network,rule,chain,
				       started_at,last_seen_at,ended_at,upload_bytes,download_bytes,
				       rule_type,rule_payload,rule_source,rule_source_id,rule_label,
				       1 connection_count, CASE WHEN ended_at IS NULL THEN 1 ELSE 0 END active_connections,
				       1 rule_variants, 1 path_variants, started_at first_started_at,
				       last_seen_at group_last_seen_at, 0 duration_seconds, %s route_key,
				       %s target_key
				FROM connection_sessions WHERE %s
				ORDER BY %s LIMIT ? OFFSET ?`,
				routeExpr, targetExpr, where, ordering,
			),
			qParams...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r ldgRow
			if err := rows.Scan(
				&r.id, &r.device, &r.host, &r.dstIP, &r.dstPort, &r.network, &r.rule, &r.chain,
				&r.startedAt, &r.lastSeenAt, &r.endedAt, &r.uploadBytes, &r.downloadBytes,
				&r.ruleType, &r.rulePayload, &r.ruleSource, &r.ruleSourceID, &r.ruleLabel,
				&r.connectionCount, &r.activeConnections, &r.ruleVariants, &r.pathVariants,
				&r.firstStartedAt, &r.groupLastSeenAt, &r.durationSeconds, &r.routeKey, &r.targetKey,
			); err != nil {
				_ = rows.Close()
				return nil, err
			}
			scannedRows = append(scannedRows, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		groupCount = sumEvents
		allGroupCount = groupCount
	} else {
		gsParams := append([]any{minGroupTraffic}, params...)
		if err := c.db.SQL.QueryRow(
			fmt.Sprintf(`
				SELECT COUNT(*) all_groups,
				       COALESCE(SUM(CASE WHEN traffic >= ? THEN 1 ELSE 0 END), 0) visible_groups
				FROM (
					SELECT SUM(upload_bytes + download_bytes) traffic
					FROM connection_sessions WHERE %s
					GROUP BY device, %s, %s
				)`, where, targetExpr, routeExpr),
			gsParams...,
		).Scan(&allGroupCount, &groupCount); err != nil {
			return nil, err
		}

		groupOrdering := "grouped.group_last_seen_at DESC, grouped.upload_bytes + grouped.download_bytes DESC"
		if order == "traffic" {
			groupOrdering = "grouped.upload_bytes + grouped.download_bytes DESC, grouped.group_last_seen_at DESC"
		}
		qParams := make([]any, 0, 1+2*len(params)+3)
		qParams = append(qParams, now)
		qParams = append(qParams, params...)
		qParams = append(qParams, params...)
		qParams = append(qParams, minGroupTraffic, limit, offset)

		rows, err := c.db.SQL.Query(
			fmt.Sprintf(`
				WITH grouped AS (
					SELECT device,
					       %s target_key,
					       %s route_key,
					       COUNT(*) connection_count,
					       COALESCE(SUM(CASE WHEN ended_at IS NULL THEN 1 ELSE 0 END), 0) active_connections,
					       COALESCE(SUM(upload_bytes), 0) upload_bytes,
					       COALESCE(SUM(download_bytes), 0) download_bytes,
					       COALESCE(MIN(started_at), 0) first_started_at,
					       COALESCE(MAX(last_seen_at), 0) group_last_seen_at,
					       COALESCE(SUM(MAX(0, COALESCE(ended_at, ?) - started_at)), 0) duration_seconds,
					       COUNT(DISTINCT COALESCE(NULLIF(rule_label, ''), NULLIF(rule, ''), 'unknown')) rule_variants,
					       COUNT(DISTINCT chain) path_variants
					FROM connection_sessions WHERE %s
					GROUP BY device, target_key, route_key
				), ranked AS (
					SELECT id, device,
					       %s target_key,
					       %s route_key,
					       ROW_NUMBER() OVER (
					           PARTITION BY device, %s, %s
					           ORDER BY last_seen_at DESC, upload_bytes + download_bytes DESC, id
					       ) row_rank
					FROM connection_sessions WHERE %s
				)
				SELECT representative.id, representative.device, representative.host,
				       representative.destination_ip, representative.destination_port,
				       representative.network, representative.rule, representative.chain,
				       representative.started_at, representative.last_seen_at,
				       representative.ended_at,
				       grouped.upload_bytes, grouped.download_bytes,
				       representative.rule_type, representative.rule_payload,
				       representative.rule_source, representative.rule_source_id,
				       representative.rule_label,
				       grouped.connection_count, grouped.active_connections,
				       grouped.rule_variants, grouped.path_variants,
				       grouped.first_started_at, grouped.group_last_seen_at,
				       grouped.duration_seconds, grouped.route_key, grouped.target_key
				FROM grouped JOIN ranked
				  ON ranked.device = grouped.device
				 AND ranked.target_key = grouped.target_key
				 AND ranked.route_key = grouped.route_key
				 AND ranked.row_rank = 1
				JOIN connection_sessions representative ON representative.id = ranked.id
				WHERE grouped.upload_bytes + grouped.download_bytes >= ?
				ORDER BY %s LIMIT ? OFFSET ?`,
				targetExpr, routeExpr, where,
				targetExpr, routeExpr, targetExpr, routeExpr, where,
				groupOrdering,
			),
			qParams...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r ldgRow
			if err := rows.Scan(
				&r.id, &r.device, &r.host, &r.dstIP, &r.dstPort, &r.network, &r.rule, &r.chain,
				&r.startedAt, &r.lastSeenAt, &r.endedAt, &r.uploadBytes, &r.downloadBytes,
				&r.ruleType, &r.rulePayload, &r.ruleSource, &r.ruleSourceID, &r.ruleLabel,
				&r.connectionCount, &r.activeConnections, &r.ruleVariants, &r.pathVariants,
				&r.firstStartedAt, &r.groupLastSeenAt, &r.durationSeconds, &r.routeKey, &r.targetKey,
			); err != nil {
				_ = rows.Close()
				return nil, err
			}
			scannedRows = append(scannedRows, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}

	aliases := c.DeviceAliases()
	groupNames := c.ldgAvailablePolicyGroups(ctx)
	ruleHooks := c.getRuleHooks()
	grouped := groupMode != "connection"

	events := make([]map[string]any, 0, len(scannedRows))
	for _, r := range scannedRows {
		chain := colParseChainJSON(r.chain)
		direct := r.routeKey == "direct"

		var policies []string
		for _, item := range chain {
			if groupNames[item] {
				policies = append(policies, item)
			}
		}
		var policy string
		if len(policies) > 0 {
			policy = policies[len(policies)-1]
		} else if direct {
			policy = "DIRECT"
		} else if len(chain) > 1 {
			policy = chain[len(chain)-2]
		} else {
			policy = chain[len(chain)-1]
		}

		node := "DIRECT"
		if !direct {
			if chain[len(chain)-1] != policy {
				node = chain[len(chain)-1]
			} else {
				node = ""
			}
		}

		startedAt := r.firstStartedAt
		if startedAt == 0 {
			startedAt = r.startedAt
		}
		if startedAt == 0 {
			startedAt = r.lastSeenAt
		}
		if startedAt == 0 {
			startedAt = now
		}
		lastSeenAt := r.groupLastSeenAt
		if lastSeenAt == 0 {
			lastSeenAt = r.lastSeenAt
		}
		if lastSeenAt == 0 {
			lastSeenAt = startedAt
		}

		var endedVal any
		statusStr := "ended"
		endRef := lastSeenAt
		if r.activeConnections > 0 {
			endedVal = nil
			statusStr = "active"
			endRef = now
		} else {
			endedVal = lastSeenAt
		}

		durSec := r.durationSeconds
		if !grouped {
			durSec = endRef - startedAt
			if durSec < 0 {
				durSec = 0
			}
		}
		spanSec := lastSeenAt - startedAt
		if spanSec < 0 {
			spanSec = 0
		}

		service, _ := colServiceFor(r.host, r.dstIP)
		storedLabel := r.ruleLabel
		if storedLabel == "" {
			storedLabel = r.rule
		}
		rm := colResolveRuleMatch(ruleHooks, r.ruleType, r.rulePayload, storedLabel)

		eventID := r.id
		if grouped {
			eventID = fmt.Sprintf("%s|%s|%s", r.device, r.routeKey, r.targetKey)
		}
		deviceName := aliases[r.device]
		if deviceName == "" {
			deviceName = r.device
		}
		network := r.network
		if network == "" {
			network = "tcp"
		}
		routeVal := "proxy"
		if direct {
			routeVal = "direct"
		}
		connCount := r.connectionCount
		if connCount < 1 {
			connCount = 1
		}
		ruleVars := r.ruleVariants
		if ruleVars < 1 {
			ruleVars = 1
		}
		pathVars := r.pathVariants
		if pathVars < 1 {
			pathVars = 1
		}

		events = append(events, map[string]any{
			"id":                 eventID,
			"latestConnectionId": r.id,
			"grouped":            grouped,
			"status":             statusStr,
			"device":             deviceName,
			"sourceIP":           r.device,
			"service":            service,
			"host":               r.host,
			"destinationIP":      r.dstIP,
			"destinationPort":    r.dstPort,
			"network":            network,
			"route":              routeVal,
			"rule":               rm.Label,
			"ruleType":           rm.Type,
			"rulePayload":        rm.Payload,
			"ruleSource":         rm.Source,
			"ruleSourceId":       rm.SourceID,
			"ruleSourceLabel":    rm.SourceLabel,
			"ruleDetail":         rm.Detail,
			"chain":              chain,
			"policyId":           policy,
			"nodeId":             node,
			"policy":             displayName(policy),
			"node":               displayName(node),
			"targetKey":          r.targetKey,
			"startedAt":          startedAt,
			"lastSeenAt":         lastSeenAt,
			"endedAt":            endedVal,
			"durationSeconds":    durSec,
			"spanSeconds":        spanSec,
			"connectionCount":    connCount,
			"activeConnections":  r.activeConnections,
			"ruleVariants":       ruleVars,
			"pathVariants":       pathVars,
			"upload":             r.uploadBytes,
			"download":           r.downloadBytes,
			"traffic":            r.uploadBytes + r.downloadBytes,
		})
	}

	retentionDays := c.settings.RetentionDays
	if retentionDays < colConnectionSessionRetentionDays {
		retentionDays = colConnectionSessionRetentionDays
	}
	unit := "device-target"
	if !grouped {
		unit = "connection"
	}
	hiddenGroups := allGroupCount - groupCount
	if hiddenGroups < 0 {
		hiddenGroups = 0
	}

	return map[string]any{
		"range":                     rangeKey,
		"route":                     route,
		"order":                     order,
		"visibility":                visibility,
		"significantThresholdBytes": ldgSignificantBytes,
		"retentionDays":             retentionDays,
		"precision": map[string]any{
			"unit":             unit,
			"target":           "host-or-ip",
			"urlPathAvailable": false,
		},
		"summary": map[string]any{
			"events":       sumEvents,
			"groups":       groupCount,
			"allGroups":    allGroupCount,
			"hiddenGroups": hiddenGroups,
			"devices":      sumDevices,
			"upload":       sumUpload,
			"download":     sumDownload,
			"traffic":      sumUpload + sumDownload,
		},
		"events": events,
	}, nil
}

func anaReconcileClasses(total, direct, proxy int64) (int64, int64, int64) {
	classified := direct + proxy
	if classified <= total {
		return direct, proxy, total - classified
	}
	if classified <= 0 {
		return 0, 0, total
	}
	directScaled := int64(math.Floor(float64(direct) * float64(total) / float64(classified)))
	return directScaled, total - directScaled, 0
}

// TrafficAnalysis builds the GET /api/traffic-analysis payload.
func (c *TrafficCollector) TrafficAnalysis(
	user User,
	rangeKey, device, groupBy, metric, service, attributionPeriod string,
) (map[string]any, int, error) {
	now := time.Now().Unix()
	startedAt, seconds, _, _, ok := rangeWindow(c.loc, rangeKey, now)
	if !ok {
		return nil, http.StatusUnprocessableEntity, errors.New("不支持的时间范围")
	}
	useDaily := rangeKey == "month"
	if !useDaily && seconds > int64(c.settings.RetentionDays)*86400 {
		return nil, http.StatusUnprocessableEntity, fmt.Errorf("当前审计数据仅保留 %d 天", c.settings.RetentionDays)
	}
	allowed := colReadableDeviceScope(user)
	if allowed != nil && device != "" && !allowed[device] {
		return nil, http.StatusNotFound, errors.New("设备不存在或无权查看")
	}

	timeCol := "ts"
	sourceTable := "traffic_detail_samples"
	totalTable := "traffic_samples"
	classTable := "traffic_samples"
	classExpr := "CASE WHEN chain = 'DIRECT' THEN 'direct' WHEN chain = 'UNKNOWN' THEN 'unknown' ELSE 'proxy' END"
	if useDaily {
		timeCol = "day_start"
		sourceTable = "traffic_detail_daily_rollups"
		totalTable = "traffic_daily_rollups"
		classTable = "traffic_class_daily_rollups"
		classExpr = "route_class"
	}

	conds := []string{timeCol + " >= ?"}
	vals := []any{startedAt}
	if device != "" {
		conds = append(conds, "device = ?")
		vals = append(vals, device)
	} else if allowed != nil {
		if len(allowed) == 0 {
			conds = append(conds, "1 = 0")
		} else {
			sorted := colSortedKeys(allowed)
			conds = append(conds, fmt.Sprintf("device IN (%s)", colPlaceholders(len(sorted))))
			for _, ip := range sorted {
				vals = append(vals, ip)
			}
		}
	}
	where := strings.Join(conds, " AND ")
	primary := "service"
	if groupBy == "target" {
		primary = "host"
	}

	type mainRow struct {
		name        string
		service     string
		up          int64
		down        int64
		connections int64
	}
	rows, err := c.db.SQL.Query(
		fmt.Sprintf(
			"SELECT %s name, MIN(service) service, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down, COALESCE(SUM(connections),0) connections FROM %s WHERE %s AND exit_mode = 'proxy' GROUP BY %s",
			primary, sourceTable, where, primary,
		),
		vals...,
	)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	var mainRows []mainRow
	for rows.Next() {
		var r mainRow
		if err := rows.Scan(&r.name, &r.service, &r.up, &r.down, &r.connections); err != nil {
			_ = rows.Close()
			return nil, http.StatusInternalServerError, err
		}
		mainRows = append(mainRows, r)
	}
	_ = rows.Close()

	type detRow struct {
		service     string
		host        string
		up          int64
		down        int64
		connections int64
	}
	var detailRows []detRow
	if groupBy == "service" {
		dRows, err := c.db.SQL.Query(
			fmt.Sprintf(
				"SELECT service, host, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down, COALESCE(SUM(connections),0) connections FROM %s WHERE %s AND exit_mode = 'proxy' GROUP BY service, host ORDER BY up + down DESC",
				sourceTable, where,
			),
			vals...,
		)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		for dRows.Next() {
			var dr detRow
			if dRows.Scan(&dr.service, &dr.host, &dr.up, &dr.down, &dr.connections) == nil {
				detailRows = append(detailRows, dr)
			}
		}
		_ = dRows.Close()
	}

	proxyDevRows, err := c.db.SQL.Query(
		fmt.Sprintf("SELECT DISTINCT device FROM %s WHERE %s AND exit_mode = 'proxy' AND device != 'unknown'", sourceTable, where),
		vals...,
	)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	proxyDeviceCount := 0
	for proxyDevRows.Next() {
		var dev string
		if proxyDevRows.Scan(&dev) == nil && !c.isInfrastructureSource(dev) {
			proxyDeviceCount++
		}
	}
	_ = proxyDevRows.Close()

	var totalUp, totalDown int64
	if err := c.db.SQL.QueryRow(
		fmt.Sprintf("SELECT COALESCE(SUM(up_bytes),0), COALESCE(SUM(down_bytes),0) FROM %s WHERE %s", totalTable, where),
		vals...,
	).Scan(&totalUp, &totalDown); err != nil {
		return nil, http.StatusInternalServerError, err
	}

	classRows, err := c.db.SQL.Query(
		fmt.Sprintf("SELECT %s route_class, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM %s WHERE %s GROUP BY %s", classExpr, classTable, where, classExpr),
		vals...,
	)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	classTotals := make(map[string][2]int64)
	for classRows.Next() {
		var rc string
		var up, dn int64
		if classRows.Scan(&rc, &up, &dn) == nil {
			classTotals[rc] = [2]int64{up, dn}
		}
	}
	_ = classRows.Close()

	directUp, proxyUp, unknownUp := anaReconcileClasses(totalUp, classTotals["direct"][0], classTotals["proxy"][0])
	directDown, proxyDown, unknownDown := anaReconcileClasses(totalDown, classTotals["direct"][1], classTotals["proxy"][1])

	var totalConnections, rawDetailTotal int64
	for _, r := range mainRows {
		totalConnections += r.connections
		rawDetailTotal += r.up + r.down
	}
	var detailScale float64
	if rawDetailTotal > 0 {
		detailScale = float64(proxyUp+proxyDown) / float64(rawDetailTotal)
	}
	denominator := proxyUp + proxyDown
	if metric == "connections" {
		denominator = totalConnections
	}

	detailsBySvc := make(map[string][]map[string]any)
	for _, dr := range detailRows {
		detailsBySvc[dr.service] = append(detailsBySvc[dr.service], map[string]any{
			"host":        dr.host,
			"up":          int64(math.RoundToEven(float64(dr.up) * detailScale)),
			"down":        int64(math.RoundToEven(float64(dr.down) * detailScale)),
			"connections": dr.connections,
		})
	}

	items := make([]map[string]any, 0, len(mainRows))
	for _, r := range mainRows {
		up := int64(math.RoundToEven(float64(r.up) * detailScale))
		down := int64(math.RoundToEven(float64(r.down) * detailScale))
		val := up + down
		if metric == "connections" {
			val = r.connections
		}
		svcName := r.service
		if groupBy == "service" {
			svcName = r.name
		}
		icon := anaServiceIcons[svcName]
		if icon == "" {
			icon = "globe"
		}
		var pct float64
		if denominator > 0 {
			pct = colRound1(float64(val) / float64(denominator) * 100.0)
		}
		dets := detailsBySvc[r.name]
		if dets == nil {
			dets = []map[string]any{}
		} else if len(dets) > 12 {
			dets = dets[:12]
		}
		items = append(items, map[string]any{
			"id":          r.name,
			"name":        r.name,
			"service":     svcName,
			"icon":        icon,
			"up":          up,
			"down":        down,
			"traffic":     up + down,
			"connections": r.connections,
			"percent":     pct,
			"details":     dets,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if metric == "connections" {
			ci := items[i]["connections"].(int64)
			cj := items[j]["connections"].(int64)
			if ci != cj {
				return ci > cj
			}
		} else {
			ti := items[i]["traffic"].(int64)
			tj := items[j]["traffic"].(int64)
			if ti != tj {
				return ti > tj
			}
		}
		return fmt.Sprint(items[i]["name"]) < fmt.Sprint(items[j]["name"])
	})

	selectedService := ""
	if service != "" {
		for _, item := range items {
			if fmt.Sprint(item["name"]) == service || fmt.Sprint(item["service"]) == service {
				selectedService = fmt.Sprint(item["service"])
				break
			}
		}
	}
	if selectedService == "" && len(items) > 0 {
		selectedService = fmt.Sprint(items[0]["service"])
	}

	attribution := map[string]any{
		"service": selectedService,
		"period":  attributionPeriod,
		"buckets": []map[string]any{},
		"devices": []map[string]any{},
	}

	if selectedService != "" {
		var attrTable, attrTime, bucketExpr string
		var attrStart int64
		switch attributionPeriod {
		case "hour":
			attrTable = "traffic_detail_samples"
			attrTime = "ts"
			attrStart = now - 24*3600
			bucketExpr = "(ts / 3600) * 3600"
		case "day":
			attrTable = "traffic_detail_daily_rollups"
			attrTime = "day_start"
			attrStart = calendarStart(c.loc, "day", now-6*86400)
			bucketExpr = "day_start"
		default:
			attrTable = "traffic_detail_daily_rollups"
			attrTime = "day_start"
			attrStart = calendarStart(c.loc, "year", now) - 32*86400
			_, offsetSec := time.Now().In(c.loc).Zone()
			bucketExpr = fmt.Sprintf("strftime('%%Y-%%m', day_start, 'unixepoch', '%+d seconds')", offsetSec)
		}

		attrConds := []string{attrTime + " >= ?", "service = ?", "exit_mode = 'proxy'"}
		attrVals := []any{attrStart, selectedService}
		if device != "" {
			attrConds = append(attrConds, "device = ?")
			attrVals = append(attrVals, device)
		} else if allowed != nil {
			if len(allowed) == 0 {
				attrConds = append(attrConds, "1 = 0")
			} else {
				sorted := colSortedKeys(allowed)
				attrConds = append(attrConds, fmt.Sprintf("device IN (%s)", colPlaceholders(len(sorted))))
				for _, ip := range sorted {
					attrVals = append(attrVals, ip)
				}
			}
		}

		aRows, err := c.db.SQL.Query(
			fmt.Sprintf(
				"SELECT %s bucket, device, COALESCE(SUM(up_bytes + down_bytes), 0) total FROM %s WHERE %s GROUP BY bucket, device ORDER BY bucket",
				bucketExpr, attrTable, strings.Join(attrConds, " AND "),
			),
			attrVals...,
		)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}

		aliases := c.DeviceAliases()
		bucketMap := make(map[string]map[string]any)
		bucketOrder := make([]string, 0)
		deviceTotals := make(map[string]int64)

		for aRows.Next() {
			var rawBucket any
			var dev string
			var total int64
			if err := aRows.Scan(&rawBucket, &dev, &total); err != nil {
				_ = aRows.Close()
				return nil, http.StatusInternalServerError, err
			}
			var keyStr, label string
			if attributionPeriod == "month" {
				keyStr = fmt.Sprint(rawBucket)
				label = keyStr
			} else {
				tsVal, _ := hlthAsInt64(rawBucket)
				keyStr = strconv.FormatInt(tsVal, 10)
				if attributionPeriod == "hour" {
					label = time.Unix(tsVal, 0).In(c.loc).Format("15:04")
				} else {
					label = time.Unix(tsVal, 0).In(c.loc).Format("01-02")
				}
			}
			bucket, exists := bucketMap[keyStr]
			if !exists {
				bucket = map[string]any{
					"time":   label,
					"values": map[string]int64{},
				}
				bucketMap[keyStr] = bucket
				bucketOrder = append(bucketOrder, keyStr)
			}
			amount := int64(math.RoundToEven(float64(total) * detailScale))
			bucket["values"].(map[string]int64)[dev] = amount
			deviceTotals[dev] += amount
		}
		_ = aRows.Close()

		buckets := make([]map[string]any, 0, len(bucketOrder))
		for _, k := range bucketOrder {
			buckets = append(buckets, bucketMap[k])
		}

		var attributedTotal int64
		for _, v := range deviceTotals {
			attributedTotal += v
		}
		if attributedTotal <= 0 {
			attributedTotal = 1
		}

		type dt struct {
			ip     string
			amount int64
		}
		devList := make([]dt, 0, len(deviceTotals))
		for ip, amt := range deviceTotals {
			devList = append(devList, dt{ip: ip, amount: amt})
		}
		sort.Slice(devList, func(i, j int) bool {
			if devList[i].amount != devList[j].amount {
				return devList[i].amount > devList[j].amount
			}
			return devList[i].ip < devList[j].ip
		})
		if len(devList) > 6 {
			devList = devList[:6]
		}
		attrDevices := make([]map[string]any, 0, len(devList))
		for _, d := range devList {
			if c.isInfrastructureSource(d.ip) {
				continue
			}
			name := aliases[d.ip]
			if name == "" {
				name = d.ip
			}
			attrDevices = append(attrDevices, map[string]any{
				"ip":      d.ip,
				"name":    name,
				"traffic": d.amount,
				"percent": colRound1(float64(d.amount) / float64(attributedTotal) * 100.0),
			})
		}
		attribution["buckets"] = buckets
		attribution["devices"] = attrDevices
	}

	if len(items) > 50 {
		items = items[:50]
	}

	return map[string]any{
		"range":   rangeKey,
		"groupBy": groupBy,
		"metric":  metric,
		"totals": map[string]any{
			"up":           totalUp,
			"down":         totalDown,
			"traffic":      totalUp + totalDown,
			"connections":  totalConnections,
			"proxyUp":      proxyUp,
			"proxyDown":    proxyDown,
			"proxy":        proxyUp + proxyDown,
			"directUp":     directUp,
			"directDown":   directDown,
			"direct":       directUp + directDown,
			"unknownUp":    unknownUp,
			"unknownDown":  unknownDown,
			"unknown":      unknownUp + unknownDown,
			"proxyDevices": proxyDeviceCount,
		},
		"items":       items,
		"attribution": attribution,
		"generatedAt": time.Now().Unix(),
	}, http.StatusOK, nil
}

// TrafficHistory builds the GET /api/traffic-history payload (monthly & yearly proxy-only totals).
func (c *TrafficCollector) TrafficHistory(user User) (map[string]any, error) {
	allowed := colReadableDeviceScope(user)
	conds := make([]string, 0, 1)
	vals := make([]any, 0)
	if allowed != nil {
		if len(allowed) == 0 {
			conds = append(conds, "1 = 0")
		} else {
			sorted := colSortedKeys(allowed)
			conds = append(conds, fmt.Sprintf("device IN (%s)", colPlaceholders(len(sorted))))
			for _, ip := range sorted {
				vals = append(vals, ip)
			}
		}
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	rows, err := c.db.SQL.Query(
		"SELECT day_start, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM traffic_daily_rollups "+where+" GROUP BY day_start ORDER BY day_start",
		vals...,
	)
	if err != nil {
		return nil, err
	}
	type dayRow struct {
		dayStart int64
		up       int64
		down     int64
	}
	var allDays []dayRow
	for rows.Next() {
		var r dayRow
		if err := rows.Scan(&r.dayStart, &r.up, &r.down); err != nil {
			_ = rows.Close()
			return nil, err
		}
		allDays = append(allDays, r)
	}
	_ = rows.Close()

	directConds := append(append([]string(nil), conds...), "route_class = 'direct'")
	directRows, err := c.db.SQL.Query(
		"SELECT day_start, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM traffic_class_daily_rollups WHERE "+strings.Join(directConds, " AND ")+" GROUP BY day_start ORDER BY day_start",
		vals...,
	)
	if err != nil {
		return nil, err
	}
	directByDay := make(map[int64][2]int64)
	for directRows.Next() {
		var ds, up, dn int64
		if directRows.Scan(&ds, &up, &dn) == nil {
			directByDay[ds] = [2]int64{up, dn}
		}
	}
	_ = directRows.Close()

	monthTotals := make(map[string][2]int64)
	yearTotals := make(map[string][2]int64)
	for _, r := range allDays {
		moment := time.Unix(r.dayStart, 0).In(c.loc)
		mKey := moment.Format("2006-01")
		yKey := moment.Format("2006")
		dir := directByDay[r.dayStart]
		pUp := r.up - dir[0]
		if pUp < 0 {
			pUp = 0
		}
		pDn := r.down - dir[1]
		if pDn < 0 {
			pDn = 0
		}
		mt := monthTotals[mKey]
		mt[0] += pUp
		mt[1] += pDn
		monthTotals[mKey] = mt

		yt := yearTotals[yKey]
		yt[0] += pUp
		yt[1] += pDn
		yearTotals[yKey] = yt
	}

	buildPeriodRows := func(src map[string][2]int64, monthly bool) []map[string]any {
		keys := make([]string, 0, len(src))
		for k := range src {
			keys = append(keys, k)
		}
		sort.Sort(sort.Reverse(sort.StringSlice(keys)))
		out := make([]map[string]any, 0, len(keys))
		for _, p := range keys {
			v := src[p]
			var label string
			if monthly && len(p) >= 7 {
				mNum, _ := strconv.Atoi(p[5:7])
				label = fmt.Sprintf("%s 年 %d 月", p[:4], mNum)
			} else {
				label = p + " 年"
			}
			out = append(out, map[string]any{
				"period": p,
				"label":  label,
				"up":     v[0],
				"down":   v[1],
				"total":  v[0] + v[1],
			})
		}
		return out
	}

	nowTime := time.Now().In(c.loc)
	curMonth := nowTime.Format("2006-01")
	prevMonth := time.Unix(calendarStart(c.loc, "month", nowTime.Unix())-1, 0).In(c.loc).Format("2006-01")
	curYear := nowTime.Format("2006")
	prevYear := strconv.Itoa(nowTime.Year() - 1)

	months := buildPeriodRows(monthTotals, true)
	years := buildPeriodRows(yearTotals, false)

	var recordedTotal int64
	for _, y := range years {
		recordedTotal += y["total"].(int64)
	}
	sumPair := func(m map[string][2]int64, key string) int64 {
		v := m[key]
		return v[0] + v[1]
	}

	return map[string]any{
		"currentMonth":  sumPair(monthTotals, curMonth),
		"previousMonth": sumPair(monthTotals, prevMonth),
		"currentYear":   sumPair(yearTotals, curYear),
		"previousYear":  sumPair(yearTotals, prevYear),
		"recordedTotal": recordedTotal,
		"months":        months,
		"years":         years,
	}, nil
}

// DeviceDetail builds the GET /api/devices/{ip} payload.
func (c *TrafficCollector) DeviceDetail(user User, deviceIP, rangeKey string) (map[string]any, int, error) {
	if c.isInfrastructureSource(deviceIP) {
		return nil, http.StatusNotFound, errors.New("设备不存在或无权查看")
	}
	now := time.Now().Unix()
	startedAt, rangeSeconds, bucketSeconds, timeFmt, ok := rangeWindow(c.loc, rangeKey, now)
	if !ok {
		return nil, http.StatusUnprocessableEntity, errors.New("不支持的时间范围")
	}

	known, err := c.KnownDevices(user)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	var selected map[string]any
	for _, row := range known {
		if fmt.Sprint(row["ip"]) == deviceIP {
			selected = row
			break
		}
	}
	if selected == nil {
		return nil, http.StatusNotFound, errors.New("设备不存在或无权查看")
	}

	conns := c.LatestConnectionsFiltered(user)
	liveDestMap := make(map[string]map[string]any)
	for _, row := range conns {
		if fmt.Sprint(row["sourceIP"]) != deviceIP {
			continue
		}
		key := hlthAsString(row["host"])
		if key == "" {
			key = hlthAsString(row["destinationIP"])
		}
		item, exists := liveDestMap[key]
		if !exists {
			item = map[string]any{
				"host":        key,
				"rule":        row["rule"],
				"rate":        int64(0),
				"up":          int64(0),
				"down":        int64(0),
				"traffic":     int64(0),
				"connections": 0,
			}
			liveDestMap[key] = item
		}
		ur, _ := hlthAsInt64(row["upRate"])
		dr, _ := hlthAsInt64(row["downRate"])
		up, _ := hlthAsInt64(row["upload"])
		dn, _ := hlthAsInt64(row["download"])
		item["rate"] = item["rate"].(int64) + ur + dr
		item["up"] = item["up"].(int64) + up
		item["down"] = item["down"].(int64) + dn
		item["traffic"] = item["up"].(int64) + item["down"].(int64)
		item["connections"] = item["connections"].(int) + 1
	}

	var (
		history   []colTimelineBucket
		histDests []struct {
			host        string
			service     string
			up          int64
			down        int64
			connections int64
		}
		flowRows []colFlowRow
	)

	if rangeKey == "month" {
		hRows, err := c.db.SQL.Query(
			"SELECT day_start bucket, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM traffic_daily_rollups WHERE device = ? AND day_start >= ? GROUP BY day_start ORDER BY day_start",
			deviceIP, startedAt,
		)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		for hRows.Next() {
			var b colTimelineBucket
			if hRows.Scan(&b.bucket, &b.up, &b.down) == nil {
				history = append(history, b)
			}
		}
		_ = hRows.Close()

		dRows, err := c.db.SQL.Query(
			"SELECT host, MIN(service) service, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down, COALESCE(SUM(connections),0) connections FROM traffic_detail_daily_rollups WHERE device = ? AND day_start >= ? GROUP BY host ORDER BY up + down DESC LIMIT 100",
			deviceIP, startedAt,
		)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		for dRows.Next() {
			var d struct {
				host        string
				service     string
				up          int64
				down        int64
				connections int64
			}
			if dRows.Scan(&d.host, &d.service, &d.up, &d.down, &d.connections) == nil {
				histDests = append(histDests, d)
			}
		}
		_ = dRows.Close()

		fRows, err := c.db.SQL.Query(
			"SELECT rule, chain, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM traffic_flow_daily_rollups WHERE device = ? AND day_start >= ? GROUP BY rule, chain ORDER BY up + down DESC",
			deviceIP, startedAt,
		)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		for fRows.Next() {
			var f colFlowRow
			if fRows.Scan(&f.rule, &f.chain, &f.up, &f.down) == nil {
				flowRows = append(flowRows, f)
			}
		}
		_ = fRows.Close()
	} else {
		hRows, err := c.db.SQL.Query(
			"SELECT (ts / ?) * ? bucket, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM traffic_samples WHERE device = ? AND ts >= ? GROUP BY bucket ORDER BY bucket",
			bucketSeconds, bucketSeconds, deviceIP, startedAt,
		)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		for hRows.Next() {
			var b colTimelineBucket
			if hRows.Scan(&b.bucket, &b.up, &b.down) == nil {
				history = append(history, b)
			}
		}
		_ = hRows.Close()

		dRows, err := c.db.SQL.Query(
			"SELECT host, MIN(service) service, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down, COALESCE(SUM(connections),0) connections FROM traffic_detail_samples WHERE device = ? AND ts >= ? GROUP BY host ORDER BY up + down DESC LIMIT 100",
			deviceIP, startedAt,
		)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		for dRows.Next() {
			var d struct {
				host        string
				service     string
				up          int64
				down        int64
				connections int64
			}
			if dRows.Scan(&d.host, &d.service, &d.up, &d.down, &d.connections) == nil {
				histDests = append(histDests, d)
			}
		}
		_ = dRows.Close()

		fRows, err := c.db.SQL.Query(
			"SELECT rule, chain, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM traffic_flow_samples WHERE device = ? AND ts >= ? GROUP BY rule, chain ORDER BY up + down DESC",
			deviceIP, startedAt,
		)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		for fRows.Next() {
			var f colFlowRow
			if fRows.Scan(&f.rule, &f.chain, &f.up, &f.down) == nil {
				flowRows = append(flowRows, f)
			}
		}
		_ = fRows.Close()
	}

	if len(flowRows) == 0 {
		fbTable := "traffic_samples"
		fbTime := "ts"
		if rangeKey == "month" {
			fbTable = "traffic_daily_rollups"
			fbTime = "day_start"
		}
		fbRows, err := c.db.SQL.Query(
			fmt.Sprintf("SELECT '历史汇总' rule, json_array(chain) chain, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM %s WHERE device = ? AND %s >= ? GROUP BY chain ORDER BY up + down DESC", fbTable, fbTime),
			deviceIP, startedAt,
		)
		if err == nil {
			for fbRows.Next() {
				var f colFlowRow
				if fbRows.Scan(&f.rule, &f.chain, &f.up, &f.down) == nil {
					flowRows = append(flowRows, f)
				}
			}
			_ = fbRows.Close()
		}
	}

	timeline := colTrafficTimeline(c.loc, history, timeFmt)
	rangeSummary := colTrafficSummary(history)

	spanSec := bucketSeconds
	if len(history) > 0 {
		spanSec = history[len(history)-1].bucket - history[0].bucket + bucketSeconds
	}
	if spanSec > rangeSeconds {
		spanSec = rangeSeconds
	}
	if spanSec < 1 {
		spanSec = 1
	}

	rangeDests := make([]map[string]any, 0, len(histDests))
	for _, d := range histDests {
		traffic := d.up + d.down
		rangeDests = append(rangeDests, map[string]any{
			"host":        d.host,
			"rule":        d.service,
			"rate":        int64(math.RoundToEven(float64(traffic) / float64(spanSec))),
			"up":          d.up,
			"down":        d.down,
			"traffic":     traffic,
			"connections": d.connections,
		})
	}

	liveDests := make([]map[string]any, 0, len(liveDestMap))
	for _, d := range liveDestMap {
		liveDests = append(liveDests, d)
	}
	sort.Slice(liveDests, func(i, j int) bool {
		return liveDests[i]["rate"].(int64) > liveDests[j]["rate"].(int64)
	})
	if len(liveDests) > 8 {
		liveDests = liveDests[:8]
	}

	destinations := rangeDests
	if rangeKey == "live" && len(liveDests) > 0 {
		destinations = liveDests
	}

	devName := hlthAsString(selected["name"])
	if devName == "" {
		devName = deviceIP
	}

	out := make(map[string]any, len(selected)+8)
	for k, v := range selected {
		out[k] = v
	}
	out["vendor"] = "局域网设备"
	out["range"] = rangeKey
	out["flow"] = colUsageFlow(devName, flowRows)
	out["flowRange"] = rangeKey
	out["destinations"] = destinations
	out["timeline"] = timeline
	out["timelineBucketSeconds"] = bucketSeconds
	out["rangeSummary"] = rangeSummary
	return out, http.StatusOK, nil
}

// DeviceSessions builds the GET /api/devices/{ip}/sessions payload.
func (c *TrafficCollector) DeviceSessions(user User, deviceIP, rangeKey string, limit int) (map[string]any, int, error) {
	allowed := colReadableDeviceScope(user)
	if c.isInfrastructureSource(deviceIP) || (allowed != nil && !allowed[deviceIP]) {
		return nil, http.StatusNotFound, errors.New("设备不存在或无权查看")
	}
	startedAt, _, _, _, ok := rangeWindow(c.loc, rangeKey, time.Now().Unix())
	if !ok {
		return nil, http.StatusUnprocessableEntity, errors.New("不支持的时间范围")
	}

	rows, err := c.db.SQL.Query(
		`SELECT id,device,host,destination_ip,destination_port,network,rule,chain,
		        started_at,last_seen_at,ended_at,upload_bytes,download_bytes,termination_reason
		 FROM connection_sessions
		 WHERE device = ? AND last_seen_at >= ?
		 ORDER BY last_seen_at DESC LIMIT ?`,
		deviceIP, startedAt, limit,
	)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	defer rows.Close()

	sessions := make([]map[string]any, 0)
	for rows.Next() {
		var (
			id, dev, host, dstIP, dstPort, network, ruleStr, chainStr string
			started, lastSeen, upBytes, downBytes                     int64
			ended                                                     sql.NullInt64
			termReason                                                sql.NullString
		)
		if err := rows.Scan(
			&id, &dev, &host, &dstIP, &dstPort, &network, &ruleStr, &chainStr,
			&started, &lastSeen, &ended, &upBytes, &downBytes, &termReason,
		); err != nil {
			return nil, http.StatusInternalServerError, err
		}
		var endedVal, termVal any
		if ended.Valid {
			endedVal = ended.Int64
		}
		if termReason.Valid {
			termVal = termReason.String
		}
		sessions = append(sessions, map[string]any{
			"id":                 id,
			"device":             dev,
			"host":               host,
			"destination_ip":     dstIP,
			"destination_port":   dstPort,
			"network":            network,
			"rule":               ruleStr,
			"chain":              colParseChainJSON(chainStr),
			"started_at":         started,
			"last_seen_at":       lastSeen,
			"ended_at":           endedVal,
			"upload_bytes":       upBytes,
			"download_bytes":     downBytes,
			"termination_reason": termVal,
			"traffic":            upBytes + downBytes,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, http.StatusInternalServerError, err
	}

	return map[string]any{
		"device":   deviceIP,
		"range":    rangeKey,
		"sessions": sessions,
	}, http.StatusOK, nil
}

// AuditQuery builds the GET /api/audit payload.
func (c *TrafficCollector) AuditQuery(user User, fromTS, toTS int64, device, chain string) (map[string]any, int, error) {
	if toTS <= fromTS || toTS-fromTS > int64(c.settings.RetentionDays)*86400 {
		return nil, http.StatusUnprocessableEntity, fmt.Errorf("查询范围必须在 1 秒到 %d 天之间", c.settings.RetentionDays)
	}
	conds := []string{"ts >= ?", "ts <= ?"}
	vals := []any{fromTS, toTS}
	if device != "" {
		conds = append(conds, "device = ?")
		vals = append(vals, device)
	}
	if chain != "" {
		conds = append(conds, "chain = ?")
		vals = append(vals, chain)
	}
	allowed := colReadableDeviceScope(user)
	if allowed != nil {
		if len(allowed) == 0 {
			conds = append(conds, "1 = 0")
		} else {
			sorted := colSortedKeys(allowed)
			conds = append(conds, fmt.Sprintf("device IN (%s)", colPlaceholders(len(sorted))))
			for _, ip := range sorted {
				vals = append(vals, ip)
			}
		}
	}
	where := strings.Join(conds, " AND ")

	tRows, err := c.db.SQL.Query(
		"SELECT (ts / 60) * 60 minute, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM traffic_samples WHERE "+where+" GROUP BY minute ORDER BY minute",
		vals...,
	)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	timeline := make([]map[string]any, 0)
	for tRows.Next() {
		var minute, up, dn int64
		if tRows.Scan(&minute, &up, &dn) == nil {
			timeline = append(timeline, map[string]any{
				"time": time.Unix(minute, 0).In(c.loc).Format(time.RFC3339),
				"up":   up,
				"down": dn,
			})
		}
	}
	_ = tRows.Close()

	dRows, err := c.db.SQL.Query(
		"SELECT device, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down, COALESCE(MAX(active),0) active FROM traffic_samples WHERE "+where+" GROUP BY device ORDER BY up + down DESC LIMIT 50",
		vals...,
	)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	devices := make([]map[string]any, 0)
	for dRows.Next() {
		var dev string
		var up, dn, active int64
		if dRows.Scan(&dev, &up, &dn, &active) == nil && !c.isInfrastructureSource(dev) {
			devices = append(devices, map[string]any{
				"device": dev,
				"up":     up,
				"down":   dn,
				"active": active,
			})
		}
	}
	_ = dRows.Close()

	cRows, err := c.db.SQL.Query(
		"SELECT chain, COALESCE(SUM(up_bytes),0) up, COALESCE(SUM(down_bytes),0) down FROM traffic_samples WHERE "+where+" GROUP BY chain ORDER BY up + down DESC LIMIT 50",
		vals...,
	)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	chains := make([]map[string]any, 0)
	for cRows.Next() {
		var ch string
		var up, dn int64
		if cRows.Scan(&ch, &up, &dn) == nil {
			chains = append(chains, map[string]any{
				"chain": ch,
				"up":    up,
				"down":  dn,
			})
		}
	}
	_ = cRows.Close()

	return map[string]any{
		"timeline": timeline,
		"devices":  devices,
		"chains":   chains,
	}, http.StatusOK, nil
}

// GatewayRuntime builds the GET /api/gateway/runtime payload.
func (c *TrafficCollector) GatewayRuntime() (map[string]any, error) {
	aliases := c.DeviceAliases()

	type accessAcc struct {
		id              string
		name            string
		up              int64
		down            int64
		currentUpRate   int64
		currentDownRate int64
		peakUpRate      int64
		peakDownRate    int64
		devices         map[string]bool
	}
	access := map[string]*accessAcc{
		"gateway": {id: "gateway", name: "透明网关", devices: make(map[string]bool)},
		"proxy":   {id: "proxy", name: "显式代理", devices: make(map[string]bool)},
		"unknown": {id: "unknown", name: "未识别来源", devices: make(map[string]bool)},
	}
	sourceTypeFor := func(addr string) string {
		if addr == "" || addr == "unknown" || c.isInfrastructureSource(addr) {
			return "unknown"
		}
		return c.deviceAccessType(addr)
	}

	aRows, err := c.db.SQL.Query("SELECT device, COALESCE(SUM(up_bytes),0), COALESCE(SUM(down_bytes),0) FROM traffic_daily_rollups GROUP BY device")
	if err != nil {
		return nil, err
	}
	for aRows.Next() {
		var dev string
		var up, dn int64
		if aRows.Scan(&dev, &up, &dn) == nil {
			st := sourceTypeFor(dev)
			access[st].up += up
			access[st].down += dn
			if dev != "unknown" && !c.isInfrastructureSource(dev) {
				lbl := aliases[dev]
				if lbl == "" {
					lbl = dev
				}
				access[st].devices[lbl] = true
			}
		}
	}
	_ = aRows.Close()

	type exitAcc struct {
		name              string
		up                int64
		down              int64
		currentUpRate     int64
		currentDownRate   int64
		peakUpRate        int64
		peakDownRate      int64
		activeConnections int
	}
	exits := make(map[string]*exitAcc)
	getExit := func(name string) *exitAcc {
		e := exits[name]
		if e == nil {
			e = &exitAcc{name: name}
			exits[name] = e
		}
		return e
	}

	eRows, err := c.db.SQL.Query("SELECT chain, COALESCE(SUM(up_bytes),0), COALESCE(SUM(down_bytes),0) FROM traffic_flow_daily_rollups GROUP BY chain")
	if err != nil {
		return nil, err
	}
	for eRows.Next() {
		var chainStr string
		var up, dn int64
		if eRows.Scan(&chainStr, &up, &dn) == nil {
			e := getExit(colRuntimeExitName(colParseChainJSON(chainStr)))
			e.up += up
			e.down += dn
		}
	}
	_ = eRows.Close()

	paRows, err := c.db.SQL.Query("SELECT key, peak_up_rate, peak_down_rate FROM runtime_peak_rates WHERE scope = 'device'")
	if err == nil {
		for paRows.Next() {
			var dev string
			var ur, dr float64
			if paRows.Scan(&dev, &ur, &dr) == nil {
				st := sourceTypeFor(dev)
				if v := int64(math.RoundToEven(ur)); v > access[st].peakUpRate {
					access[st].peakUpRate = v
				}
				if v := int64(math.RoundToEven(dr)); v > access[st].peakDownRate {
					access[st].peakDownRate = v
				}
			}
		}
		_ = paRows.Close()
	}

	peRows, err := c.db.SQL.Query("SELECT key, peak_up_rate, peak_down_rate FROM runtime_peak_rates WHERE scope = 'exit'")
	if err == nil {
		for peRows.Next() {
			var ch string
			var ur, dr float64
			if peRows.Scan(&ch, &ur, &dr) == nil {
				e := getExit(colRuntimeExitName(colParseChainJSON(ch)))
				if v := int64(math.RoundToEven(ur)); v > e.peakUpRate {
					e.peakUpRate = v
				}
				if v := int64(math.RoundToEven(dr)); v > e.peakDownRate {
					e.peakDownRate = v
				}
			}
		}
		_ = peRows.Close()
	}

	c.mu.RLock()
	liveDevices := c.devices
	liveConns := c.connections
	c.mu.RUnlock()

	for _, d := range liveDevices {
		ip := hlthAsString(d["ip"])
		st := sourceTypeFor(ip)
		upF, _ := hlthAsFloat64(d["up"])
		dnF, _ := hlthAsFloat64(d["down"])
		access[st].currentUpRate += int64(math.RoundToEven(upF))
		access[st].currentDownRate += int64(math.RoundToEven(dnF))
	}
	for _, conn := range liveConns {
		chain := hlthCloneStringSlice(conn["chain"])
		e := getExit(colRuntimeExitName(chain))
		ur, _ := hlthAsInt64(conn["upRate"])
		dr, _ := hlthAsInt64(conn["downRate"])
		e.currentUpRate += ur
		e.currentDownRate += dr
		e.activeConnections++
	}

	accessItems := make([]map[string]any, 0, 3)
	var grandTotal int64
	for _, key := range []string{"gateway", "proxy", "unknown"} {
		a := access[key]
		total := a.up + a.down
		if total > 0 || a.currentUpRate > 0 || a.currentDownRate > 0 {
			grandTotal += total
			accessItems = append(accessItems, map[string]any{
				"id":              a.id,
				"name":            a.name,
				"up":              a.up,
				"down":            a.down,
				"total":           total,
				"currentUpRate":   a.currentUpRate,
				"currentDownRate": a.currentDownRate,
				"peakUpRate":      a.peakUpRate,
				"peakDownRate":    a.peakDownRate,
				"devices":         colSortedKeys(a.devices),
			})
		}
	}

	exitList := make([]*exitAcc, 0, len(exits))
	activeExits := 0
	for _, e := range exits {
		if e.activeConnections > 0 {
			activeExits++
		}
		exitList = append(exitList, e)
	}
	sort.Slice(exitList, func(i, j int) bool {
		ti := exitList[i].up + exitList[i].down
		tj := exitList[j].up + exitList[j].down
		if ti != tj {
			return ti > tj
		}
		if exitList[i].activeConnections != exitList[j].activeConnections {
			return exitList[i].activeConnections > exitList[j].activeConnections
		}
		return exitList[i].name < exitList[j].name
	})
	if len(exitList) > 100 {
		exitList = exitList[:100]
	}
	exitItems := make([]map[string]any, 0, len(exitList))
	for _, e := range exitList {
		exitItems = append(exitItems, map[string]any{
			"name":              e.name,
			"up":                e.up,
			"down":              e.down,
			"total":             e.up + e.down,
			"currentUpRate":     e.currentUpRate,
			"currentDownRate":   e.currentDownRate,
			"peakUpRate":        e.peakUpRate,
			"peakDownRate":      e.peakDownRate,
			"activeConnections": e.activeConnections,
		})
	}

	uptime := time.Now().Unix() - c.startedAt
	if uptime < 0 {
		uptime = 0
	}
	return map[string]any{
		"startedAt":     c.startedAt,
		"uptimeSeconds": uptime,
		"online":        c.Online(),
		"version":       c.Version(),
		"health":        c.healthSnapshot(),
		"total":         grandTotal,
		"access":        accessItems,
		"exits":         exitItems,
		"activeExits":   activeExits,
	}, nil
}

// GatewayEvents builds the GET /api/gateway/events payload.
func (c *TrafficCollector) GatewayEvents(level, query string, limit, offset int) (map[string]any, error) {
	conds := make([]string, 0, 2)
	params := make([]any, 0, 4)
	if level != "all" {
		conds = append(conds, "level = ?")
		params = append(params, level)
	}
	if query != "" {
		conds = append(conds, "(title LIKE ? OR message LIKE ? OR category LIKE ?)")
		needle := "%" + truncateRunes(query, 100) + "%"
		params = append(params, needle, needle, needle)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := c.db.SQL.QueryRow("SELECT COUNT(*) FROM gateway_events "+where, params...).Scan(&total); err != nil {
		return nil, err
	}

	qParams := append(append([]any(nil), params...), limit, offset)
	rows, err := c.db.SQL.Query(
		"SELECT id, level, category, title, message, detail_json, created_at FROM gateway_events "+where+" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?",
		qParams...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]map[string]any, 0)
	for rows.Next() {
		var (
			id, createdAt                        int64
			lvl, category, title, msg, detailRaw string
		)
		if err := rows.Scan(&id, &lvl, &category, &title, &msg, &detailRaw, &createdAt); err != nil {
			return nil, err
		}
		detail := map[string]any{}
		if strings.TrimSpace(detailRaw) != "" {
			_ = json.Unmarshal([]byte(detailRaw), &detail)
			if detail == nil {
				detail = map[string]any{}
			}
		}
		events = append(events, map[string]any{
			"id":        id,
			"level":     lvl,
			"category":  category,
			"title":     title,
			"message":   msg,
			"detail":    detail,
			"createdAt": createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return map[string]any{
		"events":        events,
		"total":         total,
		"retentionDays": c.settings.EventRetentionDays,
	}, nil
}

// ============================================================================
// HTTP Handlers (exact parity with clients/docker/server/main.py)
// ============================================================================

// HandleHealthLive serves GET /health/live.
func (c *TrafficCollector) HandleHealthLive(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// HandleHealthReady serves GET /health and GET /health/ready.
func (c *TrafficCollector) HandleHealthReady(w http.ResponseWriter, r *http.Request) {
	dbOK := c.db != nil && c.db.Ping()
	mihomoOK := c.Online()
	ready := mihomoOK && dbOK
	status := http.StatusOK
	statusText := "ok"
	if !ready {
		status = http.StatusServiceUnavailable
		statusText = "unavailable"
	}
	writeJSON(w, status, map[string]any{
		"status":   statusText,
		"mihomo":   mihomoOK,
		"database": dbOK,
	})
}

// HandleDashboard serves GET /api/dashboard.
func (c *TrafficCollector) HandleDashboard(w http.ResponseWriter, r *http.Request, user User) {
	rangeKey := r.URL.Query().Get("range")
	if rangeKey == "" {
		rangeKey = "live"
	}
	if _, ok := dashboardTimelineRanges[rangeKey]; !ok {
		writeError(w, http.StatusUnprocessableEntity, "不支持的时间范围")
		return
	}
	payload, err := c.SnapshotDashboard(user, rangeKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取仪表盘统计数据")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// HandleConnections serves GET /api/connections.
func (c *TrafficCollector) HandleConnections(w http.ResponseWriter, r *http.Request, user User) {
	writeJSON(w, http.StatusOK, map[string]any{
		"connections": c.LatestConnectionsFiltered(user),
	})
}

// HandleCloseAllConnections serves DELETE /api/connections (admin only).
func (c *TrafficCollector) HandleCloseAllConnections(w http.ResponseWriter, r *http.Request, admin User) {
	if c.bridge == nil {
		writeError(w, http.StatusBadGateway, "无法终止全部连接")
		return
	}
	if err := c.bridge.CloseAllConnections(r.Context()); err != nil {
		writeError(w, http.StatusBadGateway, "无法终止全部连接")
		return
	}
	c.db.RecordAudit(&admin.ID, "terminate_all", "connection", nil, "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleCloseConnection serves DELETE /api/connections/{id} (admin only).
func (c *TrafficCollector) HandleCloseConnection(w http.ResponseWriter, r *http.Request, admin User, connectionID string) {
	if c.bridge == nil {
		writeError(w, http.StatusBadGateway, "无法终止该连接")
		return
	}
	if _, err := c.bridge.CloseConnection(r.Context(), connectionID); err != nil {
		writeError(w, http.StatusBadGateway, "无法终止该连接")
		return
	}
	_, _ = c.db.SQL.Exec(
		"UPDATE connection_sessions SET ended_at = ?, termination_reason = 'admin', terminated_by = ? WHERE id = ?",
		time.Now().Unix(), admin.ID, connectionID,
	)
	c.db.RecordAudit(&admin.ID, "terminate", "connection", &connectionID, "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func colParseIntQuery(r *http.Request, name string, def, minVal, maxVal int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return def, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal || (maxVal >= 0 && v > maxVal) {
		return 0, fmt.Errorf("参数 %s 无效", name)
	}
	return v, nil
}

// HandleConnectionStatistics serves GET /api/connection-statistics.
func (c *TrafficCollector) HandleConnectionStatistics(w http.ResponseWriter, r *http.Request, user User) {
	q := r.URL.Query()
	rangeKey := q.Get("range")
	if rangeKey == "" {
		rangeKey = "24h"
	}
	if _, ok := connectionHistoryRanges[rangeKey]; !ok {
		writeError(w, http.StatusUnprocessableEntity, "不支持的时间范围")
		return
	}
	status := q.Get("status")
	if status == "" {
		status = "active"
	}
	if status != "active" && status != "history" && status != "all" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的连接状态筛选")
		return
	}
	limit, err := colParseIntQuery(r, "limit", 500, 1, 1000)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	offset, err := colParseIntQuery(r, "offset", 0, 0, -1)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	payload, err := c.ConnectionStatistics(user, rangeKey, status, limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取连接统计数据")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// HandleTrafficLedger serves GET /api/traffic-ledger.
func (c *TrafficCollector) HandleTrafficLedger(w http.ResponseWriter, r *http.Request, user User) {
	q := r.URL.Query()
	rangeKey := q.Get("range")
	if rangeKey == "" {
		rangeKey = "24h"
	}
	if _, ok := trafficLedgerRanges[rangeKey]; !ok {
		writeError(w, http.StatusUnprocessableEntity, "不支持的时间范围")
		return
	}
	route := q.Get("route")
	if route == "" {
		route = "proxy"
	}
	if route != "proxy" && route != "direct" && route != "all" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的路由筛选")
		return
	}
	order := q.Get("order")
	if order == "" {
		order = "traffic"
	}
	if order != "traffic" && order != "recent" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的排序方式")
		return
	}
	groupMode := q.Get("group")
	if groupMode == "" {
		groupMode = "device-target"
	}
	if groupMode != "device-target" && groupMode != "connection" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的聚合维度")
		return
	}
	visibility := q.Get("visibility")
	if visibility == "" {
		visibility = "significant"
	}
	if visibility != "significant" && visibility != "all" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的可见性参数")
		return
	}
	device := strings.TrimSpace(q.Get("device"))
	if len([]rune(device)) > 80 {
		writeError(w, http.StatusUnprocessableEntity, "device 参数过长")
		return
	}
	query := strings.TrimSpace(q.Get("query"))
	if len([]rune(query)) > 120 {
		writeError(w, http.StatusUnprocessableEntity, "query 参数过长")
		return
	}
	target := strings.TrimSpace(q.Get("target"))
	if len([]rune(target)) > 253 {
		writeError(w, http.StatusUnprocessableEntity, "target 参数过长")
		return
	}
	limit, err := colParseIntQuery(r, "limit", 100, 1, 500)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	offset, err := colParseIntQuery(r, "offset", 0, 0, -1)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	payload, err := c.TrafficLedger(r.Context(), user, rangeKey, route, order, device, query, limit, offset, groupMode, visibility, target)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取流量账本数据")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// HandleTrafficAnalysis serves GET /api/traffic-analysis.
func (c *TrafficCollector) HandleTrafficAnalysis(w http.ResponseWriter, r *http.Request, user User) {
	q := r.URL.Query()
	rangeKey := q.Get("range")
	if rangeKey == "" {
		rangeKey = "24h"
	}
	groupBy := q.Get("groupBy")
	if groupBy == "" {
		groupBy = "service"
	}
	if groupBy != "service" && groupBy != "target" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的分组方式")
		return
	}
	metric := q.Get("metric")
	if metric == "" {
		metric = "traffic"
	}
	if metric != "traffic" && metric != "connections" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的指标类型")
		return
	}
	attributionPeriod := q.Get("attributionPeriod")
	if attributionPeriod == "" {
		attributionPeriod = "day"
	}
	if attributionPeriod != "hour" && attributionPeriod != "day" && attributionPeriod != "month" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的归因周期")
		return
	}
	device := strings.TrimSpace(q.Get("device"))
	service := strings.TrimSpace(q.Get("service"))

	payload, status, err := c.TrafficAnalysis(user, rangeKey, device, groupBy, metric, service, attributionPeriod)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// HandleTrafficHistory serves GET /api/traffic-history.
func (c *TrafficCollector) HandleTrafficHistory(w http.ResponseWriter, r *http.Request, user User) {
	payload, err := c.TrafficHistory(user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取历史流量统计")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// HandleDeviceDetail serves GET /api/devices/{ip}.
func (c *TrafficCollector) HandleDeviceDetail(w http.ResponseWriter, r *http.Request, user User, deviceIP string) {
	rangeKey := r.URL.Query().Get("range")
	if rangeKey == "" {
		rangeKey = "live"
	}
	if _, ok := dashboardTimelineRanges[rangeKey]; !ok {
		writeError(w, http.StatusUnprocessableEntity, "不支持的时间范围")
		return
	}
	payload, status, err := c.DeviceDetail(user, deviceIP, rangeKey)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// HandleDeviceSessions serves GET /api/devices/{ip}/sessions.
func (c *TrafficCollector) HandleDeviceSessions(w http.ResponseWriter, r *http.Request, user User, deviceIP string) {
	rangeKey := r.URL.Query().Get("range")
	if rangeKey == "" {
		rangeKey = "24h"
	}
	if _, ok := dashboardTimelineRanges[rangeKey]; !ok {
		writeError(w, http.StatusUnprocessableEntity, "不支持的时间范围")
		return
	}
	limit, err := colParseIntQuery(r, "limit", 200, 1, 1000)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	payload, status, err := c.DeviceSessions(user, deviceIP, rangeKey, limit)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// HandleGetDeviceAliases serves GET /api/device-aliases (admin only).
func (c *TrafficCollector) HandleGetDeviceAliases(w http.ResponseWriter, r *http.Request, admin User) {
	rawAliases := c.DeviceAliases()
	aliases := make(map[string]string, len(rawAliases))
	for addr, label := range rawAliases {
		if !c.isInfrastructureSource(addr) {
			aliases[addr] = label
		}
	}
	devices, err := c.KnownDevices(admin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取设备列表")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"aliases": aliases,
		"devices": devices,
	})
}

type colDeviceAliasesRequest struct {
	Aliases map[string]string `json:"aliases"`
}

// HandleUpdateDeviceAliases serves PUT /api/device-aliases (admin only).
func (c *TrafficCollector) HandleUpdateDeviceAliases(w http.ResponseWriter, r *http.Request, admin User) {
	var req colDeviceAliasesRequest
	if err := decodeJSON(r, 1<<20, &req); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	normalized := make(map[string]string, len(req.Aliases))
	for address, alias := range req.Aliases {
		parsed, err := netip.ParseAddr(strings.TrimSpace(address))
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("无效的设备 IP：%s", address))
			return
		}
		label := strings.TrimSpace(alias)
		runeLen := len([]rune(label))
		if runeLen < 1 || runeLen > 80 {
			writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("设备 %s 的名称需为 1–80 个字符", address))
			return
		}
		normalized[parsed.Unmap().String()] = label
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(normalized); err != nil {
		writeError(w, http.StatusInternalServerError, "无法序列化设备名称")
		return
	}
	if err := writeFileAtomic(c.settings.DataDir, c.settings.DeviceAliasesPath, buf.Bytes(), 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存设备名称")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"aliases": normalized})
}

// HandleAudit serves GET /api/audit.
func (c *TrafficCollector) HandleAudit(w http.ResponseWriter, r *http.Request, user User) {
	q := r.URL.Query()
	now := time.Now().Unix()
	fromTS := now - 86400
	toTS := now
	if raw := strings.TrimSpace(q.Get("from_ts")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "无效的 from_ts 参数")
			return
		}
		fromTS = v
	}
	if raw := strings.TrimSpace(q.Get("to_ts")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "无效的 to_ts 参数")
			return
		}
		toTS = v
	}
	device := strings.TrimSpace(q.Get("device"))
	chain := strings.TrimSpace(q.Get("chain"))

	payload, status, err := c.AuditQuery(user, fromTS, toTS, device, chain)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// HandleGatewayHealth serves GET /api/gateway/health.
func (c *TrafficCollector) HandleGatewayHealth(w http.ResponseWriter, r *http.Request, user User) {
	writeJSON(w, http.StatusOK, map[string]any{
		"health": c.healthSnapshot(),
	})
}

// HandleGatewayHealthCheck serves POST /api/gateway/health/check.
func (c *TrafficCollector) HandleGatewayHealthCheck(w http.ResponseWriter, r *http.Request, user User) {
	var result map[string]any
	if h := c.getHealth(); h != nil {
		result = h.ProbeGateway(r.Context(), true)
	} else {
		result = c.healthSnapshot()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"health": result,
	})
}

// HandleGatewayRuntime serves GET /api/gateway/runtime (admin only).
func (c *TrafficCollector) HandleGatewayRuntime(w http.ResponseWriter, r *http.Request, admin User) {
	payload, err := c.GatewayRuntime()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取网关运行统计")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (c *TrafficCollector) liveProxyConfig(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Cookie")
	if c.bridge == nil {
		writeError(w, http.StatusBadGateway, "无法读取当前代理配置，请检查 mihomo 状态")
		return nil, false
	}
	cfg, err := c.bridge.GetConfigs(r.Context())
	if err != nil || cfg == nil {
		writeError(w, http.StatusBadGateway, "无法读取当前代理配置，请检查 mihomo 状态")
		return nil, false
	}
	return cfg, true
}

// HandleGatewayProxy serves GET /api/gateway/proxy (admin only).
func (c *TrafficCollector) HandleGatewayProxy(w http.ResponseWriter, r *http.Request, admin User) {
	cfg, ok := c.liveProxyConfig(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, BuildProxyAccess(cfg, c.settings.LANNetwork))
}

// HandleGatewayProxyCredentials serves GET /api/gateway/proxy/credentials (admin only).
func (c *TrafficCollector) HandleGatewayProxyCredentials(w http.ResponseWriter, r *http.Request, admin User) {
	cfg, ok := c.liveProxyConfig(w, r)
	if !ok {
		return
	}
	paths := make([]string, 0, 2)
	if strings.TrimSpace(c.settings.ManagedConfigPath) != "" {
		paths = append(paths, c.settings.ManagedConfigPath)
	}
	if strings.TrimSpace(c.settings.ConfigPath) != "" {
		paths = append(paths, c.settings.ConfigPath)
	}
	accounts, err := buildProxyCredentials(cfg, paths)
	if err != nil {
		writeError(w, http.StatusBadGateway, "无法读取代理密码，请检查已应用的 mihomo 配置文件")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

// HandleGatewayEvents serves GET /api/gateway/events (admin only).
func (c *TrafficCollector) HandleGatewayEvents(w http.ResponseWriter, r *http.Request, admin User) {
	q := r.URL.Query()
	level := q.Get("level")
	if level == "" {
		level = "all"
	}
	if level != "all" && level != "info" && level != "warning" && level != "error" {
		writeError(w, http.StatusUnprocessableEntity, "不支持的事件级别")
		return
	}
	query := strings.TrimSpace(q.Get("query"))
	if len([]rune(query)) > 100 {
		writeError(w, http.StatusUnprocessableEntity, "query 参数最多 100 个字符")
		return
	}
	limit, err := colParseIntQuery(r, "limit", 200, 1, 500)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	offset, err := colParseIntQuery(r, "offset", 0, 0, -1)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	payload, err := c.GatewayEvents(level, query, limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取网关运行事件")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}
