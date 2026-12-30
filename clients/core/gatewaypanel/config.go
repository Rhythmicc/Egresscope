package gatewaypanel

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed default-rule-sets.json
var EmbeddedDefaultRuleSets []byte

const DefaultPanelVersion = "0.4.1"

// Settings mirrors the Python gateway panel configuration with full legacy SSSLB/SSSLAB env compatibility.
type Settings struct {
	ListenAddr               string
	EmbedMihomo              bool
	MihomoHomeDir            string
	SmartStatePath           string
	SmartListenAddr          string
	ControllerURL            string
	ControllerSecret         string
	AllowInsecureController  bool
	ConfigPath               string
	DataDir                  string
	StaticDir                string
	SessionSecret            string
	AdminUsername            string
	AdminPassword            string
	SecureCookie             bool
	RetentionDays            int
	EventRetentionDays       int
	PollInterval             float64
	DeviceAliasesPath        string
	DefaultRuleSetsPath      string
	Timezone                 string
	LANNetwork               string
	SubscriptionAllowedPorts string
	InfrastructureSourceIPs  string
	GeoIPMMDBPath            string
	GeoIPOnlineService       string
	GeoIPMMDBURL             string
	SmartURL                 string
	ManagedConfigPath        string
	PanelVersion             string
	LCDEnable                bool
	LCDDevice                string
	LCDSize                  string
	LCDPWMPath               string
	LCDKeyEvent              string
	LCDBrightness            int
}

func envWithLegacy(name, legacy, fallback string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	if legacy != "" {
		if v, ok := os.LookupEnv(legacy); ok {
			return v
		}
	}
	return fallback
}

func envInt(name, legacy string, fallback int) int {
	raw := strings.TrimSpace(envWithLegacy(name, legacy, ""))
	if raw == "" {
		return fallback
	}
	if v, err := strconv.Atoi(raw); err == nil {
		return v
	}
	return fallback
}

func envFloat(name, legacy string, fallback float64) float64 {
	raw := strings.TrimSpace(envWithLegacy(name, legacy, ""))
	if raw == "" {
		return fallback
	}
	if v, err := strconv.ParseFloat(raw, 64); err == nil {
		return v
	}
	return fallback
}

func envBool(name, legacy string, fallback bool) bool {
	raw := strings.TrimSpace(envWithLegacy(name, legacy, ""))
	if raw == "" {
		return fallback
	}
	return strings.EqualFold(raw, "true") || raw == "1"
}

// LoadSettingsFromEnv builds Settings from environment variables with full backward compatibility.
func LoadSettingsFromEnv() Settings {
	dataDir := envWithLegacy("EGRESSCOPE_DATA_DIR", "SSSLAB_DATA_DIR", "/data")
	configPath := envWithLegacy("MIHOMO_CONFIG_PATH", "", "/mihomo/config.yaml")
	mihomoHome := envWithLegacy("EGRESSCOPE_MIHOMO_HOME_DIR", "", "")
	if mihomoHome == "" {
		mihomoHome = filepath.Dir(configPath)
		if mihomoHome == "" || mihomoHome == "." {
			mihomoHome = "/etc/mihomo"
		}
	}
	managedCfg := envWithLegacy(
		"EGRESSCOPE_MANAGED_CONFIG_PATH",
		"SSSLAB_MANAGED_CONFIG_PATH",
		filepath.Join(dataDir, "mihomo-managed.yaml"),
	)
	deviceAliases := envWithLegacy(
		"EGRESSCOPE_DEVICE_ALIASES",
		"SSSLAB_DEVICE_ALIASES",
		filepath.Join(dataDir, "devices.json"),
	)
	smartState := envWithLegacy("EGRESSCOPE_SMART_STATE", "", filepath.Join(dataDir, "smart_state.json"))
	controllerURL := strings.TrimRight(envWithLegacy("MIHOMO_CONTROLLER_URL", "", "http://127.0.0.1:9090"), "/")
	smartURL := strings.TrimRight(envWithLegacy("EGRESSCOPE_SMART_URL", "SSSLAB_SMART_URL", "http://127.0.0.1:9091"), "/")
	panelVersion := strings.TrimSpace(envWithLegacy("EGRESSCOPE_PANEL_VERSION", "", DefaultPanelVersion))
	if panelVersion == "" {
		panelVersion = DefaultPanelVersion
	}

	return Settings{
		ListenAddr:               envWithLegacy("EGRESSCOPE_LISTEN_ADDR", "", "0.0.0.0:2086"),
		EmbedMihomo:              envBool("EGRESSCOPE_EMBED_MIHOMO", "", false),
		MihomoHomeDir:            mihomoHome,
		SmartStatePath:           smartState,
		SmartListenAddr:          strings.TrimSpace(envWithLegacy("EGRESSCOPE_SMART_LISTEN", "", "")),
		ControllerURL:            controllerURL,
		ControllerSecret:         envWithLegacy("MIHOMO_CONTROLLER_SECRET", "", ""),
		AllowInsecureController:  envBool("MIHOMO_ALLOW_INSECURE_CONTROLLER", "", false),
		ConfigPath:               configPath,
		DataDir:                  dataDir,
		StaticDir:                envWithLegacy("EGRESSCOPE_STATIC_DIR", "SSSLAB_STATIC_DIR", "/app/static"),
		SessionSecret:            envWithLegacy("EGRESSCOPE_SESSION_SECRET", "SSSLAB_SESSION_SECRET", ""),
		AdminUsername:            envWithLegacy("EGRESSCOPE_ADMIN_USERNAME", "SSSLAB_ADMIN_USERNAME", "admin"),
		AdminPassword:            envWithLegacy("EGRESSCOPE_ADMIN_PASSWORD", "SSSLAB_ADMIN_PASSWORD", ""),
		SecureCookie:             envBool("EGRESSCOPE_SECURE_COOKIE", "SSSLAB_SECURE_COOKIE", true),
		RetentionDays:            envInt("EGRESSCOPE_AUDIT_RETENTION_DAYS", "SSSLAB_AUDIT_RETENTION_DAYS", 30),
		EventRetentionDays:       envInt("EGRESSCOPE_EVENT_RETENTION_DAYS", "SSSLAB_EVENT_RETENTION_DAYS", 90),
		PollInterval:             envFloat("EGRESSCOPE_POLL_INTERVAL", "SSSLAB_POLL_INTERVAL", 1),
		DeviceAliasesPath:        deviceAliases,
		DefaultRuleSetsPath:      envWithLegacy("EGRESSCOPE_DEFAULT_RULE_SETS", "SSSLAB_DEFAULT_RULE_SETS", ""),
		Timezone:                 envWithLegacy("EGRESSCOPE_TIMEZONE", "SSSLAB_TIMEZONE", "Asia/Shanghai"),
		LANNetwork:               envWithLegacy("EGRESSCOPE_LAN_NETWORK", "SSSLAB_LAN_NETWORK", "192.168.31.0/24"),
		SubscriptionAllowedPorts: envWithLegacy("EGRESSCOPE_SUBSCRIPTION_ALLOWED_PORTS", "SSSLAB_SUBSCRIPTION_ALLOWED_PORTS", "80,443,8080,8443"),
		InfrastructureSourceIPs:  envWithLegacy("EGRESSCOPE_INFRASTRUCTURE_SOURCE_IPS", "SSSLAB_INFRASTRUCTURE_SOURCE_IPS", "127.0.0.1,::1,198.18.0.1,172.17.0.2,172.18.0.3"),
		GeoIPMMDBPath:            envWithLegacy("EGRESSCOPE_GEOIP_MMDB", "SSSLAB_GEOIP_MMDB", ""),
		GeoIPOnlineService:       envWithLegacy("EGRESSCOPE_GEOIP_SERVICE_URL", "SSSLAB_GEOIP_SERVICE_URL", ""),
		GeoIPMMDBURL:             envWithLegacy("EGRESSCOPE_GEOIP_MMDB_URL", "SSSLAB_GEOIP_MMDB_URL", "https://cdn.jsdelivr.net/npm/geolite2-city/GeoLite2-City.mmdb.gz"),
		SmartURL:                 smartURL,
		ManagedConfigPath:        managedCfg,
		PanelVersion:             panelVersion,
		LCDEnable:                envBool("EGRESSCOPE_LCD_ENABLE", "", false),
		LCDDevice:                envWithLegacy("EGRESSCOPE_LCD_DEV", "", "/dev/fb0"),
		LCDSize:                  envWithLegacy("EGRESSCOPE_LCD_SIZE", "", "240x240"),
		LCDPWMPath:               strings.TrimSpace(envWithLegacy("EGRESSCOPE_LCD_PWM", "", "")),
		LCDKeyEvent:              strings.TrimSpace(envWithLegacy("EGRESSCOPE_LCD_KEY", "", "")),
		LCDBrightness:            envInt("EGRESSCOPE_LCD_BRIGHTNESS", "", 85),
	}
}

// DBPath preserves compatibility with existing NAS installations that use ssslab-proxy.db.
func (s Settings) DBPath() string {
	legacy := filepath.Join(s.DataDir, "ssslab-proxy.db")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return filepath.Join(s.DataDir, "egresscope.db")
}

// EffectiveGeoIPMMDBPath returns the configured or managed GeoLite2-City MMDB path.
func (s Settings) EffectiveGeoIPMMDBPath() string {
	if strings.TrimSpace(s.GeoIPMMDBPath) != "" {
		return strings.TrimSpace(s.GeoIPMMDBPath)
	}
	return filepath.Join(s.DataDir, "geoip", "GeoLite2-City.mmdb")
}

// Location returns the configured display timezone.
func (s Settings) Location() *time.Location {
	tz := strings.TrimSpace(s.Timezone)
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
		if tz == "Asia/Shanghai" {
			return time.FixedZone("Asia/Shanghai", 8*3600)
		}
	}
	return time.FixedZone("Asia/Shanghai", 8*3600)
}

// InfraIPSet parses infrastructure source IPs (excluded from end-user device listings).
func (s Settings) InfraIPSet() map[string]bool {
	out := make(map[string]bool)
	for _, part := range strings.Split(s.InfrastructureSourceIPs, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out[p] = true
		}
	}
	return out
}

// AllowedSubPorts parses the allowed ports for subscription downloads.
func (s Settings) AllowedSubPorts() map[int]bool {
	out := make(map[int]bool)
	for _, part := range strings.Split(s.SubscriptionAllowedPorts, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if v, err := strconv.Atoi(p); err == nil && v >= 1 && v <= 65535 {
			out[v] = true
		}
	}
	if len(out) == 0 {
		out[80] = true
		out[443] = true
	}
	return out
}

// ReadDefaultRuleSetsBytes loads default-rule-sets.json from Settings.DefaultRuleSetsPath or embedded bytes.
func (s Settings) ReadDefaultRuleSetsBytes() []byte {
	if strings.TrimSpace(s.DefaultRuleSetsPath) != "" {
		if data, err := os.ReadFile(s.DefaultRuleSetsPath); err == nil && len(data) > 0 {
			return data
		}
	}
	return EmbeddedDefaultRuleSets
}

// chownToDataDir ensures files created while running as uid 0 (for /dev/net/tun in unified mode)
// preserve the owner UID:GID of DataDir (e.g. 10001:10001 on NAS).
func chownToDataDir(dataDir, targetPath string) {
	if dataDir == "" || targetPath == "" || os.Geteuid() != 0 {
		return
	}
	info, err := os.Stat(dataDir)
	if err != nil {
		return
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return
	}
	if st.Uid == 0 && st.Gid == 0 {
		return
	}
	_ = os.Chown(targetPath, int(st.Uid), int(st.Gid))
}

// writeFileAtomic atomically writes data to path with perm and aligns ownership to dataDir when running as root.
func writeFileAtomic(dataDir, path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	chownToDataDir(dataDir, dir)

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	chownToDataDir(dataDir, tmpName)
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	chownToDataDir(dataDir, path)
	return nil
}

// HTTP JSON helpers matching React src/api.js expectations (errors ALWAYS return {"detail": "..."}).

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, detail string) {
	writeJSON(w, status, map[string]any{"detail": detail})
}

func writeAgentError(w http.ResponseWriter, err *AgentAuthError) {
	writeJSON(w, err.StatusCode, map[string]any{
		"code":   err.Code,
		"detail": err.Detail,
		"error":  err.Detail,
	})
}

func decodeJSON(r *http.Request, maxBytes int64, dst any) error {
	if r.Body == nil {
		return errors.New("请求体为空")
	}
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBytes))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("无效的 JSON 请求体: %w", err)
	}
	return nil
}

// clientIP extracts the caller IP, honoring X-Forwarded-For only from loopback reverse proxies.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if host == "127.0.0.1" || host == "::1" {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			parts := strings.Split(xff, ",")
			if first := strings.TrimSpace(parts[0]); first != "" {
				return first
			}
		}
	}
	if host == "" {
		return "unknown"
	}
	return host
}

// --- Shared time, range, naming, and formatting utilities (parity with time_utils.py) ---

type timelineRangeSpec struct {
	Seconds       int64
	BucketSeconds int64
	TimeFormat    string
}

var dashboardTimelineRanges = map[string]timelineRangeSpec{
	"live":  {Seconds: 15 * 60, BucketSeconds: 10, TimeFormat: "15:04:05"},
	"1h":    {Seconds: 60 * 60, BucketSeconds: 60, TimeFormat: "15:04"},
	"6h":    {Seconds: 6 * 60 * 60, BucketSeconds: 5 * 60, TimeFormat: "15:04"},
	"24h":   {Seconds: 24 * 60 * 60, BucketSeconds: 15 * 60, TimeFormat: "15:04"},
	"7d":    {Seconds: 7 * 24 * 60 * 60, BucketSeconds: 60 * 60, TimeFormat: "01-02 15:04"},
	"14d":   {Seconds: 14 * 24 * 60 * 60, BucketSeconds: 2 * 60 * 60, TimeFormat: "01-02 15:04"},
	"month": {Seconds: 31 * 24 * 60 * 60, BucketSeconds: 24 * 60 * 60, TimeFormat: "01-02"},
}

var connectionHistoryRanges = map[string]int64{
	"1h":  60 * 60,
	"6h":  6 * 60 * 60,
	"24h": 24 * 60 * 60,
	"7d":  7 * 24 * 60 * 60,
	"30d": 30 * 24 * 60 * 60,
}

var trafficLedgerRanges = map[string]int64{
	"live":  15 * 60,
	"1h":    60 * 60,
	"6h":    6 * 60 * 60,
	"24h":   24 * 60 * 60,
	"7d":    7 * 24 * 60 * 60,
	"14d":   14 * 24 * 60 * 60,
	"month": 30 * 24 * 60 * 60,
}

func calendarStart(loc *time.Location, period string, ts int64) int64 {
	if loc == nil {
		loc = time.UTC
	}
	cur := time.Unix(ts, 0).In(loc)
	switch period {
	case "day":
		return time.Date(cur.Year(), cur.Month(), cur.Day(), 0, 0, 0, 0, loc).Unix()
	case "month":
		return time.Date(cur.Year(), cur.Month(), 1, 0, 0, 0, 0, loc).Unix()
	case "year":
		return time.Date(cur.Year(), time.January, 1, 0, 0, 0, 0, loc).Unix()
	default:
		return ts
	}
}

func rangeWindow(loc *time.Location, rangeKey string, now int64) (start int64, windowSec int64, bucketSec int64, timeFmt string, ok bool) {
	spec, exists := dashboardTimelineRanges[rangeKey]
	if !exists {
		return 0, 0, 0, "", false
	}
	if rangeKey == "month" {
		start = calendarStart(loc, "month", now)
	} else {
		start = now - spec.Seconds
	}
	windowSec = now - start
	if windowSec < 1 {
		windowSec = 1
	}
	return start, windowSec, spec.BucketSeconds, spec.TimeFormat, true
}

func humanBytes(value int64) string {
	amount := float64(value)
	if amount < 0 {
		amount = 0
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	unit := units[0]
	for _, u := range units {
		unit = u
		if amount < 1024 || u == units[len(units)-1] {
			break
		}
		amount /= 1024
	}
	return fmt.Sprintf("%.1f %s", amount, unit)
}

func anomalyDecisionLabel(decision string) string {
	switch decision {
	case "block":
		return "阻断目标"
	case "direct":
		return "改走直连"
	default:
		return "仅提醒"
	}
}

var (
	cleanNamePrefixRe = regexp.MustCompile(`^[^A-Za-z0-9\x{3400}-\x{9fff}\[]+`)
	emojiPresentRe    = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}\x{2600}-\x{27BF}\x{2B00}-\x{2BFF}\x{FE0F}\x{2190}-\x{21FF}]`)
)

type regionFlagEntry struct {
	keywords []string
	flag     string
}

var regionFlags = []regionFlagEntry{
	{[]string{"香港", "Hong Kong", "HKG"}, "🇭🇰"},
	{[]string{"台湾", "Taiwan", "TPE"}, "🇨🇳"},
	{[]string{"新加坡", "狮城", "Singapore", "SGP"}, "🇸🇬"},
	{[]string{"日本", "Japan", "Tokyo", "Osaka", "NRT", "KIX"}, "🇯🇵"},
	{[]string{"美国", "United States", "USA", "Los Angeles", "San Jose", "LAX", "SJC"}, "🇺🇸"},
	{[]string{"英国", "United Kingdom", "London", "GBR"}, "🇬🇧"},
	{[]string{"韩国", "Korea", "Seoul", "ICN"}, "🇰🇷"},
	{[]string{"德国", "Germany", "Frankfurt", "FRA"}, "🇩🇪"},
	{[]string{"法国", "France", "Paris", "CDG"}, "🇫🇷"},
	{[]string{"加拿大", "Canada", "Toronto", "YTO"}, "🇨🇦"},
	{[]string{"澳大利亚", "澳洲", "Australia", "Sydney", "SYD"}, "🇦🇺"},
}

func cleanName(name string) string {
	cleaned := strings.TrimSpace(cleanNamePrefixRe.ReplaceAllString(name, ""))
	if cleaned == "" {
		return name
	}
	return cleaned
}

func displayName(name string) string {
	raw := strings.TrimSpace(name)
	if emojiPresentRe.MatchString(raw) {
		return raw
	}
	cleaned := cleanName(raw)
	lowered := strings.ToLower(cleaned)
	for _, entry := range regionFlags {
		for _, kw := range entry.keywords {
			if strings.Contains(lowered, strings.ToLower(kw)) {
				return entry.flag + " " + cleaned
			}
		}
	}
	return cleaned
}

func durationString(startISO string) string {
	if strings.TrimSpace(startISO) == "" {
		return "—"
	}
	t, err := parseISO8601(startISO)
	if err != nil {
		return "—"
	}
	secs := int64(time.Since(t).Seconds())
	if secs < 0 {
		secs = 0
	}
	return fmt.Sprintf("%02d:%02d:%02d", secs/3600, (secs%3600)/60, secs%60)
}

func startTimestamp(startISO string, fallback int64) int64 {
	if strings.TrimSpace(startISO) == "" {
		return fallback
	}
	t, err := parseISO8601(startISO)
	if err != nil {
		return fallback
	}
	return t.Unix()
}

func parseISO8601(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, s)
}

// --- Read-only explicit proxy access presentation (parity with proxy_access.py) ---

func buildProxyAccounts(cfg map[string]any, reveal bool) ([]map[string]any, error) {
	accounts := make([]map[string]any, 0)
	authList, _ := cfg["authentication"].([]any)
	for _, item := range authList {
		s, ok := item.(string)
		if !ok {
			continue
		}
		username, password, hasSep := strings.Cut(s, ":")
		acc := map[string]any{"id": len(accounts), "username": username}
		if reveal {
			if !hasSep {
				return nil, errors.New("控制器未返回代理密码")
			}
			acc["password"] = password
		}
		accounts = append(accounts, acc)
	}
	return accounts, nil
}

func buildProxyCredentials(cfg map[string]any, paths []string) ([]map[string]any, error) {
	accounts, err := buildProxyAccounts(cfg, false)
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return []map[string]any{}, nil
	}
	passwords := make(map[string]string)
	if authList, ok := cfg["authentication"].([]any); ok {
		for _, item := range authList {
			if s, ok := item.(string); ok {
				if u, p, sep := strings.Cut(s, ":"); sep {
					passwords[u] = p
				}
			}
		}
	}
	allFound := func() bool {
		for _, acc := range accounts {
			if _, ok := passwords[fmt.Sprint(acc["username"])]; !ok {
				return false
			}
		}
		return true
	}
	for _, p := range paths {
		if allFound() {
			break
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil || doc == nil {
			continue
		}
		if authList, ok := doc["authentication"].([]any); ok {
			for _, item := range authList {
				if s, ok := item.(string); ok {
					if u, pass, sep := strings.Cut(s, ":"); sep {
						if _, exists := passwords[u]; !exists {
							passwords[u] = pass
						}
					}
				}
			}
		}
	}
	if !allFound() {
		return nil, errors.New("已应用配置中找不到当前代理账户的密码")
	}
	out := make([]map[string]any, 0, len(accounts))
	for _, acc := range accounts {
		u := fmt.Sprint(acc["username"])
		out = append(out, map[string]any{
			"id":       acc["id"],
			"username": u,
			"password": passwords[u],
		})
	}
	return out, nil
}

func resolveProxyHost(cfg map[string]any, lanNetwork string) *string {
	binding := "*"
	if v, ok := cfg["bind-address"].(string); ok && strings.TrimSpace(v) != "" {
		binding = strings.TrimSpace(v)
	}
	if binding != "*" && binding != "0.0.0.0" && binding != "::" && binding != "[::]" {
		s := strings.Trim(binding, "[]")
		return &s
	}
	allowLan, _ := cfg["allow-lan"].(bool)
	if !allowLan {
		s := "127.0.0.1"
		return &s
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(lanNetwork))
	if err == nil {
		target := prefix.Addr().Next()
		if !target.IsValid() {
			target = prefix.Addr()
		}
		network := "udp4"
		if target.Is6() {
			network = "udp6"
		}
		conn, err := net.Dial(network, net.JoinHostPort(target.String(), "9"))
		if err == nil {
			defer conn.Close()
			if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
				if addr, ok := netip.AddrFromSlice(udpAddr.IP); ok {
					addr = addr.Unmap()
					if !addr.IsLoopback() && !addr.IsUnspecified() {
						s := addr.String()
						return &s
					}
				}
			}
		}
	}
	return nil
}

func toIntPort(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, n > 0 && n <= 65535
	case int64:
		return int(n), n > 0 && n <= 65535
	case float64:
		return int(n), int(n) > 0 && int(n) <= 65535
	default:
		return 0, false
	}
}

func toStringSlice(v any) []string {
	out := make([]string, 0)
	switch items := v.(type) {
	case []string:
		return append(out, items...)
	case []any:
		for _, item := range items {
			out = append(out, fmt.Sprint(item))
		}
	}
	return out
}

// BuildProxyAccess formats read-only explicit proxy listeners for /api/gateway/proxy.
func BuildProxyAccess(cfg map[string]any, lanNetwork string) map[string]any {
	host := resolveProxyHost(cfg, lanNetwork)
	listeners := make([]map[string]any, 0, 3)
	specs := []struct {
		key   string
		label string
	}{
		{"mixed-port", "HTTP / SOCKS5"},
		{"port", "HTTP"},
		{"socks-port", "SOCKS5"},
	}
	for _, spec := range specs {
		port, ok := toIntPort(cfg[spec.key])
		if !ok {
			continue
		}
		var addr any
		if host != nil {
			if strings.Contains(*host, ":") {
				addr = fmt.Sprintf("[%s]:%d", *host, port)
			} else {
				addr = fmt.Sprintf("%s:%d", *host, port)
			}
		}
		var hostVal any
		if host != nil {
			hostVal = *host
		}
		listeners = append(listeners, map[string]any{
			"id":       spec.key,
			"protocol": spec.label,
			"host":     hostVal,
			"port":     port,
			"address":  addr,
		})
	}
	bindAddr := "*"
	if v, ok := cfg["bind-address"].(string); ok && v != "" {
		bindAddr = v
	}
	allowLan, _ := cfg["allow-lan"].(bool)
	accounts, _ := buildProxyAccounts(cfg, false)
	if accounts == nil {
		accounts = []map[string]any{}
	}
	return map[string]any{
		"listeners":        listeners,
		"allowLan":         allowLan,
		"bindAddress":      bindAddr,
		"accounts":         accounts,
		"skipAuthPrefixes": toStringSlice(cfg["skip-auth-prefixes"]),
		"lanAllowedIPs":    toStringSlice(cfg["lan-allowed-ips"]),
		"lanDisallowedIPs": toStringSlice(cfg["lan-disallowed-ips"]),
	}
}
