package mihomoengine

import (
	"fmt"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/Rhythmicc/Egresscope/clients/core/smart"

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

// Options configures the shared embedded Mihomo engine used by both macOS and Android.
type Options struct {
	AndroidMode   bool
	SocketProtect func(fd int) bool
	SmartEngine   *smart.Engine
	AppendLog     func(source, level, msg string)
}

// Engine hosts official Mihomo in-process and injects Egresscope SmartGroups without forking Mihomo.
type Engine struct {
	mu          sync.Mutex
	tunMu       sync.Mutex
	androidMode bool
	protectFn   func(fd int) bool
	smart       *smart.Engine
	smartGroups []*SmartGroup
	appendFn    func(source, level, msg string)
	logStop     chan struct{}
	started     bool
}

// New creates a shared embedded Mihomo engine.
func New(opts Options) *Engine {
	return &Engine{
		androidMode: opts.AndroidMode,
		protectFn:   opts.SocketProtect,
		smart:       opts.SmartEngine,
		appendFn:    opts.AppendLog,
	}
}

func (e *Engine) installSocketHook() {
	if e.protectFn == nil {
		return
	}
	fn := e.protectFn
	dialer.DefaultSocketHook = func(network, address string, conn syscall.RawConn) error {
		return conn.Control(func(fd uintptr) {
			_ = fn(int(fd))
		})
	}
}

func (e *Engine) Start(coreDir, cfgPath, dataDir string) error {
	_, _, err := e.StartWithInfo(coreDir, cfgPath, dataDir)
	return err
}

// StartWithInfo starts Mihomo in-process, wraps SmartGroups, and returns the parsed controller secret and wrapped count.
func (e *Engine) StartWithInfo(coreDir, cfgPath, dataDir string) (string, int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if dataDir != "" {
		_ = os.Setenv("SAFE_PATHS", dataDir)
	}
	route.SetEmbedMode(false)
	e.installSocketHook()
	constant.SetHomeDir(coreDir)
	constant.SetConfig(cfgPath)

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return "", 0, fmt.Errorf("read rendered config: %w", err)
	}
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		return "", 0, fmt.Errorf("mihomo parse: %w", err)
	}

	groups := wrapSmartGroupsCollect(cfg, e.smart)
	e.smartGroups = groups
	wrapped := len(groups)
	hub.ApplyConfig(cfg)

	if e.androidMode && cfg.General.Tun.Enable && cfg.General.Tun.FileDescriptor > 0 && !listener.GetTunConf().Enable {
		return "", wrapped, fmt.Errorf("mihomo TUN listener failed to start on fd %d (stack=%s)", cfg.General.Tun.FileDescriptor, cfg.General.Tun.Stack)
	}

	if e.logStop == nil && e.appendFn != nil {
		stopCh := make(chan struct{})
		e.logStop = stopCh
		go e.pumpLogs(stopCh)
	}
	if wrapped > 0 && e.appendFn != nil {
		e.appendFn("smart", "info", fmt.Sprintf("activated %d Egresscope SmartGroups (algorithm=%s)", wrapped, e.smart.Snapshot().Algorithm))
	}
	e.started = true
	return strings.TrimSpace(cfg.Controller.Secret), wrapped, nil
}

func (e *Engine) Reload(cfgPath string) error {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fmt.Errorf("read rendered config: %w", err)
	}
	_, _, err = e.ReloadBytes(raw, cfgPath)
	return err
}

// ReloadBytes parses raw Mihomo YAML, wraps all SmartGroups in-place, and applies the live configuration.
func (e *Engine) ReloadBytes(raw []byte, cfgPath string) (string, int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		return "", 0, fmt.Errorf("mihomo config validation failed: %w", err)
	}

	if e.androidMode {
		// Preserve the exact live TUN config when reloading with the same Android VpnService fd
		// so listener.ReCreateTun sees tunConf.Equal(LastTunConf)==true and invokes OnReload()
		// instead of closing and trying to reopen the already-owned file descriptor (EBADF).
		e.tunMu.Lock()
		liveTun := listener.GetTunConf()
		if liveTun.Enable && liveTun.FileDescriptor > 0 && cfg.General.Tun.Enable && cfg.General.Tun.FileDescriptor == liveTun.FileDescriptor {
			cfg.General.Tun = liveTun
		}
		e.tunMu.Unlock()
	}

	groups := wrapSmartGroupsCollect(cfg, e.smart)
	e.smartGroups = groups
	wrapped := len(groups)
	if cfgPath != "" {
		constant.SetConfig(cfgPath)
	}
	hub.ApplyConfig(cfg)

	if e.androidMode && cfg.General.Tun.Enable && cfg.General.Tun.FileDescriptor > 0 && !listener.GetTunConf().Enable {
		return "", wrapped, fmt.Errorf("mihomo TUN listener failed to start on fd %d (stack=%s)", cfg.General.Tun.FileDescriptor, cfg.General.Tun.Stack)
	}
	if wrapped > 0 && e.appendFn != nil {
		e.appendFn("smart", "info", fmt.Sprintf("reloaded %d Egresscope SmartGroups", wrapped))
	}
	return strings.TrimSpace(cfg.Controller.Secret), wrapped, nil
}

// UpdateTUN attaches or detaches Mihomo's Android TUN listener directly without triggering a full
// hub.ApplyConfig reload (which would synchronously block on HTTP rule-provider initialization).
func (e *Engine) UpdateTUN(enabled bool, fd int, stack string) error {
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
	mtu := uint32(9000)
	recvMsgX := true
	if runtime.GOOS == "ios" {
		mtu = 4096
		recvMsgX = false
	}
	tunConf := LC.Tun{
		Enable:               true,
		Stack:                stackVal,
		DNSHijack:            []string{"any:53", "tcp://any:53"},
		AutoRoute:            false,
		AutoRedirect:         false,
		AutoDetectInterface:  false,
		StrictRoute:          false,
		MTU:                  mtu,
		Inet4Address:         []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")},
		Inet6Address:         []netip.Prefix{netip.MustParsePrefix("fdfe:dcba:9876::1/126")},
		RecvMsgX:             recvMsgX,
		ProcessorsPerChannel: 1,
		FileDescriptor:       fd,
	}
	listener.ReCreateTun(tunConf, tunnel.Tunnel)
	if !listener.GetTunConf().Enable {
		return fmt.Errorf("mihomo TUN listener failed to start on fd %d (stack=%s)", fd, stackVal)
	}
	return nil
}

// SyncSmartHealth refreshes live Mihomo proxy alive/delay status into the Smart Engine for all wrapped groups.
func (e *Engine) SyncSmartHealth() {
	e.mu.Lock()
	groups := make([]*SmartGroup, len(e.smartGroups))
	copy(groups, e.smartGroups)
	e.mu.Unlock()
	for _, sg := range groups {
		sg.SyncLiveHealth()
	}
}

func (e *Engine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.logStop != nil {
		close(e.logStop)
		e.logStop = nil
	}
	e.smartGroups = nil
	if e.started {
		executor.Shutdown()
		e.started = false
	}
	if e.smart != nil {
		_ = e.smart.SaveNow()
	}
	return nil
}

func (e *Engine) Version() string {
	v := strings.TrimSpace(constant.Version)
	if v == "" || v == "unknown version" {
		return "v1.19.34"
	}
	return v
}

func (e *Engine) pumpLogs(stopCh <-chan struct{}) {
	sub := mlog.Subscribe()
	defer mlog.UnSubscribe(sub)

	for {
		select {
		case <-stopCh:
			return
		case evt, ok := <-sub:
			if !ok {
				return
			}
			level := "info"
			switch evt.LogLevel {
			case mlog.ERROR:
				level = "error"
			case mlog.WARNING:
				level = "warning"
			case mlog.DEBUG:
				level = "debug"
			}
			if e.appendFn != nil {
				e.appendFn("mihomo", level, evt.Payload)
			}
		}
	}
}
