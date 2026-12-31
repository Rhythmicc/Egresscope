package gatewaypanel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	P "github.com/metacubex/mihomo/constant/provider"
	"github.com/metacubex/mihomo/rules/provider"
	"gopkg.in/yaml.v3"
)

const canonicalSurgeRuleSetBaseURL = "https://raw.githubusercontent.com/Rhythmicc/Egresscope/main/shared/surge-rulesets/"

var (
	surgeCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")

	canonicalBuiltInRuleSetIDsOnce sync.Once
	canonicalBuiltInRuleSetIDs     map[string]bool

	surgeAllowedClassicalTypes = map[string]bool{
		"DOMAIN":          true,
		"DOMAIN-SUFFIX":   true,
		"DOMAIN-KEYWORD":  true,
		"DOMAIN-WILDCARD": true,
		"IP-CIDR":         true,
		"IP-CIDR6":        true,
		"GEOIP":           true,
		"USER-AGENT":      true,
		"URL-REGEX":       true,
		"PROCESS-NAME":    true,
		"DEST-PORT":       true,
		"SRC-IP":          true,
		"IN-PORT":         true,
		"PROTOCOL":        true,
	}
)

func loadCanonicalBuiltInRuleSetIDs() map[string]bool {
	canonicalBuiltInRuleSetIDsOnce.Do(func() {
		ids := make(map[string]bool, 32)
		var payload struct {
			RuleSets []struct {
				ID string `json:"id"`
			} `json:"ruleSets"`
		}
		if err := json.Unmarshal(EmbeddedDefaultRuleSets, &payload); err == nil {
			for _, item := range payload.RuleSets {
				if id := strings.TrimSpace(item.ID); id != "" {
					ids[id] = true
				}
			}
		}
		canonicalBuiltInRuleSetIDs = ids
	})
	return canonicalBuiltInRuleSetIDs
}

// IsCanonicalBuiltInRuleSetID reports whether id belongs to Egresscope's built-in default rule-set catalog.
func IsCanonicalBuiltInRuleSetID(id string) bool {
	return loadCanonicalBuiltInRuleSetIDs()[strings.TrimSpace(id)]
}

// CanonicalSurgeRuleSetURL returns the public GitHub Raw URL for a canonical built-in Surge rule-set.
func CanonicalSurgeRuleSetURL(id string) string {
	return canonicalSurgeRuleSetBaseURL + url.PathEscape(strings.TrimSpace(id)) + ".list"
}

// ParseDeliveryOrigin extracts "scheme://host" from managedURL and reports whether its host
// is publicly reachable (i.e., not localhost, RFC1918, Tailscale CGNAT 100.64.0.0/10, or LAN suffixes).
func IsPublicDeliveryOrigin(managedURL string) (string, bool) {
	raw := strings.TrimSpace(managedURL)
	if raw == "" {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(parsed.Host) == "" {
		return "", false
	}
	origin := fmt.Sprintf("%s://%s", scheme, parsed.Host)
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(parsed.Hostname()), "."))
	if host == "" || host == "localhost" {
		return origin, false
	}
	for _, suffix := range []string{".local", ".lan", ".internal", ".home.arpa", ".ts.net", ".localhost"} {
		if strings.HasSuffix(host, suffix) {
			return origin, false
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
			addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() ||
			surgeCGNATPrefix.Contains(addr) {
			return origin, false
		}
		return origin, true
	}
	if !strings.Contains(host, ".") {
		return origin, false
	}
	return origin, true
}

func surgeRuleSetPayloadLines(raw []byte, format string) ([]string, error) {
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if strings.EqualFold(strings.TrimSpace(format), "yaml") {
		var doc struct {
			Payload []string `yaml:"payload"`
		}
		if err := yaml.Unmarshal(trimmed, &doc); err != nil {
			return nil, fmt.Errorf("解析 YAML 规则集失败: %w", err)
		}
		return doc.Payload, nil
	}
	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	// Allow long lines without hitting default 64KiB scanner limit.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lines := make([]string, 0, 64)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

func surgeStripInlineComment(line string) string {
	s := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, ";") || strings.HasPrefix(s, "//") {
		return ""
	}
	if idx := strings.Index(s, " #"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if idx := strings.Index(s, " //"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return strings.Trim(s, `"'`)
}

func surgeValidDomainHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func surgeNormalizeDomainSetEntry(raw string) string {
	entry := surgeStripInlineComment(raw)
	if entry == "" {
		return ""
	}
	upper := strings.ToUpper(entry)
	isSuffix := false
	switch {
	case strings.HasPrefix(upper, "DOMAIN-SUFFIX,"):
		parts := strings.Split(entry, ",")
		if len(parts) < 2 {
			return ""
		}
		entry = strings.TrimSpace(parts[1])
		isSuffix = true
	case strings.HasPrefix(upper, "DOMAIN,"):
		parts := strings.Split(entry, ",")
		if len(parts) < 2 {
			return ""
		}
		entry = strings.TrimSpace(parts[1])
	case strings.Contains(entry, ","):
		return ""
	}

	switch {
	case strings.HasPrefix(entry, "+."):
		entry = entry[2:]
		isSuffix = true
	case strings.HasPrefix(entry, "*."):
		entry = entry[2:]
		isSuffix = true
	case strings.HasPrefix(entry, "."):
		entry = entry[1:]
		isSuffix = true
	}
	entry = strings.ToLower(strings.TrimSpace(entry))
	if !surgeValidDomainHost(entry) {
		return ""
	}
	if isSuffix {
		return "." + entry
	}
	return entry
}

func surgeNormalizeIPCIDRLine(raw string) string {
	entry := surgeStripInlineComment(raw)
	if entry == "" {
		return ""
	}
	upper := strings.ToUpper(entry)
	if strings.HasPrefix(upper, "IP-CIDR,") || strings.HasPrefix(upper, "IP-CIDR6,") {
		parts := strings.Split(entry, ",")
		if len(parts) < 2 {
			return ""
		}
		entry = strings.TrimSpace(parts[1])
	} else if idx := strings.Index(entry, ","); idx >= 0 {
		entry = strings.TrimSpace(entry[:idx])
	}
	prefix, err := netip.ParsePrefix(entry)
	if err != nil {
		if addr, addrErr := netip.ParseAddr(entry); addrErr == nil {
			addr = addr.Unmap()
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		} else {
			return ""
		}
	}
	masked := prefix.Masked()
	if masked.Addr().Is4() {
		return "IP-CIDR," + masked.String() + ",no-resolve"
	}
	return "IP-CIDR6," + masked.String() + ",no-resolve"
}

func surgeNormalizeClassicalLine(raw string) string {
	entry := surgeStripInlineComment(raw)
	if entry == "" {
		return ""
	}
	parts := strings.Split(entry, ",")
	if len(parts) < 2 {
		return ""
	}
	ruleType := strings.ToUpper(strings.TrimSpace(parts[0]))
	switch ruleType {
	case "DST-PORT":
		ruleType = "DEST-PORT"
	case "SRC-IP-CIDR":
		ruleType = "SRC-IP"
	}
	if !surgeAllowedClassicalTypes[ruleType] {
		return ""
	}
	val := strings.TrimSpace(parts[1])
	if val == "" {
		return ""
	}
	if ruleType == "IP-CIDR" || ruleType == "IP-CIDR6" {
		if prefix, err := netip.ParsePrefix(val); err == nil {
			masked := prefix.Masked()
			if masked.Addr().Is4() {
				ruleType = "IP-CIDR"
			} else {
				ruleType = "IP-CIDR6"
			}
			val = masked.String()
		}
	}
	cleaned := []string{ruleType, val}
	for _, opt := range parts[2:] {
		opt = strings.TrimSpace(opt)
		if strings.EqualFold(opt, "no-resolve") {
			cleaned = append(cleaned, "no-resolve")
		}
	}
	return strings.Join(cleaned, ",")
}

// ConvertRuleSetToSurge converts a Mihomo/Clash rule-set (.mrs binary, .yaml, or .txt) into
// Surge-native DOMAIN-SET (for behavior="domain") or RULE-SET (for behavior="ipcidr"/"classical").
func ConvertRuleSetToSurge(raw []byte, behavior, format string) (string, string, error) {
	beh := strings.ToLower(strings.TrimSpace(behavior))
	if beh == "" {
		beh = "classical"
	}
	fmtName := strings.ToLower(strings.TrimSpace(format))
	if fmtName == "" {
		fmtName = "text"
	}

	switch beh {
	case "domain":
		var rawLines []string
		if fmtName == "mrs" {
			var decoded bytes.Buffer
			if err := provider.ConvertToMrs(raw, P.Domain, P.MrsRule, &decoded); err != nil {
				return "", "", fmt.Errorf("解码 domain .mrs 失败: %w", err)
			}
			var err error
			rawLines, err = surgeRuleSetPayloadLines(decoded.Bytes(), "text")
			if err != nil {
				return "", "", err
			}
		} else {
			var err error
			rawLines, err = surgeRuleSetPayloadLines(raw, fmtName)
			if err != nil {
				return "", "", err
			}
		}

		suffixSet := make(map[string]bool, len(rawLines))
		normalized := make([]string, 0, len(rawLines))
		seen := make(map[string]bool, len(rawLines))
		for _, line := range rawLines {
			entry := surgeNormalizeDomainSetEntry(line)
			if entry == "" || seen[entry] {
				continue
			}
			seen[entry] = true
			if strings.HasPrefix(entry, ".") {
				suffixSet[entry[1:]] = true
			}
			normalized = append(normalized, entry)
		}
		// In Surge DOMAIN-SET, ".example.com" already matches both "example.com" and subdomains.
		var out strings.Builder
		count := 0
		for _, entry := range normalized {
			if !strings.HasPrefix(entry, ".") && suffixSet[entry] {
				continue
			}
			out.WriteString(entry)
			out.WriteByte('\n')
			count++
		}
		if count == 0 {
			return "", "", errors.New("规则集转换后为空")
		}
		return "DOMAIN-SET", out.String(), nil

	case "ipcidr":
		var rawLines []string
		if fmtName == "mrs" {
			var decoded bytes.Buffer
			if err := provider.ConvertToMrs(raw, P.IPCIDR, P.MrsRule, &decoded); err != nil {
				return "", "", fmt.Errorf("解码 ipcidr .mrs 失败: %w", err)
			}
			var err error
			rawLines, err = surgeRuleSetPayloadLines(decoded.Bytes(), "text")
			if err != nil {
				return "", "", err
			}
		} else {
			var err error
			rawLines, err = surgeRuleSetPayloadLines(raw, fmtName)
			if err != nil {
				return "", "", err
			}
		}

		seen := make(map[string]bool, len(rawLines))
		var out strings.Builder
		count := 0
		for _, line := range rawLines {
			entry := surgeNormalizeIPCIDRLine(line)
			if entry == "" || seen[entry] {
				continue
			}
			seen[entry] = true
			out.WriteString(entry)
			out.WriteByte('\n')
			count++
		}
		if count == 0 {
			return "", "", errors.New("IP 规则集转换后为空")
		}
		return "RULE-SET", out.String(), nil

	default:
		if fmtName == "mrs" {
			return "", "", errors.New("classical 规则集不支持 mrs 格式")
		}
		rawLines, err := surgeRuleSetPayloadLines(raw, fmtName)
		if err != nil {
			return "", "", err
		}
		seen := make(map[string]bool, len(rawLines))
		var out strings.Builder
		count := 0
		for _, line := range rawLines {
			entry := surgeNormalizeClassicalLine(line)
			if entry == "" || seen[entry] {
				continue
			}
			seen[entry] = true
			out.WriteString(entry)
			out.WriteByte('\n')
			count++
		}
		if count == 0 {
			return "", "", errors.New("经典规则集转换后无 Surge 支持的规则")
		}
		return "RULE-SET", out.String(), nil
	}
}

func surgeRuleSetSafeFilename(id string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(id) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), ".")
	if res == "" {
		sum := sha1.Sum([]byte(id))
		return hex.EncodeToString(sum[:])[:12]
	}
	return res
}

func (h *SubscriptionHandlers) lookupDeliveryRuleSet(id string) map[string]any {
	target := strings.TrimSpace(id)
	if target == "" {
		return nil
	}
	if h.subs != nil {
		if items, err := h.subs.loadDeliveryRuleSets(); err == nil {
			for _, item := range items {
				if strings.TrimSpace(dlvString(item["id"])) == target {
					return item
				}
			}
		}
	}
	if items, err := dlvDefaultDeliveryRuleSets(h.settings); err == nil {
		for _, item := range items {
			if strings.TrimSpace(dlvString(item["id"])) == target {
				return item
			}
		}
	}
	return nil
}

func (h *SubscriptionHandlers) findLocalRuleProviderFile(id, urlStr, fmtName string) (string, os.FileInfo) {
	if strings.TrimSpace(h.settings.MihomoHomeDir) == "" {
		return "", nil
	}
	ext := dlvRuleProviderExt(fmtName)
	rsDir := filepath.Join(h.settings.MihomoHomeDir, "ruleset")
	keys := []string{id}
	if urlStr != "" && urlStr != id {
		keys = append(keys, urlStr)
	}
	prefixes := []string{"ssslab-", "egresscope-"}
	for _, key := range keys {
		sum := sha1.Sum([]byte(key))
		hash := hex.EncodeToString(sum[:])[:12]
		for _, prefix := range prefixes {
			candidate := filepath.Join(rsDir, prefix+hash+ext)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Size() > 0 {
				return candidate, info
			}
		}
	}
	return "", nil
}

func surgeDownloadViaLocalProxy(ctx context.Context, rawURL string) ([]byte, error) {
	proxyURL, err := url.Parse("http://127.0.0.1:7890")
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		Proxy:               http.ProxyURL(proxyURL),
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Timeout: 15 * time.Second, Transport: tr}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", subDefaultUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("规则集源返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, subMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > subMaxBytes {
		return nil, errors.New("规则集超过 8 MiB 限制")
	}
	return body, nil
}

func surgeAtomicWriteCache(path string, content []byte) {
	if strings.TrimSpace(path) == "" {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".surge-rs-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Chmod(tmpPath, 0o644)
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
	}
}

// HandleSurgeRuleSetDelivery handles GET /sub/ruleset/{id} (accepting optional .list/.txt suffix).
// Restricted strictly to known catalog rule-set IDs (zero SSRF surface).
func (h *SubscriptionHandlers) HandleSurgeRuleSetDelivery(w http.ResponseWriter, r *http.Request, rawID string) {
	id := strings.TrimSpace(rawID)
	id = strings.TrimSuffix(id, ".list")
	id = strings.TrimSuffix(id, ".txt")
	if id == "" || strings.ContainsAny(id, `/\`) {
		writeError(w, http.StatusNotFound, "规则集不存在")
		return
	}

	item := h.lookupDeliveryRuleSet(id)
	if item == nil {
		writeError(w, http.StatusNotFound, "规则集不存在")
		return
	}

	rawURL := strings.TrimSpace(dlvString(item["url"]))
	behavior := strings.TrimSpace(dlvString(item["behavior"]))
	if behavior == "" {
		behavior = "classical"
	}
	fmtName := strings.TrimSpace(dlvString(item["format"]))
	if fmtName == "" {
		fmtName = "text"
	}
	interval, ok := dlvToInt(item["interval"])
	if !ok || interval <= 0 {
		interval = 86400
	}
	if interval < 300 {
		interval = 300
	}

	var cachePath string
	if strings.TrimSpace(h.settings.DataDir) != "" {
		cachePath = filepath.Join(h.settings.DataDir, "surge-rulesets", surgeRuleSetSafeFilename(id)+".list")
	}

	writeList := func(body []byte) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}

	var cachedBytes []byte
	var cacheInfo os.FileInfo
	if cachePath != "" {
		if info, err := os.Stat(cachePath); err == nil && !info.IsDir() && info.Size() > 0 {
			cacheInfo = info
			cachedBytes, _ = os.ReadFile(cachePath)
		}
	}

	// 1. Fast path: local Mihomo rule-provider file on disk.
	if localPath, localInfo := h.findLocalRuleProviderFile(id, rawURL, fmtName); localPath != "" {
		if len(cachedBytes) > 0 && cacheInfo != nil && !cacheInfo.ModTime().Before(localInfo.ModTime()) {
			writeList(cachedBytes)
			return
		}
		if rawBytes, err := os.ReadFile(localPath); err == nil && len(rawBytes) > 0 {
			if _, converted, err := ConvertRuleSetToSurge(rawBytes, behavior, fmtName); err == nil {
				out := []byte(converted)
				surgeAtomicWriteCache(cachePath, out)
				writeList(out)
				return
			}
		}
	}

	// 2. Fresh converted disk cache within TTL.
	if len(cachedBytes) > 0 && cacheInfo != nil && time.Since(cacheInfo.ModTime()) < time.Duration(interval)*time.Second {
		writeList(cachedBytes)
		return
	}

	// 3. Upstream fetch (SSRF-validated), trying direct first then local Mihomo proxy fallback.
	validatedURL, err := ValidateSubscriptionURL(r.Context(), h.settings, rawURL)
	if err == nil {
		directCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		rawBytes, _, fetchErr := subDownloadSubscription(directCtx, h.settings, validatedURL)
		cancel()
		if fetchErr != nil {
			proxyCtx, pCancel := context.WithTimeout(r.Context(), 15*time.Second)
			rawBytes, fetchErr = surgeDownloadViaLocalProxy(proxyCtx, validatedURL)
			pCancel()
		}
		if fetchErr == nil && len(rawBytes) > 0 {
			if _, converted, convErr := ConvertRuleSetToSurge(rawBytes, behavior, fmtName); convErr == nil {
				out := []byte(converted)
				surgeAtomicWriteCache(cachePath, out)
				writeList(out)
				return
			}
		}
	}

	// 4. Stale-if-error fallback so Surge updates never fail transiently.
	if len(cachedBytes) > 0 {
		writeList(cachedBytes)
		return
	}
	writeError(w, http.StatusBadGateway, "无法获取或转换该 Surge 规则集")
}
