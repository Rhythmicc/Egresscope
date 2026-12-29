package config

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

//go:embed default_rule_sets.json
var defaultRuleSetsJSON []byte

const (
	// DeliveryTestURL is the health-check URL used by Egresscope auto/load-balance groups.
	DeliveryTestURL = "https://www.gstatic.com/generate_204"
	// MaxTemplateNodes caps the maximum nodes retained from one profile.
	MaxTemplateNodes = 2000

	MainPolicy         = "🚀 节点选择"
	ManualPolicy       = "🔧 手动切换"
	TailscaleProxyName = "Tailscale"
	TailscalePolicy    = "🌐 Tailscale"
	DirectPolicy       = "🎯 全球直连"
	RejectPolicy       = "🛑 全球拦截"
	CleanPolicy        = "🍃 应用净化"
	FinalPolicy        = "🐟 漏网之鱼"
)

// ServicePolicies lists the canonical Egresscope service policy groups in template order.
var ServicePolicies = []string{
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

// directFirstServicePolicies lists service policy groups that should default to DirectPolicy first.
var directFirstServicePolicies = map[string]bool{
	"🌏 国内媒体":  true,
	"📺 哔哩哔哩":  true,
	"🍎 苹果服务":  true,
	"Ⓜ️ 微软服务": true,
	"📢 谷歌FCM": true,
}

var defaultDirectNameservers = []string{
	"223.5.5.5",
	"119.29.29.29",
	"223.6.6.6",
	"119.28.28.28",
}

func defaultFakeIPFilter() []string {
	return []string{
		"*.lan",
		"*.local",
		"localhost.ptlogin2.qq.com",
		"localhost.sec.qq.com",
		"time.*.com",
		"time.*.gov",
		"time.*.edu.cn",
		"time.*.apple.com",
		"time-ios.apple.com",
		"ntp.*.com",
		"*.ntp.org.cn",
		"pool.ntp.org",
		"+.msftconnecttest.com",
		"+.msftncsi.com",
		"connectivitycheck.gstatic.com",
		"captive.apple.com",
		"stun.*.*",
		"stun.*.*.*",
		"+.stun.*.*",
		"+.stun.*.*.*",
		"*.mcdn.bilivideo.cn",
		"+.music.163.com",
		"*.126.net",
		"musicapi.taihe.com",
		"*.kuwo.cn",
		"+.y.qq.com",
		"+.music.tc.qq.com",
		"aqqmusic.tc.qq.com",
		"*.xiami.com",
		"*.kugou.com",
		"+.market.xiaomi.com",
	}
}

// IsFakeIPBypassedHost reports whether host matches Egresscope's built-in fake-ip-filter list.
func IsFakeIPBypassedHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	for _, pat := range defaultFakeIPFilter() {
		p := strings.ToLower(strings.TrimSpace(pat))
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "+.") {
			suffix := p[2:]
			if h == suffix || strings.HasSuffix(h, "."+suffix) {
				return true
			}
			continue
		}
		if matchWildcardHost(p, h) {
			return true
		}
	}
	return false
}

func matchWildcardHost(pattern, host string) bool {
	patParts := strings.Split(pattern, ".")
	hostParts := strings.Split(host, ".")
	if len(patParts) != len(hostParts) {
		return false
	}
	for i := range patParts {
		if patParts[i] != "*" && patParts[i] != hostParts[i] {
			return false
		}
	}
	return true
}

func normalizeProxyNode(m map[string]any) {
	proxyType := strings.ToLower(strings.TrimSpace(stringField(m["type"])))
	if proxyType != "anytls" {
		return
	}
	if dr, ok := m["disable-reuse"].(bool); ok && dr {
		return
	}
	// Mihomo v1.19.34 resets idle-session-check-interval / idle-session-timeout <= 5 back to 30s.
	// Keeping check=6..8s (default 6) and timeout=6..8s (default 8) guarantees sum <= 14s < 15s
	// SmartGroup circuit cooldown so NAT-dropped zombie mux sessions expire before half-open probes.
	checkInt := parseOptionalPositiveInt(m["idle-session-check-interval"])
	if checkInt <= 5 || checkInt > 8 {
		checkInt = 6
	}
	timeoutInt := parseOptionalPositiveInt(m["idle-session-timeout"])
	if timeoutInt <= 5 || timeoutInt > 8 {
		timeoutInt = 8
	}
	m["idle-session-check-interval"] = checkInt
	m["idle-session-timeout"] = timeoutInt
	m["min-idle-session"] = 0
}

func parseOptionalPositiveInt(v any) int {
	switch val := v.(type) {
	case int:
		return val
	case int64:
		return int(val)
	case uint64:
		return int(val)
	case float64:
		return int(val)
	case string:
		p, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return 0
		}
		return p
	default:
		return 0
	}
}

func builtinDirectFastPathRules() []string {
	return []string{
		"DOMAIN-SUFFIX,lan," + DirectPolicy,
		"DOMAIN-SUFFIX,local," + DirectPolicy,
		"IP-CIDR,127.0.0.0/8," + DirectPolicy + ",no-resolve",
		"IP-CIDR,10.0.0.0/8," + DirectPolicy + ",no-resolve",
		"IP-CIDR,172.16.0.0/12," + DirectPolicy + ",no-resolve",
		"IP-CIDR,192.168.0.0/16," + DirectPolicy + ",no-resolve",
		// Douyin / ByteDance hot domains + gaps absent from geosite/cn.mrs
		"DOMAIN-SUFFIX,douyin.com," + DirectPolicy,
		"DOMAIN-SUFFIX,douyinvod.com," + DirectPolicy,
		"DOMAIN-SUFFIX,snssdk.com," + DirectPolicy,
		"DOMAIN-SUFFIX,toutiaopage.com," + DirectPolicy,
	}
}

type ruleSetCatalog struct {
	Version  int           `json:"version"`
	RuleSets []ruleSetSpec `json:"ruleSets"`
}

type ruleSetSpec struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Policy    string `json:"policy"`
	Enabled   *bool  `json:"enabled"`
	Interval  int    `json:"interval"`
	Behavior  string `json:"behavior"`
	Format    string `json:"format"`
	NoResolve bool   `json:"noResolve,omitempty"`
}

func ruleProviderFileExt(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "mrs":
		return ".mrs"
	case "yaml":
		return ".yaml"
	default:
		return ".txt"
	}
}

type countryEntry struct {
	iso     string
	chinese string
}

type hintGroup struct {
	key   string
	hints []string
}

type englishCountryEntry struct {
	hint    string
	chinese string
}

var countryOrder = []countryEntry{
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

var regionHints = []hintGroup{
	{"香港", []string{"香港", "hong kong", "🇭🇰"}},
	{"日本", []string{"日本", "japan", "tokyo", "osaka", "🇯🇵"}},
	{"美国", []string{"美国", "united states", "los angeles", "san jose", "seattle", "🇺🇸", "🇺🇲"}},
	{"新加坡", []string{"新加坡", "狮城", "singapore", "🇸🇬"}},
	{"英国", []string{"英国", "united kingdom", "london", "🇬🇧"}},
	{"台湾", []string{"台湾", "taiwan", "🇹🇼", "🇨🇳"}},
	{"德国", []string{"德国", "germany", "berlin", "🇩🇪"}},
}

var cityHints = []hintGroup{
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

var countryCities = map[string][]string{
	"香港":     {"香港"},
	"日本":     {"东京", "大阪"},
	"韩国":     {"首尔", "釜山"},
	"新加坡":    {"新加坡"},
	"台湾":     {"台北"},
	"美国":     {"洛杉矶", "圣何塞", "西雅图", "旧金山", "纽约", "芝加哥", "达拉斯", "凤凰城", "阿什本", "圣克拉拉", "丹佛", "亚特兰大", "迈阿密", "波士顿", "休斯顿", "波特兰", "盐湖城", "拉斯维加斯"},
	"德国":     {"法兰克福", "柏林"},
	"法国":     {"巴黎"},
	"英国":     {"伦敦"},
	"荷兰":     {"阿姆斯特丹"},
	"澳大利亚":   {"悉尼", "墨尔本"},
	"俄罗斯":    {"莫斯科", "圣彼得堡"},
	"阿联酋":    {"迪拜"},
	"泰国":     {"曼谷"},
	"马来西亚":   {"吉隆坡"},
	"菲律宾":    {"马尼拉"},
	"印度":     {"孟买", "新德里", "班加罗尔"},
	"土耳其":    {"伊斯坦布尔"},
	"意大利":    {"米兰"},
	"巴西":     {"圣保罗"},
	"西班牙":    {"马德里"},
	"爱尔兰":    {"都柏林"},
	"越南":     {"胡志明", "河内"},
	"印度尼西亚":  {"雅加达"},
	"加拿大":    {"多伦多", "温哥华", "蒙特利尔"},
	"波兰":     {"华沙"},
	"瑞士":     {"苏黎世"},
	"奥地利":    {"维也纳"},
	"捷克":     {"布拉格"},
	"瑞典":     {"斯德哥尔摩"},
	"芬兰":     {"赫尔辛基"},
	"丹麦":     {"哥本哈根"},
	"挪威":     {"奥斯陆"},
	"比利时":    {"布鲁塞尔"},
	"葡萄牙":    {"里斯本"},
	"罗马尼亚":   {"布加勒斯特"},
	"乌克兰":    {"基辅"},
	"墨西哥":    {"墨西哥城"},
	"阿根廷":    {"布宜诺斯艾利斯"},
	"智利":     {"圣地亚哥"},
	"南非":     {"约翰内斯堡"},
	"以色列":    {"特拉维夫"},
	"卡塔尔":    {"多哈"},
}

var englishCountryNames = []englishCountryEntry{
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

var (
	isoToCountry     map[string]string
	regionEmojis     map[string]string
	allRegionalNames map[string]bool
	cityToCountry    map[string]string
	reservedGroups   map[string]bool
	defaultRuleSets  []ruleSetSpec
)

func init() {
	isoToCountry = make(map[string]string, len(countryOrder))
	regionEmojis = make(map[string]string, len(countryOrder)+1)
	allRegionalNames = make(map[string]bool, len(countryOrder)+1)

	for _, c := range countryOrder {
		isoToCountry[c.iso] = c.chinese
		if c.chinese == "台湾" {
			regionEmojis[c.chinese] = "🇨🇳"
		} else {
			regionEmojis[c.chinese] = isoToFlag(c.iso)
		}
		allRegionalNames[RegionPolicyName(c.chinese)] = true
	}
	regionEmojis["其他"] = "🌐"
	allRegionalNames[RegionPolicyName("其他")] = true

	cityToCountry = make(map[string]string)
	for country, cities := range countryCities {
		for _, city := range cities {
			cityToCountry[city] = country
		}
	}

	reservedGroups = map[string]bool{
		MainPolicy:         true,
		ManualPolicy:       true,
		TailscaleProxyName: true,
		TailscalePolicy:    true,
		DirectPolicy:       true,
		RejectPolicy:       true,
		CleanPolicy:        true,
		FinalPolicy:        true,
		"DIRECT":           true,
		"REJECT":           true,
		"GLOBAL":           true,
	}
	for _, svc := range ServicePolicies {
		reservedGroups[svc] = true
	}
	for rp := range allRegionalNames {
		reservedGroups[rp] = true
		reservedGroups[rp+"智能"] = true
		reservedGroups[rp+"最佳"] = true
		reservedGroups[rp+"均衡"] = true
	}

	var catalog ruleSetCatalog
	if err := json.Unmarshal(defaultRuleSetsJSON, &catalog); err != nil {
		panic(fmt.Sprintf("invalid embedded default_rule_sets.json: %v", err))
	}
	for _, item := range catalog.RuleSets {
		if item.Enabled != nil && !*item.Enabled {
			continue
		}
		u := strings.TrimSpace(item.URL)
		pol := strings.TrimSpace(item.Policy)
		if (!strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://")) || pol == "" {
			continue
		}
		item.URL = u
		item.Policy = pol
		defaultRuleSets = append(defaultRuleSets, item)
	}
}

func isoToFlag(iso string) string {
	if len(iso) != 2 {
		return "🌐"
	}
	var b strings.Builder
	for i := 0; i < 2; i++ {
		ch := iso[i]
		if ch >= 'A' && ch <= 'Z' {
			b.WriteRune(rune(0x1F1E6) + rune(ch-'A'))
		}
	}
	return b.String()
}

// RegionPolicyName formats a region label with Egresscope's canonical flag emoji prefix.
func RegionPolicyName(region string) string {
	if region == "" {
		region = "其他"
	}
	emoji, ok := regionEmojis[region]
	if !ok {
		emoji = "🌐"
	}
	return emoji + " " + region
}

// ClassifyNodeRegion maps a proxy node name to its canonical Chinese region name,
// returning "" when unmatched (which groups under "其他").
func ClassifyNodeRegion(name string) string {
	runes := []rune(name)
	for i := 0; i+1 < len(runes); i++ {
		r1, r2 := runes[i], runes[i+1]
		if r1 >= 0x1F1E6 && r1 <= 0x1F1FF && r2 >= 0x1F1E6 && r2 <= 0x1F1FF {
			iso := string([]rune{
				'A' + (r1 - 0x1F1E6),
				'A' + (r2 - 0x1F1E6),
			})
			if iso == "CN" {
				return "台湾"
			}
			if country, ok := isoToCountry[iso]; ok {
				return country
			}
		}
	}

	lowered := strings.ToLower(name)
	for _, group := range regionHints {
		for _, hint := range group.hints {
			folded := strings.ToLower(hint)
			if hasASCIILetter(folded) {
				if latinTokenMatches(lowered, folded) {
					return group.key
				}
			} else if strings.Contains(lowered, folded) {
				return group.key
			}
		}
	}

	for _, city := range cityHints {
		for _, hint := range city.hints {
			folded := strings.ToLower(hint)
			matched := false
			if hasCJK(folded) {
				matched = strings.Contains(lowered, folded)
			} else {
				matched = latinTokenMatches(lowered, folded)
			}
			if matched {
				if country := cityToCountry[city.key]; country != "" {
					return country
				}
			}
		}
	}

	for _, c := range countryOrder {
		if strings.Contains(name, c.chinese) {
			return c.chinese
		}
	}

	for _, ec := range englishCountryNames {
		if latinTokenMatches(lowered, ec.hint) {
			return ec.chinese
		}
	}

	for _, sc := range shortRegionCodes {
		if latinTokenMatches(lowered, sc.hint) {
			return sc.chinese
		}
	}

	return ""
}

var shortRegionCodes = []englishCountryEntry{
	{"hk", "香港"},
	{"jp", "日本"},
	{"us", "美国"},
	{"usa", "美国"},
	{"sg", "新加坡"},
	{"uk", "英国"},
	{"gb", "英国"},
	{"tw", "台湾"},
	{"de", "德国"},
	{"kr", "韩国"},
	{"fr", "法国"},
	{"ca", "加拿大"},
	{"au", "澳大利亚"},
	{"nl", "荷兰"},
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'a' && s[i] <= 'z' {
			return true
		}
	}
	return false
}

func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x3400 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func isASCIILowerDigit(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func latinTokenMatches(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		leftOK := start == 0 || !isASCIILowerDigit(haystack[start-1])
		rightOK := end == len(haystack) || !isASCIILowerDigit(haystack[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
		if offset > len(haystack) {
			return false
		}
	}
}

var (
	trafficQuotaRatioRe = regexp.MustCompile(`(?i)^\s*\d+(?:\.\d+)?\s*[kmgt]?i?b?\s*[|/／]\s*\d+(?:\.\d+)?\s*[kmgt]?i?b?\s*$`)
	dummyPlaceholderIPs = map[string]bool{
		"9.9.9.9":         true,
		"1.1.1.1":         true,
		"8.8.8.8":         true,
		"0.0.0.0":         true,
		"127.0.0.1":       true,
		"114.114.114.114": true,
		"example.com":     true,
	}
	bannerKeywords = []string{
		"剩余流量",
		"当前流量",
		"已用流量",
		"流量重置",
		"套餐到期",
		"到期时间",
		"过期时间",
		"距离下次重置",
		"traffic reset",
		"expire date",
		"remaining traffic",
		"next reset",
		"官方网址",
		"官网",
		"最新地址",
		"最新网址",
		"购买订阅",
	}
)

func isPlaceholderOrInfoNode(name, server string, port int) bool {
	normalizedServer := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(server), "."))
	if port == 1 && dummyPlaceholderIPs[normalizedServer] {
		return true
	}
	lowerName := strings.ToLower(strings.TrimSpace(name))
	for _, kw := range bannerKeywords {
		if strings.Contains(lowerName, kw) {
			return true
		}
	}
	if trafficQuotaRatioRe.MatchString(lowerName) && strings.ContainsAny(lowerName, "kmgtb") {
		return true
	}
	return false
}

// ExtractProxyNodes extracts and normalizes proxy node objects from raw Clash/Mihomo YAML,
// discarding upstream proxy-groups and rules.
func ExtractProxyNodes(rawYAML []byte) ([]map[string]any, error) {
	var root map[string]any
	if err := yaml.Unmarshal(rawYAML, &root); err != nil {
		return nil, fmt.Errorf("parse profile yaml: %w", err)
	}
	if len(root) == 0 {
		return nil, nil
	}

	rawList, ok := root["proxies"].([]any)
	if !ok || len(rawList) == 0 {
		return nil, nil
	}

	filtered := make([]map[string]any, 0, len(rawList))
	unfiltered := make([]map[string]any, 0, len(rawList))
	usedFilteredNames := make(map[string]bool, len(rawList))
	usedUnfilteredNames := make(map[string]bool, len(rawList))

	for _, item := range rawList {
		m := ensureStringMap(item)
		if len(m) == 0 {
			continue
		}

		name := strings.TrimSpace(stringField(m["name"]))
		proxyType := strings.ToLower(strings.TrimSpace(stringField(m["type"])))
		server := strings.TrimSpace(stringField(m["server"]))
		port, portOK := parsePortValue(m["port"])

		if hasControlChar(name) || hasControlChar(server) {
			return nil, fmt.Errorf("节点名称或服务器地址包含非法控制字符")
		}
		if name == "" || proxyType == "" || proxyType == "direct" || proxyType == "reject" || server == "" || !portOK {
			continue
		}

		unfilteredName := name
		if reservedGroups[unfilteredName] {
			unfilteredName = uniqueSuffixedName(unfilteredName+" (节点)", usedUnfilteredNames)
		}
		if !usedUnfilteredNames[unfilteredName] && len(unfiltered) < MaxTemplateNodes {
			rawCopy := ensureStringMap(m)
			rawCopy["name"] = unfilteredName
			rawCopy["type"] = proxyType
			rawCopy["server"] = server
			rawCopy["port"] = port
			normalizeProxyNode(rawCopy)
			usedUnfilteredNames[unfilteredName] = true
			unfiltered = append(unfiltered, rawCopy)
		}

		if isPlaceholderOrInfoNode(name, server, port) {
			continue
		}

		safeName := name
		if reservedGroups[safeName] {
			safeName = uniqueSuffixedName(safeName+" (节点)", usedFilteredNames)
		}
		if usedFilteredNames[safeName] {
			continue
		}

		m["name"] = safeName
		m["type"] = proxyType
		m["server"] = server
		m["port"] = port
		normalizeProxyNode(m)

		usedFilteredNames[safeName] = true
		filtered = append(filtered, m)
		if len(filtered) >= MaxTemplateNodes {
			break
		}
	}

	if len(filtered) > 0 {
		return filtered, nil
	}
	return unfiltered, nil
}

func uniqueSuffixedName(base string, used map[string]bool) string {
	if !used[base] {
		return base
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s %d", base, n)
		if !used[cand] {
			return cand
		}
	}
}

func stringField(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func parsePortValue(v any) (int, bool) {
	switch val := v.(type) {
	case int:
		return val, val >= 1 && val <= 65535
	case int64:
		p := int(val)
		return p, p >= 1 && p <= 65535
	case uint64:
		if val > 65535 {
			return 0, false
		}
		p := int(val)
		return p, p >= 1
	case float64:
		p := int(val)
		return p, p >= 1 && p <= 65535 && float64(p) == val
	case string:
		p, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return 0, false
		}
		return p, p >= 1 && p <= 65535
	default:
		return 0, false
	}
}

func hasControlChar(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 32 || r == 127 || r == '\u2028' || r == '\u2029' {
			return true
		}
	}
	return false
}

type regionBucket struct {
	region  string
	members []string
}

func groupNodesByRegion(nodes []map[string]any) []regionBucket {
	grouped := make(map[string][]string)
	var other []string

	for _, node := range nodes {
		name, _ := node["name"].(string)
		region := ClassifyNodeRegion(name)
		if region == "" {
			other = append(other, name)
		} else {
			grouped[region] = append(grouped[region], name)
		}
	}

	buckets := make([]regionBucket, 0, len(grouped)+1)
	for _, c := range countryOrder {
		if members := grouped[c.chinese]; len(members) > 0 {
			buckets = append(buckets, regionBucket{region: c.chinese, members: members})
			delete(grouped, c.chinese)
		}
	}
	if len(grouped) > 0 {
		extras := make([]string, 0, len(grouped))
		for k := range grouped {
			extras = append(extras, k)
		}
		sort.Strings(extras)
		for _, k := range extras {
			buckets = append(buckets, regionBucket{region: k, members: grouped[k]})
		}
	}
	if len(other) > 0 {
		buckets = append(buckets, regionBucket{region: "其他", members: other})
	}
	return buckets
}

func buildTemplateConfig(nodes []map[string]any, rulesCfg *RulesConfig) map[string]any {
	buckets := groupNodesByRegion(nodes)
	availablePolicies := make(map[string]bool, len(buckets))
	regionalGroups := make([]string, 0, len(buckets))
	for _, b := range buckets {
		pol := RegionPolicyName(b.region)
		regionalGroups = append(regionalGroups, pol)
		availablePolicies[pol] = true
	}

	allNodeNames := make([]string, 0, len(nodes)+1)
	for _, node := range nodes {
		if name, ok := node["name"].(string); ok {
			allNodeNames = append(allNodeNames, name)
		}
	}

	mainProxies := make([]string, 0, len(regionalGroups)+2)
	mainProxies = append(mainProxies, regionalGroups...)
	mainProxies = append(mainProxies, ManualPolicy, "DIRECT")

	manualProxies := make([]string, 0, len(allNodeNames)+1)
	manualProxies = append(manualProxies, allNodeNames...)
	manualProxies = append(manualProxies, "DIRECT")

	policyChoices := make([]string, 0, 3+len(regionalGroups))
	policyChoices = append(policyChoices, MainPolicy, DirectPolicy, ManualPolicy)
	policyChoices = append(policyChoices, regionalGroups...)

	directFirstChoices := make([]string, 0, 3+len(regionalGroups))
	directFirstChoices = append(directFirstChoices, DirectPolicy, MainPolicy, ManualPolicy)
	directFirstChoices = append(directFirstChoices, regionalGroups...)

	proxyGroups := make([]map[string]any, 0, 6+len(ServicePolicies)+len(buckets)*4)
	proxyGroups = append(proxyGroups,
		map[string]any{
			"name":    MainPolicy,
			"type":    "select",
			"proxies": mainProxies,
		},
		map[string]any{
			"name":    ManualPolicy,
			"type":    "select",
			"proxies": manualProxies,
		},
	)

	for _, svc := range ServicePolicies {
		var choices []string
		if directFirstServicePolicies[svc] {
			choices = append([]string(nil), directFirstChoices...)
		} else {
			choices = append([]string(nil), policyChoices...)
		}
		proxyGroups = append(proxyGroups, map[string]any{
			"name":    svc,
			"type":    "select",
			"proxies": choices,
		})
	}

	proxyGroups = append(proxyGroups,
		map[string]any{
			"name":    DirectPolicy,
			"type":    "select",
			"proxies": []string{"DIRECT", MainPolicy},
		},
		map[string]any{
			"name":    RejectPolicy,
			"type":    "select",
			"proxies": []string{"REJECT", DirectPolicy},
		},
		map[string]any{
			"name":    CleanPolicy,
			"type":    "select",
			"proxies": []string{"REJECT", DirectPolicy},
		},
		map[string]any{
			"name":    FinalPolicy,
			"type":    "select",
			"proxies": append([]string(nil), policyChoices...),
		},
	)

	for _, b := range buckets {
		pol := RegionPolicyName(b.region)
		smartName := pol + "智能"
		bestName := pol + "最佳"
		balanceName := pol + "均衡"
		membersCopySmart := append([]string(nil), b.members...)
		membersCopyBest := append([]string(nil), b.members...)
		membersCopyBalance := append([]string(nil), b.members...)

		proxyGroups = append(proxyGroups,
			map[string]any{
				"name":    pol,
				"type":    "select",
				"proxies": []string{smartName, bestName, balanceName, ManualPolicy},
			},
			map[string]any{
				"name":            smartName,
				"type":            "load-balance",
				"proxies":         membersCopySmart,
				"url":             DeliveryTestURL,
				"expected-status": 204,
				"interval":        300,
				"timeout":         5000,
				"strategy":        "consistent-hashing",
				"lazy":            true,
			},
			map[string]any{
				"name":            bestName,
				"type":            "url-test",
				"proxies":         membersCopyBest,
				"url":             DeliveryTestURL,
				"expected-status": 204,
				"interval":        300,
				"timeout":         5000,
				"tolerance":       80,
				"lazy":            true,
			},
			map[string]any{
				"name":            balanceName,
				"type":            "load-balance",
				"proxies":         membersCopyBalance,
				"url":             DeliveryTestURL,
				"expected-status": 204,
				"interval":        300,
				"timeout":         5000,
				"strategy":        "consistent-hashing",
				"lazy":            true,
			},
		)
	}

	activeRuleSets := DefaultRuleSets()
	var customRules []CustomRule
	if rulesCfg != nil && rulesCfg.Initialized {
		activeRuleSets = rulesCfg.RuleSets
		customRules = rulesCfg.CustomRules
	}

	validPolicies := make(map[string]bool, len(builtinRulePolicies)+len(proxyGroups)+len(allNodeNames)+2)
	for k := range builtinRulePolicies {
		validPolicies[k] = true
	}
	validPolicies[TailscalePolicy] = true
	validPolicies[TailscaleProxyName] = true
	for _, g := range proxyGroups {
		if name := strings.TrimSpace(stringField(g["name"])); name != "" {
			validPolicies[name] = true
		}
	}
	for _, name := range allNodeNames {
		validPolicies[name] = true
	}

	var beforeCustom, afterCustom []string
	for _, cr := range customRules {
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
		if !validPolicies[parsed.Policy] {
			if allRegionalNames[parsed.Policy] {
				// Gracefully fall back if a regional policy is absent in the current subscription.
				parts := strings.Split(norm.Content, ",")
				if len(parts) >= 3 {
					parts[2] = MainPolicy
					norm.Content = strings.Join(parts, ",")
				}
			} else {
				continue
			}
		}
		if norm.Placement == "after" {
			afterCustom = append(afterCustom, norm.Content)
		} else {
			beforeCustom = append(beforeCustom, norm.Content)
		}
	}

	fastDirectRules := builtinDirectFastPathRules()
	ruleProviders := make(map[string]any, len(activeRuleSets))
	rules := make([]string, 0, len(beforeCustom)+len(fastDirectRules)+len(activeRuleSets)+len(afterCustom)+2)
	rules = append(rules, beforeCustom...)
	rules = append(rules, fastDirectRules...)
	for _, spec := range activeRuleSets {
		if !spec.Enabled {
			continue
		}
		norm, err := ValidateRuleSet(spec)
		if err != nil {
			continue
		}
		providerID := RuleProviderID(norm)

		ruleProviders[providerID] = map[string]any{
			"type":     "http",
			"url":      norm.URL,
			"path":     "./ruleset/" + providerID + ruleProviderFileExt(norm.Format),
			"interval": norm.Interval,
			"behavior": norm.Behavior,
			"format":   norm.Format,
			"proxy":    MainPolicy,
		}

		targetPolicy := norm.Policy
		if allRegionalNames[targetPolicy] && !availablePolicies[targetPolicy] {
			targetPolicy = MainPolicy
		} else if !validPolicies[targetPolicy] {
			targetPolicy = MainPolicy
		}
		if norm.NoResolve {
			rules = append(rules, fmt.Sprintf("RULE-SET,%s,%s,no-resolve", providerID, targetPolicy))
		} else {
			rules = append(rules, fmt.Sprintf("RULE-SET,%s,%s", providerID, targetPolicy))
		}
	}
	rules = append(rules, afterCustom...)
	rules = append(rules,
		"GEOIP,CN,"+DirectPolicy,
		"MATCH,"+FinalPolicy,
	)

	return map[string]any{
		"ipv6":              false,
		"unified-delay":     true,
		"tcp-concurrent":    true,
		"find-process-mode": "strict",
		"profile": map[string]any{
			"store-selected": true,
		},
		"dns": map[string]any{
			"enable":        true,
			"ipv6":          false,
			"enhanced-mode": "fake-ip",
			"fake-ip-range": "198.18.0.1/16",
			"fake-ip-filter": defaultFakeIPFilter(),
			"default-nameserver": []string{
				"223.5.5.5",
				"119.29.29.29",
				"1.1.1.1",
			},
			"proxy-server-nameserver": []string{
				"system",
				"223.5.5.5",
				"119.29.29.29",
				"1.1.1.1",
			},
			"direct-nameserver": append([]string(nil), defaultDirectNameservers...),
			"nameserver": []string{
				"system",
				"119.29.29.29",
				"223.5.5.5",
				"https://dns.alidns.com/dns-query",
			},
		},
		"proxies":        nodes,
		"proxy-groups":   proxyGroups,
		"rule-providers": ruleProviders,
		"rules":          rules,
	}
}
