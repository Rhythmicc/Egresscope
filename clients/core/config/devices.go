package config

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// GatewayDevice persists user-assigned metadata and per-device routing policy
// for a LAN client routed through Egresscope's Gateway / LAN Proxy.
type GatewayDevice struct {
	ID        string    `json:"id"`
	MAC       string    `json:"mac,omitempty"`
	IP        string    `json:"ip"`
	Name      string    `json:"name,omitempty"`
	Hostname  string    `json:"hostname,omitempty"`
	Vendor    string    `json:"vendor,omitempty"`
	Icon      string    `json:"icon,omitempty"`   // desktop|laptop|phone|tablet|tv|game|server|speaker|iot|router|generic
	Policy    string    `json:"policy,omitempty"` // "" (follow gateway default) | DIRECT | REJECT | <strategy group>
	Note      string    `json:"note,omitempty"`
	FirstSeen time.Time `json:"firstSeen,omitempty"`
	LastSeen  time.Time `json:"lastSeen,omitempty"`
}

var allowedDeviceIcons = map[string]bool{
	"":        true,
	"desktop": true,
	"laptop":  true,
	"phone":   true,
	"tablet":  true,
	"tv":      true,
	"game":    true,
	"server":  true,
	"speaker": true,
	"iot":     true,
	"router":  true,
	"generic": true,
}

// NormalizeMAC canonicalizes a MAC address (including macOS `arp -an` single-digit hex octets
// such as "2e:5:1c:a9:a:6f") into lowercase zero-padded colon-separated form ("2e:05:1c:a9:0a:6f").
// Returns "" for invalid, incomplete, all-zero, broadcast, or multicast MAC addresses.
func NormalizeMAC(raw string) string {
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	if trimmed == "" || strings.Contains(trimmed, "incomplete") {
		return ""
	}
	trimmed = strings.ReplaceAll(trimmed, "-", ":")
	parts := strings.Split(trimmed, ":")
	if len(parts) != 6 {
		return ""
	}
	var octets [6]byte
	allZero := true
	allFF := true
	for i, p := range parts {
		if len(p) == 0 || len(p) > 2 {
			return ""
		}
		v, err := strconv.ParseUint(p, 16, 8)
		if err != nil {
			return ""
		}
		b := byte(v)
		octets[i] = b
		if b != 0x00 {
			allZero = false
		}
		if b != 0xff {
			allFF = false
		}
	}
	if allZero || allFF {
		return ""
	}
	// Reject multicast MACs (LSB of first octet == 1).
	if octets[0]&0x01 != 0 {
		return ""
	}
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		octets[0], octets[1], octets[2], octets[3], octets[4], octets[5])
}

// CanonicalDeviceID returns a stable device identifier keyed by MAC when available, else IP.
func CanonicalDeviceID(mac, ip string) string {
	if normMAC := NormalizeMAC(mac); normMAC != "" {
		return "mac:" + normMAC
	}
	if parsed := net.ParseIP(strings.TrimSpace(ip)); parsed != nil {
		return "ip:" + parsed.String()
	}
	return ""
}

// ValidateGatewayDevice normalizes and validates a GatewayDevice record before persistence.
func ValidateGatewayDevice(d GatewayDevice) (GatewayDevice, error) {
	ipStr := strings.TrimSpace(d.IP)
	parsedIP := net.ParseIP(ipStr)
	if parsedIP == nil {
		return GatewayDevice{}, fmt.Errorf("无效的设备 IP 地址: %q", d.IP)
	}
	if parsedIP.IsLoopback() || parsedIP.IsUnspecified() || parsedIP.IsMulticast() {
		return GatewayDevice{}, fmt.Errorf("设备 IP 不能为回环、未指定或组播地址: %q", d.IP)
	}
	d.IP = parsedIP.String()

	rawMAC := strings.TrimSpace(d.MAC)
	if rawMAC != "" {
		normMAC := NormalizeMAC(rawMAC)
		if normMAC == "" {
			return GatewayDevice{}, fmt.Errorf("无效的 MAC 地址: %q", d.MAC)
		}
		d.MAC = normMAC
	}

	d.Name = strings.TrimSpace(d.Name)
	if utf8.RuneCountInString(d.Name) > 80 {
		return GatewayDevice{}, errors.New("设备名称不能超过 80 个字符")
	}
	if hasControlChar(d.Name) {
		return GatewayDevice{}, errors.New("设备名称包含非法控制字符")
	}

	d.Hostname = strings.TrimSpace(d.Hostname)
	d.Vendor = strings.TrimSpace(d.Vendor)
	if d.Vendor == "" && d.MAC != "" {
		d.Vendor = LookupOUIVendor(d.MAC)
	}

	d.Icon = strings.ToLower(strings.TrimSpace(d.Icon))
	if !allowedDeviceIcons[d.Icon] {
		d.Icon = "generic"
	}

	d.Policy = strings.TrimSpace(d.Policy)
	if strings.EqualFold(d.Policy, "default") || d.Policy == "跟随规则" {
		d.Policy = ""
	}
	if hasControlChar(d.Policy) || strings.Contains(d.Policy, ",") {
		return GatewayDevice{}, fmt.Errorf("无效的设备策略名: %q", d.Policy)
	}

	d.Note = strings.TrimSpace(d.Note)
	if utf8.RuneCountInString(d.Note) > 200 {
		return GatewayDevice{}, errors.New("设备备注不能超过 200 个字符")
	}

	if id := strings.TrimSpace(d.ID); id == "" {
		d.ID = CanonicalDeviceID(d.MAC, d.IP)
	} else {
		d.ID = id
	}
	if d.ID == "" {
		return GatewayDevice{}, errors.New("无法生成设备标识")
	}
	return d, nil
}

// Compact built-in OUI prefix table (top consumer LAN device vendors).
var ouiVendorPrefixes = map[string]string{
	// Apple
	"00:03:93": "Apple", "00:1b:63": "Apple", "00:1c:b3": "Apple", "00:23:12": "Apple",
	"00:25:00": "Apple", "04:0c:ce": "Apple", "10:dd:b1": "Apple", "14:10:9f": "Apple",
	"14:7d:da": "Apple", "18:ee:69": "Apple", "20:c9:d0": "Apple", "28:cf:da": "Apple",
	"28:cf:e9": "Apple", "34:36:3b": "Apple", "38:f9:d3": "Apple", "3c:07:54": "Apple",
	"3c:15:c2": "Apple", "40:cb:c0": "Apple", "4c:8d:79": "Apple", "54:26:96": "Apple",
	"58:d3:49": "Apple", "5c:f9:38": "Apple", "60:03:08": "Apple", "68:5b:35": "Apple", "6c:40:08": "Apple",
	"70:56:81": "Apple", "78:31:c1": "Apple", "7c:d1:c3": "Apple", "80:a9:97": "Apple",
	"80:e6:50": "Apple", "84:38:35": "Apple", "88:63:df": "Apple", "8c:85:90": "Apple",
	"90:72:40": "Apple", "98:01:a7": "Apple", "9c:20:7b": "Apple", "a4:5e:60": "Apple",
	"a4:83:e7": "Apple", "a8:20:66": "Apple", "a8:51:ab": "Apple", "ac:bc:32": "Apple",
	"b0:be:83": "Apple", "b8:09:8a": "Apple", "b8:e8:56": "Apple", "bc:52:b7": "Apple",
	"c4:b3:01": "Apple", "c8:2a:14": "Apple", "c8:bc:c8": "Apple", "d0:11:e5": "Apple",
	"d0:25:98": "Apple", "d0:81:7a": "Apple", "d4:9a:20": "Apple", "dc:2b:2a": "Apple",
	"e0:ac:cb": "Apple", "e4:ce:8f": "Apple", "f0:18:98": "Apple", "f0:d4:f7": "Apple",
	"f4:5c:89": "Apple", "f8:1e:df": "Apple",
	// Xiaomi
	"0c:1d:af": "Xiaomi", "14:f6:5a": "Xiaomi", "18:ef:3a": "Xiaomi", "28:6c:07": "Xiaomi",
	"28:d1:27": "Xiaomi", "34:ce:00": "Xiaomi", "50:64:2b": "Xiaomi", "58:44:98": "Xiaomi",
	"5c:02:14": "Xiaomi", "64:09:80": "Xiaomi", "64:b4:73": "Xiaomi",
	"64:cc:2e": "Xiaomi", "74:23:44": "Xiaomi", "78:11:dc": "Xiaomi", "7c:1d:d9": "Xiaomi",
	"8c:be:be": "Xiaomi", "98:fa:e3": "Xiaomi", "a4:a9:30": "Xiaomi", "ac:c1:ee": "Xiaomi",
	"b0:e2:35": "Xiaomi", "c4:0b:cb": "Xiaomi", "d4:97:0b": "Xiaomi", "f0:b4:29": "Xiaomi",
	"f8:a4:5f": "Xiaomi",
	// Aqara / Lumi
	"54:ef:44": "Aqara", "68:ab:bc": "Aqara", "8c:d0:b2": "Aqara", "d4:f0:ea": "Aqara",
	// Anker
	"ac:cf:85": "Anker", "f4:9d:8a": "Anker",
	// Sony / PlayStation
	"00:04:1f": "Sony", "00:13:a9": "Sony", "00:1d:ba": "Sony", "00:24:8d": "Sony",
	"28:0d:fc": "Sony", "70:9e:29": "Sony", "a8:e3:ee": "Sony", "bc:60:a7": "Sony",
	"c8:63:f1": "Sony", "f8:46:1c": "Sony",
	// Nintendo
	"00:09:bf": "Nintendo", "00:17:ab": "Nintendo", "00:1b:7a": "Nintendo", "00:1f:32": "Nintendo",
	"00:22:aa": "Nintendo", "34:af:2c": "Nintendo", "40:d2:8a": "Nintendo", "58:bd:a3": "Nintendo",
	"7c:bb:8a": "Nintendo", "98:b6:e9": "Nintendo", "b8:ae:6e": "Nintendo", "cc:fb:65": "Nintendo",
	"e0:0c:7f": "Nintendo", "e8:4e:ce": "Nintendo",
	// Samsung
	"00:12:47": "Samsung", "00:16:32": "Samsung", "00:1d:25": "Samsung", "14:49:e0": "Samsung",
	"28:39:5e": "Samsung", "38:aa:3c": "Samsung", "50:cc:f8": "Samsung", "78:47:1d": "Samsung",
	"8c:77:12": "Samsung", "a0:82:1f": "Samsung", "bc:14:85": "Samsung", "cc:07:ab": "Samsung",
	"e4:40:e2": "Samsung", "f4:7b:5e": "Samsung",
	// Google / Nest
	"00:1a:11": "Google", "18:b4:30": "Google", "3c:5a:b4": "Google", "54:60:09": "Google",
	"94:eb:2c": "Google", "a4:77:33": "Google", "d8:6c:63": "Google", "f4:f5:d8": "Google",
	// Synology / QNAP
	"00:11:32": "Synology", "90:09:d0": "Synology",
	"00:08:9b": "QNAP", "24:5e:be": "QNAP",
	// Raspberry Pi
	"b8:27:eb": "Raspberry Pi", "dc:a6:32": "Raspberry Pi", "e4:5f:01": "Raspberry Pi", "2c:cf:67": "Raspberry Pi",
	// Intel / Realtek / Dell / Lenovo / ASUS / Huawei / Ubiquiti / Espressif / Microsoft / Amazon / Sonos / TP-Link
	"00:1b:21": "Intel", "3c:97:0e": "Lenovo", "54:ee:75": "Lenovo", "a4:4c:c8": "Dell",
	"18:03:73": "Dell", "00:e0:4c": "Realtek", "52:54:00": "QEMU",
	"04:18:d6": "Ubiquiti", "24:a4:3c": "Ubiquiti", "74:83:c2": "Ubiquiti", "fc:ec:da": "Ubiquiti",
	"24:0a:c4": "Espressif", "30:ae:a4": "Espressif", "84:cc:a8": "Espressif", "a4:cf:12": "Espressif",
	"00:e0:fc": "Huawei", "28:6e:d4": "Huawei", "48:46:fb": "Huawei", "88:ce:fa": "Huawei",
	"04:92:26": "ASUS", "1c:87:2c": "ASUS", "2c:56:dc": "ASUS", "b0:6e:bf": "ASUS",
	"00:50:f2": "Microsoft", "28:18:78": "Microsoft", "7c:1e:52": "Microsoft",
	"40:b4:cd": "Amazon", "68:54:fd": "Amazon", "fc:65:de": "Amazon",
	"00:0e:58": "Sonos", "5c:aa:fd": "Sonos", "78:28:ca": "Sonos",
	"50:c7:bf": "TP-Link", "98:da:c4": "TP-Link", "b0:be:76": "TP-Link", "c0:25:e9": "TP-Link",
}

// LookupOUIVendor returns a best-effort manufacturer name for a normalized MAC address.
// Randomized / locally-administered MACs return "" so the UI stays uncluttered.
func LookupOUIVendor(mac string) string {
	norm := NormalizeMAC(mac)
	if len(norm) < 8 {
		return ""
	}
	if v, ok := ouiVendorPrefixes[norm[:8]]; ok {
		return v
	}
	return ""
}

// InferDeviceIcon chooses a sensible icon category key from vendor, hostname, or custom name.
func InferDeviceIcon(vendor, hostname, name string) string {
	combined := strings.ToLower(strings.TrimSpace(name + " " + hostname + " " + vendor))
	switch {
	case strings.Contains(combined, "homepod") || strings.Contains(combined, "audioaccessory") ||
		strings.Contains(combined, "soundbox") || strings.Contains(combined, "miaisoundbox") ||
		strings.Contains(combined, "xiaomi sound") || strings.Contains(combined, "sonos") ||
		strings.Contains(combined, "音箱"):
		return "speaker"
	case strings.Contains(combined, "apple tv") || strings.Contains(combined, "appletv") ||
		strings.Contains(combined, "mitv") || strings.Contains(combined, "chromecast") ||
		strings.Contains(combined, "shield") || strings.Contains(combined, "电视") ||
		strings.Contains(combined, "tv"):
		return "tv"
	case strings.Contains(combined, "playstation") || strings.Contains(combined, "ps5") ||
		strings.Contains(combined, "ps4") || strings.Contains(combined, "switch") ||
		strings.Contains(combined, "nintendo") || strings.Contains(combined, "xbox") ||
		strings.Contains(combined, "steamdeck") || strings.Contains(combined, "sony"):
		return "game"
	case strings.Contains(combined, "ipad") || strings.Contains(combined, "tablet") ||
		strings.Contains(combined, "平板"):
		return "tablet"
	case strings.Contains(combined, "aqara") || strings.Contains(combined, "lumi") ||
		strings.Contains(combined, "acpartner") || strings.Contains(combined, "空调伴侣") ||
		strings.Contains(combined, "yeelight") || strings.Contains(combined, "yeelink") ||
		strings.Contains(combined, "roborock") || strings.Contains(combined, "rockrobo") ||
		strings.Contains(combined, "dreame") || strings.Contains(combined, "espressif") ||
		strings.Contains(combined, "nest") || strings.Contains(combined, "mihome") ||
		strings.Contains(combined, "plug") || strings.Contains(combined, "sensor") ||
		strings.Contains(combined, "iot"):
		return "iot"
	case strings.Contains(combined, "iphone") || strings.Contains(combined, "pixel") ||
		strings.Contains(combined, "android") || strings.Contains(combined, "xiaomi") ||
		strings.Contains(combined, "huawei") || strings.Contains(combined, "samsung") ||
		strings.Contains(combined, "手机") || strings.Contains(combined, "phone"):
		return "phone"
	case strings.Contains(combined, "macbook") || strings.Contains(combined, "mbp") ||
		strings.Contains(combined, "mba") || strings.Contains(combined, "laptop") ||
		strings.Contains(combined, "thinkpad"):
		return "laptop"
	case strings.Contains(combined, "synology") || strings.Contains(combined, "qnap") ||
		strings.Contains(combined, "nas") || strings.Contains(combined, "server") ||
		strings.Contains(combined, "pve") || strings.Contains(combined, "ubuntu") ||
		strings.Contains(combined, "debian") || strings.Contains(combined, "raspberry"):
		return "server"
	case strings.Contains(combined, "ubiquiti") || strings.Contains(combined, "openwrt") ||
		strings.Contains(combined, "router") || strings.Contains(combined, "repeater") ||
		strings.Contains(combined, "中继器") || strings.Contains(combined, "网关") ||
		strings.Contains(combined, "路由"):
		return "router"
	case strings.Contains(combined, "mac") || strings.Contains(combined, "imac") ||
		strings.Contains(combined, "dell") || strings.Contains(combined, "lenovo") ||
		strings.Contains(combined, "desktop") || strings.Contains(combined, "pc") ||
		strings.Contains(combined, "windows"):
		return "desktop"
	default:
		return "generic"
	}
}
