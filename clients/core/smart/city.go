package smart

import "strings"

type cityAlias struct {
	token string
	city  string
	ascii bool // if true and len <= 4, require non-ASCII-letter token boundaries
}

// Ordered from most specific (multi-word / Chinese / full English names) to short IATA/city codes.
var cityAliases = []cityAlias{
	// Multi-word English names first
	{token: "los angeles", city: "洛杉矶"},
	{token: "san jose", city: "圣何塞"},
	{token: "silicon valley", city: "圣何塞"},
	{token: "san francisco", city: "旧金山"},
	{token: "san diego", city: "圣地亚哥"},
	{token: "new york", city: "纽约"},
	{token: "las vegas", city: "拉斯维加斯"},
	{token: "new taipei", city: "新北"},
	{token: "hong kong", city: "香港"},
	{token: "hongkong", city: "香港"},

	// Chinese city names
	{token: "西雅图", city: "西雅图"},
	{token: "洛杉矶", city: "洛杉矶"},
	{token: "圣何塞", city: "圣何塞"},
	{token: "硅谷", city: "圣何塞"},
	{token: "旧金山", city: "旧金山"},
	{token: "纽约", city: "纽约"},
	{token: "芝加哥", city: "芝加哥"},
	{token: "达拉斯", city: "达拉斯"},
	{token: "迈阿密", city: "迈阿密"},
	{token: "亚特兰大", city: "亚特兰大"},
	{token: "阿什本", city: "阿什本"},
	{token: "弗吉尼亚", city: "阿什本"},
	{token: "凤凰城", city: "凤凰城"},
	{token: "丹佛", city: "丹佛"},
	{token: "拉斯维加斯", city: "拉斯维加斯"},
	{token: "波特兰", city: "波特兰"},
	{token: "俄勒冈", city: "波特兰"},
	{token: "华盛顿", city: "华盛顿"},
	{token: "波士顿", city: "波士顿"},
	{token: "休斯顿", city: "休斯顿"},
	{token: "圣地亚哥", city: "圣地亚哥"},
	{token: "东京", city: "东京"},
	{token: "大阪", city: "大阪"},
	{token: "埼玉", city: "埼玉"},
	{token: "福冈", city: "福冈"},
	{token: "伦敦", city: "伦敦"},
	{token: "曼彻斯特", city: "曼彻斯特"},
	{token: "法兰克福", city: "法兰克福"},
	{token: "柏林", city: "柏林"},
	{token: "慕尼黑", city: "慕尼黑"},
	{token: "阿姆斯特丹", city: "阿姆斯特丹"},
	{token: "巴黎", city: "巴黎"},
	{token: "多伦多", city: "多伦多"},
	{token: "温哥华", city: "温哥华"},
	{token: "蒙特利尔", city: "蒙特利尔"},
	{token: "悉尼", city: "悉尼"},
	{token: "墨尔本", city: "墨尔本"},
	{token: "首尔", city: "首尔"},
	{token: "春川", city: "春川"},
	{token: "台北", city: "台北"},
	{token: "高雄", city: "高雄"},
	{token: "台中", city: "台中"},
	{token: "彰化", city: "彰化"},
	{token: "新竹", city: "新竹"},
	{token: "桃园", city: "桃园"},
	{token: "新北", city: "新北"},
	{token: "新加坡", city: "新加坡"},
	{token: "狮城", city: "新加坡"},
	{token: "香港", city: "香港"},

	// Full English city names
	{token: "seattle", city: "西雅图"},
	{token: "chicago", city: "芝加哥"},
	{token: "dallas", city: "达拉斯"},
	{token: "miami", city: "迈阿密"},
	{token: "atlanta", city: "亚特兰大"},
	{token: "ashburn", city: "阿什本"},
	{token: "virginia", city: "阿什本"},
	{token: "phoenix", city: "凤凰城"},
	{token: "denver", city: "丹佛"},
	{token: "portland", city: "波特兰"},
	{token: "oregon", city: "波特兰"},
	{token: "washington", city: "华盛顿"},
	{token: "boston", city: "波士顿"},
	{token: "houston", city: "休斯顿"},
	{token: "tokyo", city: "东京"},
	{token: "osaka", city: "大阪"},
	{token: "saitama", city: "埼玉"},
	{token: "fukuoka", city: "福冈"},
	{token: "london", city: "伦敦"},
	{token: "manchester", city: "曼彻斯特"},
	{token: "frankfurt", city: "法兰克福"},
	{token: "berlin", city: "柏林"},
	{token: "munich", city: "慕尼黑"},
	{token: "amsterdam", city: "阿姆斯特丹"},
	{token: "paris", city: "巴黎"},
	{token: "toronto", city: "多伦多"},
	{token: "vancouver", city: "温哥华"},
	{token: "montreal", city: "蒙特利尔"},
	{token: "sydney", city: "悉尼"},
	{token: "melbourne", city: "墨尔本"},
	{token: "seoul", city: "首尔"},
	{token: "chuncheon", city: "春川"},
	{token: "taipei", city: "台北"},
	{token: "kaohsiung", city: "高雄"},
	{token: "taichung", city: "台中"},
	{token: "changhua", city: "彰化"},
	{token: "hsinchu", city: "新竹"},
	{token: "taoyuan", city: "桃园"},
	{token: "singapore", city: "新加坡"},

	// Boundary-checked IATA / short ASCII codes
	{token: "sea", city: "西雅图", ascii: true},
	{token: "lax", city: "洛杉矶", ascii: true},
	{token: "sjc", city: "圣何塞", ascii: true},
	{token: "sfo", city: "旧金山", ascii: true},
	{token: "nyc", city: "纽约", ascii: true},
	{token: "jfk", city: "纽约", ascii: true},
	{token: "ewr", city: "纽约", ascii: true},
	{token: "ord", city: "芝加哥", ascii: true},
	{token: "dfw", city: "达拉斯", ascii: true},
	{token: "mia", city: "迈阿密", ascii: true},
	{token: "atl", city: "亚特兰大", ascii: true},
	{token: "iad", city: "阿什本", ascii: true},
	{token: "phx", city: "凤凰城", ascii: true},
	{token: "den", city: "丹佛", ascii: true},
	{token: "las", city: "拉斯维加斯", ascii: true},
	{token: "pdx", city: "波特兰", ascii: true},
	{token: "dca", city: "华盛顿", ascii: true},
	{token: "bos", city: "波士顿", ascii: true},
	{token: "iah", city: "休斯顿", ascii: true},
	{token: "san", city: "圣地亚哥", ascii: true},
	{token: "nrt", city: "东京", ascii: true},
	{token: "hnd", city: "东京", ascii: true},
	{token: "tyo", city: "东京", ascii: true},
	{token: "kix", city: "大阪", ascii: true},
	{token: "osa", city: "大阪", ascii: true},
	{token: "fuk", city: "福冈", ascii: true},
	{token: "lhr", city: "伦敦", ascii: true},
	{token: "lon", city: "伦敦", ascii: true},
	{token: "man", city: "曼彻斯特", ascii: true},
	{token: "fra", city: "法兰克福", ascii: true},
	{token: "ams", city: "阿姆斯特丹", ascii: true},
	{token: "cdg", city: "巴黎", ascii: true},
	{token: "par", city: "巴黎", ascii: true},
	{token: "yyz", city: "多伦多", ascii: true},
	{token: "yvr", city: "温哥华", ascii: true},
	{token: "yul", city: "蒙特利尔", ascii: true},
	{token: "syd", city: "悉尼", ascii: true},
	{token: "mel", city: "墨尔本", ascii: true},
	{token: "icn", city: "首尔", ascii: true},
	{token: "sel", city: "首尔", ascii: true},
	{token: "tpe", city: "台北", ascii: true},
	{token: "khh", city: "高雄", ascii: true},
	{token: "sin", city: "新加坡", ascii: true},
	{token: "sgp", city: "新加坡", ascii: true},
	{token: "hkg", city: "香港", ascii: true},
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func containsBoundedToken(s, token string) bool {
	start := 0
	for {
		idx := strings.Index(s[start:], token)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(token)
		leftOK := pos == 0 || !isASCIILetter(s[pos-1])
		rightOK := end == len(s) || !isASCIILetter(s[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

// ExtractNodeCity parses a proxy node display name into a canonical city label
// for same-city exit anchoring. Returns "" if no recognizable city is present.
func ExtractNodeCity(nodeName string) string {
	lower := strings.ToLower(strings.TrimSpace(nodeName))
	if lower == "" {
		return ""
	}
	for _, a := range cityAliases {
		if a.ascii {
			if containsBoundedToken(lower, a.token) {
				return a.city
			}
			continue
		}
		if strings.Contains(lower, a.token) {
			return a.city
		}
	}
	return ""
}
