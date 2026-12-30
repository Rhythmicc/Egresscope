//go:build !linux

package hwdisplay

import (
	"context"
	"log"
)

// Runner is a no-op stub on non-Linux hosts so macOS/Windows builds remain clean and lightweight.
type Runner struct {
	cfg Config
}

func NewRunner(cfg Config, _ func(page int) Snapshot) *Runner {
	return &Runner{cfg: cfg}
}

func (r *Runner) Start(_ context.Context) error {
	if r.cfg.Enable {
		log.Printf("[hwdisplay] onboard ST7789V display is Linux-only (skipping on this OS)")
	}
	return nil
}
