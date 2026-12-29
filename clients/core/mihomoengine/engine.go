package mihomoengine

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/smart"

	"github.com/metacubex/mihomo/common/utils"
	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/resolver"
	mconfig "github.com/metacubex/mihomo/config"
	"github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/hub/route"
	"github.com/metacubex/mihomo/listener"
	LC "github.com/metacubex/mihomo/listener/config"
	mlog "github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

// Options configures the shared embedded Mihomo engine used by both macOS and Android.
type Options struct {
	AndroidMode   bool
	SocketProtect func(fd int) bool
	SmartEngine   *smart.Engine
	ICMPForwarder ICMPForwarder
	AppendLog     func(source, level, msg string)
}

// Engine hosts official Mihomo in-process and injects Egresscope SmartGroups without forking Mihomo.
type Engine struct {
	mu          sync.Mutex
	tunMu       sync.Mutex
	androidMode bool
	protectFn   func(fd int) bool
	smart       *smart.Engine
	icmpFwd     ICMPForwarder
	managedTUN   *managedTUN
	smartGroups  []*SmartGroup
	warmupCancel context.CancelFunc
	appendFn     func(source, level, msg string)
	logStop      chan struct{}
	started      bool
}

// New creates a shared embedded Mihomo engine.
func New(opts Options) *Engine {
	return &Engine{
		androidMode: opts.AndroidMode,
		protectFn:   opts.SocketProtect,
		smart:       opts.SmartEngine,
		icmpFwd:     opts.ICMPForwarder,
		appendFn:    opts.AppendLog,
	}
}

// SetICMPForwarder updates the Tailscale ICMP forwarder used by the managed TUN listener.
func (e *Engine) SetICMPForwarder(fwd ICMPForwarder) {
	e.tunMu.Lock()
	e.icmpFwd = fwd
	e.tunMu.Unlock()
}

// TUNActive reports whether the embedded managed TUN interface is actually open and running.
func (e *Engine) TUNActive() bool {
	e.tunMu.Lock()
	defer e.tunMu.Unlock()
	return e.managedTUN != nil
}

// TUNDeviceName returns the live OS TUN device name (e.g. "utun5") when active.
func (e *Engine) TUNDeviceName() string {
	e.tunMu.Lock()
	defer e.tunMu.Unlock()
	if e.managedTUN == nil {
		return ""
	}
	return e.managedTUN.DeviceName()
}

func (e *Engine) reconcileManagedTUN(tunConf LC.Tun) error {
	tunConf.Sort()
	e.tunMu.Lock()
	defer e.tunMu.Unlock()

	if !tunConf.Enable {
		if e.managedTUN != nil {
			_ = e.managedTUN.Close()
			e.managedTUN = nil
		}
		listener.LastTunConf = LC.Tun{Enable: false}
		return nil
	}

	if e.managedTUN != nil && e.managedTUN.conf.Equal(tunConf) {
		e.managedTUN.OnReload()
		listener.LastTunConf = tunConf
		return nil
	}

	if e.managedTUN != nil {
		_ = e.managedTUN.Close()
		e.managedTUN = nil
	}

	lister, err := newManagedTUN(tunConf, tunnel.Tunnel, e.icmpFwd)
	if err != nil {
		listener.LastTunConf = LC.Tun{Enable: false}
		mlog.Errorln("Start TUN listening error: %s", err.Error())
		return fmt.Errorf("start TUN listener: %w", err)
	}
	e.managedTUN = lister
	listener.LastTunConf = lister.conf
	mlog.Infoln("[TUN] Tun adapter listening at: %s", lister.Address())
	return nil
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
	cfg, err := parseConfigWithDefaults(raw)
	if err != nil {
		return "", 0, fmt.Errorf("mihomo parse: %w", err)
	}

	groups := wrapSmartGroupsCollect(cfg, e.smart)
	e.smartGroups = groups
	wrapped := len(groups)

	// Start logs before ApplyConfig/TUN so any TUN startup diagnostics are captured.
	if e.logStop == nil && e.appendFn != nil {
		stopCh := make(chan struct{})
		e.logStop = stopCh
		go e.pumpLogs(stopCh)
	}

	desiredTUN := cfg.General.Tun
	cfg.General.Tun = LC.Tun{Enable: false}
	hub.ApplyConfig(cfg)

	if err := e.reconcileManagedTUN(desiredTUN); err != nil {
		return "", wrapped, err
	}

	if wrapped > 0 {
		if e.appendFn != nil {
			e.appendFn("smart", "info", fmt.Sprintf("activated %d Egresscope SmartGroups (algorithm=%s)", wrapped, e.smart.Snapshot().Algorithm))
		}
		e.scheduleWarmupLocked(1500 * time.Millisecond)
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

	cfg, err := parseConfigWithDefaults(raw)
	if err != nil {
		return "", 0, fmt.Errorf("mihomo config validation failed: %w", err)
	}

	if e.androidMode {
		// Preserve the exact live TUN config when reloading with the same Android VpnService / iOS PacketTunnel fd
		// so reconcileManagedTUN invokes OnReload() instead of closing and reopening the already-owned fd (EBADF).
		e.tunMu.Lock()
		if e.managedTUN != nil && cfg.General.Tun.Enable && cfg.General.Tun.FileDescriptor > 0 &&
			cfg.General.Tun.FileDescriptor == e.managedTUN.conf.FileDescriptor {
			cfg.General.Tun = e.managedTUN.conf
		}
		e.tunMu.Unlock()
	}

	groups := wrapSmartGroupsCollect(cfg, e.smart)
	e.smartGroups = groups
	wrapped := len(groups)
	if cfgPath != "" {
		constant.SetConfig(cfgPath)
	}
	desiredTUN := cfg.General.Tun
	cfg.General.Tun = LC.Tun{Enable: false}
	hub.ApplyConfig(cfg)

	if err := e.reconcileManagedTUN(desiredTUN); err != nil {
		return "", wrapped, err
	}
	if wrapped > 0 {
		if e.appendFn != nil {
			e.appendFn("smart", "info", fmt.Sprintf("reloaded %d Egresscope SmartGroups", wrapped))
		}
		e.scheduleWarmupLocked(1500 * time.Millisecond)
	}
	return strings.TrimSpace(cfg.Controller.Secret), wrapped, nil
}

// UpdateTUN attaches or detaches Mihomo's Android/iOS TUN listener directly without triggering a full
// hub.ApplyConfig reload (which would synchronously block on HTTP rule-provider initialization).
func (e *Engine) UpdateTUN(enabled bool, fd int, stack string) error {
	if !enabled || fd <= 0 {
		return e.reconcileManagedTUN(LC.Tun{Enable: false})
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
	return e.reconcileManagedTUN(tunConf)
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

func (e *Engine) scheduleWarmupLocked(delay time.Duration) {
	if e.warmupCancel != nil {
		e.warmupCancel()
		e.warmupCancel = nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.warmupCancel = cancel
	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		e.WarmupSmartGroups(ctx, true)
	}()
}

// WarmupSmartGroups probes SmartGroups with bounded concurrency so lazy: true groups
// have verified health data instead of locking onto unverified cold-start nodes.
func (e *Engine) WarmupSmartGroups(ctx context.Context, onlyUntested bool) {
	e.mu.Lock()
	groups := make([]*SmartGroup, len(e.smartGroups))
	copy(groups, e.smartGroups)
	e.mu.Unlock()
	if len(groups) == 0 {
		return
	}

	sem := make(chan struct{}, 2)
	var wg sync.WaitGroup
	for _, sg := range groups {
		if sg == nil {
			continue
		}
		if onlyUntested {
			tested := false
			for _, p := range sg.ProxyGroup.Proxies() {
				if alive, delay := probeProxyHealth(p, sg.testURL); alive && delay > 0 {
					tested = true
					break
				}
			}
			if tested {
				continue
			}
		}
		wg.Add(1)
		go func(group *SmartGroup) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			gCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			_, _ = group.URLTest(gCtx, group.testURL, utils.IntRanges[uint16]{})
		}(sg)
	}
	wg.Wait()
}

// FlushNetworkState clears DNS cache, resets resolver connections, and closes live tracked sessions.
func (e *Engine) FlushNetworkState() {
	resolver.ClearCache()
	resolver.ResetConnection()
	if statistic.DefaultManager != nil {
		statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
			_ = c.Close()
			return true
		})
	}
}

// SetSuspended toggles Mihomo's tunnel suspend state for Android Doze / screen-off lifecycle.
func (e *Engine) SetSuspended(suspended bool) {
	if suspended {
		tunnel.OnSuspend()
		return
	}
	tunnel.OnRunning()
	e.FlushNetworkState()
}

func (e *Engine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.warmupCancel != nil {
		e.warmupCancel()
		e.warmupCancel = nil
	}
	_ = e.reconcileManagedTUN(LC.Tun{Enable: false})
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

func parseOptionalPositiveInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case uint64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func isTruthyProxyOpt(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		switch strings.ToLower(strings.TrimSpace(b)) {
		case "1", "true", "yes", "on":
			return true
		}
	}
	return false
}

// normalizeAnyTLSProxyMap clamps AnyTLS idle-session pooling parameters into the safe 6–8s window
// (Mihomo v1.19.34 resets values <= 5 back to 30s) so legacy configs on disk immediately avoid
// zombie idle TLS sessions without requiring a manual subscription re-fetch.
func normalizeAnyTLSProxyMap(p map[string]any) {
	if p == nil {
		return
	}
	if !strings.EqualFold(strings.TrimSpace(fmt.Sprint(p["type"])), "anytls") {
		return
	}
	if isTruthyProxyOpt(p["disable-reuse"]) {
		return
	}
	checkInt := parseOptionalPositiveInt(p["idle-session-check-interval"])
	if checkInt <= 5 || checkInt > 8 {
		checkInt = 6
	}
	timeoutInt := parseOptionalPositiveInt(p["idle-session-timeout"])
	if timeoutInt <= 5 || timeoutInt > 8 {
		timeoutInt = 8
	}
	p["idle-session-check-interval"] = checkInt
	p["idle-session-timeout"] = timeoutInt
	p["min-idle-session"] = 0
}

func parseConfigWithDefaults(raw []byte) (*mconfig.Config, error) {
	rawCfg, err := mconfig.UnmarshalRawConfig(raw)
	if err != nil {
		return nil, err
	}
	for _, p := range rawCfg.Proxy {
		normalizeAnyTLSProxyMap(p)
	}
	return mconfig.ParseRawConfig(rawCfg)
}
