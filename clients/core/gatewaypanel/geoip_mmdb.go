package gatewaypanel

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang"
)

const (
	geoDefaultOnlineService = "https://ipwho.is/{ip}"
	geoMaxUploadBytes       = 200 * 1024 * 1024
	geoMaxDecompressedBytes = 256 * 1024 * 1024
)

var geoOnlineServices = []string{
	"https://ipwho.is/{ip}",
	"http://ip-api.com/json/{ip}?fields=status,country,countryCode,city,query",
	"https://ipapi.co/{ip}/json/",
}

// ISO 3166-1 alpha-2 -> Chinese primary region name (parity with server/geoip.py).
var geoCountryCodes = map[string]string{
	"US": "美国",
	"JP": "日本",
	"HK": "香港",
	"SG": "新加坡",
	"GB": "英国",
	"TW": "台湾",
	"DE": "德国",
	"KR": "韩国",
	"FR": "法国",
	"CA": "加拿大",
	"AU": "澳大利亚",
	"NL": "荷兰",
	"RU": "俄罗斯",
	"TH": "泰国",
	"VN": "越南",
	"MY": "马来西亚",
	"PH": "菲律宾",
	"IN": "印度",
	"TR": "土耳其",
	"IT": "意大利",
	"BR": "巴西",
	"ES": "西班牙",
	"IE": "爱尔兰",
	"ID": "印度尼西亚",
	"AE": "阿联酋",
	"PL": "波兰",
	"CH": "瑞士",
	"AT": "奥地利",
	"CZ": "捷克",
	"SE": "瑞典",
	"FI": "芬兰",
	"DK": "丹麦",
	"NO": "挪威",
	"BE": "比利时",
	"PT": "葡萄牙",
	"RO": "罗马尼亚",
	"UA": "乌克兰",
	"MX": "墨西哥",
	"AR": "阿根廷",
	"CL": "智利",
	"ZA": "南非",
	"IL": "以色列",
	"QA": "卡塔尔",
	"BG": "保加利亚",
	"HU": "匈牙利",
}

var geoEnglishCountryNames = map[string]string{
	"united states":        "美国",
	"united kingdom":       "英国",
	"hong kong":            "香港",
	"taiwan":               "台湾",
	"germany":              "德国",
	"japan":                "日本",
	"singapore":            "新加坡",
	"south korea":          "韩国",
	"korea":                "韩国",
	"france":               "法国",
	"canada":               "加拿大",
	"australia":            "澳大利亚",
	"netherlands":          "荷兰",
	"russia":               "俄罗斯",
	"thailand":             "泰国",
	"vietnam":              "越南",
	"malaysia":             "马来西亚",
	"philippines":          "菲律宾",
	"india":                "印度",
	"turkey":               "土耳其",
	"italy":                "意大利",
	"brazil":               "巴西",
	"spain":                "西班牙",
	"ireland":              "爱尔兰",
	"indonesia":            "印度尼西亚",
	"united arab emirates": "阿联酋",
	"poland":               "波兰",
	"switzerland":          "瑞士",
	"austria":              "奥地利",
	"czech republic":       "捷克",
	"czechia":              "捷克",
	"sweden":               "瑞典",
	"finland":              "芬兰",
	"denmark":              "丹麦",
	"norway":               "挪威",
	"belgium":              "比利时",
	"portugal":             "葡萄牙",
	"romania":              "罗马尼亚",
	"ukraine":              "乌克兰",
	"mexico":               "墨西哥",
	"argentina":            "阿根廷",
	"chile":                "智利",
	"south africa":         "南非",
	"israel":               "以色列",
	"qatar":                "卡塔尔",
	"bulgaria":             "保加利亚",
	"hungary":              "匈牙利",
}

type geoCityHintEntry struct {
	city  string
	hints []string
}

// Ordered city hint table matching CITY_HINTS insertion order in server/geoip.py.
var geoCityHintsList = []geoCityHintEntry{
	{"香港", []string{"香港", "hong kong", "hkg"}},
	{"东京", []string{"东京", "tokyo", "nrt"}},
	{"大阪", []string{"大阪", "osaka", "kix"}},
	{"首尔", []string{"首尔", "seoul", "icn"}},
	{"新加坡", []string{"新加坡", "singapore", "sin"}},
	{"台北", []string{"台北", "taipei", "tpe"}},
	{"洛杉矶", []string{"洛杉矶", "los angeles", "lax"}},
	{"圣何塞", []string{"圣何塞", "san jose", "sjc"}},
	{"西雅图", []string{"西雅图", "seattle", "sea"}},
	{"旧金山", []string{"旧金山", "san francisco", "sfo"}},
	{"纽约", []string{"纽约", "new york", "nyc"}},
	{"芝加哥", []string{"芝加哥", "chicago", "ord"}},
	{"达拉斯", []string{"达拉斯", "dallas", "dfw"}},
	{"凤凰城", []string{"凤凰城", "phoenix", "phx"}},
	{"法兰克福", []string{"法兰克福", "frankfurt", "fra"}},
	{"巴黎", []string{"巴黎", "paris", "cdg"}},
	{"伦敦", []string{"伦敦", "london", "city of london", "lhr"}},
	{"阿姆斯特丹", []string{"阿姆斯特丹", "amsterdam", "ams"}},
	{"悉尼", []string{"悉尼", "sydney", "syd"}},
	{"墨尔本", []string{"墨尔本", "melbourne", "mel"}},
	{"莫斯科", []string{"莫斯科", "moscow", "svo"}},
	{"迪拜", []string{"迪拜", "dubai", "dxb"}},
	{"曼谷", []string{"曼谷", "bangkok", "bkk"}},
	{"吉隆坡", []string{"吉隆坡", "kuala lumpur", "kul"}},
	{"马尼拉", []string{"马尼拉", "manila", "mnl"}},
	{"孟买", []string{"孟买", "mumbai", "bom"}},
	{"伊斯坦布尔", []string{"伊斯坦布尔", "istanbul", "ist"}},
	{"米兰", []string{"米兰", "milan", "mxp"}},
	{"圣保罗", []string{"圣保罗", "sao paulo", "gru"}},
	{"马德里", []string{"马德里", "madrid", "mad"}},
	{"都柏林", []string{"都柏林", "dublin", "dub"}},
	{"胡志明", []string{"胡志明", "ho chi minh", "sgn"}},
	{"河内", []string{"河内", "hanoi", "han"}},
	{"雅加达", []string{"雅加达", "jakarta", "cgk"}},
	{"柏林", []string{"柏林", "berlin", "ber"}},
	{"阿什本", []string{"阿什本", "ashburn", "iad"}},
	{"圣克拉拉", []string{"圣克拉拉", "santa clara", "svc"}},
	{"丹佛", []string{"丹佛", "denver", "den"}},
	{"亚特兰大", []string{"亚特兰大", "atlanta", "atl"}},
	{"迈阿密", []string{"迈阿密", "miami", "mia"}},
	{"波士顿", []string{"波士顿", "boston", "bos"}},
	{"休斯顿", []string{"休斯顿", "houston", "iah"}},
	{"波特兰", []string{"波特兰", "portland", "pdx"}},
	{"盐湖城", []string{"盐湖城", "salt lake city", "slc"}},
	{"拉斯维加斯", []string{"拉斯维加斯", "las vegas", "las"}},
	{"多伦多", []string{"多伦多", "toronto", "yyz"}},
	{"温哥华", []string{"温哥华", "vancouver", "yvr"}},
	{"蒙特利尔", []string{"蒙特利尔", "montreal", "yul"}},
	{"新德里", []string{"新德里", "new delhi", "del"}},
	{"班加罗尔", []string{"班加罗尔", "bangalore", "blr"}},
	{"釜山", []string{"釜山", "busan", "pus"}},
	{"华沙", []string{"华沙", "warsaw", "waw"}},
	{"苏黎世", []string{"苏黎世", "zurich", "zrh"}},
	{"维也纳", []string{"维也纳", "vienna", "vie"}},
	{"布拉格", []string{"布拉格", "prague", "prg"}},
	{"斯德哥尔摩", []string{"斯德哥尔摩", "stockholm", "arn"}},
	{"赫尔辛基", []string{"赫尔辛基", "helsinki", "hel"}},
	{"哥本哈根", []string{"哥本哈根", "copenhagen", "cph"}},
	{"奥斯陆", []string{"奥斯陆", "oslo", "osl"}},
	{"布鲁塞尔", []string{"布鲁塞尔", "brussels", "bru"}},
	{"里斯本", []string{"里斯本", "lisbon", "lis"}},
	{"布加勒斯特", []string{"布加勒斯特", "bucharest", "otp"}},
	{"基辅", []string{"基辅", "kyiv", "kbp"}},
	{"圣彼得堡", []string{"圣彼得堡", "saint petersburg", "led"}},
	{"墨西哥城", []string{"墨西哥城", "mexico city", "mex"}},
	{"布宜诺斯艾利斯", []string{"布宜诺斯艾利斯", "buenos aires", "eze"}},
	{"圣地亚哥", []string{"圣地亚哥", "santiago", "scl"}},
	{"约翰内斯堡", []string{"约翰内斯堡", "johannesburg", "jnb"}},
	{"特拉维夫", []string{"特拉维夫", "tel aviv", "tlv"}},
	{"多哈", []string{"多哈", "doha", "doh"}},
}

var geoCountryCities = map[string][]string{
	"香港":    {"香港"},
	"日本":    {"东京", "大阪"},
	"韩国":    {"首尔", "釜山"},
	"新加坡":   {"新加坡"},
	"台湾":    {"台北"},
	"美国":    {"洛杉矶", "圣何塞", "西雅图", "旧金山", "纽约", "芝加哥", "达拉斯", "凤凰城", "阿什本", "圣克拉拉", "丹佛", "亚特兰大", "迈阿密", "波士顿", "休斯顿", "波特兰", "盐湖城", "拉斯维加斯"},
	"德国":    {"法兰克福", "柏林"},
	"法国":    {"巴黎"},
	"英国":    {"伦敦"},
	"荷兰":    {"阿姆斯特丹"},
	"澳大利亚":  {"悉尼", "墨尔本"},
	"俄罗斯":   {"莫斯科", "圣彼得堡"},
	"阿联酋":   {"迪拜"},
	"泰国":    {"曼谷"},
	"马来西亚":  {"吉隆坡"},
	"菲律宾":   {"马尼拉"},
	"印度":    {"孟买", "新德里", "班加罗尔"},
	"土耳其":   {"伊斯坦布尔"},
	"意大利":   {"米兰"},
	"巴西":    {"圣保罗"},
	"西班牙":   {"马德里"},
	"爱尔兰":   {"都柏林"},
	"越南":    {"胡志明", "河内"},
	"印度尼西亚": {"雅加达"},
	"加拿大":   {"多伦多", "温哥华", "蒙特利尔"},
	"波兰":    {"华沙"},
	"瑞士":    {"苏黎世"},
	"奥地利":   {"维也纳"},
	"捷克":    {"布拉格"},
	"瑞典":    {"斯德哥尔摩"},
	"芬兰":    {"赫尔辛基"},
	"丹麦":    {"哥本哈根"},
	"挪威":    {"奥斯陆"},
	"比利时":   {"布鲁塞尔"},
	"葡萄牙":   {"里斯本"},
	"罗马尼亚":  {"布加勒斯特"},
	"乌克兰":   {"基辅"},
	"墨西哥":   {"墨西哥城"},
	"阿根廷":   {"布宜诺斯艾利斯"},
	"智利":    {"圣地亚哥"},
	"南非":    {"约翰内斯堡"},
	"以色列":   {"特拉维夫"},
	"卡塔尔":   {"多哈"},
}

var (
	geoCountryFlags        map[string]string
	geoValidChineseCountry map[string]bool
	geoCityCountries       map[string]string
	geoEnglishCityIndex    map[string]string
	geoNonGlobalV4         []netip.Prefix
	geoNonGlobalV6         []netip.Prefix
)

func init() {
	geoCountryFlags = make(map[string]string, len(geoCountryCodes))
	geoValidChineseCountry = make(map[string]bool, len(geoCountryCodes))
	for iso, cn := range geoCountryCodes {
		geoCountryFlags[cn] = geoFlagFromISO(iso)
		geoValidChineseCountry[cn] = true
	}
	// Product convention matching server/geoip.py.
	geoCountryFlags["台湾"] = "🇨🇳"

	geoCityCountries = make(map[string]string, len(geoCityHintsList))
	for country, cities := range geoCountryCities {
		for _, city := range cities {
			geoCityCountries[city] = country
		}
	}

	geoEnglishCityIndex = make(map[string]string, len(geoCityHintsList)*2)
	for _, entry := range geoCityHintsList {
		for _, hint := range entry.hints {
			if !geoContainsCJK(hint) {
				geoEnglishCityIndex[strings.ToLower(hint)] = entry.city
			}
		}
	}

	v4CIDRs := []string{
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"224.0.0.0/4",
		"240.0.0.0/4",
	}
	for _, cidr := range v4CIDRs {
		geoNonGlobalV4 = append(geoNonGlobalV4, netip.MustParsePrefix(cidr))
	}

	v6CIDRs := []string{
		"fc00::/7",
		"100::/64",
		"2001:db8::/32",
		"2001:2::/48",
		"2001:10::/28",
		"2001:20::/28",
		"64:ff9b:1::/48",
		"fec0::/10",
	}
	for _, cidr := range v6CIDRs {
		geoNonGlobalV6 = append(geoNonGlobalV6, netip.MustParsePrefix(cidr))
	}
}

func geoFlagFromISO(iso string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(iso) {
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(0x1F1E6 + (r - 'A'))
		}
	}
	return b.String()
}

func geoContainsCJK(s string) bool {
	for _, r := range s {
		if r >= 0x3400 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func geoIsASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

// geoHasLatinToken matches (?<![a-z0-9]){token}(?![a-z0-9]) on lowercased ASCII/UTF-8 text.
func geoHasLatinToken(lowered, token string) bool {
	if token == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(lowered[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		beforeOK := start == 0 || !geoIsASCIIAlphaNum(lowered[start-1])
		afterOK := end == len(lowered) || !geoIsASCIIAlphaNum(lowered[end])
		if beforeOK && afterOK {
			return true
		}
		offset = start + 1
		if offset >= len(lowered) {
			return false
		}
	}
}

func geoIsGlobalIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if addr.Is4() {
		for _, pfx := range geoNonGlobalV4 {
			if pfx.Contains(addr) {
				return false
			}
		}
		return true
	}
	if !addr.IsGlobalUnicast() {
		return false
	}
	for _, pfx := range geoNonGlobalV6 {
		if pfx.Contains(addr) {
			return false
		}
	}
	return true
}

// GeoCountryFlag returns the emoji flag for a normalized Chinese country name.
func GeoCountryFlag(country string) string {
	return geoCountryFlags[country]
}

// GeoCountryFlags returns a copy of the Chinese country -> emoji flag table.
func GeoCountryFlags() map[string]string {
	out := make(map[string]string, len(geoCountryFlags))
	for k, v := range geoCountryFlags {
		out[k] = v
	}
	return out
}

// GeoNormalizeCountry maps ISO alpha-2, English full names, or Chinese names to the canonical Chinese region name.
func GeoNormalizeCountry(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	if len(text) == 2 {
		if cn, ok := geoCountryCodes[strings.ToUpper(text)]; ok {
			return cn
		}
	}
	if geoValidChineseCountry[text] {
		return text
	}
	if cn, ok := geoEnglishCountryNames[strings.ToLower(text)]; ok {
		return cn
	}
	return text
}

// GeoCityOf heuristically extracts a secondary Chinese city label from a proxy node name.
func GeoCityOf(name string) string {
	lowered := strings.ToLower(name)
	for _, entry := range geoCityHintsList {
		for _, hint := range entry.hints {
			hLower := strings.ToLower(hint)
			if geoContainsCJK(hint) {
				if strings.Contains(lowered, hLower) {
					return entry.city
				}
			} else if geoHasLatinToken(lowered, hLower) {
				return entry.city
			}
		}
	}
	return ""
}

// GeoNormalizeCity normalizes a Chinese or English city label.
func GeoNormalizeCity(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	for _, entry := range geoCityHintsList {
		for _, hint := range entry.hints {
			if hint == text || strings.EqualFold(hint, text) {
				return entry.city
			}
		}
	}
	if city, ok := geoEnglishCityIndex[strings.ToLower(text)]; ok {
		return city
	}
	return text
}

// GeoCountryOfCity returns the Chinese country corresponding to a city label.
func GeoCountryOfCity(city string) string {
	return geoCityCountries[GeoNormalizeCity(city)]
}

type geoValidationError struct {
	msg string
}

func (e *geoValidationError) Error() string { return e.msg }

type geoDownloadError struct {
	err error
}

func (e *geoDownloadError) Error() string { return e.err.Error() }
func (e *geoDownloadError) Unwrap() error { return e.err }

// GeoMMDBInstallInfo describes an installed GeoLite2 MMDB file.
type GeoMMDBInstallInfo struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type geoMMDBRecord struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	City struct {
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"city"`
}

// GeoIPResolver resolves exit IPs using an offline GeoLite2-City .mmdb reader first,
// falling back to online HTTP GeoIP providers when offline lookup misses.
type GeoIPResolver struct {
	settings      Settings
	db            *DB
	mmdbPath      string
	onlineService string

	mu     sync.RWMutex
	reader *maxminddb.Reader

	opMu         sync.Mutex
	onlineClient *http.Client
	dlClient     *http.Client
}

var _ GeoIPLookup = (*GeoIPResolver)(nil)

// NewGeoIPResolver constructs a thread-safe GeoIPResolver bound to settings.EffectiveGeoIPMMDBPath().
func NewGeoIPResolver(settings Settings, db *DB) *GeoIPResolver {
	onlineSvc := strings.TrimSpace(settings.GeoIPOnlineService)
	if onlineSvc == "" {
		onlineSvc = geoDefaultOnlineService
	}
	onlineTransport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 4 * time.Second,
		}).DialContext,
		MaxIdleConns:    8,
		IdleConnTimeout: 30 * time.Second,
	}
	dlTransport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 15 * time.Second,
		}).DialContext,
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	r := &GeoIPResolver{
		settings:      settings,
		db:            db,
		mmdbPath:      settings.EffectiveGeoIPMMDBPath(),
		onlineService: onlineSvc,
		onlineClient: &http.Client{
			Timeout:   8 * time.Second,
			Transport: onlineTransport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		dlClient: &http.Client{
			Timeout:   180 * time.Second,
			Transport: dlTransport,
		},
	}
	r.Reload()
	return r
}

// Close closes the open MMDB reader cleanly.
func (r *GeoIPResolver) Close() error {
	r.mu.Lock()
	old := r.reader
	r.reader = nil
	r.mu.Unlock()
	if old != nil {
		return old.Close()
	}
	return nil
}

// Reload opens (or re-opens) the configured MMDB file and swaps it atomically.
func (r *GeoIPResolver) Reload() bool {
	var next *maxminddb.Reader
	if strings.TrimSpace(r.mmdbPath) != "" {
		if reader, err := maxminddb.Open(r.mmdbPath); err == nil {
			next = reader
		}
	}
	r.mu.Lock()
	old := r.reader
	r.reader = next
	r.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return next != nil
}

// CityOf implements GeoIPLookup.
func (r *GeoIPResolver) CityOf(name string) string {
	return GeoCityOf(name)
}

// NormalizeCountry implements GeoIPLookup.
func (r *GeoIPResolver) NormalizeCountry(name string) string {
	return GeoNormalizeCountry(name)
}

// LookupIP implements GeoIPLookup (offline MMDB preferred, online services fallback).
func (r *GeoIPResolver) LookupIP(ip string) (string, string) {
	cleaned, _, _ := strings.Cut(strings.TrimSpace(ip), "%")
	addr, err := netip.ParseAddr(cleaned)
	if err != nil {
		return "", ""
	}
	addr = addr.Unmap()
	if !geoIsGlobalIP(addr) {
		return "", ""
	}
	if country, city, ok := r.lookupOffline(addr); ok {
		return country, city
	}
	country, city, _ := r.lookupOnline(addr.String())
	return country, city
}

func (r *GeoIPResolver) lookupOffline(addr netip.Addr) (string, string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.reader == nil {
		return "", "", false
	}
	var rec geoMMDBRecord
	if err := r.reader.Lookup(net.IP(addr.AsSlice()), &rec); err != nil {
		return "", "", false
	}
	iso := strings.ToUpper(strings.TrimSpace(rec.Country.ISOCode))
	city := strings.TrimSpace(rec.City.Names["en"])
	if city == "" {
		city = strings.TrimSpace(rec.City.Names["zh-CN"])
	}
	country := geoCountryCodes[iso]
	if country == "" {
		country = iso
	}
	if country == "" && city == "" {
		return "", "", false
	}
	return country, city, true
}

func (r *GeoIPResolver) lookupOnline(ipStr string) (string, string, bool) {
	services := make([]string, 0, len(geoOnlineServices)+1)
	if r.onlineService != "" && strings.Contains(r.onlineService, "{ip}") {
		services = append(services, r.onlineService)
	}
	for _, svc := range geoOnlineServices {
		exists := false
		for _, s := range services {
			if s == svc {
				exists = true
				break
			}
		}
		if !exists {
			services = append(services, svc)
		}
	}

	for _, svc := range services {
		if !strings.Contains(svc, "{ip}") {
			continue
		}
		endpoint := strings.ReplaceAll(svc, "{ip}", ipStr)
		payload := r.fetchOnlineJSON(endpoint)
		if payload == nil {
			continue
		}
		iso := geoFirstString(payload["country_code"], payload["countryCode"])
		var country string
		if len(iso) == 2 {
			upper := strings.ToUpper(iso)
			if cn, ok := geoCountryCodes[upper]; ok {
				country = cn
			} else {
				country = upper
			}
		} else {
			country = GeoNormalizeCountry(geoFirstString(payload["country_name"], payload["country"]))
		}
		city := geoFirstString(payload["city"])
		if country != "" || city != "" {
			return country, city, true
		}
	}
	return "", "", false
}

func (r *GeoIPResolver) fetchOnlineJSON(endpoint string) map[string]any {
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Egresscope/0.4")
	resp, err := r.onlineClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var payload map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&payload); err != nil {
		return nil
	}
	return payload
}

func geoFirstString(vals ...any) string {
	for _, v := range vals {
		if s, ok := v.(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

// MMDBStatus returns exact JSON status metadata matching geoip.py GeoIPResolver.mmdb_status().
func (r *GeoIPResolver) MMDBStatus() map[string]any {
	path := r.mmdbPath
	if strings.TrimSpace(path) == "" {
		return map[string]any{
			"enabled":    false,
			"path":       "",
			"size":       int64(0),
			"modifiedAt": nil,
		}
	}
	r.mu.RLock()
	loaded := r.reader != nil
	r.mu.RUnlock()

	info, err := os.Stat(path)
	if err != nil {
		return map[string]any{
			"enabled":    false,
			"path":       path,
			"size":       int64(0),
			"modifiedAt": nil,
		}
	}
	return map[string]any{
		"enabled":    loaded,
		"path":       path,
		"size":       info.Size(),
		"modifiedAt": info.ModTime().Unix(),
	}
}

func geoDecompressGzipLimited(raw []byte, maxBytes int64) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	data, err := io.ReadAll(io.LimitReader(gr, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("decompressed payload exceeds size limit")
	}
	return data, nil
}

func geoValidateAndSaveMMDB(dataDir, destPath string, raw []byte, invalidMsg string) (int64, error) {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	chownToDataDir(dataDir, dir)

	tmp, err := os.CreateTemp(dir, ".geoip-validate-*.mmdb.tmp")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}

	probe, err := maxminddb.Open(tmpName)
	if err != nil {
		return 0, &geoValidationError{msg: invalidMsg}
	}
	_ = probe.Close()

	if err := writeFileAtomic(dataDir, destPath, raw, 0o600); err != nil {
		return 0, err
	}
	return int64(len(raw)), nil
}

// InstallMMDBFromURL downloads a .mmdb or .mmdb.gz database, verifies it with maxminddb.Open,
// and atomically replaces the managed MMDB file.
func (r *GeoIPResolver) InstallMMDBFromURL(ctx context.Context, downloadURL string) (GeoMMDBInstallInfo, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return GeoMMDBInstallInfo{}, &geoDownloadError{err: err}
	}
	req.Header.Set("User-Agent", "Egresscope/0.4")
	resp, err := r.dlClient.Do(req)
	if err != nil {
		return GeoMMDBInstallInfo{}, &geoDownloadError{err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return GeoMMDBInstallInfo{}, &geoDownloadError{err: fmt.Errorf("HTTP %d", resp.StatusCode)}
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, geoMaxUploadBytes+1))
	if err != nil {
		return GeoMMDBInstallInfo{}, &geoDownloadError{err: err}
	}
	if len(raw) == 0 {
		return GeoMMDBInstallInfo{}, &geoValidationError{msg: "下载内容为空"}
	}
	if int64(len(raw)) > geoMaxUploadBytes {
		return GeoMMDBInstallInfo{}, &geoValidationError{msg: "GeoIP 库文件不能超过 200 MiB"}
	}

	isGzip := strings.HasSuffix(strings.ToLower(strings.TrimSpace(downloadURL)), ".gz") ||
		(len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b)
	if isGzip {
		decompressed, gerr := geoDecompressGzipLimited(raw, geoMaxDecompressedBytes)
		if gerr != nil || len(decompressed) == 0 {
			return GeoMMDBInstallInfo{}, &geoValidationError{msg: "下载的 .gz 文件无法解压"}
		}
		raw = decompressed
	}

	size, err := geoValidateAndSaveMMDB(r.settings.DataDir, r.mmdbPath, raw, "下载的文件不是有效的 MaxMind GeoIP 数据库")
	if err != nil {
		return GeoMMDBInstallInfo{}, err
	}
	r.Reload()
	return GeoMMDBInstallInfo{Path: r.mmdbPath, Size: size}, nil
}

// EnsureDefaultMMDB downloads the default GeoLite2-City database in the background on startup
// when the offline MMDB file is missing.
func (r *GeoIPResolver) EnsureDefaultMMDB(ctx context.Context) {
	if strings.TrimSpace(r.mmdbPath) == "" || strings.TrimSpace(r.settings.GeoIPMMDBURL) == "" {
		return
	}
	if info, err := os.Stat(r.mmdbPath); err == nil && info.Size() > 0 {
		return
	}
	info, err := r.InstallMMDBFromURL(ctx, r.settings.GeoIPMMDBURL)
	if err != nil {
		log.Printf("gatewaypanel: 默认 GeoIP 库下载失败，回退在线解析：%v", err)
		return
	}
	if r.db != nil {
		r.db.RecordGatewayEvent(
			r.settings.EventRetentionDays,
			"info",
			"system",
			"GeoIP 地区库已自动下载",
			"启动时检测到离线库缺失，已从默认源安装。",
			map[string]any{"size": info.Size},
			nil,
		)
	}
}

// --- HTTP Handlers (/api/geoip/mmdb*) ---

// HandleGetStatus serves GET /api/geoip/mmdb.
func (r *GeoIPResolver) HandleGetStatus(w http.ResponseWriter, req *http.Request) {
	status := r.MMDBStatus()
	status["downloadUrl"] = r.settings.GeoIPMMDBURL
	writeJSON(w, http.StatusOK, status)
}

// HandleDownload serves POST /api/geoip/mmdb/download.
func (r *GeoIPResolver) HandleDownload(w http.ResponseWriter, req *http.Request) {
	info, err := r.InstallMMDBFromURL(req.Context(), r.settings.GeoIPMMDBURL)
	if err != nil {
		var valErr *geoValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusUnprocessableEntity, valErr.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "下载离线 GeoIP 库失败，请检查面板容器能否访问 jsDelivr")
		return
	}
	if r.db != nil {
		r.db.RecordGatewayEvent(
			r.settings.EventRetentionDays,
			"info",
			"system",
			"GeoIP 地区库已下载",
			"离线库已安装："+filepath.Base(r.mmdbPath),
			map[string]any{"size": info.Size},
			nil,
		)
	}
	status := r.MMDBStatus()
	status["downloadUrl"] = r.settings.GeoIPMMDBURL
	writeJSON(w, http.StatusOK, status)
}

// HandleUpload serves POST /api/geoip/mmdb (201 Created, supports raw .mmdb or .mmdb.gz).
func (r *GeoIPResolver) HandleUpload(w http.ResponseWriter, req *http.Request) {
	ct := strings.ToLower(req.Header.Get("Content-Type"))
	if !strings.Contains(ct, "octet-stream") {
		writeError(w, http.StatusUnsupportedMediaType, "请以 application/octet-stream 上传 .mmdb 文件")
		return
	}
	if req.Body == nil {
		writeError(w, http.StatusUnprocessableEntity, "上传内容为空")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, geoMaxUploadBytes+1))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "读取上传文件失败")
		return
	}
	if int64(len(raw)) > geoMaxUploadBytes {
		writeError(w, http.StatusUnprocessableEntity, "GeoIP 库文件不能超过 200 MiB")
		return
	}
	if len(raw) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "上传内容为空")
		return
	}

	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		decompressed, gerr := geoDecompressGzipLimited(raw, geoMaxDecompressedBytes)
		if gerr != nil || len(decompressed) == 0 {
			writeError(w, http.StatusUnprocessableEntity, "上传的 .gz 文件无法解压")
			return
		}
		raw = decompressed
	}

	r.opMu.Lock()
	size, saveErr := geoValidateAndSaveMMDB(r.settings.DataDir, r.mmdbPath, raw, "文件不是有效的 MaxMind GeoIP 数据库")
	if saveErr == nil {
		r.Reload()
	}
	r.opMu.Unlock()

	if saveErr != nil {
		var valErr *geoValidationError
		if errors.As(saveErr, &valErr) {
			writeError(w, http.StatusUnprocessableEntity, valErr.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "保存 GeoIP 地区库失败")
		return
	}

	if r.db != nil {
		r.db.RecordGatewayEvent(
			r.settings.EventRetentionDays,
			"info",
			"system",
			"GeoIP 地区库已更新",
			"离线库已替换："+filepath.Base(r.mmdbPath),
			map[string]any{"size": size},
			nil,
		)
	}
	status := r.MMDBStatus()
	status["downloadUrl"] = r.settings.GeoIPMMDBURL
	writeJSON(w, http.StatusCreated, status)
}

// HandleDelete serves DELETE /api/geoip/mmdb.
func (r *GeoIPResolver) HandleDelete(w http.ResponseWriter, req *http.Request) {
	r.opMu.Lock()
	if strings.TrimSpace(r.mmdbPath) != "" {
		if err := os.Remove(r.mmdbPath); err != nil && !os.IsNotExist(err) {
			r.opMu.Unlock()
			writeError(w, http.StatusInternalServerError, "删除离线 GeoIP 库失败")
			return
		}
	}
	r.Reload()
	r.opMu.Unlock()

	status := r.MMDBStatus()
	status["downloadUrl"] = r.settings.GeoIPMMDBURL
	writeJSON(w, http.StatusOK, status)
}
