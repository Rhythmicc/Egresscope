package hwdisplay

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func sampleSnapshot(page int) Snapshot {
	return Snapshot{
		GatewayIP:     "192.168.31.2",
		DNSAddr:       "192.168.31.2",
		TailscaleIP:   "100.64.0.8",
		PanelURL:      "http://192.168.31.2:2086",
		Mode:          "RULE",
		Healthy:       true,
		TailscaleUp:   true,
		EgressLabel:   "JP TOKYO",
		EgressLatency: 46,
		RxBps:         18_450_000,
		TxBps:         2_620_000,
		RxHistory: []uint64{
			1_200_000, 1_800_000, 2_400_000, 3_100_000, 5_600_000, 9_200_000, 12_400_000, 11_000_000,
			8_500_000, 6_400_000, 7_800_000, 14_200_000, 19_800_000, 22_100_000, 17_500_000, 15_900_000,
			12_000_000, 10_400_000, 13_800_000, 16_200_000, 18_900_000, 21_400_000, 20_100_000, 18_450_000,
		},
		ActiveClients: 11,
		HealthyNodes:  138,
		TotalNodes:    145,
		MemMiB:        48.6,
		CPUPercent:    1.4,
		Uptime:        74*time.Hour + 18*time.Minute,
		Version:       "v0.4.1",
		Page:          page,
	}
}

func TestRenderAndEncodeRGB565(t *testing.T) {
	cases := []struct {
		name string
		w, h int
		page int
	}{
		{"240x240_page0", 240, 240, 0},
		{"240x240_page1", 240, 240, 1},
		{"320x170_page0", 320, 170, 0},
		{"320x170_page1", 320, 170, 1},
	}

	previewDir := os.Getenv("EGRESSCOPE_HUD_PREVIEW_DIR")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			img := RenderFrame(sampleSnapshot(tc.page), tc.w, tc.h)
			if img.Bounds().Dx() != tc.w || img.Bounds().Dy() != tc.h {
				t.Fatalf("unexpected bounds %v", img.Bounds())
			}
			rgb := EncodeRGB565BE(img)
			wantBytes := tc.w * tc.h * 2
			if len(rgb) != wantBytes {
				t.Fatalf("rgb565 len = %d, want %d", len(rgb), wantBytes)
			}
			// Verify non-blank frame (pixels vary from background).
			nonZero := 0
			for i := 0; i < len(rgb); i += 2 {
				if rgb[i] != rgb[0] || rgb[i+1] != rgb[1] {
					nonZero++
				}
			}
			if nonZero < tc.w*tc.h/10 {
				t.Fatalf("rendered frame looks mostly blank (nonZero=%d)", nonZero)
			}

			if previewDir != "" {
				if err := os.MkdirAll(previewDir, 0o755); err != nil {
					t.Fatalf("mkdir preview dir: %v", err)
				}
				outPath := filepath.Join(previewDir, "hud_"+tc.name+".png")
				f, err := os.Create(outPath)
				if err != nil {
					t.Fatalf("create png: %v", err)
				}
				defer f.Close()
				if err := png.Encode(f, img); err != nil {
					t.Fatalf("encode png: %v", err)
				}
			}
		})
	}
}

func TestParseSize(t *testing.T) {
	if w, h := ParseSize("320x170"); w != 320 || h != 170 {
		t.Fatalf("got %dx%d, want 320x170", w, h)
	}
	if w, h := ParseSize("invalid"); w != 240 || h != 240 {
		t.Fatalf("fallback got %dx%d, want 240x240", w, h)
	}
}
