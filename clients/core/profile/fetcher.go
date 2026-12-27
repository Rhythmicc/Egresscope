package profile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// MaxProfileBytes caps downloaded or imported Clash/Mihomo YAML size at 16 MiB.
const MaxProfileBytes = 16 << 20

// Result holds a validated Clash/Mihomo profile YAML and parsed metadata.
type Result struct {
	RawYAML       []byte
	SuggestedName string
	SourceHint    string
	NodeCount     int
	Upload        int64
	Download      int64
	Total         int64
	Expire        int64
}

// Fetcher downloads Clash/Mihomo subscription YAML files directly without using system proxies.
type Fetcher struct {
	client *http.Client
}

// NewFetcher constructs a Fetcher with Proxy disabled so subscription refreshes still work if the proxy drops.
func NewFetcher(timeout time.Duration) *Fetcher {
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	transport := &http.Transport{
		Proxy:                 nil, // Explicit direct connection: bypass system proxy.
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &Fetcher{
		client: &http.Client{
			Timeout:   timeout,
			Transport: transport,
		},
	}
}

// Fetch downloads and validates a subscription URL (http/https).
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (Result, error) {
	trimmed := strings.TrimSpace(rawURL)
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return Result{}, errors.New("订阅地址格式无效")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return Result{}, fmt.Errorf("不支持的订阅协议 %q：仅支持 http 或 https", parsed.Scheme)
	}
	if parsed.Host == "" {
		return Result{}, errors.New("订阅地址缺少主机名")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return Result{}, errors.New("无法构造订阅请求")
	}
	req.Header.Set("User-Agent", "Clash.Meta/1.19.34 EgresscopeMac/1.0")
	req.Header.Set("Accept", "application/yaml, text/yaml, text/plain, */*")

	resp, err := f.client.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) && uerr.Err != nil {
			return Result{}, fmt.Errorf("拉取订阅失败（%s）：%v", parsed.Host, uerr.Err)
		}
		return Result{}, fmt.Errorf("拉取订阅失败（%s）", parsed.Host)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, fmt.Errorf("订阅服务器返回 HTTP %d（%s）", resp.StatusCode, parsed.Host)
	}

	limited := io.LimitReader(resp.Body, MaxProfileBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return Result{}, fmt.Errorf("读取订阅内容失败：%w", err)
	}
	if len(body) > MaxProfileBytes {
		return Result{}, fmt.Errorf("订阅体积超过 %d 字节限制", MaxProfileBytes)
	}

	nodeCount, err := ValidateProfileYAML(body)
	if err != nil {
		return Result{}, err
	}

	up, down, total, expire := ParseSubscriptionUserinfo(resp.Header.Get("Subscription-Userinfo"))
	suggested := parseSuggestedName(resp.Header.Get("Content-Disposition"), parsed)

	return Result{
		RawYAML:       body,
		SuggestedName: suggested,
		SourceHint:    parsed.Host,
		NodeCount:     nodeCount,
		Upload:        up,
		Download:      down,
		Total:         total,
		Expire:        expire,
	}, nil
}

// ParseLocalYAML validates a locally imported Clash/Mihomo YAML payload.
func ParseLocalYAML(body []byte, fallbackName string) (Result, error) {
	if len(body) > MaxProfileBytes {
		return Result{}, fmt.Errorf("配置文件体积超过 %d 字节限制", MaxProfileBytes)
	}
	nodeCount, err := ValidateProfileYAML(body)
	if err != nil {
		return Result{}, err
	}
	name := strings.TrimSpace(fallbackName)
	if name == "" {
		name = "本地 Clash 配置"
	}
	return Result{
		RawYAML:       body,
		SuggestedName: name,
		SourceHint:    "本地 YAML",
		NodeCount:     nodeCount,
	}, nil
}

// ValidateProfileYAML parses raw bytes as Clash/Mihomo YAML, rejects configs whose proxies only point
// to loopback addresses, and returns the node count in `proxies`.
func ValidateProfileYAML(body []byte) (int, error) {
	if len(strings.TrimSpace(string(body))) == 0 {
		return 0, errors.New("订阅或配置内容为空")
	}
	var root map[string]any
	if err := yaml.Unmarshal(body, &root); err != nil {
		return 0, fmt.Errorf("内容不是有效的 Clash/Mihomo YAML：%w", err)
	}
	if len(root) == 0 {
		return 0, errors.New("YAML 配置为空")
	}

	_, hasProxies := root["proxies"]
	_, hasGroups := root["proxy-groups"]
	_, hasProviders := root["proxy-providers"]
	_, hasRules := root["rules"]
	if !hasProxies && !hasGroups && !hasProviders && !hasRules {
		return 0, errors.New("YAML 缺少 Clash/Mihomo 核心段（proxies、proxy-groups、proxy-providers 或 rules）")
	}

	nodeCount := 0
	if rawProxies, ok := root["proxies"].([]any); ok {
		nodeCount = len(rawProxies)
		serverCount := 0
		loopbackCount := 0
		for _, item := range rawProxies {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			srv, _ := m["server"].(string)
			srv = strings.TrimSpace(srv)
			if srv == "" {
				continue
			}
			serverCount++
			if isLoopbackServer(srv) {
				loopbackCount++
			}
		}
		if serverCount > 0 && loopbackCount == serverCount && !hasProviders {
			return 0, errors.New("配置中的所有代理节点均指向本机回环地址（127.0.0.1 / localhost），无法在 Mac 上独立直连，请导入包含远端节点的官方 Clash/Mihomo 订阅")
		}
	}
	return nodeCount, nil
}

func isLoopbackServer(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().IsLoopback()
	}
	return false
}

var safeDisplayQueryKeys = map[string]bool{
	"flag":    true,
	"locale":  true,
	"lang":    true,
	"target":  true,
	"ver":     true,
	"version": true,
	"udp":     true,
	"tfo":     true,
	"scv":     true,
	"emoji":   true,
}

func isSafeQueryVal(s string) bool {
	if s == "" || len(s) > 16 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

// SanitizeAgentURL masks a subscription URL down to scheme://host/•••• so zero path or query
// metadata can leak into AI Agent contexts.
func SanitizeAgentURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return ""
	}
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	return scheme + "://" + parsed.Host + "/••••"
}

// SanitizeDisplayURL redacts userinfo, non-whitelisted query parameters (including keyless Base64 blobs),
// and opaque path tokens for safe UI/API display.
func SanitizeDisplayURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return ""
	}
	parsed.User = nil
	parsed.Fragment = ""

	if parsed.Path != "" {
		segs := strings.Split(parsed.Path, "/")
		for i, seg := range segs {
			if seg == "" {
				continue
			}
			lower := strings.ToLower(seg)
			if lower == "sub" || lower == "combo" || lower == "clash.yaml" || lower == "clash" || lower == "api" || lower == "v1" || lower == "link" || lower == "subscribe" {
				continue
			}
			if len(seg) >= 12 || (i > 0 && (strings.EqualFold(segs[i-1], "sub") || strings.EqualFold(segs[i-1], "combo") || strings.EqualFold(segs[i-1], "link"))) {
				segs[i] = "••••"
			}
		}
		parsed.Path = strings.Join(segs, "/")
	}

	if parsed.RawQuery != "" {
		rawPairs := strings.Split(parsed.RawQuery, "&")
		keptSafe := make([]string, 0, len(rawPairs))
		redactedAny := false
		for _, pair := range rawPairs {
			if pair == "" {
				continue
			}
			rawK, rawV, hasEq := strings.Cut(pair, "=")
			if !hasEq {
				redactedAny = true
				continue
			}
			k, errK := url.QueryUnescape(rawK)
			v, errV := url.QueryUnescape(rawV)
			lk := strings.ToLower(strings.TrimSpace(k))
			if errK == nil && errV == nil && safeDisplayQueryKeys[lk] && isSafeQueryVal(v) {
				keptSafe = append(keptSafe, url.QueryEscape(lk)+"="+url.QueryEscape(v))
			} else if errK == nil && len(lk) > 0 && len(lk) <= 16 && isSafeQueryVal(lk) {
				keptSafe = append(keptSafe, url.QueryEscape(lk)+"=••••")
			} else {
				redactedAny = true
			}
		}
		if redactedAny {
			keptSafe = append(keptSafe, "••••")
		}
		parsed.RawQuery = strings.Join(keptSafe, "&")
	}

	return parsed.String()
}

// ParseSubscriptionUserinfo parses Clash/Mihomo Subscription-Userinfo headers such as
// `upload=123; download=456; total=789; expire=1790000000`.
func ParseSubscriptionUserinfo(header string) (upload, download, total, expire int64) {
	if strings.TrimSpace(header) == "" {
		return 0, 0, 0, 0
	}
	parts := strings.Split(header, ";")
	for _, part := range parts {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		valStr := strings.TrimSpace(kv[1])
		val, err := strconv.ParseInt(valStr, 10, 64)
		if err != nil {
			if fval, ferr := strconv.ParseFloat(valStr, 64); ferr == nil {
				val = int64(fval)
			} else {
				continue
			}
		}
		switch key {
		case "upload":
			upload = val
		case "download":
			download = val
		case "total":
			total = val
		case "expire":
			expire = val
		}
	}
	return upload, download, total, expire
}

func parseSuggestedName(contentDisposition string, parsedURL *url.URL) string {
	if contentDisposition != "" {
		if _, params, err := mime.ParseMediaType(contentDisposition); err == nil {
			if name := strings.TrimSpace(params["filename"]); name != "" {
				return trimYAMLSuffix(path.Base(name))
			}
		}
	}
	if parsedURL != nil && parsedURL.Host != "" {
		return parsedURL.Host
	}
	return "Egresscope Profile"
}

func trimYAMLSuffix(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".yaml", ".yml"} {
		if strings.HasSuffix(lower, ext) && len(name) > len(ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}
