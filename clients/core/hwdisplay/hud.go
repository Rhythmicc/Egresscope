// Package hwdisplay renders the onboard ST7789V SPI IPS gateway status HUD
// for the Egresscope-RK3566-Gateway-V1 appliance (240x240 1.54" and 320x170/320x240 1.9"/2.0").
// Zero external dependencies, zero CGO, disabled unless EGRESSCOPE_LCD_ENABLE=true.
package hwdisplay

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"
)

// Snapshot captures live gateway telemetry shown on the onboard IPS screen.
type Snapshot struct {
	GatewayIP     string        // e.g. "192.168.31.2"
	DNSAddr       string        // e.g. "192.168.31.2"
	TailscaleIP   string        // e.g. "100.64.0.8" (optional)
	PanelURL      string        // e.g. "http://192.168.31.2:2086"
	Mode          string        // "RULE" | "GLOBAL" | "DIRECT"
	Healthy       bool          // Mihomo + DB ready
	TailscaleUp   bool          // Tailscale mesh active
	EgressLabel   string        // e.g. "JP Tokyo" or "US Silicon Valley"
	EgressLatency int           // ms
	RxBps         uint64        // download bytes/sec
	TxBps         uint64        // upload bytes/sec
	RxHistory     []uint64      // up to 48 samples (oldest -> newest)
	ActiveClients int           // active LAN client count
	HealthyNodes  int           // available proxy nodes
	TotalNodes    int           // total proxy nodes
	MemMiB        float64       // process RSS / cgroup MiB
	CPUPercent    float64       // system/process CPU %
	Uptime        time.Duration // gateway uptime
	Version       string        // e.g. "v0.4.1"
	Page          int           // 0 = Gateway HUD, 1 = Diagnostics & Panel
}

// Config controls the hardware display driver.
type Config struct {
	Enable     bool
	DevicePath string // "/dev/fb0" or "/dev/spidev3.0"
	Width      int    // 240 or 320
	Height     int    // 240, 170, or 320
	PWMPath    string // "/sys/class/pwm/pwmchip0/pwm0" (optional)
	Brightness int    // 10..100 (%)
	KeyEvent   string // "/dev/input/event0" (SW4 GPIO3_C7 page toggle, optional)
	Interval   time.Duration
}

// ParseSize parses "240x240", "320x170", or "320x240" into (w, h).
func ParseSize(s string) (int, int) {
	s = strings.ToLower(strings.TrimSpace(s))
	var w, h int
	if _, err := fmt.Sscanf(s, "%dx%d", &w, &h); err == nil && w >= 128 && h >= 128 && w <= 480 && h <= 480 {
		return w, h
	}
	return 240, 240
}

// Palette tuned for high-contrast IPS readability at arm's length.
var (
	colBG          = color.RGBA{0x09, 0x0D, 0x16, 0xFF} // Deep midnight slate
	colCard        = color.RGBA{0x12, 0x1A, 0x2B, 0xFF} // Elevated card
	colCardBorder  = color.RGBA{0x22, 0x30, 0x4A, 0xFF} // Subtle hairline
	colAccent      = color.RGBA{0x38, 0xBD, 0xF8, 0xFF} // Sky cyan (Gateway IP)
	colGreen       = color.RGBA{0x22, 0xC5, 0x5E, 0xFF} // Online / healthy
	colGreenBg     = color.RGBA{0x0E, 0x32, 0x22, 0xFF}
	colAmber       = color.RGBA{0xF5, 0x9E, 0x0B, 0xFF} // Latency warn
	colRed         = color.RGBA{0xEF, 0x44, 0x44, 0xFF} // Offline
	colRedBg       = color.RGBA{0x3B, 0x12, 0x17, 0xFF}
	colTextPrimary = color.RGBA{0xF8, 0xFA, 0xFC, 0xFF}
	colTextMuted   = color.RGBA{0x8A, 0x9B, 0xB8, 0xFF}
	colSparkFill   = color.RGBA{0x16, 0x4E, 0x63, 0xFF}
	colSparkLine   = color.RGBA{0x38, 0xBD, 0xF8, 0xFF}
	colTxLine      = color.RGBA{0xA7, 0x8B, 0xFA, 0xFF}
)

// RenderFrame renders Snapshot into an RGBA image of size (width x height).
func RenderFrame(snap Snapshot, width, height int) *image.RGBA {
	if width <= 0 {
		width = 240
	}
	if height <= 0 {
		height = 240
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	fillRect(img, 0, 0, width, height, colBG)

	if width >= 300 && height <= 200 {
		renderWide170(img, snap)
	} else {
		renderSquare240(img, snap)
	}
	return img
}

// EncodeRGB565BE encodes an RGBA image into big-endian RGB565 bytes for ST7789V SPI/fbdev.
func EncodeRGB565BE(img *image.RGBA) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]byte, w*h*2)
	idx := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		rowOff := (y - b.Min.Y) * img.Stride
		for x := 0; x < w; x++ {
			off := rowOff + x*4
			r := uint16(img.Pix[off])
			g := uint16(img.Pix[off+1])
			bl := uint16(img.Pix[off+2])
			rgb565 := ((r & 0xF8) << 8) | ((g & 0xFC) << 3) | (bl >> 3)
			out[idx] = byte(rgb565 >> 8)
			out[idx+1] = byte(rgb565 & 0xFF)
			idx += 2
		}
	}
	return out
}

func renderSquare240(img *image.RGBA, s Snapshot) {
	w := img.Bounds().Dx()
	pad := 8

	// Top header bar
	drawHeader(img, pad, 6, w-pad*2, s)

	if s.Page%2 == 1 {
		// Page 1: Diagnostics & Panel URL
		y := 32
		drawCard(img, pad, y, w-pad*2, 54)
		drawText(img, pad+8, y+7, "WEB MANAGEMENT PANEL", 1, colTextMuted)
		url := s.PanelURL
		if url == "" && s.GatewayIP != "" {
			url = "http://" + s.GatewayIP + ":2086"
		}
		if url == "" {
			url = "http://0.0.0.0:2086"
		}
		drawText(img, pad+8, y+22, truncateASCII(url, 26), 1, colAccent)
		drawText(img, pad+8, y+38, "TAILSCALE: "+fallback(s.TailscaleIP, "OFFLINE"), 1, colTextPrimary)

		y += 62
		halfW := (w - pad*3) / 2
		drawCard(img, pad, y, halfW, 52)
		drawText(img, pad+8, y+7, "MEMORY", 1, colTextMuted)
		drawText(img, pad+8, y+24, fmt.Sprintf("%.1fM", s.MemMiB), 2, colGreen)

		drawCard(img, pad*2+halfW, y, halfW, 52)
		drawText(img, pad*2+halfW+8, y+7, "CPU LOAD", 1, colTextMuted)
		drawText(img, pad*2+halfW+8, y+24, fmt.Sprintf("%.1f%%", s.CPUPercent), 2, colTextPrimary)

		y += 60
		drawCard(img, pad, y, w-pad*2, 74)
		drawText(img, pad+8, y+8, "APPLIANCE HEALTH", 1, colTextMuted)
		drawText(img, pad+8, y+24, fmt.Sprintf("NODES  : %d / %d OK", s.HealthyNodes, s.TotalNodes), 1, colTextPrimary)
		drawText(img, pad+8, y+40, "UPTIME : "+formatUptime(s.Uptime), 1, colTextPrimary)
		drawText(img, pad+8, y+56, "CORE   : PURE-GO "+fallback(s.Version, "v0.4"), 1, colAccent)
		return
	}

	// Page 0: Gateway Primary HUD (240x240)
	y := 32
	// Hero Card: Gateway & DNS IP
	drawCard(img, pad, y, w-pad*2, 62)
	drawText(img, pad+8, y+7, "GATEWAY & DNS IP", 1, colTextMuted)
	gw := fallback(s.GatewayIP, "0.0.0.0")
	scale := 2
	if len(gw) > 15 {
		scale = 1
	}
	drawText(img, pad+8, y+22, gw, scale, colAccent)
	drawText(img, pad+8, y+46, fmt.Sprintf("MODE:%s  LAN:%d DEV", fallback(strings.ToUpper(s.Mode), "RULE"), s.ActiveClients), 1, colTextPrimary)

	// Egress Smart Card
	y += 70
	drawCard(img, pad, y, w-pad*2, 48)
	drawText(img, pad+8, y+7, "SMART EGRESS", 1, colTextMuted)
	latCol := colGreen
	if s.EgressLatency > 250 {
		latCol = colAmber
	}
	if s.EgressLatency <= 0 {
		latCol = colTextMuted
	}
	latStr := "--ms"
	if s.EgressLatency > 0 {
		latStr = fmt.Sprintf("%dms", s.EgressLatency)
	}
	drawText(img, pad+8, y+22, truncateASCII(fallback(s.EgressLabel, "DIRECT"), 14), 2, colTextPrimary)
	drawText(img, w-pad-8-len(latStr)*6, y+28, latStr, 1, latCol)

	// Throughput + Sparkline Card
	y += 56
	hRem := img.Bounds().Dy() - y - pad
	if hRem < 64 {
		hRem = 64
	}
	drawCard(img, pad, y, w-pad*2, hRem)
	drawText(img, pad+8, y+7, "DN "+formatRate(s.RxBps), 1, colSparkLine)
	txStr := "UP " + formatRate(s.TxBps)
	drawText(img, w-pad-8-len(txStr)*6, y+7, txStr, 1, colTxLine)
	drawSparkline(img, pad+8, y+22, w-pad*2-16, hRem-30, s.RxHistory)
}

func renderWide170(img *image.RGBA, s Snapshot) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	pad := 8
	drawHeader(img, pad, 5, w-pad*2, s)

	y := 28
	leftW := 184
	rightX := pad*2 + leftW
	rightW := w - rightX - pad

	if s.Page%2 == 1 {
		drawCard(img, pad, y, w-pad*2, h-y-pad)
		drawText(img, pad+10, y+10, "WEB PANEL & SYSTEM DIAGNOSTICS", 1, colTextMuted)
		drawText(img, pad+10, y+28, truncateASCII(fallback(s.PanelURL, "http://"+fallback(s.GatewayIP, "0.0.0.0")+":2086"), 44), 1, colAccent)
		drawText(img, pad+10, y+48, "TAILSCALE : "+fallback(s.TailscaleIP, "OFFLINE"), 1, colTextPrimary)
		drawText(img, pad+10, y+68, fmt.Sprintf("MEMORY    : %.1f MiB   CPU: %.1f%%", s.MemMiB, s.CPUPercent), 1, colGreen)
		drawText(img, pad+10, y+88, fmt.Sprintf("NODES     : %d / %d HEALTHY", s.HealthyNodes, s.TotalNodes), 1, colTextPrimary)
		drawText(img, pad+10, y+108, "UPTIME    : "+formatUptime(s.Uptime)+"   "+fallback(s.Version, "v0.4"), 1, colTextMuted)
		return
	}

	// Left hero card: Gateway IP + Egress
	drawCard(img, pad, y, leftW, h-y-pad)
	drawText(img, pad+8, y+8, "GATEWAY & DNS IP", 1, colTextMuted)
	drawText(img, pad+8, y+24, fallback(s.GatewayIP, "0.0.0.0"), 2, colAccent)
	drawText(img, pad+8, y+52, "SMART EGRESS", 1, colTextMuted)
	drawText(img, pad+8, y+66, truncateASCII(fallback(s.EgressLabel, "DIRECT"), 18), 1, colTextPrimary)
	latStr := "--ms"
	if s.EgressLatency > 0 {
		latStr = fmt.Sprintf("%dms", s.EgressLatency)
	}
	drawText(img, pad+8, y+82, fmt.Sprintf("LAT:%s  DEV:%d", latStr, s.ActiveClients), 1, colGreen)
	drawText(img, pad+8, y+104, fmt.Sprintf("RAM:%.0fM  %s", s.MemMiB, fallback(strings.ToUpper(s.Mode), "RULE")), 1, colTextMuted)

	// Right card: Throughput & sparkline
	drawCard(img, rightX, y, rightW, h-y-pad)
	drawText(img, rightX+8, y+8, "DN "+formatRate(s.RxBps), 1, colSparkLine)
	drawText(img, rightX+8, y+22, "UP "+formatRate(s.TxBps), 1, colTxLine)
	drawSparkline(img, rightX+8, y+40, rightW-16, h-y-pad-48, s.RxHistory)
}

func drawHeader(img *image.RGBA, x, y, w int, s Snapshot) {
	drawText(img, x, y+4, "EGRESSCOPE", 1, colTextPrimary)
	statusText := "ONLINE"
	fg, bg := colGreen, colGreenBg
	if !s.Healthy {
		statusText = "BOOT"
		fg, bg = colRed, colRedBg
	}
	pillW := len(statusText)*6 + 14
	px := x + w - pillW
	fillRoundedRect(img, px, y, pillW, 16, 4, bg)
	fillRect(img, px+4, y+5, 5, 5, fg)
	drawText(img, px+12, y+4, statusText, 1, fg)
}

func drawCard(img *image.RGBA, x, y, w, h int) {
	fillRoundedRect(img, x, y, w, h, 5, colCard)
	strokeRect(img, x, y, w, h, colCardBorder)
}

func drawSparkline(img *image.RGBA, x, y, w, h int, samples []uint64) {
	if w < 10 || h < 10 {
		return
	}
	// Baseline
	fillRect(img, x, y+h-1, w, 1, colCardBorder)
	if len(samples) == 0 {
		return
	}
	var maxV uint64 = 1024 // min 1 KB/s scale
	for _, v := range samples {
		if v > maxV {
			maxV = v
		}
	}
	n := len(samples)
	if n > w {
		samples = samples[n-w:]
		n = w
	}
	barW := w / n
	if barW < 1 {
		barW = 1
	}
	for i, v := range samples {
		bx := x + i*barW
		if bx >= x+w {
			break
		}
		frac := float64(v) / float64(maxV)
		bh := int(math.Round(frac * float64(h-3)))
		if bh < 1 && v > 0 {
			bh = 1
		}
		if bh > 0 {
			fillRect(img, bx, y+h-1-bh, barW, bh, colSparkFill)
			fillRect(img, bx, y+h-1-bh, barW, 2, colSparkLine)
		}
	}
}

func fillRect(img *image.RGBA, x, y, w, h int, c color.RGBA) {
	b := img.Bounds()
	for yy := y; yy < y+h; yy++ {
		if yy < b.Min.Y || yy >= b.Max.Y {
			continue
		}
		for xx := x; xx < x+w; xx++ {
			if xx < b.Min.X || xx >= b.Max.X {
				continue
			}
			img.SetRGBA(xx, yy, c)
		}
	}
}

func fillRoundedRect(img *image.RGBA, x, y, w, h, r int, c color.RGBA) {
	if r <= 0 {
		fillRect(img, x, y, w, h, c)
		return
	}
	fillRect(img, x+r, y, w-2*r, h, c)
	fillRect(img, x, y+r, w, h-2*r, c)
	for dy := 0; dy < r; dy++ {
		for dx := 0; dx < r; dx++ {
			if (r-dx)*(r-dx)+(r-dy)*(r-dy) <= r*r {
				img.SetRGBA(x+dx, y+dy, c)
				img.SetRGBA(x+w-1-dx, y+dy, c)
				img.SetRGBA(x+dx, y+h-1-dy, c)
				img.SetRGBA(x+w-1-dx, y+h-1-dy, c)
			}
		}
	}
}

func strokeRect(img *image.RGBA, x, y, w, h int, c color.RGBA) {
	fillRect(img, x+1, y, w-2, 1, c)
	fillRect(img, x+1, y+h-1, w-2, 1, c)
	fillRect(img, x, y+1, 1, h-2, c)
	fillRect(img, x+w-1, y+1, 1, h-2, c)
}

func fallback(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func truncateASCII(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 2 {
		return s[:max]
	}
	return s[:max-2] + ".."
}

func formatRate(bps uint64) string {
	switch {
	case bps >= 100*1024*1024:
		return fmt.Sprintf("%.0fM/s", float64(bps)/(1024*1024))
	case bps >= 1024*1024:
		return fmt.Sprintf("%.1fM/s", float64(bps)/(1024*1024))
	case bps >= 1024:
		return fmt.Sprintf("%.0fK/s", float64(bps)/1024)
	default:
		return fmt.Sprintf("%dB/s", bps)
	}
}

func formatUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSec := int64(d.Seconds())
	days := totalSec / 86400
	hrs := (totalSec % 86400) / 3600
	mins := (totalSec % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%dd %02dh", days, hrs)
	}
	return fmt.Sprintf("%02dh %02dm", hrs, mins)
}

// Compact 5x7 ASCII bitmap font (uppercase + digits + punctuation) for razor-sharp IPS rendering.
var font5x7 = map[rune][7]uint8{
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1E, 0x01, 0x01, 0x0E, 0x01, 0x01, 0x1E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1C, 0x12, 0x11, 0x11, 0x11, 0x12, 0x1C},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x12, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C},
	':': {0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00},
	'/': {0x01, 0x02, 0x02, 0x04, 0x08, 0x08, 0x10},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},
	'%': {0x18, 0x19, 0x02, 0x04, 0x08, 0x13, 0x03},
	'&': {0x0C, 0x12, 0x14, 0x08, 0x15, 0x12, 0x0D},
	'+': {0x00, 0x04, 0x04, 0x1F, 0x04, 0x04, 0x00},
	'(': {0x02, 0x04, 0x08, 0x08, 0x08, 0x04, 0x02},
	')': {0x08, 0x04, 0x02, 0x02, 0x02, 0x04, 0x08},
}

func drawText(img *image.RGBA, x, y int, text string, scale int, c color.RGBA) {
	if scale < 1 {
		scale = 1
	}
	cx := x
	for _, r := range strings.ToUpper(text) {
		glyph, ok := font5x7[r]
		if !ok {
			glyph = font5x7[' ']
		}
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for col := 0; col < 5; col++ {
				if (bits>>(4-col))&1 == 1 {
					fillRect(img, cx+col*scale, y+row*scale, scale, scale, c)
				}
			}
		}
		cx += 6 * scale
	}
}
