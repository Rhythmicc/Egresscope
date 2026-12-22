package main

import (
	"fmt"
	"net/netip"
	"os"
	"strings"
	"sync"
	"syscall"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/hub/route"
	"github.com/metacubex/mihomo/listener"
	LC "github.com/metacubex/mihomo/listener/config"
	mlog "github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
)

// SocketProtectFunc is invoked for every outbound socket created by Mihomo so Android VpnService.protect(fd) can exempt it.
type SocketProtectFunc func(fd int) bool

var (
	protectMu sync.RWMutex
	protectFn SocketProtectFunc
)

// SetSocketProtectFunc registers the Android VpnService socket protector callback.
func SetSocketProtectFunc(fn SocketProtectFunc) {
	protectMu.Lock()
	protectFn = fn
	protectMu.Unlock()
}

func invokeSocketProtect(fd int) bool {
	protectMu.RLock()
	fn := protectFn
	protectMu.RUnlock()
	if fn == nil {
		return true
	}
	return fn(fd)
}

func installMihomoSocketHook() {
	dialer.DefaultSocketHook = func(network, address string, conn syscall.RawConn) error {
		return conn.Control(func(fd uintptr) {
			_ = invokeSocketProtect(int(fd))
		})
	}
}

// MihomoEmbeddedEngine implements clients/core/core.EmbeddedEngine in-process for Android.
type MihomoEmbeddedEngine struct {
	mu       sync.Mutex
	tunMu    sync.Mutex
	appendFn func(source, level, msg string)
	logStop  chan struct{}
	started  bool
}

// NewMihomoEmbeddedEngine creates an in-process Mihomo engine bridged to Manager.AppendLog.
func NewMihomoEmbeddedEngine(appendFn func(source, level, msg string)) *MihomoEmbeddedEngine {
	return &MihomoEmbeddedEngine{appendFn: appendFn}
}

func (e *MihomoEmbeddedEngine) Start(coreDir, cfgPath, dataDir string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if dataDir != "" {
		_ = os.Setenv("SAFE_PATHS", dataDir)
	}
	route.SetEmbedMode(false)
	installMihomoSocketHook()
	constant.SetHomeDir(coreDir)
	constant.SetConfig(cfgPath)

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fmt.Errorf("read rendered config: %w", err)
	}
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		return fmt.Errorf("mihomo parse: %w", err)
	}
	hub.ApplyConfig(cfg)
	if cfg.General.Tun.Enable && cfg.General.Tun.FileDescriptor > 0 && !listener.GetTunConf().Enable {
		return fmt.Errorf("mihomo TUN listener failed to start on fd %d (stack=%s)", cfg.General.Tun.FileDescriptor, cfg.General.Tun.Stack)
	}

	if e.logStop == nil && e.appendFn != nil {
		stopCh := make(chan struct{})
		e.logStop = stopCh
		go e.pumpLogs(stopCh)
	}
	e.started = true
	return nil
}

func (e *MihomoEmbeddedEngine) Reload(cfgPath string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fmt.Errorf("read rendered config: %w", err)
	}
	// Parse and validate BEFORE touching live Mihomo state so invalid rules roll back cleanly.
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		return fmt.Errorf("mihomo config validation failed: %w", err)
	}
	// Preserve the exact live TUN config when reloading with the same Android VpnService fd
	// so listener.ReCreateTun sees tunConf.Equal(LastTunConf)==true and invokes OnReload()
	// instead of closing and trying to reopen the already-owned file descriptor (EBADF).
	e.tunMu.Lock()
	liveTun := listener.GetTunConf()
	if liveTun.Enable && liveTun.FileDescriptor > 0 && cfg.General.Tun.Enable && cfg.General.Tun.FileDescriptor == liveTun.FileDescriptor {
		cfg.General.Tun = liveTun
	}
	e.tunMu.Unlock()

	constant.SetConfig(cfgPath)
	hub.ApplyConfig(cfg)
	if cfg.General.Tun.Enable && cfg.General.Tun.FileDescriptor > 0 && !listener.GetTunConf().Enable {
		return fmt.Errorf("mihomo TUN listener failed to start on fd %d (stack=%s)", cfg.General.Tun.FileDescriptor, cfg.General.Tun.Stack)
	}
	return nil
}

// UpdateTUN attaches or detaches Mihomo's TUN listener directly without triggering a full
// hub.ApplyConfig reload (which would synchronously block on HTTP rule-provider initialization).
func (e *MihomoEmbeddedEngine) UpdateTUN(enabled bool, fd int, stack string) error {
	e.tunMu.Lock()
	defer e.tunMu.Unlock()

	if !enabled || fd <= 0 {
		listener.ReCreateTun(LC.Tun{Enable: false}, tunnel.Tunnel)
		return nil
	}

	stackVal := constant.TunGvisor
	if parsed, ok := constant.StackTypeMapping[strings.ToLower(strings.TrimSpace(stack))]; ok {
		stackVal = parsed
	}
	tunConf := LC.Tun{
		Enable:               true,
		Stack:                stackVal,
		DNSHijack:            []string{"any:53", "tcp://any:53"},
		AutoRoute:            false,
		AutoRedirect:         false,
		AutoDetectInterface:  false,
		StrictRoute:          false,
		MTU:                  9000,
		Inet4Address:         []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")},
		Inet6Address:         []netip.Prefix{netip.MustParsePrefix("fdfe:dcba:9876::1/126")},
		RecvMsgX:             true,
		ProcessorsPerChannel: 1,
		FileDescriptor:       fd,
	}
	listener.ReCreateTun(tunConf, tunnel.Tunnel)
	if !listener.GetTunConf().Enable {
		return fmt.Errorf("mihomo TUN listener failed to start on fd %d (stack=%s)", fd, stackVal)
	}
	return nil
}

func (e *MihomoEmbeddedEngine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.logStop != nil {
		close(e.logStop)
		e.logStop = nil
	}
	if e.started {
		executor.Shutdown()
		e.started = false
	}
	return nil
}

func (e *MihomoEmbeddedEngine) Version() string {
	v := strings.TrimSpace(constant.Version)
	if v == "" || v == "unknown version" {
		return "v1.19.34"
	}
	return v
}

func (e *MihomoEmbeddedEngine) pumpLogs(stopCh <-chan struct{}) {
	sub := mlog.Subscribe()
	defer mlog.UnSubscribe(sub)

	for {
		select {
		case <-stopCh:
			return
		case ev, ok := <-sub:
			if !ok {
				return
			}
			level := strings.ToLower(strings.TrimSpace(ev.LogLevel.String()))
			if level == "" {
				level = "info"
			}
			e.appendFn("mihomo", level, ev.Payload)
		}
	}
}
