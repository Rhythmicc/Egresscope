package gatewaypanel

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

const (
	dlvMaxNodeNameLength = 256
	dlvTestURL           = "https://www.gstatic.com/generate_204"
	dlvSurgeTestURL      = "http://www.gstatic.com/generate_204"

	dlvMainPolicy   = "🚀 节点选择"
	dlvManualPolicy = "🔧 手动切换"
	dlvDirectPolicy = "🎯 全球直连"
	dlvRejectPolicy = "🛑 全球拦截"
	dlvCleanPolicy  = "🍃 应用净化"
	dlvFinalPolicy  = "🐟 漏网之鱼"
)

var dlvServicePolicies = []string{
	"💬 Ai平台",
	"🐙 GitHub",
	"🔍 谷歌服务",
	"🎵 TikTok",
	"📹 油管视频",
	"🎥 奈飞视频",
	"🎬 Disney+",
	"🎞️ HBO",
	"📺 巴哈姆特",
	"🌍 国外媒体",
	"📲 电报信息",
	"🎓 学术资源",
	"🪙 加密货币",
	"🎮 游戏平台",
	"📺 哔哩哔哩",
	"🌏 国内媒体",
	"🍎 苹果服务",
	"Ⓜ️ 微软服务",
	"📢 谷歌FCM",
}

var dlvDirectFirstServicePolicies = map[string]bool{
	"🌏 国内媒体":  true,
	"📺 哔哩哔哩":  true,
	"🍎 苹果服务":  true,
	"Ⓜ️ 微软服务": true,
	"📢 谷歌FCM": true,
}

var dlvSurgeBuiltinFastRules = []string{
	"RULE-SET,LAN," + dlvDirectPolicy + ",no-resolve",
	"DOMAIN-SUFFIX,lan," + dlvDirectPolicy,
	"DOMAIN-SUFFIX,local," + dlvDirectPolicy,
	"DOMAIN-SUFFIX,douyin.com," + dlvDirectPolicy,
	"DOMAIN-SUFFIX,douyinvod.com," + dlvDirectPolicy,
	"DOMAIN-SUFFIX,snssdk.com," + dlvDirectPolicy,
	"DOMAIN-SUFFIX,toutiaopage.com," + dlvDirectPolicy,
	"DOMAIN-SUFFIX,githubusercontent.com,🐙 GitHub",
}

var dlvSubscriptionTypes = map[string]bool{
	"ss":        true,
	"ssr":       true,
	"vmess":     true,
	"vless":     true,
	"trojan":    true,
	"anytls":    true,
	"hysteria":  true,
	"hysteria2": true,
	"tuic":      true,
	"socks5":    true,
	"http":      true,
}

type dlvHintEntry struct {
	name  string
	hints []string
}

var dlvRegionHints = []dlvHintEntry{
	{"香港", []string{"香港", "hong kong", "🇭🇰"}},
	{"日本", []string{"日本", "japan", "tokyo", "osaka", "🇯🇵"}},
	{"美国", []string{"美国", "united states", "los angeles", "san jose", "seattle", "🇺🇸", "🇺🇲"}},
	{"新加坡", []string{"新加坡", "狮城", "singapore", "🇸🇬"}},
	{"英国", []string{"英国", "united kingdom", "london", "🇬🇧"}},
	{"台湾", []string{"台湾", "taiwan", "🇹🇼", "🇨🇳"}},
	{"德国", []string{"德国", "germany", "berlin", "🇩🇪"}},
}

type dlvCountryDef struct {
	iso     string
	chinese string
}

// dlvCountryList preserves exact insertion order from Python geoip.COUNTRY_CODES.
var dlvCountryList = []dlvCountryDef{
	{"US", "美国"},
	{"JP", "日本"},
	{"HK", "香港"},
	{"SG", "新加坡"},
	{"GB", "英国"},
	{"TW", "台湾"},
	{"DE", "德国"},
	{"KR", "韩国"},
	{"FR", "法国"},
	{"CA", "加拿大"},
	{"AU", "澳大利亚"},
	{"NL", "荷兰"},
	{"RU", "俄罗斯"},
	{"TH", "泰国"},
	{"VN", "越南"},
	{"MY", "马来西亚"},
	{"PH", "菲律宾"},
	{"IN", "印度"},
	{"TR", "土耳其"},
	{"IT", "意大利"},
	{"BR", "巴西"},
	{"ES", "西班牙"},
	{"IE", "爱尔兰"},
	{"ID", "印度尼西亚"},
	{"AE", "阿联酋"},
	{"PL", "波兰"},
	{"CH", "瑞士"},
	{"AT", "奥地利"},
	{"CZ", "捷克"},
	{"SE", "瑞典"},
	{"FI", "芬兰"},
	{"DK", "丹麦"},
	{"NO", "挪威"},
	{"BE", "比利时"},
	{"PT", "葡萄牙"},
	{"RO", "罗马尼亚"},
	{"UA", "乌克兰"},
	{"MX", "墨西哥"},
	{"AR", "阿根廷"},
	{"CL", "智利"},
	{"ZA", "南非"},
	{"IL", "以色列"},
	{"QA", "卡塔尔"},
	{"BG", "保加利亚"},
	{"HU", "匈牙利"},
}

type dlvEnglishCountryDef struct {
	english string
	chinese string
}

var dlvEnglishCountryList = []dlvEnglishCountryDef{
	{"united states", "美国"},
	{"united kingdom", "英国"},
	{"hong kong", "香港"},
	{"taiwan", "台湾"},
	{"germany", "德国"},
	{"japan", "日本"},
	{"singapore", "新加坡"},
	{"south korea", "韩国"},
	{"korea", "韩国"},
	{"france", "法国"},
	{"canada", "加拿大"},
	{"australia", "澳大利亚"},
	{"netherlands", "荷兰"},
	{"russia", "俄罗斯"},
	{"thailand", "泰国"},
	{"vietnam", "越南"},
	{"malaysia", "马来西亚"},
	{"philippines", "菲律宾"},
	{"india", "印度"},
	{"turkey", "土耳其"},
	{"italy", "意大利"},
	{"brazil", "巴西"},
	{"spain", "西班牙"},
	{"ireland", "爱尔兰"},
	{"indonesia", "印度尼西亚"},
	{"united arab emirates", "阿联酋"},
	{"poland", "波兰"},
	{"switzerland", "瑞士"},
	{"austria", "奥地利"},
	{"czech republic", "捷克"},
	{"czechia", "捷克"},
	{"sweden", "瑞典"},
	{"finland", "芬兰"},
	{"denmark", "丹麦"},
	{"norway", "挪威"},
	{"belgium", "比利时"},
	{"portugal", "葡萄牙"},
	{"romania", "罗马尼亚"},
	{"ukraine", "乌克兰"},
	{"mexico", "墨西哥"},
	{"argentina", "阿根廷"},
	{"chile", "智利"},
	{"south africa", "南非"},
	{"israel", "以色列"},
	{"qatar", "卡塔尔"},
	{"bulgaria", "保加利亚"},
	{"hungary", "匈牙利"},
}

var dlvCityHints = []dlvHintEntry{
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

var dlvCountryCities = map[string][]string{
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
	dlvCountryCodes  map[string]string
	dlvCountryFlags  map[string]string
	dlvRegionEmojis  map[string]string
	dlvCityCountries map[string]string

	dlvSurgeSectionRe = regexp.MustCompile(`(?im)^\[Proxy\]\s*$`)
	dlvLeadingFlagRe  = regexp.MustCompile(`^([\x{1F1E6}-\x{1F1FF}]{2})\s*`)
	dlvControlCharRe  = regexp.MustCompile(`[\x00-\x1f\x7f]`)
	dlvURLRedactRe    = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)
)

func init() {
	dlvCountryCodes = make(map[string]string, len(dlvCountryList))
	dlvCountryFlags = make(map[string]string, len(dlvCountryList))
	dlvRegionEmojis = make(map[string]string, len(dlvCountryList)+1)
	for _, entry := range dlvCountryList {
		dlvCountryCodes[entry.iso] = entry.chinese
		flag := dlvCountryFlagFromISO(entry.iso)
		dlvCountryFlags[entry.chinese] = flag
		dlvRegionEmojis[entry.chinese] = flag
	}
	// Product convention: Taiwan exits use 🇨🇳 to align with provider labels.
	dlvCountryFlags["台湾"] = "🇨🇳"
	dlvRegionEmojis["台湾"] = "🇨🇳"
	dlvRegionEmojis["其他"] = "🌐"

	dlvCityCountries = make(map[string]string, 96)
	for country, cities := range dlvCountryCities {
		for _, city := range cities {
			dlvCityCountries[city] = country
		}
	}
}

func dlvCountryFlagFromISO(iso string) string {
	var b strings.Builder
	for _, r := range iso {
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(0x1F1E6 + (r - 'A'))
		}
	}
	return b.String()
}

func dlvIsASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func dlvHasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'a' && s[i] <= 'z' {
			return true
		}
	}
	return false
}

func dlvHasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x3400 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// dlvContainsLatinToken matches `(?<![a-z0-9])token(?![a-z0-9])` on already-lowercased strings.
func dlvContainsLatinToken(lowered, token string) bool {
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
		leftOK := start == 0 || !dlvIsASCIIAlnum(lowered[start-1])
		rightOK := end == len(lowered) || !dlvIsASCIIAlnum(lowered[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func dlvCityOf(name string) string {
	lowered := strings.ToLower(name)
	for _, entry := range dlvCityHints {
		for _, hint := range entry.hints {
			folded := strings.ToLower(hint)
			if dlvHasCJK(hint) {
				if strings.Contains(lowered, folded) {
					return entry.name
				}
			} else if dlvContainsLatinToken(lowered, folded) {
				return entry.name
			}
		}
	}
	return ""
}

// dlvSubscriptionRegion extracts the normalized Chinese country/region name from a proxy node name.
func dlvSubscriptionRegion(name string) string {
	lowered := strings.ToLower(name)
	runes := []rune(name)
	for i := 0; i+1 < len(runes); i++ {
		first, second := runes[i], runes[i+1]
		if first >= 0x1F1E6 && first <= 0x1F1FF && second >= 0x1F1E6 && second <= 0x1F1FF {
			iso := string([]rune{'A' + first - 0x1F1E6, 'A' + second - 0x1F1E6})
			if country, ok := dlvCountryCodes[iso]; ok && country != "" {
				return country
			}
			if iso == "CN" {
				return "台湾"
			}
		}
	}

	for _, entry := range dlvRegionHints {
		for _, hint := range entry.hints {
			folded := strings.ToLower(hint)
			if dlvHasASCIILetter(folded) {
				if dlvContainsLatinToken(lowered, folded) {
					return entry.name
				}
			} else if strings.Contains(lowered, folded) {
				return entry.name
			}
		}
	}

	if city := dlvCityOf(name); city != "" {
		if country, ok := dlvCityCountries[city]; ok && country != "" {
			return country
		}
	}

	for _, entry := range dlvCountryList {
		if strings.Contains(name, entry.chinese) {
			return entry.chinese
		}
	}
	for _, entry := range dlvEnglishCountryList {
		if dlvContainsLatinToken(lowered, entry.english) {
			return entry.chinese
		}
	}
	return ""
}

func dlvString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func dlvToInt(v any) (int, bool) {
	switch n := v.(type) {
	case nil:
		return 0, false
	case int:
		return n, true
	case int64:
		return int(n), true
	case int32:
		return int(n), true
	case uint:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := n.Float64(); err == nil {
			return int(f), true
		}
		return 0, false
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		if i, err := strconv.Atoi(s); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func dlvToInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case nil:
		return 0, false
	case int:
		return int64(n), true
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case uint:
		return int64(n), true
	case uint64:
		return int64(n), true
	case float64:
		return int64(n), true
	case float32:
		return int64(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
		if f, err := n.Float64(); err == nil {
			return int64(f), true
		}
		return 0, false
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func dlvTruthy(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		switch strings.ToLower(strings.TrimSpace(b)) {
		case "1", "true", "yes", "on":
			return true
		default:
			return false
		}
	case int:
		return b != 0
	case int64:
		return b != 0
	case float64:
		return b != 0
	default:
		return false
	}
}

func dlvSurgeBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func dlvParseSurgeProxy(name, value string) map[string]any {
	rawParts := strings.Split(value, ",")
	parts := make([]string, len(rawParts))
	for i, p := range rawParts {
		parts[i] = strings.TrimSpace(p)
	}
	if len(parts) < 3 {
		return nil
	}
	proxyType := strings.ToLower(parts[0])
	tlsImplicit := false
	switch proxyType {
	case "https":
		proxyType = "http"
		tlsImplicit = true
	case "socks5-tls":
		proxyType = "socks5"
		tlsImplicit = true
	case "tuic-v5":
		proxyType = "tuic"
	}
	if proxyType == "direct" || !dlvSubscriptionTypes[proxyType] {
		return nil
	}
	port, err := strconv.Atoi(parts[2])
	if err != nil {
		return nil
	}
	params := make(map[string]string)
	for _, part := range parts[3:] {
		if k, v, ok := strings.Cut(part, "="); ok {
			params[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	proxy := map[string]any{
		"name":   strings.TrimSpace(name),
		"type":   proxyType,
		"server": parts[1],
		"port":   port,
	}
	if tlsImplicit {
		proxy["tls"] = true
	}
	switch proxyType {
	case "ss":
		cipher := params["encrypt-method"]
		if cipher == "" {
			cipher = params["cipher"]
		}
		if cipher == "" {
			cipher = "aes-256-gcm"
		}
		proxy["cipher"] = cipher
		proxy["password"] = params["password"]
		if obfs := params["obfs"]; obfs != "" {
			proxy["obfs"] = obfs
		}
		if obfsHost := params["obfs-host"]; obfsHost != "" {
			proxy["obfs-host"] = obfsHost
		}
	case "trojan", "anytls", "hysteria", "hysteria2":
		pass := params["password"]
		if pass == "" {
			pass = params["auth"]
		}
		proxy["password"] = pass
		if proxyType == "hysteria2" {
			if sp := params["salamander-password"]; sp != "" {
				proxy["salamander-password"] = sp
			}
			if dbw := params["download-bandwidth"]; dbw != "" {
				proxy["download-bandwidth"] = dbw
			}
			if ph := params["port-hopping"]; ph != "" {
				proxy["port-hopping"] = ph
			}
		}
	case "tuic":
		if u := params["uuid"]; u != "" {
			proxy["uuid"] = u
		}
		if p := params["password"]; p != "" {
			proxy["password"] = p
		}
		if tok := params["token"]; tok != "" {
			proxy["token"] = tok
		}
	case "vmess", "vless":
		u := params["username"]
		if u == "" {
			u = params["uuid"]
		}
		proxy["uuid"] = u
		if proxyType == "vmess" {
			altRaw := params["alter-id"]
			if altRaw == "" {
				altRaw = params["alterid"]
			}
			alterID, err := strconv.Atoi(altRaw)
			if err != nil {
				alterID = 0
			}
			proxy["alterId"] = alterID
			cipher := params["encrypt-method"]
			if cipher == "" {
				cipher = params["cipher"]
			}
			if cipher == "" {
				cipher = "auto"
			}
			proxy["cipher"] = cipher
			if aead, exists := params["vmess-aead"]; exists {
				proxy["vmess-aead"] = dlvSurgeBool(aead)
			}
		}
	case "socks5", "http":
		if params["username"] != "" {
			proxy["username"] = params["username"]
		}
		if params["password"] != "" {
			proxy["password"] = params["password"]
		}
	}

	strOpts := [][2]string{
		{"sni", "sni"},
		{"server-name", "servername"},
		{"client-fingerprint", "client-fingerprint"},
		{"network", "network"},
		{"ws-path", "ws-path"},
		{"ws-headers", "ws-headers"},
		{"alpn", "alpn"},
	}
	for _, pair := range strOpts {
		if val := params[pair[0]]; val != "" {
			proxy[pair[1]] = val
		}
	}
	boolOpts := [][2]string{
		{"skip-cert-verify", "skip-cert-verify"},
		{"tfo", "tfo"},
		{"udp-relay", "udp"},
		{"tls", "tls"},
		{"ws", "ws"},
	}
	for _, pair := range boolOpts {
		if val, exists := params[pair[0]]; exists {
			proxy[pair[1]] = dlvSurgeBool(val)
		}
	}
	if reuse, exists := params["reuse"]; exists && !dlvSurgeBool(reuse) {
		proxy["disable-reuse"] = true
	}
	return proxy
}

// NormalizeAnyTLSIdleOpts enforces Egresscope's critical AnyTLS idle-session clamping
// (idle-session-check-interval 6..8 -> default 6, idle-session-timeout 6..8 -> default 8,
// min-idle-session: 0 unless disable-reuse is true).
func NormalizeAnyTLSIdleOpts(node map[string]any) {
	if node == nil {
		return
	}
	if strings.ToLower(strings.TrimSpace(dlvString(node["type"]))) != "anytls" {
		return
	}
	if dr, ok := node["disable-reuse"]; ok {
		switch v := dr.(type) {
		case bool:
			if v {
				return
			}
		case string:
			if dlvSurgeBool(v) {
				return
			}
		}
	}
	checkInterval, _ := dlvToInt(node["idle-session-check-interval"])
	if checkInterval <= 5 || checkInterval > 8 {
		checkInterval = 6
	}
	idleTimeout, _ := dlvToInt(node["idle-session-timeout"])
	if idleTimeout <= 5 || idleTimeout > 8 {
		idleTimeout = 8
	}
	node["idle-session-check-interval"] = checkInterval
	node["idle-session-timeout"] = idleTimeout
	node["min-idle-session"] = 0
}

func dlvCloneMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func dlvNormalizeYAMLValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = dlvNormalizeYAMLValue(item)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[fmt.Sprint(k)] = dlvNormalizeYAMLValue(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = dlvNormalizeYAMLValue(item)
		}
		return out
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return int(i)
		}
		if f, err := val.Float64(); err == nil {
			return f
		}
		return val.String()
	default:
		return v
	}
}

func dlvDecodeJSONWithNumbers(raw string, dst any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(dst)
}

func dlvParseNodeSliceJSON(raw string) []map[string]any {
	if strings.TrimSpace(raw) == "" {
		return []map[string]any{}
	}
	var items []map[string]any
	if err := dlvDecodeJSONWithNumbers(raw, &items); err != nil || items == nil {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		normalized, _ := dlvNormalizeYAMLValue(item).(map[string]any)
		if normalized != nil {
			out = append(out, normalized)
		}
	}
	return out
}

func dlvHasDisallowedControlChar(s string) bool {
	for _, r := range s {
		if r < 32 || r == 127 || r == '\u2028' || r == '\u2029' {
			return true
		}
	}
	return false
}

func dlvNormalizeSubscriptionNodes(rawNodes []map[string]any) ([]map[string]any, error) {
	normalized := make([]map[string]any, 0, len(rawNodes))
	names := make(map[string]bool, len(rawNodes))
	for _, raw := range rawNodes {
		if raw == nil {
			continue
		}
		node := dlvCloneMap(raw)
		name := strings.TrimSpace(dlvString(node["name"]))
		proxyType := strings.ToLower(strings.TrimSpace(dlvString(node["type"])))
		server := strings.TrimSpace(dlvString(node["server"]))
		if len([]rune(name)) > dlvMaxNodeNameLength {
			return nil, fmt.Errorf("节点名称最多允许 %d 个字符", dlvMaxNodeNameLength)
		}
		if dlvHasDisallowedControlChar(name) || dlvHasDisallowedControlChar(server) {
			return nil, errors.New("节点名称和服务器地址不能包含控制字符")
		}
		port, ok := dlvToInt(node["port"])
		if !ok || name == "" || names[name] || proxyType == "" || server == "" || port < 1 || port > 65535 {
			continue
		}
		node["name"] = name
		node["type"] = proxyType
		node["server"] = server
		node["port"] = port
		NormalizeAnyTLSIdleOpts(node)
		names[name] = true
		normalized = append(normalized, node)
	}
	if len(normalized) == 0 {
		return nil, errors.New("订阅中没有可用的 mihomo 节点")
	}
	if len(normalized) > 2000 {
		return nil, errors.New("单个订阅最多允许 2000 个节点")
	}
	return normalized, nil
}

// ParseSubscription parses Surge INI or Mihomo/Clash YAML subscription content into normalized node maps.
func ParseSubscription(content []byte) (string, []map[string]any, error) {
	trimmed := bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF})
	text := strings.TrimSpace(string(trimmed))
	if text == "" {
		return "", nil, errors.New("订阅内容为空")
	}
	if dlvSurgeSectionRe.MatchString(text) {
		section := ""
		nodes := make([]map[string]any, 0)
		for _, rawLine := range strings.Split(text, "\n") {
			line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
			if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
				section = strings.ToLower(line)
				continue
			}
			if section != "[proxy]" || line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
				continue
			}
			name, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			if parsed := dlvParseSurgeProxy(name, value); parsed != nil {
				nodes = append(nodes, parsed)
			}
		}
		normalized, err := dlvNormalizeSubscriptionNodes(nodes)
		if err != nil {
			return "", nil, err
		}
		return "surge", normalized, nil
	}

	var rawDoc any
	if err := yaml.Unmarshal([]byte(text), &rawDoc); err != nil {
		return "", nil, errors.New("订阅不是有效的 Surge 或 Mihomo 配置")
	}
	doc, ok := dlvNormalizeYAMLValue(rawDoc).(map[string]any)
	if !ok || doc == nil {
		return "", nil, errors.New("目前支持 Surge 配置和包含 proxies 的 Mihomo/Clash YAML")
	}
	proxiesRaw, ok := doc["proxies"].([]any)
	if !ok {
		return "", nil, errors.New("目前支持 Surge 配置和包含 proxies 的 Mihomo/Clash YAML")
	}
	nodes := make([]map[string]any, 0, len(proxiesRaw))
	for _, item := range proxiesRaw {
		if m, ok := item.(map[string]any); ok {
			nodes = append(nodes, m)
		}
	}
	normalized, err := dlvNormalizeSubscriptionNodes(nodes)
	if err != nil {
		return "", nil, err
	}
	return "mihomo", normalized, nil
}

func dlvSubscriptionUsage(header string) map[string]int64 {
	result := make(map[string]int64)
	for _, item := range strings.Split(header, ";") {
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		switch key {
		case "upload", "download", "total", "expire":
			if parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				result[key] = parsed
			}
		}
	}
	return result
}

func dlvMaskedSubscriptionURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" {
		return "http://未知来源/••••"
	}
	host := parsed.Hostname()
	if host == "" {
		host = "未知来源"
	}
	return fmt.Sprintf("%s://%s/••••", parsed.Scheme, host)
}

func dlvSanitizedSubscriptionError(err error, sourceURL string) string {
	msg := ""
	if err != nil {
		msg = strings.TrimSpace(err.Error())
	}
	if msg == "" {
		msg = "订阅刷新失败"
	}
	if sourceURL != "" {
		msg = strings.ReplaceAll(msg, sourceURL, dlvMaskedSubscriptionURL(sourceURL))
	}
	msg = dlvURLRedactRe.ReplaceAllStringFunc(msg, func(match string) string {
		return dlvMaskedSubscriptionURL(match)
	})
	return truncateRunes(msg, 500)
}

func dlvExtractMapSlice(raw any) []map[string]any {
	switch items := raw.(type) {
	case []map[string]any:
		return items
	case []any:
		out := make([]map[string]any, 0, len(items))
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

// OverlaySubscriptionNodes replaces base proxies and updates proxy-group memberships cleanly.
func OverlaySubscriptionNodes(config map[string]any, nodes []map[string]any) (map[string]any, error) {
	if len(nodes) == 0 {
		return nil, errors.New("订阅没有可用节点，请先刷新或调整节点过滤")
	}
	oldNodes := dlvExtractMapSlice(config["proxies"])
	oldNames := make(map[string]bool, len(oldNodes))
	for _, item := range oldNodes {
		if name := dlvString(item["name"]); name != "" {
			oldNames[name] = true
		}
	}

	normalizedAny := make([]any, 0, len(nodes))
	newNames := make([]string, 0, len(nodes))
	for _, raw := range nodes {
		if raw == nil {
			continue
		}
		cp := dlvCloneMap(raw)
		NormalizeAnyTLSIdleOpts(cp)
		normalizedAny = append(normalizedAny, cp)
		newNames = append(newNames, dlvString(cp["name"]))
	}

	groups := dlvExtractMapSlice(config["proxy-groups"])
	groupNames := make(map[string]bool, len(groups))
	for _, g := range groups {
		if name := dlvString(g["name"]); name != "" {
			groupNames[name] = true
		}
	}

	var collisions []string
	for _, name := range newNames {
		if groupNames[name] {
			collisions = append(collisions, name)
		}
	}
	if len(collisions) > 0 {
		sort.Strings(collisions)
		return nil, fmt.Errorf("订阅节点名称与策略组冲突：%s", collisions[0])
	}

	config["proxies"] = normalizedAny
	for _, group := range groups {
		rawMembers, exists := group["proxies"]
		if !exists || rawMembers == nil {
			continue
		}
		var members []string
		switch typed := rawMembers.(type) {
		case []string:
			members = typed
		case []any:
			members = make([]string, 0, len(typed))
			for _, m := range typed {
				members = append(members, dlvString(m))
			}
		default:
			continue
		}

		replaced := make([]string, 0)
		preserved := make([]string, 0)
		for _, m := range members {
			if oldNames[m] {
				replaced = append(replaced, m)
			} else {
				preserved = append(preserved, m)
			}
		}
		if len(replaced) == 0 {
			continue
		}

		region := dlvSubscriptionRegion(dlvString(group["name"]))
		if region == "" {
			memberRegions := make(map[string]bool)
			for _, item := range replaced {
				if r := dlvSubscriptionRegion(item); r != "" {
					memberRegions[r] = true
				}
			}
			if len(memberRegions) == 1 {
				for r := range memberRegions {
					region = r
				}
			}
		}

		candidates := make([]string, 0)
		for _, name := range newNames {
			if region == "" || dlvSubscriptionRegion(name) == region {
				candidates = append(candidates, name)
			}
		}
		if len(candidates) == 0 {
			if len(preserved) > 0 {
				next := make([]any, len(preserved))
				for i, p := range preserved {
					next[i] = p
				}
				group["proxies"] = next
			} else {
				group["proxies"] = []any{"REJECT"}
			}
			continue
		}
		seen := make(map[string]bool, len(preserved)+len(candidates))
		combined := make([]any, 0, len(preserved)+len(candidates))
		for _, item := range preserved {
			if !seen[item] {
				seen[item] = true
				combined = append(combined, item)
			}
		}
		for _, item := range candidates {
			if !seen[item] {
				seen[item] = true
				combined = append(combined, item)
			}
		}
		group["proxies"] = combined
	}
	return config, nil
}

type dlvRegionGroup struct {
	region  string
	members []string
}

func dlvDeliveryRegionPolicy(region string) string {
	emoji := dlvRegionEmojis[region]
	if emoji == "" {
		emoji = "🌐"
	}
	return emoji + " " + region
}

func dlvDeliveryRegions(nodes []map[string]any) []dlvRegionGroup {
	grouped := make(map[string][]string)
	other := make([]string, 0)
	for _, node := range nodes {
		name := dlvString(node["name"])
		region := dlvSubscriptionRegion(name)
		if region != "" {
			grouped[region] = append(grouped[region], name)
		} else {
			other = append(other, name)
		}
	}

	result := make([]dlvRegionGroup, 0, len(grouped)+1)
	for _, entry := range dlvCountryList {
		if members := grouped[entry.chinese]; len(members) > 0 {
			result = append(result, dlvRegionGroup{region: entry.chinese, members: members})
			delete(grouped, entry.chinese)
		}
	}
	if len(grouped) > 0 {
		remaining := make([]string, 0, len(grouped))
		for region := range grouped {
			remaining = append(remaining, region)
		}
		sort.Strings(remaining)
		for _, region := range remaining {
			if members := grouped[region]; len(members) > 0 {
				result = append(result, dlvRegionGroup{region: region, members: members})
			}
		}
	}
	if len(other) > 0 {
		result = append(result, dlvRegionGroup{region: "其他", members: other})
	}
	return result
}

func dlvDeliveryPolicy(policy string, regions []dlvRegionGroup, validPolicies map[string]bool, isSurge bool) string {
	p := strings.TrimSpace(policy)
	if p == "" {
		return dlvMainPolicy
	}
	switch strings.ToUpper(p) {
	case "DIRECT":
		return "DIRECT"
	case "REJECT":
		return "REJECT"
	case "REJECT-DROP", "REJECT-TINYGIF":
		if isSurge {
			return strings.ToUpper(p)
		}
		return "REJECT"
	}
	if validPolicies != nil {
		if validPolicies[p] {
			return p
		}
		return dlvMainPolicy
	}
	available := make(map[string]bool, len(regions))
	for _, r := range regions {
		available[dlvDeliveryRegionPolicy(r.region)] = true
	}
	regional := make(map[string]bool, len(dlvRegionEmojis))
	for region := range dlvRegionEmojis {
		regional[dlvDeliveryRegionPolicy(region)] = true
	}
	if !regional[p] || available[p] {
		return p
	}
	return dlvMainPolicy
}

func dlvRuleProviderExt(fmtName string) string {
	switch strings.ToLower(strings.TrimSpace(fmtName)) {
	case "mrs":
		return ".mrs"
	case "yaml":
		return ".yaml"
	default:
		return ".txt"
	}
}

func dlvDefaultDeliveryRuleSets(settings Settings) ([]map[string]any, error) {
	raw := settings.ReadDefaultRuleSetsBytes()
	if len(raw) == 0 {
		return nil, errors.New("无法读取交付规则集目录")
	}
	var payload struct {
		RuleSets []map[string]any `json:"ruleSets"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("无法读取交付规则集目录")
	}
	result := make([]map[string]any, 0, len(payload.RuleSets))
	for _, item := range payload.RuleSets {
		if item == nil {
			continue
		}
		if enabled, exists := item["enabled"]; exists && !dlvTruthy(enabled) {
			continue
		}
		u := strings.TrimSpace(dlvString(item["url"]))
		policy := strings.TrimSpace(dlvString(item["policy"]))
		if (!strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://")) || policy == "" {
			continue
		}
		result = append(result, item)
	}
	return result, nil
}

type dlvClashProxyGroup struct {
	Name           string   `yaml:"name"`
	Type           string   `yaml:"type"`
	Proxies        []string `yaml:"proxies"`
	URL            string   `yaml:"url,omitempty"`
	ExpectedStatus int      `yaml:"expected-status,omitempty"`
	Interval       int      `yaml:"interval,omitempty"`
	Timeout        int      `yaml:"timeout,omitempty"`
	Tolerance      int      `yaml:"tolerance,omitempty"`
	Strategy       string   `yaml:"strategy,omitempty"`
	Lazy           *bool    `yaml:"lazy,omitempty"`
}

type dlvClashRuleProvider struct {
	Type     string `yaml:"type"`
	URL      string `yaml:"url"`
	Path     string `yaml:"path"`
	Interval int    `yaml:"interval"`
	Behavior string `yaml:"behavior"`
	Format   string `yaml:"format"`
	Proxy    string `yaml:"proxy"`
}

type dlvClashProfile struct {
	StoreSelected bool `yaml:"store-selected"`
}

type dlvClashDNS struct {
	Enable       bool     `yaml:"enable"`
	IPv6         bool     `yaml:"ipv6"`
	EnhancedMode string   `yaml:"enhanced-mode"`
	FakeIPRange  string   `yaml:"fake-ip-range"`
	Nameserver   []string `yaml:"nameserver"`
}

type dlvClashDocument struct {
	MixedPort     int                             `yaml:"mixed-port"`
	AllowLan      bool                            `yaml:"allow-lan"`
	Mode          string                          `yaml:"mode"`
	LogLevel      string                          `yaml:"log-level"`
	IPv6          bool                            `yaml:"ipv6"`
	UnifiedDelay  bool                            `yaml:"unified-delay"`
	TCPConcurrent bool                            `yaml:"tcp-concurrent"`
	Profile       dlvClashProfile                 `yaml:"profile"`
	DNS           dlvClashDNS                     `yaml:"dns"`
	Proxies       []map[string]any                `yaml:"proxies"`
	ProxyGroups   []dlvClashProxyGroup            `yaml:"proxy-groups"`
	RuleProviders map[string]dlvClashRuleProvider `yaml:"rule-providers"`
	Rules         []string                        `yaml:"rules"`
}

// RenderClashDelivery renders a full Mihomo/Clash YAML subscription with Smart/Best/Balanced regional overlays.
func RenderClashDelivery(name string, nodes []map[string]any, ruleSets []map[string]any) (string, error) {
	_ = name
	regions := dlvDeliveryRegions(nodes)
	regionalGroups := make([]string, 0, len(regions))
	for _, r := range regions {
		regionalGroups = append(regionalGroups, dlvDeliveryRegionPolicy(r.region))
	}

	policyChoices := make([]string, 0, 3+len(regionalGroups))
	policyChoices = append(policyChoices, dlvMainPolicy, dlvDirectPolicy, dlvManualPolicy)
	policyChoices = append(policyChoices, regionalGroups...)

	directFirstChoices := make([]string, 0, 3+len(regionalGroups))
	directFirstChoices = append(directFirstChoices, dlvDirectPolicy, dlvMainPolicy, dlvManualPolicy)
	directFirstChoices = append(directFirstChoices, regionalGroups...)

	mainProxies := make([]string, 0, len(regionalGroups)+2)
	mainProxies = append(mainProxies, regionalGroups...)
	mainProxies = append(mainProxies, dlvManualPolicy, "DIRECT")

	manualProxies := make([]string, 0, len(nodes)+1)
	for _, node := range nodes {
		manualProxies = append(manualProxies, dlvString(node["name"]))
	}
	manualProxies = append(manualProxies, "DIRECT")

	proxyGroups := make([]dlvClashProxyGroup, 0, 6+len(dlvServicePolicies)+4*len(regions))
	proxyGroups = append(proxyGroups,
		dlvClashProxyGroup{Name: dlvMainPolicy, Type: "select", Proxies: mainProxies},
		dlvClashProxyGroup{Name: dlvManualPolicy, Type: "select", Proxies: manualProxies},
	)
	for _, policy := range dlvServicePolicies {
		var choicesCopy []string
		if dlvDirectFirstServicePolicies[policy] {
			choicesCopy = append([]string(nil), directFirstChoices...)
		} else {
			choicesCopy = append([]string(nil), policyChoices...)
		}
		proxyGroups = append(proxyGroups, dlvClashProxyGroup{Name: policy, Type: "select", Proxies: choicesCopy})
	}
	proxyGroups = append(proxyGroups,
		dlvClashProxyGroup{Name: dlvDirectPolicy, Type: "select", Proxies: []string{"DIRECT", dlvMainPolicy}},
		dlvClashProxyGroup{Name: dlvRejectPolicy, Type: "select", Proxies: []string{"REJECT", dlvDirectPolicy}},
		dlvClashProxyGroup{Name: dlvCleanPolicy, Type: "select", Proxies: []string{"REJECT", dlvDirectPolicy}},
		dlvClashProxyGroup{Name: dlvFinalPolicy, Type: "select", Proxies: append([]string(nil), policyChoices...)},
	)

	lazyTrue := true
	for _, r := range regions {
		policy := dlvDeliveryRegionPolicy(r.region)
		smartGroup := policy + "智能"
		bestGroup := policy + "最佳"
		balancedGroup := policy + "均衡"
		proxyGroups = append(proxyGroups,
			dlvClashProxyGroup{
				Name:    policy,
				Type:    "select",
				Proxies: []string{smartGroup, bestGroup, balancedGroup, dlvManualPolicy},
			},
			dlvClashProxyGroup{
				Name:           smartGroup,
				Type:           "url-test",
				Proxies:        append([]string(nil), r.members...),
				URL:            dlvTestURL,
				ExpectedStatus: 204,
				Interval:       300,
				Timeout:        5000,
				Tolerance:      80,
				Lazy:           &lazyTrue,
			},
			dlvClashProxyGroup{
				Name:           bestGroup,
				Type:           "url-test",
				Proxies:        append([]string(nil), r.members...),
				URL:            dlvTestURL,
				ExpectedStatus: 204,
				Interval:       300,
				Timeout:        5000,
				Tolerance:      80,
				Lazy:           &lazyTrue,
			},
			dlvClashProxyGroup{
				Name:           balancedGroup,
				Type:           "load-balance",
				Proxies:        append([]string(nil), r.members...),
				URL:            dlvTestURL,
				ExpectedStatus: 204,
				Interval:       300,
				Timeout:        5000,
				Strategy:       "consistent-hashing",
				Lazy:           &lazyTrue,
			},
		)
	}

	validPolicies := make(map[string]bool, len(proxyGroups)+len(nodes))
	for _, g := range proxyGroups {
		validPolicies[g.Name] = true
	}
	for _, node := range nodes {
		if n := dlvString(node["name"]); n != "" {
			validPolicies[n] = true
		}
	}

	ruleProviders := make(map[string]dlvClashRuleProvider, len(ruleSets))
	rules := make([]string, 0, len(ruleSets)+2)
	for _, item := range ruleSets {
		idKey := dlvString(item["id"])
		if idKey == "" {
			idKey = dlvString(item["url"])
		}
		sum := sha1.Sum([]byte(idKey))
		providerID := "egresscope-" + hex.EncodeToString(sum[:])[:12]

		fmtName := dlvString(item["format"])
		if fmtName == "" {
			fmtName = "text"
		}
		behavior := dlvString(item["behavior"])
		if behavior == "" {
			behavior = "classical"
		}
		interval, ok := dlvToInt(item["interval"])
		if !ok || interval <= 0 {
			interval = 86400
		}
		if interval < 300 {
			interval = 300
		}
		ruleProviders[providerID] = dlvClashRuleProvider{
			Type:     "http",
			URL:      dlvString(item["url"]),
			Path:     fmt.Sprintf("./ruleset/%s%s", providerID, dlvRuleProviderExt(fmtName)),
			Interval: interval,
			Behavior: behavior,
			Format:   fmtName,
			Proxy:    dlvMainPolicy,
		}
		targetPolicy := dlvDeliveryPolicy(dlvString(item["policy"]), regions, validPolicies, false)
		if dlvTruthy(item["noResolve"]) {
			rules = append(rules, fmt.Sprintf("RULE-SET,%s,%s,no-resolve", providerID, targetPolicy))
		} else {
			rules = append(rules, fmt.Sprintf("RULE-SET,%s,%s", providerID, targetPolicy))
		}
	}
	rules = append(rules, fmt.Sprintf("GEOIP,CN,%s", dlvDirectPolicy), fmt.Sprintf("MATCH,%s", dlvFinalPolicy))

	normalizedNodes := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		cp := dlvCloneMap(node)
		NormalizeAnyTLSIdleOpts(cp)
		normalizedNodes = append(normalizedNodes, cp)
	}

	doc := dlvClashDocument{
		MixedPort:     7890,
		AllowLan:      false,
		Mode:          "rule",
		LogLevel:      "info",
		IPv6:          false,
		UnifiedDelay:  true,
		TCPConcurrent: true,
		Profile:       dlvClashProfile{StoreSelected: true},
		DNS: dlvClashDNS{
			Enable:       true,
			IPv6:         false,
			EnhancedMode: "fake-ip",
			FakeIPRange:  "198.18.0.1/16",
			Nameserver:   []string{"119.29.29.29", "223.5.5.5", "https://dns.alidns.com/dns-query"},
		},
		Proxies:       normalizedNodes,
		ProxyGroups:   proxyGroups,
		RuleProviders: ruleProviders,
		Rules:         rules,
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func dlvSurgeScalar(v any) string {
	var b strings.Builder
	for _, r := range dlvString(v) {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case ',':
			b.WriteString(`\,`)
		case '\r':
			b.WriteString(`\r`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\u2028', '\u2029':
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			if r < 32 || r == 127 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func dlvParseLeadingPositiveInt(v any) int {
	if n, ok := dlvToInt(v); ok && n > 0 {
		return n
	}
	s := strings.TrimSpace(dlvString(v))
	if s == "" {
		return 0
	}
	var digits strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		} else if digits.Len() > 0 {
			break
		}
	}
	if digits.Len() == 0 {
		return 0
	}
	n, _ := strconv.Atoi(digits.String())
	return n
}

func dlvSurgeWSOptions(node map[string]any) []string {
	isWS := strings.EqualFold(strings.TrimSpace(dlvString(node["network"])), "ws") || dlvTruthy(node["ws"])
	if !isWS {
		return nil
	}
	opts := []string{"ws=true"}
	wsPath := strings.TrimSpace(dlvString(node["ws-path"]))
	wsHeaders := strings.TrimSpace(dlvString(node["ws-headers"]))
	if wsMap, ok := node["ws-opts"].(map[string]any); ok && wsMap != nil {
		if p := strings.TrimSpace(dlvString(wsMap["path"])); p != "" {
			wsPath = p
		}
		if hdrs, ok := wsMap["headers"].(map[string]any); ok && len(hdrs) > 0 {
			keys := make([]string, 0, len(hdrs))
			for k := range hdrs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			pairs := make([]string, 0, len(keys))
			for _, k := range keys {
				if val := strings.TrimSpace(dlvString(hdrs[k])); val != "" {
					pairs = append(pairs, fmt.Sprintf("%s:%s", strings.TrimSpace(k), val))
				}
			}
			if len(pairs) > 0 {
				wsHeaders = strings.Join(pairs, "|")
			}
		}
	}
	if wsPath != "" {
		opts = append(opts, "ws-path="+dlvSurgeScalar(wsPath))
	}
	if wsHeaders != "" {
		opts = append(opts, "ws-headers="+dlvSurgeScalar(wsHeaders))
	}
	return opts
}

func dlvSurgeNodeLine(node map[string]any) string {
	name := dlvSurgeScalar(node["name"])
	proxyType := strings.ToLower(strings.TrimSpace(dlvString(node["type"])))
	server := dlvSurgeScalar(node["server"])
	port, ok := dlvToInt(node["port"])
	if !ok {
		return ""
	}

	surgeType := proxyType
	useTLS := dlvTruthy(node["tls"])
	switch proxyType {
	case "http":
		if useTLS {
			surgeType = "https"
		}
	case "socks5":
		if useTLS {
			surgeType = "socks5-tls"
		}
	case "tuic":
		if strings.TrimSpace(dlvString(node["token"])) == "" && strings.TrimSpace(dlvString(node["uuid"])) != "" {
			surgeType = "tuic-v5"
		}
	}

	parts := []string{surgeType, server, strconv.Itoa(port)}
	supportsTLS := false

	switch proxyType {
	case "ss":
		cipher := dlvString(node["cipher"])
		if cipher == "" {
			cipher = "aes-256-gcm"
		}
		parts = append(parts,
			"encrypt-method="+dlvSurgeScalar(cipher),
			"password="+dlvSurgeScalar(node["password"]),
		)
		obfsMode := strings.ToLower(strings.TrimSpace(dlvString(node["obfs"])))
		obfsHost := strings.TrimSpace(dlvString(node["obfs-host"]))
		plugin := strings.ToLower(strings.TrimSpace(dlvString(node["plugin"])))
		if pluginOpts, ok := node["plugin-opts"].(map[string]any); ok && pluginOpts != nil {
			if plugin == "obfs" || plugin == "obfs-local" {
				if m := strings.ToLower(strings.TrimSpace(dlvString(pluginOpts["mode"]))); m != "" {
					obfsMode = m
				}
				if h := strings.TrimSpace(dlvString(pluginOpts["host"])); h != "" {
					obfsHost = h
				}
			} else if plugin == "v2ray-plugin" && strings.EqualFold(dlvString(pluginOpts["mode"]), "websocket") {
				if dlvTruthy(pluginOpts["tls"]) {
					obfsMode = "wss"
				} else {
					obfsMode = "ws"
				}
				if h := strings.TrimSpace(dlvString(pluginOpts["host"])); h != "" {
					obfsHost = h
				}
			}
		}
		if obfsMode == "http" || obfsMode == "tls" || obfsMode == "ws" || obfsMode == "wss" {
			parts = append(parts, "obfs="+dlvSurgeScalar(obfsMode))
			if obfsHost != "" {
				parts = append(parts, "obfs-host="+dlvSurgeScalar(obfsHost))
			}
		}
	case "trojan":
		supportsTLS = true
		parts = append(parts, "password="+dlvSurgeScalar(node["password"]))
		parts = append(parts, dlvSurgeWSOptions(node)...)
	case "anytls":
		supportsTLS = true
		parts = append(parts, "password="+dlvSurgeScalar(node["password"]))
	case "hysteria2":
		supportsTLS = true
		parts = append(parts, "password="+dlvSurgeScalar(node["password"]))
		if bw := dlvParseLeadingPositiveInt(node["download-bandwidth"]); bw > 0 {
			parts = append(parts, "download-bandwidth="+strconv.Itoa(bw))
		} else if bw := dlvParseLeadingPositiveInt(node["down"]); bw > 0 {
			parts = append(parts, "download-bandwidth="+strconv.Itoa(bw))
		}
		if ph := strings.TrimSpace(dlvString(node["port-hopping"])); ph != "" {
			parts = append(parts, "port-hopping="+dlvSurgeScalar(ph))
		} else if ph := strings.TrimSpace(dlvString(node["ports"])); ph != "" {
			parts = append(parts, "port-hopping="+dlvSurgeScalar(ph))
		}
		sp := strings.TrimSpace(dlvString(node["salamander-password"]))
		if sp == "" && strings.EqualFold(strings.TrimSpace(dlvString(node["obfs"])), "salamander") {
			sp = strings.TrimSpace(dlvString(node["obfs-password"]))
		}
		if sp != "" {
			parts = append(parts, "salamander-password="+dlvSurgeScalar(sp))
		}
	case "vmess":
		parts = append(parts, "username="+dlvSurgeScalar(node["uuid"]))
		cipher := strings.ToLower(strings.TrimSpace(dlvString(node["cipher"])))
		if cipher == "chacha20-poly1305" {
			cipher = "chacha20-ietf-poly1305"
		}
		// Surge vmess encrypt-method only accepts aes-128-gcm or chacha20-ietf-poly1305;
		// omit encrypt-method for "auto", "none", "zero", or empty so Surge negotiates cleanly.
		if cipher == "aes-128-gcm" || cipher == "chacha20-ietf-poly1305" {
			parts = append(parts, "encrypt-method="+dlvSurgeScalar(cipher))
		}
		if aeadVal, exists := node["vmess-aead"]; exists && aeadVal != nil {
			if dlvTruthy(aeadVal) {
				parts = append(parts, "vmess-aead=true")
			} else {
				parts = append(parts, "vmess-aead=false")
			}
		} else if altID, hasAlt := dlvToInt(node["alterId"]); !hasAlt || altID == 0 {
			parts = append(parts, "vmess-aead=true")
		}
		if useTLS {
			supportsTLS = true
			parts = append(parts, "tls=true")
		}
		parts = append(parts, dlvSurgeWSOptions(node)...)
	case "http", "socks5":
		if useTLS {
			supportsTLS = true
		}
		if u := dlvString(node["username"]); u != "" {
			parts = append(parts, "username="+dlvSurgeScalar(u))
		}
		if p := dlvString(node["password"]); p != "" {
			parts = append(parts, "password="+dlvSurgeScalar(p))
		}
	case "tuic":
		supportsTLS = true
		if surgeType == "tuic-v5" {
			parts = append(parts,
				"uuid="+dlvSurgeScalar(node["uuid"]),
				"password="+dlvSurgeScalar(node["password"]),
			)
		} else {
			tok := dlvString(node["token"])
			if tok == "" {
				tok = dlvString(node["password"])
			}
			parts = append(parts, "token="+dlvSurgeScalar(tok))
		}
	default:
		return ""
	}

	if supportsTLS {
		sni := dlvString(node["sni"])
		if sni == "" {
			sni = dlvString(node["servername"])
		}
		if sni != "" {
			parts = append(parts, "sni="+dlvSurgeScalar(sni))
		}
		if scv, exists := node["skip-cert-verify"]; exists && scv != nil {
			if dlvTruthy(scv) {
				parts = append(parts, "skip-cert-verify=true")
			} else {
				parts = append(parts, "skip-cert-verify=false")
			}
		}
	}
	if dlvTruthy(node["udp"]) && (proxyType == "ss" || proxyType == "socks5") {
		parts = append(parts, "udp-relay=true")
	}
	if dlvTruthy(node["tfo"]) {
		parts = append(parts, "tfo=true")
	}
	if proxyType == "anytls" {
		if dlvTruthy(node["disable-reuse"]) {
			parts = append(parts, "reuse=false")
		} else {
			parts = append(parts, "reuse=true")
		}
	}
	return fmt.Sprintf("%s = %s", name, strings.Join(parts, ", "))
}

func dlvSurgeRuleSetLine(item map[string]any, targetPolicy, managedURL string) string {
	id := strings.TrimSpace(dlvString(item["id"]))
	rawURL := strings.TrimSpace(dlvString(item["url"]))
	if rawURL == "" {
		return ""
	}
	behavior := strings.ToLower(strings.TrimSpace(dlvString(item["behavior"])))
	if behavior == "" {
		behavior = "classical"
	}
	fmtName := strings.ToLower(strings.TrimSpace(dlvString(item["format"])))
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

	ruleKind := "RULE-SET"
	if behavior == "domain" {
		ruleKind = "DOMAIN-SET"
	}

	origin, isPublic := IsPublicDeliveryOrigin(managedURL)
	var surgeURL string
	switch {
	case isPublic && id != "":
		surgeURL = origin + "/sub/ruleset/" + url.PathEscape(id) + ".list"
	case id != "" && IsCanonicalBuiltInRuleSetID(id) && (fmtName == "mrs" || strings.HasSuffix(strings.ToLower(rawURL), ".mrs")):
		surgeURL = CanonicalSurgeRuleSetURL(id)
	case fmtName != "mrs" && behavior != "domain":
		surgeURL = rawURL
	case origin != "" && id != "":
		surgeURL = origin + "/sub/ruleset/" + url.PathEscape(id) + ".list"
	case id != "" && IsCanonicalBuiltInRuleSetID(id):
		surgeURL = CanonicalSurgeRuleSetURL(id)
	default:
		// Never emit raw binary .mrs URLs into Surge configs.
		if fmtName == "mrs" || strings.HasSuffix(strings.ToLower(rawURL), ".mrs") {
			return ""
		}
		surgeURL = rawURL
	}

	if ruleKind == "DOMAIN-SET" {
		return fmt.Sprintf("DOMAIN-SET,%s,%s,update-interval=%d", surgeURL, targetPolicy, interval)
	}
	if dlvTruthy(item["noResolve"]) {
		return fmt.Sprintf("RULE-SET,%s,%s,no-resolve,update-interval=%d", surgeURL, targetPolicy, interval)
	}
	return fmt.Sprintf("RULE-SET,%s,%s,update-interval=%d", surgeURL, targetPolicy, interval)
}

// RenderSurgeDelivery renders a full Surge managed configuration file.
func RenderSurgeDelivery(name string, nodes []map[string]any, ruleSets []map[string]any, managedURL string) (string, error) {
	_ = name
	supportedNodes := make([]map[string]any, 0, len(nodes))
	proxyLines := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if line := dlvSurgeNodeLine(node); line != "" {
			supportedNodes = append(supportedNodes, node)
			proxyLines = append(proxyLines, line)
		}
	}
	if len(proxyLines) == 0 {
		return "", errors.New("该订阅没有 Surge 支持的节点协议")
	}

	regions := dlvDeliveryRegions(supportedNodes)
	regionalGroups := make([]string, 0, len(regions))
	for _, r := range regions {
		regionalGroups = append(regionalGroups, dlvDeliveryRegionPolicy(r.region))
	}
	policyChoices := make([]string, 0, 3+len(regionalGroups))
	policyChoices = append(policyChoices, dlvMainPolicy, dlvDirectPolicy, dlvManualPolicy)
	policyChoices = append(policyChoices, regionalGroups...)

	directFirstChoices := make([]string, 0, 3+len(regionalGroups))
	directFirstChoices = append(directFirstChoices, dlvDirectPolicy, dlvMainPolicy, dlvManualPolicy)
	directFirstChoices = append(directFirstChoices, regionalGroups...)

	nodeNames := make([]string, 0, len(supportedNodes))
	for _, node := range supportedNodes {
		nodeNames = append(nodeNames, dlvSurgeScalar(node["name"]))
	}

	mainList := append(append([]string(nil), regionalGroups...), dlvManualPolicy, "DIRECT")
	manualList := append(append([]string(nil), nodeNames...), "DIRECT")

	validPolicies := make(map[string]bool, 6+len(dlvServicePolicies)+3*len(regions)+len(supportedNodes))
	for _, node := range supportedNodes {
		if n := dlvString(node["name"]); n != "" {
			validPolicies[n] = true
		}
	}
	for _, base := range []string{dlvMainPolicy, dlvManualPolicy, dlvDirectPolicy, dlvRejectPolicy, dlvCleanPolicy, dlvFinalPolicy} {
		validPolicies[base] = true
	}

	groupLines := make([]string, 0, 6+len(dlvServicePolicies)+3*len(regions))
	groupLines = append(groupLines,
		fmt.Sprintf("%s = select, %s", dlvMainPolicy, strings.Join(mainList, ", ")),
		fmt.Sprintf("%s = select, %s", dlvManualPolicy, strings.Join(manualList, ", ")),
	)
	policyChoicesJoined := strings.Join(policyChoices, ", ")
	directFirstChoicesJoined := strings.Join(directFirstChoices, ", ")
	for _, policy := range dlvServicePolicies {
		validPolicies[policy] = true
		choices := policyChoicesJoined
		if dlvDirectFirstServicePolicies[policy] {
			choices = directFirstChoicesJoined
		}
		groupLines = append(groupLines, fmt.Sprintf("%s = select, %s", policy, choices))
	}
	groupLines = append(groupLines,
		fmt.Sprintf("%s = select, DIRECT, %s", dlvDirectPolicy, dlvMainPolicy),
		fmt.Sprintf("%s = select, REJECT, %s", dlvRejectPolicy, dlvDirectPolicy),
		fmt.Sprintf("%s = select, REJECT, %s", dlvCleanPolicy, dlvDirectPolicy),
		fmt.Sprintf("%s = select, %s", dlvFinalPolicy, policyChoicesJoined),
	)

	for _, r := range regions {
		policy := dlvDeliveryRegionPolicy(r.region)
		best := policy + "最佳"
		sticky := policy + "智能"
		validPolicies[policy] = true
		validPolicies[best] = true
		validPolicies[sticky] = true
		escapedMembers := make([]string, len(r.members))
		for i, m := range r.members {
			escapedMembers[i] = dlvSurgeScalar(m)
		}
		joinedMembers := strings.Join(escapedMembers, ", ")
		groupLines = append(groupLines,
			fmt.Sprintf("%s = select, %s, %s, %s", policy, best, sticky, dlvManualPolicy),
			fmt.Sprintf("%s = url-test, %s, url=%s, interval=300, tolerance=80, timeout=5", best, joinedMembers, dlvSurgeTestURL),
			fmt.Sprintf("%s = load-balance, %s, url=%s, interval=300, timeout=5, persistent=true", sticky, joinedMembers, dlvSurgeTestURL),
		)
	}

	ruleLines := make([]string, 0, len(dlvSurgeBuiltinFastRules)+len(ruleSets))
	ruleLines = append(ruleLines, dlvSurgeBuiltinFastRules...)
	for _, item := range ruleSets {
		targetPolicy := dlvDeliveryPolicy(dlvString(item["policy"]), regions, validPolicies, true)
		if line := dlvSurgeRuleSetLine(item, targetPolicy, managedURL); line != "" {
			ruleLines = append(ruleLines, line)
		}
	}

	lines := make([]string, 0, 20+len(proxyLines)+len(groupLines)+len(ruleLines))
	if strings.TrimSpace(managedURL) != "" {
		lines = append(lines, fmt.Sprintf("#!MANAGED-CONFIG %s interval=86400 strict=false", managedURL), "")
	}
	lines = append(lines,
		"[General]",
		"loglevel = notify",
		"dns-server = system, 119.29.29.29, 223.5.5.5",
		"test-timeout = 5",
		"skip-proxy = 127.0.0.1, localhost, *.local, 192.168.0.0/16, 10.0.0.0/8, 172.16.0.0/12, 100.64.0.0/10",
		"tun-excluded-routes = 192.168.0.0/16, 10.0.0.0/8, 172.16.0.0/12, 100.64.0.0/10",
		"ipv6 = false",
		"",
		"[Proxy]",
	)
	lines = append(lines, proxyLines...)
	lines = append(lines, "", "[Proxy Group]")
	lines = append(lines, groupLines...)
	lines = append(lines, "", "[Rule]")
	lines = append(lines, ruleLines...)
	lines = append(lines,
		fmt.Sprintf("GEOIP,CN,%s", dlvDirectPolicy),
		fmt.Sprintf("FINAL,%s,dns-failed", dlvFinalPolicy),
		"",
	)
	return strings.Join(lines, "\n"), nil
}

func dlvSanitizeComboNodeName(value string) string {
	cleaned := strings.TrimSpace(dlvControlCharRe.ReplaceAllString(value, " "))
	runes := []rune(cleaned)
	if len(runes) > dlvMaxNodeNameLength {
		cleaned = strings.TrimRightFunc(string(runes[:dlvMaxNodeNameLength]), unicode.IsSpace)
	}
	if cleaned == "" {
		return "Node"
	}
	return cleaned
}

func dlvFormatPrefixedNodeName(provider, original string) string {
	stripped := strings.TrimLeftFunc(original, unicode.IsSpace)
	if loc := dlvLeadingFlagRe.FindStringSubmatchIndex(stripped); loc != nil {
		flag := stripped[loc[2]:loc[3]]
		rest := strings.TrimSpace(stripped[loc[1]:])
		if rest != "" {
			return dlvSanitizeComboNodeName(fmt.Sprintf("%s [%s] %s", flag, provider, rest))
		}
		return dlvSanitizeComboNodeName(fmt.Sprintf("%s [%s]", flag, provider))
	}
	return dlvSanitizeComboNodeName(fmt.Sprintf("[%s] %s", provider, stripped))
}

type dlvNodeSource struct {
	subID        string
	providerName string
	nodes        []map[string]any
}

func dlvStripInternalKeys(item map[string]any) map[string]any {
	clean := make(map[string]any, len(item))
	for k, v := range item {
		if strings.HasPrefix(k, "_") {
			continue
		}
		clean[k] = v
	}
	return clean
}

func dlvShortID(sid string, n int) string {
	r := []rune(sid)
	if len(r) <= n {
		return sid
	}
	return string(r[:n])
}

func dlvMergeSubscriptionNodeSources(
	sources []dlvNodeSource,
	prefixMode string,
	singlePassthrough bool,
	reservedNames map[string]bool,
) ([]map[string]any, map[string][]string) {
	if len(sources) == 0 {
		return []map[string]any{}, map[string][]string{}
	}
	if singlePassthrough && len(sources) == 1 {
		src := sources[0]
		resolved := make([]map[string]any, 0, len(src.nodes))
		names := make([]string, 0, len(src.nodes))
		for _, item := range src.nodes {
			if item == nil {
				continue
			}
			name := strings.TrimSpace(dlvString(item["name"]))
			if name == "" {
				continue
			}
			clean := dlvStripInternalKeys(item)
			NormalizeAnyTLSIdleOpts(clean)
			resolved = append(resolved, clean)
			names = append(names, name)
		}
		return resolved, map[string][]string{src.subID: names}
	}

	rawProviderNames := make(map[string]string, len(sources))
	subOrder := make([]string, 0, len(sources))
	for _, src := range sources {
		if _, exists := rawProviderNames[src.subID]; !exists {
			subOrder = append(subOrder, src.subID)
			pName := strings.TrimSpace(src.providerName)
			if pName == "" {
				pName = dlvShortID(src.subID, 6)
			}
			rawProviderNames[src.subID] = pName
		}
	}
	nameCounts := make(map[string]int, len(rawProviderNames))
	for _, name := range rawProviderNames {
		nameCounts[name]++
	}
	providerLabels := make(map[string]string, len(subOrder))
	for _, sid := range subOrder {
		rawName := rawProviderNames[sid]
		if nameCounts[rawName] == 1 {
			providerLabels[sid] = rawName
		} else {
			providerLabels[sid] = fmt.Sprintf("%s·%s", rawName, dlvShortID(sid, 6))
		}
	}

	reserved := make(map[string]bool, len(reservedNames)+len(dlvServicePolicies)+6)
	for k, v := range reservedNames {
		if v {
			reserved[k] = true
		}
	}
	for _, p := range []string{
		dlvMainPolicy, dlvManualPolicy, dlvDirectPolicy,
		dlvRejectPolicy, dlvCleanPolicy, dlvFinalPolicy,
	} {
		reserved[p] = true
	}
	for _, p := range dlvServicePolicies {
		reserved[p] = true
	}

	rawNameTotals := make(map[string]int)
	for _, src := range sources {
		for _, item := range src.nodes {
			if item == nil {
				continue
			}
			if n := strings.TrimSpace(dlvString(item["name"])); n != "" {
				rawNameTotals[n]++
			}
		}
	}

	usedNames := make(map[string]bool, len(reserved)+64)
	for k := range reserved {
		usedNames[k] = true
	}
	resolved := make([]map[string]any, 0)
	bySub := make(map[string][]string, len(sources))

	for _, src := range sources {
		provider := providerLabels[src.subID]
		for _, item := range src.nodes {
			if item == nil {
				continue
			}
			origRaw := strings.TrimSpace(dlvString(item["name"]))
			if origRaw == "" {
				continue
			}
			origName := dlvSanitizeComboNodeName(origRaw)
			var candidate string
			if prefixMode == "provider" {
				candidate = dlvFormatPrefixedNodeName(provider, origName)
			} else if rawNameTotals[origName] > 1 || reserved[origName] {
				candidate = dlvFormatPrefixedNodeName(provider, origName)
			} else {
				candidate = origName
			}

			finalName := candidate
			suffix := 2
			for usedNames[finalName] {
				tail := fmt.Sprintf(" #%d", suffix)
				maxBase := dlvMaxNodeNameLength - len([]rune(tail))
				if maxBase < 1 {
					maxBase = 1
				}
				candRunes := []rune(candidate)
				if len(candRunes) > maxBase {
					candRunes = candRunes[:maxBase]
				}
				base := strings.TrimRightFunc(string(candRunes), unicode.IsSpace)
				finalName = base + tail
				suffix++
			}
			usedNames[finalName] = true
			cleanNode := dlvStripInternalKeys(item)
			cleanNode["name"] = finalName
			NormalizeAnyTLSIdleOpts(cleanNode)
			resolved = append(resolved, cleanNode)
			bySub[src.subID] = append(bySub[src.subID], finalName)
		}
	}

	return resolved, bySub
}
