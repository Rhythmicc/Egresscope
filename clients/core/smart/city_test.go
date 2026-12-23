package smart

import "testing"

func TestExtractNodeCity(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"🇺🇸 美国西雅图 06", "西雅图"},
		{"🇺🇸 美国洛杉矶 05 Direct Google", "洛杉矶"},
		{"🇺🇸 美国圣何塞 01 [Premium]", "圣何塞"},
		{"🇺🇸 美国硅谷 02", "圣何塞"},
		{"🇺🇸 US-LAX-01", "洛杉矶"},
		{"US Seattle 02", "西雅图"},
		{"US-SJC-03", "圣何塞"},
		{"🇺🇸 San Francisco 01", "旧金山"},
		{"🇺🇸 New York 04", "纽约"},
		{"🇯🇵 日本东京 01", "东京"},
		{"🇯🇵 日本大阪 02", "大阪"},
		{"JP-NRT-01", "东京"},
		{"UK London 03", "伦敦"},
		{"🇩🇪 Frankfurt 01", "法兰克福"},
		{"🇸🇬 新加坡 04", "新加坡"},
		{"🇭🇰 香港 12", "香港"},
		{"🇹🇼 台北 01", "台北"},
		// Ensure non-city labels & substrings never false-match 3-letter IATA codes.
		{"🇺🇸 US-01 Direct", ""},
		{"🇬🇧 英国 05", ""},
		{"🇺🇸 Premium Node", ""},
		{"🇺🇸 Release-01", ""},
		{"🇺🇸 Island-02", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ExtractNodeCity(tc.name); got != tc.want {
			t.Errorf("ExtractNodeCity(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
