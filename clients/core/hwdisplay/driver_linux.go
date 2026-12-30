//go:build linux

package hwdisplay

import (
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Linux spidev ioctl constants (architecture-independent on arm64/amd64 Linux).
const (
	spiIOCWrMode        = 0x40016B01
	spiIOCWrBitsPerWord = 0x40016B03
	spiIOCWrMaxSpeedHz  = 0x40046B04
	spiIOCMessage1      = 0x40206B00
)

type spiIOCTransfer struct {
	txBuf       uint64
	rxBuf       uint64
	len         uint32
	speedHz     uint32
	delayUsecs  uint16
	bitsPerWord uint8
	csChange    uint8
	txNBits     uint8
	rxNBits     uint8
	wordDelay   uint8
	pad         uint8
}

// Runner drives the onboard ST7789V display via Linux framebuffer (/dev/fb*)
// or raw SPI (/dev/spidev*), with optional PWM0 backlight & SW4 GPIO key toggle.
type Runner struct {
	cfg      Config
	provider func(page int) Snapshot
	page     atomic.Int32
}

// NewRunner creates an onboard hardware HUD runner.
func NewRunner(cfg Config, provider func(page int) Snapshot) *Runner {
	if cfg.Width <= 0 || cfg.Height <= 0 {
		cfg.Width, cfg.Height = 240, 240
	}
	if cfg.Interval <= 0 {
		cfg.Interval = time.Second
	}
	if cfg.Brightness <= 0 || cfg.Brightness > 100 {
		cfg.Brightness = 85
	}
	if cfg.DevicePath == "" {
		cfg.DevicePath = "/dev/fb0"
	}
	return &Runner{cfg: cfg, provider: provider}
}

// Start launches the HUD refresh loop and optional SW4 button listener until ctx cancels.
func (r *Runner) Start(ctx context.Context) error {
	if !r.cfg.Enable {
		return nil
	}
	if r.cfg.PWMPath != "" {
		_ = setPWMBrightness(r.cfg.PWMPath, r.cfg.Brightness)
	}
	if r.cfg.KeyEvent != "" {
		go r.watchKeyEvent(ctx, r.cfg.KeyEvent)
	}

	go func() {
		ticker := time.NewTicker(r.cfg.Interval)
		defer ticker.Stop()

		var lastErr string
		renderOnce := func() {
			snap := r.provider(int(r.page.Load()))
			snap.Page = int(r.page.Load())
			frame := RenderFrame(snap, r.cfg.Width, r.cfg.Height)
			buf := EncodeRGB565BE(frame)
			if err := r.flush(buf); err != nil {
				if err.Error() != lastErr {
					log.Printf("[hwdisplay] flush %s: %v", r.cfg.DevicePath, err)
					lastErr = err.Error()
				}
			} else {
				lastErr = ""
			}
		}

		renderOnce()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				renderOnce()
			}
		}
	}()
	return nil
}

func (r *Runner) flush(rgb565 []byte) error {
	if strings.HasPrefix(r.cfg.DevicePath, "/dev/spidev") {
		return flushRawSPI(r.cfg.DevicePath, rgb565)
	}
	// Default: Linux fbdev (/dev/fb0) created by panel-mipi-dbi / fb_st7789v DT overlay.
	f, err := os.OpenFile(r.cfg.DevicePath, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteAt(rgb565, 0)
	return err
}

func flushRawSPI(dev string, payload []byte) error {
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	mode := uint8(0)
	bpw := uint8(8)
	speed := uint32(40_000_000)
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), spiIOCWrMode, uintptr(unsafe.Pointer(&mode)))
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), spiIOCWrBitsPerWord, uintptr(unsafe.Pointer(&bpw)))
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), spiIOCWrMaxSpeedHz, uintptr(unsafe.Pointer(&speed)))

	const chunk = 4096
	for off := 0; off < len(payload); off += chunk {
		end := off + chunk
		if end > len(payload) {
			end = len(payload)
		}
		seg := payload[off:end]
		tr := spiIOCTransfer{
			txBuf:       uint64(uintptr(unsafe.Pointer(&seg[0]))),
			len:         uint32(len(seg)),
			speedHz:     speed,
			bitsPerWord: bpw,
		}
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), spiIOCMessage1, uintptr(unsafe.Pointer(&tr)))
		if errno != 0 {
			return fmt.Errorf("spidev transfer failed: %w", errno)
		}
	}
	return nil
}

// watchKeyEvent listens for Linux input_event presses from SW4 (GPIO3_C7 KEY_PROG1) to toggle pages.
func (r *Runner) watchKeyEvent(ctx context.Context, path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	go func() {
		<-ctx.Done()
		_ = f.Close()
	}()

	// 64-bit Linux struct input_event = 24 bytes: sec(8) + usec(8) + type(2) + code(2) + value(4).
	buf := make([]byte, 24)
	for {
		n, err := f.Read(buf)
		if err != nil || n < 24 {
			return
		}
		evType := binary.LittleEndian.Uint16(buf[16:18])
		evVal := int32(binary.LittleEndian.Uint32(buf[20:24]))
		if evType == 1 && evVal == 1 { // EV_KEY press
			r.page.Add(1)
		}
	}
}

func setPWMBrightness(pwmDir string, percent int) error {
	const periodNs = 50000 // 20 kHz flicker-free PWM0_M0 backlight
	if percent < 5 {
		percent = 5
	}
	if percent > 100 {
		percent = 100
	}
	duty := periodNs * percent / 100
	_ = os.WriteFile(filepath.Join(pwmDir, "period"), []byte(strconv.Itoa(periodNs)), 0o644)
	_ = os.WriteFile(filepath.Join(pwmDir, "duty_cycle"), []byte(strconv.Itoa(duty)), 0o644)
	return os.WriteFile(filepath.Join(pwmDir, "enable"), []byte("1"), 0o644)
}
