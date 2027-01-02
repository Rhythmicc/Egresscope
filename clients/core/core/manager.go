package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"
	"github.com/Rhythmicc/Egresscope/clients/core/tailscale"
)

const (
	maxLogLines = 500

	// DefaultGeoIPURL is Mihomo's default geoip.metadb upstream release asset.
	DefaultGeoIPURL = "https://github.com/MetaCubeX/meta-rules-dat/releases/latest/download/geoip.metadb"
	// MaxGeoIPBytes caps imported or downloaded geoip.metadb payloads at 64 MiB.
	MaxGeoIPBytes = 64 << 20
	geoIPSource   = "MetaCubeX/meta-rules-dat"
)

var mmdbMetadataMarker = []byte("\xab\xcd\xefMaxMind.com")

// GeoIPStatus describes the on-disk geoip.metadb state and Mihomo auto-update preferences.
type GeoIPStatus struct {
	Available         bool       `json:"available"`
	FileName          string     `json:"fileName"`
	Path              string     `json:"path"`
	Size              int64      `json:"size"`
	UpdatedAt         *time.Time `json:"updatedAt,omitempty"`
	Source            string     `json:"source"`
	GeoAutoUpdate     bool       `json:"geoAutoUpdate"`
	GeoUpdateInterval int        `json:"geoUpdateInterval"`
}

// LogEntry represents one log line emitted by Mihomo or egresscoped.
type LogEntry struct {
	Seq       uint64    `json:"seq"`
	Timestamp time.Time `json:"timestamp"`
	Source    string    `json:"source"`
	Level     string    `json:"level"`
	Message   string    `json:"message"`
}

// TailscaleRuntime describes the full live Tailscale mesh state exposed by egresscoped.
type TailscaleRuntime = tailscale.RuntimeStatus

// MeshPeer represents either the local node or a peer in the joined tailnet.
type MeshPeer = tailscale.MeshPeer

// TailscalePingResult reports the path and latency returned by LocalClient.Ping.
type TailscalePingResult = tailscale.PingResult

// RuntimeStatus summarizes Mihomo supervisor state.
type RuntimeStatus struct {
	Running                bool
	ProxyRunning           bool
	CoreVersion            string
	PID                    int
	LastError              string
	StartedAt              *time.Time
	TUNKnown               bool
	TUNActive              bool
	TUNDevice              string
	TUNScope               string
	GatewayActive          bool
	ExternalTailscale      bool
	ExternalTailscaleIface string
}

// EmbeddedEngine allows hosting Mihomo in-process (e.g. inside an Android JNI shared library)
// instead of spawning an external mihomo child process.
type EmbeddedEngine interface {
	Start(coreDir, cfgPath, dataDir string) error
	Reload(cfgPath string) error
	UpdateTUN(enabled bool, fd int, stack string) error
	Stop() error
	Version() string
}

// Manager supervises the Mihomo core child process (or embedded engine), renders runtime configs, and buffers logs.
type Manager struct {
	store         *config.Store
	sourceCoreDir string
	ownerUID      int
	ownerGID      int
	client        *Client

	mu                sync.Mutex
	embedded          EmbeddedEngine
	androidMode       bool
	privileged        bool
	tunScope          string
	masterTunFD       int
	activeTunFD       int
	activeTunDev      uint64
	activeTunIno      uint64
	activeTunHasStat  bool
	activeTunStack    string
	cmd               *exec.Cmd
	doneCh            chan struct{}
	trafficCancel     context.CancelFunc
	running           bool
	stopping          bool
	lastError         string
	coreVersion       string
	pid               int
	startedAt         time.Time
	appliedSettings        config.Settings
	appliedTSUpstream      string
	externalTailscale      bool
	externalTailscaleIface string

	ts                *tailscale.Service
	resolverMgr       *tailscale.ResolverManager
	gateway           *gatewayController
	devices           *deviceTracker
	smart             *smart.Engine
	tsUpstreamPort    int
	routesReloadMu    sync.Mutex
	routesReloadTimer *time.Timer

	diagMu           sync.Mutex
	egressCache      EgressInfo
	egressProbing    bool
	servicesCache    ServiceProbesSnapshot
	servicesProbing  bool

	logMu  sync.RWMutex
	logSeq uint64
	logs   []LogEntry

	geoMu    sync.Mutex
	geoIPURL string
}

// NewManager creates a core process supervisor.
func NewManager(store *config.Store, sourceCoreDir string, ownerUID, ownerGID int) *Manager {
	st := store.GetState()
	m := &Manager{
		store:         store,
		sourceCoreDir: strings.TrimSpace(sourceCoreDir),
		ownerUID:      ownerUID,
		ownerGID:      ownerGID,
		client:        NewClient(st.Settings.ControllerAddr, st.ControllerSecret),
		logs:          make([]LogEntry, 0, maxLogLines),
		geoIPURL:      DefaultGeoIPURL,
	}
	m.ts = tailscale.NewService(store, m.AppendLog, m.handleTailscaleRoutesChanged)
	m.resolverMgr = tailscale.NewResolverManager(tailscale.DefaultResolverDir, m.AppendLog)
	m.gateway = newGatewayController(m.AppendLog)
	m.devices = newDeviceTracker()
	m.smart = smart.NewEngine(smart.EngineOptions{
		StatePath: filepath.Join(store.DataDir(), "smart_state.json"),
	})
	return m
}

// SmartEngine returns the shared in-process online Smart Routing Engine.
func (m *Manager) SmartEngine() *smart.Engine {
	return m.smart
}

// TailscaleService returns the in-process Tailscale service (also satisfies mihomoengine.ICMPForwarder).
func (m *Manager) TailscaleService() *tailscale.Service {
	return m.ts
}

// SmartStatus returns the live smart routing observability snapshot.
func (m *Manager) SmartStatus() smart.StatusSnapshot {
	if m.smart == nil {
		return smart.StatusSnapshot{Groups: []smart.GroupSnapshot{}}
	}
	m.mu.Lock()
	emb := m.embedded
	m.mu.Unlock()
	if syncer, ok := emb.(interface{ SyncSmartHealth() }); ok {
		syncer.SyncSmartHealth()
	}
	return m.smart.Snapshot()
}

// ResetSmart clears learned smart routing metrics for one group (or all groups if empty).
func (m *Manager) ResetSmart(group string) error {
	if m.smart == nil {
		return nil
	}
	return m.smart.Reset(group)
}

// SmartTelemetry returns the desensitized smart routing telemetry ring buffer.
func (m *Manager) SmartTelemetry() []smart.TelemetryRecord {
	if m.smart == nil {
		return []smart.TelemetryRecord{}
	}
	return m.smart.ExportTelemetry()
}

// SetGeoIPURL overrides the upstream download URL used by UpdateGeoIP fallback (primarily for tests).
func (m *Manager) SetGeoIPURL(rawURL string) {
	m.geoMu.Lock()
	defer m.geoMu.Unlock()
	if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
		m.geoIPURL = trimmed
	}
}

// SetEmbeddedEngine attaches an in-process Mihomo engine (used by both macOS and Android).
// Android callers should additionally call SetAndroidMode(true) for VpnService TUN FD rendering.
func (m *Manager) SetEmbeddedEngine(engine EmbeddedEngine) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.embedded = engine
	if engine != nil && strings.TrimSpace(m.coreVersion) == "" {
		if v := strings.TrimSpace(engine.Version()); v != "" {
			m.coreVersion = v
		}
	}
}

// SetAndroidMode toggles Android-specific config rendering (TUN file-descriptor mode and non-system DNS).
func (m *Manager) SetAndroidMode(enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.androidMode = enabled
}

// SetPrivileged records whether the daemon is running with root/LaunchDaemon privileges
// so Tailscale can automatically open a scoped utun and manage /etc/resolver on macOS.
func (m *Manager) SetPrivileged(privileged bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.privileged = privileged
}

// TUNFD returns the currently active duplicated TUN file descriptor (0 when inactive).
func (m *Manager) TUNFD() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeTunFD
}

func closeIfSameFD(fd int, hasStat bool, dev, ino uint64) {
	if fd <= 0 {
		return
	}
	if !hasStat {
		return
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		// Already closed (EBADF).
		return
	}
	if uint64(st.Dev) == dev && uint64(st.Ino) == ino {
		_ = syscall.Close(fd)
	}
}

// SetTUNFD duplicates the Android VpnService master file descriptor and activates Mihomo TUN in-place.
func (m *Manager) SetTUNFD(ctx context.Context, masterFD int) error {
	if masterFD <= 0 {
		return errors.New("invalid tun file descriptor")
	}

	var masterStat syscall.Stat_t
	hasStat := syscall.Fstat(masterFD, &masterStat) == nil
	dev, ino := uint64(masterStat.Dev), uint64(masterStat.Ino)

	dupFD, err := syscall.Dup(masterFD)
	if err != nil {
		return fmt.Errorf("dup tun fd: %w", err)
	}
	st := m.store.GetState()
	m.mu.Lock()
	prevDupFD := m.activeTunFD
	prevHasStat := m.activeTunHasStat
	prevDev := m.activeTunDev
	prevIno := m.activeTunIno
	m.masterTunFD = masterFD
	m.activeTunFD = dupFD
	m.activeTunDev = dev
	m.activeTunIno = ino
	m.activeTunHasStat = hasStat
	m.activeTunStack = st.Settings.TUNStack
	wasRunning := m.running
	embedded := m.embedded
	m.mu.Unlock()

	var applyErr error
	if !wasRunning {
		applyErr = m.Start(ctx)
	} else if embedded != nil {
		// Fast-path: attach TUN directly via listener.ReCreateTun without blocking on full RuleProviders reload.
		if _, writeErr := m.RenderAndWriteConfig(st); writeErr != nil {
			applyErr = writeErr
		} else if err := embedded.UpdateTUN(true, dupFD, st.Settings.TUNStack); err != nil {
			applyErr = err
		} else {
			m.mu.Lock()
			m.appliedSettings = st.Settings
			m.mu.Unlock()
			m.InvalidateDiagnosticsCache()
			m.AppendLog("daemon", "info", fmt.Sprintf("attached embedded mihomo TUN (tunFD=%d, stack=%s)", dupFD, st.Settings.TUNStack))
		}
	} else {
		applyErr = m.reloadEmbeddedOrController(ctx, st, true)
	}

	// Ensure any previous duplicated TUN fd was released if Mihomo did not close it.
	if prevDupFD > 0 && prevDupFD != dupFD {
		closeIfSameFD(prevDupFD, prevHasStat, prevDev, prevIno)
	}

	if applyErr != nil {
		m.mu.Lock()
		m.masterTunFD = 0
		m.activeTunFD = 0
		m.activeTunHasStat = false
		m.mu.Unlock()
		closeIfSameFD(dupFD, hasStat, dev, ino)
		return applyErr
	}
	return nil
}

// ClearTUNFD detaches the Android TUN file descriptor cleanly before VpnService closes its ParcelFileDescriptor.
func (m *Manager) ClearTUNFD(ctx context.Context) error {
	m.mu.Lock()
	oldDupFD := m.activeTunFD
	oldHasStat := m.activeTunHasStat
	oldDev := m.activeTunDev
	oldIno := m.activeTunIno
	m.masterTunFD = 0
	m.activeTunFD = 0
	m.activeTunHasStat = false
	wasRunning := m.running
	embedded := m.embedded
	androidMode := m.androidMode
	m.mu.Unlock()

	var err error
	if wasRunning {
		st := m.store.GetState()
		if embedded != nil {
			// Fast-path: close Mihomo TUN listener immediately (<1ms) without waiting on RuleProviders reload
			// or disk config re-rendering during Android VpnService teardown.
			err = embedded.UpdateTUN(false, 0, "")
			if !androidMode {
				if _, writeErr := m.RenderAndWriteConfig(st); writeErr != nil && err == nil {
					err = writeErr
				}
			}
			m.mu.Lock()
			m.appliedSettings = st.Settings
			m.mu.Unlock()
			m.InvalidateDiagnosticsCache()
			m.AppendLog("daemon", "info", "detached embedded mihomo TUN")
		} else {
			err = m.reloadEmbeddedOrController(ctx, st, true)
		}
	}
	// Guarantee zero leaked /dev/tun fd even if Mihomo never took ownership of oldDupFD.
	closeIfSameFD(oldDupFD, oldHasStat, oldDev, oldIno)
	return err
}

// Client returns the Mihomo REST API client.
func (m *Manager) Client() *Client {
	return m.client
}

// Status returns a snapshot of the Mihomo process status.
func (m *Manager) Status() RuntimeStatus {
	m.mu.Lock()
	embedded := m.embedded
	running := m.running
	coreVersion := m.coreVersion
	pid := m.pid
	lastError := m.lastError
	startedAtTime := m.startedAt
	extTS := m.externalTailscale
	extTSIface := m.externalTailscaleIface
	tunScope := m.tunScope
	m.mu.Unlock()

	var startedAt *time.Time
	if running && !startedAtTime.IsZero() {
		t := startedAtTime.UTC()
		startedAt = &t
	}
	if !running {
		tunScope = config.TUNScopeNone
	}
	if coreVersion == "" && embedded != nil {
		coreVersion = strings.TrimSpace(embedded.Version())
	}
	st := RuntimeStatus{
		Running:                running,
		ProxyRunning:           running && m.store.GetState().Settings.ProxyEnabled,
		CoreVersion:            coreVersion,
		PID:                    pid,
		LastError:              lastError,
		StartedAt:              startedAt,
		TUNScope:               tunScope,
		ExternalTailscale:      extTS,
		ExternalTailscaleIface: extTSIface,
	}
	if embedded != nil {
		st.TUNKnown = true
		if reporter, ok := embedded.(interface {
			TUNActive() bool
			TUNDeviceName() string
		}); ok {
			st.TUNActive = running && reporter.TUNActive()
			if st.TUNActive {
				st.TUNDevice = reporter.TUNDeviceName()
			} else {
				st.TUNScope = config.TUNScopeNone
			}
		}
	}
	if m.gateway != nil {
		st.GatewayActive = st.ProxyRunning && st.TUNScope == config.TUNScopeFull && m.gateway.Active()
	}
	return st
}

func (m *Manager) reconcileGatewayForwarding(st config.AppState) {
	if m.gateway == nil {
		return
	}
	m.mu.Lock()
	privileged := m.privileged
	androidMode := m.androidMode
	running := m.running
	tunScope := m.tunScope
	m.mu.Unlock()

	want := privileged && !androidMode && running &&
		st.Settings.ProxyEnabled && st.Settings.TUNEnabled && st.Settings.GatewayMode &&
		tunScope == config.TUNScopeFull
	_, _ = m.gateway.Reconcile(want)
}

func (m *Manager) syncTailscaleTUNState() {
	if m.ts == nil {
		return
	}
	st := m.Status()
	// Only force physical IP_BOUND_IF bypass during Full Proxy TUN; scoped Tailscale TUN
	// does not capture public IPs, keeping Surge/LAN coexistence clean.
	fullTUNActive := st.Running && st.TUNActive && st.TUNScope == config.TUNScopeFull
	if !st.TUNKnown {
		m.mu.Lock()
		fullTUNActive = m.running && m.tunScope == config.TUNScopeFull
		m.mu.Unlock()
	}
	m.ts.SetTUNActive(fullTUNActive)
}

// Logs returns up to the latest maxLogLines buffered log entries.
func (m *Manager) Logs() []LogEntry {
	m.logMu.RLock()
	defer m.logMu.RUnlock()
	out := make([]LogEntry, len(m.logs))
	copy(out, m.logs)
	return out
}

// AppendLog adds a structured log line to the ring buffer.
func (m *Manager) AppendLog(source, level, msg string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return
	}
	m.logMu.Lock()
	defer m.logMu.Unlock()
	m.logSeq++
	entry := LogEntry{
		Seq:       m.logSeq,
		Timestamp: time.Now().UTC(),
		Source:    source,
		Level:     level,
		Message:   trimmed,
	}
	if len(m.logs) >= maxLogLines {
		copy(m.logs, m.logs[1:])
		m.logs[len(m.logs)-1] = entry
		return
	}
	m.logs = append(m.logs, entry)
}

func (m *Manager) runtimeCoreDir() string {
	return filepath.Join(m.store.DataDir(), "core")
}

func (m *Manager) runtimeConfigPath() string {
	return filepath.Join(m.store.DataDir(), "config.yaml")
}

// SyncAssets ensures runtime `mihomo` and `geoip.metadb` exist under `<dataDir>/core`.
func (m *Manager) SyncAssets() (string, error) {
	targetDir := m.runtimeCoreDir()
	if err := m.store.EnsureDir(targetDir, 0o755); err != nil {
		return "", err
	}

	targetMihomo := filepath.Join(targetDir, "mihomo")
	targetGeoIP := filepath.Join(targetDir, "geoip.metadb")

	if m.sourceCoreDir != "" {
		srcMihomo := filepath.Join(m.sourceCoreDir, "mihomo")
		if fileExists(srcMihomo) {
			if err := m.copyIfDifferent(srcMihomo, targetMihomo, 0o755); err != nil {
				return "", fmt.Errorf("sync mihomo binary: %w", err)
			}
		}
		if !nonEmptyFileExists(targetGeoIP) {
			srcGeoIP := filepath.Join(m.sourceCoreDir, "geoip.metadb")
			if fileExists(srcGeoIP) {
				if err := m.copyIfDifferent(srcGeoIP, targetGeoIP, 0o644); err != nil {
					return "", fmt.Errorf("sync geoip.metadb: %w", err)
				}
			}
		}
	}

	if !fileExists(targetMihomo) {
		return "", fmt.Errorf("mihomo core binary not found at %s (sourceCoreDir=%q)", targetMihomo, m.sourceCoreDir)
	}
	if err := os.Chmod(targetMihomo, 0o755); err != nil {
		return "", fmt.Errorf("chmod mihomo: %w", err)
	}
	return targetMihomo, nil
}

func (m *Manager) copyIfDifferent(src, dst string, perm os.FileMode) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	if dstInfo, err := os.Stat(dst); err == nil &&
		dstInfo.Size() == srcInfo.Size() &&
		dstInfo.ModTime().Unix() == srcInfo.ModTime().Unix() {
		_ = os.Chmod(dst, perm)
		return nil
	}
	srcSum, err := fileSHA256(src)
	if err != nil {
		return err
	}
	if dstSum, err := fileSHA256(dst); err == nil && bytes.Equal(srcSum, dstSum) {
		_ = os.Chmod(dst, perm)
		_ = os.Chtimes(dst, srcInfo.ModTime(), srcInfo.ModTime())
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := m.store.WriteFileAtomic(dst, data, perm); err != nil {
		return err
	}
	_ = os.Chtimes(dst, srcInfo.ModTime(), srcInfo.ModTime())
	return nil
}

func activeProfilesFromState(st config.AppState) []config.Profile {
	return st.ActiveProfiles()
}

func activeProxyProfilesFromState(st config.AppState) []config.Profile {
	if !st.Settings.ProxyEnabled {
		return nil
	}
	return activeProfilesFromState(st)
}

func effectiveTSUpstreamKey(st config.AppState) string {
	if !st.Settings.ProxyEnabled || len(st.EffectiveActiveProfileIDs()) == 0 {
		return ""
	}
	enabled, upstream := config.ResolveTailscaleEffective(st.Settings)
	if !enabled || upstream == "DIRECT" {
		return ""
	}
	return upstream
}

func (m *Manager) ensureTSUpstreamPort(enabled bool, upstream string, hasProfile bool) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !enabled || upstream == "DIRECT" || !hasProfile {
		m.tsUpstreamPort = 0
		return 0
	}
	if m.tsUpstreamPort > 0 {
		return m.tsUpstreamPort
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		m.AppendLog("tailscale", "warning", fmt.Sprintf("allocate upstream listener port failed: %v", err))
		return 0
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	m.tsUpstreamPort = port
	return port
}

// RenderAndWriteConfig renders `<dataDir>/config.yaml` from store state.
func (m *Manager) RenderAndWriteConfig(st config.AppState) (string, error) {
	activeProfs := activeProxyProfilesFromState(st)
	entries := make([]config.NamedProfileYAML, 0, len(activeProfs))
	for _, prof := range activeProfs {
		raw, err := m.store.ReadProfileYAML(prof.ID)
		if err != nil {
			return "", fmt.Errorf("load active profile %s: %w", prof.ID, err)
		}
		entries = append(entries, config.NamedProfileYAML{
			Profile: prof,
			RawYAML: raw,
		})
	}

	m.mu.Lock()
	tunFD := m.activeTunFD
	androidMode := m.androidMode
	privileged := m.privileged
	m.mu.Unlock()

	renderSettings := st.Settings
	if !st.Settings.ProxyEnabled {
		renderSettings.TUNEnabled = false
		renderSettings.GatewayMode = false
		renderSettings.SystemProxy = false
		renderSettings.AllowLAN = false
	}

	var tsOpts config.TailscaleRenderOpts
	tsOpts.TUNFD = tunFD
	tsOpts.AndroidMode = androidMode
	tsOpts.AllowScopedTailscaleTUN = privileged && !androidMode && tunFD == 0
	tsOpts.ProxyDisabled = !st.Settings.ProxyEnabled
	if st.Settings.ProxyEnabled && (st.Settings.GatewayMode || st.Settings.AllowLAN) {
		tsOpts.GatewayDevices = st.Devices
	}
	enabled, upstream := config.ResolveTailscaleEffective(renderSettings)
	hasProfile := len(entries) > 0
	if enabled && m.ts != nil {
		tsOpts.BridgePort = m.ts.BridgePort()
		tsOpts.DNSPort = m.ts.DNSPort()
		tsOpts.UpstreamPort = m.ensureTSUpstreamPort(true, upstream, hasProfile)
		tsOpts.PeerRoutes = m.ts.PeerRoutes()
		tsOpts.MagicDNSSuffix = m.ts.MagicDNSSuffix()
		m.mu.Lock()
		m.externalTailscale = false
		m.externalTailscaleIface = ""
		m.mu.Unlock()
	} else {
		m.ensureTSUpstreamPort(false, "DIRECT", false)
		extIface, extFound := "", false
		if !androidMode && tunFD == 0 {
			extIface, extFound = DetectExternalTailscaleInterface()
		}
		tsOpts.ExternalTailscaleCoexist = extFound
		m.mu.Lock()
		m.externalTailscale = extFound
		m.externalTailscaleIface = extIface
		m.mu.Unlock()
	}

	nextTUNScope := config.ResolveTUNScope(renderSettings, hasProfile, enabled, tsOpts)
	rendered, err := config.RenderMihomoConfigForProfiles(entries, renderSettings, st.Rules, st.ControllerSecret, tsOpts)
	if err != nil {
		return "", err
	}
	cfgPath := m.runtimeConfigPath()
	if err := m.store.WriteFileAtomic(cfgPath, rendered, 0o600); err != nil {
		return "", err
	}
	m.mu.Lock()
	m.tunScope = nextTUNScope
	m.mu.Unlock()
	if m.resolverMgr != nil {
		if nextTUNScope == config.TUNScopeTailscale && enabled && st.Settings.Tailscale.AcceptDNS && tsOpts.DNSPort > 0 && !androidMode && tunFD == 0 {
			domains := []string{"ts.net"}
			if suffix := strings.TrimSpace(tsOpts.MagicDNSSuffix); suffix != "" {
				domains = append(domains, suffix)
			}
			for _, route := range st.Settings.Tailscale.ExtraRoutes {
				trimmed := strings.TrimSpace(route)
				if trimmed == "" || net.ParseIP(trimmed) != nil {
					continue
				}
				if _, _, err := net.ParseCIDR(trimmed); err == nil {
					continue
				}
				domains = append(domains, trimmed)
			}
			if rErr := m.resolverMgr.Sync(true, tsOpts.DNSPort, domains); rErr != nil {
				m.AppendLog("tailscale", "warning", fmt.Sprintf("sync macOS split-DNS resolver failed: %v", rErr))
			}
		} else {
			_ = m.resolverMgr.Cleanup()
		}
	}
	return cfgPath, nil
}

// Start launches the Mihomo process (or embedded engine) with the rendered configuration and waits for its controller API.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	embedded := m.embedded
	m.stopping = false
	m.lastError = ""
	m.mu.Unlock()

	if embedded != nil {
		return m.startEmbedded(ctx, embedded)
	}

	mihomoBin, err := m.SyncAssets()
	if err != nil {
		m.setLastError(err.Error())
		return err
	}

	st := m.store.GetState()
	cfgPath, err := m.RenderAndWriteConfig(st)
	if err != nil {
		m.setLastError(err.Error())
		return err
	}

	m.client.Configure(st.Settings.ControllerAddr, st.ControllerSecret)

	coreDir := m.runtimeCoreDir()
	cmd := exec.Command(mihomoBin, "-d", coreDir, "-f", cfgPath)
	cmd.Env = filteredCoreEnv(m.store.DataDir())

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		errMsg := fmt.Sprintf("start mihomo failed: %v", err)
		m.setLastError(errMsg)
		m.AppendLog("daemon", "error", errMsg)
		return errors.New(errMsg)
	}

	doneCh := make(chan struct{})
	trafficCtx, trafficCancel := context.WithCancel(context.Background())

	m.mu.Lock()
	m.cmd = cmd
	m.doneCh = doneCh
	m.trafficCancel = trafficCancel
	m.running = true
	m.pid = cmd.Process.Pid
	m.startedAt = time.Now()
	m.appliedSettings = st.Settings
	m.appliedTSUpstream = effectiveTSUpstreamKey(st)
	m.mu.Unlock()
	m.InvalidateDiagnosticsCache()

	m.AppendLog("daemon", "info", fmt.Sprintf("started mihomo (pid=%d, tun=%v, mixedPort=%d)", cmd.Process.Pid, st.Settings.TUNEnabled, st.Settings.MixedPort))

	go m.drainLogs("mihomo", stdout)
	go m.drainLogs("mihomo", stderr)
	go m.waitProcess(cmd, doneCh, trafficCancel)

	version, waitErr := m.waitForController(ctx, doneCh)
	if waitErr != nil {
		m.setLastError(waitErr.Error())
		m.AppendLog("daemon", "error", waitErr.Error())
		_ = m.Stop(context.Background())
		return waitErr
	}

	m.mu.Lock()
	m.coreVersion = version
	m.mu.Unlock()

	m.reconcileGatewayForwarding(st)
	go m.client.RunTrafficSampler(trafficCtx)
	go m.reconcileTailscale(st)
	return nil
}

// Stop gracefully sends SIGTERM to Mihomo (with 3s fallback to SIGKILL) or shuts down the embedded engine.
func (m *Manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	embedded := m.embedded
	cmd := m.cmd
	doneCh := m.doneCh
	trafficCancel := m.trafficCancel
	wasRunning := m.running
	m.stopping = true
	m.trafficCancel = nil
	if embedded != nil {
		m.running = false
		m.pid = 0
		m.activeTunFD = 0
	}
	m.mu.Unlock()

	if m.gateway != nil {
		_, _ = m.gateway.Reconcile(false)
	}
	if m.resolverMgr != nil {
		_ = m.resolverMgr.Cleanup()
	}
	if m.ts != nil {
		m.ts.SetTUNActive(false)
		m.ts.Stop()
	}
	if trafficCancel != nil {
		trafficCancel()
	}
	m.client.ClearTraffic()
	m.InvalidateDiagnosticsCache()

	if embedded != nil {
		if wasRunning {
			if err := embedded.Stop(); err != nil {
				return err
			}
			m.AppendLog("daemon", "info", "stopped embedded mihomo")
		}
		return nil
	}

	if cmd == nil || cmd.Process == nil || !wasRunning {
		return nil
	}

	_ = cmd.Process.Signal(syscall.SIGTERM)

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()

	select {
	case <-doneCh:
	case <-timer.C:
		_ = cmd.Process.Signal(syscall.SIGKILL)
		select {
		case <-doneCh:
		case <-time.After(1 * time.Second):
		}
	case <-ctx.Done():
		_ = cmd.Process.Signal(syscall.SIGKILL)
		select {
		case <-doneCh:
		case <-time.After(1 * time.Second):
		}
	}

	m.AppendLog("daemon", "info", "stopped mihomo")
	return nil
}

// Close stops the embedded Tailscale service and releases its loopback bridge listeners.
func (m *Manager) Close() {
	m.routesReloadMu.Lock()
	if m.routesReloadTimer != nil {
		m.routesReloadTimer.Stop()
		m.routesReloadTimer = nil
	}
	m.routesReloadMu.Unlock()
	if m.gateway != nil {
		_, _ = m.gateway.Reconcile(false)
	}
	if m.resolverMgr != nil {
		_ = m.resolverMgr.Cleanup()
	}
	if m.ts != nil {
		m.ts.Close()
	}
	if m.smart != nil {
		_ = m.smart.Close()
	}
}

// ApplyState applies new settings or profile changes via hot-reload or full core restart when needed.
func (m *Manager) ApplyState(ctx context.Context, nextState config.AppState, forceRestart bool) error {
	m.mu.Lock()
	embedded := m.embedded
	wasRunning := m.running
	prev := m.appliedSettings
	prevTSUpstream := m.appliedTSUpstream
	prevTUNScope := m.tunScope
	masterFD := m.masterTunFD
	prevStack := m.activeTunStack
	m.mu.Unlock()

	if !wasRunning {
		return m.Start(ctx)
	}

	if embedded != nil {
		if forceRestart {
			if err := m.Stop(ctx); err != nil {
				return err
			}
			return m.Start(ctx)
		}
		// On Android embedded mode, keep activeTunFD stable unless TUNStack changes while VPN is active.
		if m.androidMode && masterFD > 0 && nextState.Settings.TUNEnabled && prevStack != nextState.Settings.TUNStack {
			if dupFD, err := syscall.Dup(masterFD); err == nil {
				m.mu.Lock()
				m.activeTunFD = dupFD
				m.activeTunStack = nextState.Settings.TUNStack
				m.mu.Unlock()
			}
		}
		return m.reloadEmbeddedOrController(ctx, nextState, false)
	}

	nextTSUpstream := effectiveTSUpstreamKey(nextState)
	m.mu.Lock()
	nextTSOpts := config.TailscaleRenderOpts{
		TUNFD:                   m.activeTunFD,
		AndroidMode:             m.androidMode,
		AllowScopedTailscaleTUN: m.privileged && !m.androidMode && m.activeTunFD == 0,
		ProxyDisabled:           !nextState.Settings.ProxyEnabled,
	}
	m.mu.Unlock()
	nextRenderSettings := nextState.Settings
	if !nextState.Settings.ProxyEnabled {
		nextRenderSettings.TUNEnabled = false
		nextRenderSettings.GatewayMode = false
		nextRenderSettings.SystemProxy = false
		nextRenderSettings.AllowLAN = false
	}
	nextTSEnabled, _ := config.ResolveTailscaleEffective(nextRenderSettings)
	nextTUNScope := config.ResolveTUNScope(nextRenderSettings, len(activeProxyProfilesFromState(nextState)) > 0, nextTSEnabled, nextTSOpts)
	needsRestart := forceRestart ||
		prev.ProxyEnabled != nextState.Settings.ProxyEnabled ||
		prevTUNScope != nextTUNScope ||
		prev.TUNEnabled != nextState.Settings.TUNEnabled ||
		prev.GatewayMode != nextState.Settings.GatewayMode ||
		prev.TUNStack != nextState.Settings.TUNStack ||
		prev.MixedPort != nextState.Settings.MixedPort ||
		prev.AllowLAN != nextState.Settings.AllowLAN ||
		prev.ControllerAddr != nextState.Settings.ControllerAddr ||
		prevTSUpstream != nextTSUpstream

	if needsRestart {
		if err := m.Stop(ctx); err != nil {
			return err
		}
		return m.Start(ctx)
	}

	cfgPath, err := m.RenderAndWriteConfig(nextState)
	if err != nil {
		return err
	}
	if err := m.client.ReloadConfig(ctx, cfgPath); err != nil {
		m.AppendLog("daemon", "warning", fmt.Sprintf("hot-reload failed (%v), restarting core", err))
		if stopErr := m.Stop(ctx); stopErr != nil {
			return stopErr
		}
		return m.Start(ctx)
	}

	m.mu.Lock()
	m.appliedSettings = nextState.Settings
	m.appliedTSUpstream = nextTSUpstream
	m.mu.Unlock()
	m.InvalidateDiagnosticsCache()
	m.AppendLog("daemon", "info", fmt.Sprintf("reloaded mihomo config (mode=%s, logLevel=%s)", nextState.Settings.Mode, nextState.Settings.LogLevel))
	go m.reconcileTailscale(nextState)
	return nil
}

// ReloadRenderedConfig renders nextState to disk and hot-reloads Mihomo in-place without
// killing or restarting Mihomo or tsnet on failure (allowing atomic rollback by the caller).
func (m *Manager) ReloadRenderedConfig(ctx context.Context, nextState config.AppState) error {
	cfgPath, err := m.RenderAndWriteConfig(nextState)
	if err != nil {
		return err
	}
	m.mu.Lock()
	embedded := m.embedded
	running := m.running
	m.mu.Unlock()
	if !running {
		return nil
	}
	if embedded != nil {
		if err := embedded.Reload(cfgPath); err != nil {
			return fmt.Errorf("mihomo 热重载失败: %w", err)
		}
	} else {
		if err := m.client.ReloadConfig(ctx, cfgPath); err != nil {
			return fmt.Errorf("mihomo 热重载失败: %w", err)
		}
	}
	m.InvalidateDiagnosticsCache()
	m.AppendLog("daemon", "info", "hot-reloaded mihomo config for rules update")
	return nil
}

func (m *Manager) startEmbedded(ctx context.Context, embedded EmbeddedEngine) error {
	targetDir := m.runtimeCoreDir()
	if err := m.store.EnsureDir(targetDir, 0o755); err != nil {
		m.setLastError(err.Error())
		return err
	}
	// Sync geoip.metadb from sourceCoreDir if not present yet.
	targetGeoIP := filepath.Join(targetDir, "geoip.metadb")
	if m.sourceCoreDir != "" && !nonEmptyFileExists(targetGeoIP) {
		srcGeoIP := filepath.Join(m.sourceCoreDir, "geoip.metadb")
		if fileExists(srcGeoIP) {
			_ = m.copyIfDifferent(srcGeoIP, targetGeoIP, 0o644)
		}
	}

	st := m.store.GetState()
	cfgPath, err := m.RenderAndWriteConfig(st)
	if err != nil {
		m.setLastError(err.Error())
		return err
	}

	m.client.Configure(st.Settings.ControllerAddr, st.ControllerSecret)
	if err := embedded.Start(targetDir, cfgPath, m.store.DataDir()); err != nil {
		errMsg := fmt.Sprintf("start embedded mihomo failed: %v", err)
		m.setLastError(errMsg)
		m.AppendLog("daemon", "error", errMsg)
		return errors.New(errMsg)
	}

	trafficCtx, trafficCancel := context.WithCancel(context.Background())
	version := embedded.Version()
	if version == "" {
		version = "embedded"
	}

	m.mu.Lock()
	m.trafficCancel = trafficCancel
	m.running = true
	m.pid = os.Getpid()
	m.coreVersion = version
	m.startedAt = time.Now()
	m.appliedSettings = st.Settings
	m.appliedTSUpstream = effectiveTSUpstreamKey(st)
	m.mu.Unlock()
	m.InvalidateDiagnosticsCache()

	m.AppendLog("daemon", "info", fmt.Sprintf("started embedded mihomo (version=%s, tunFD=%d, mixedPort=%d)", version, m.TUNFD(), st.Settings.MixedPort))

	m.reconcileGatewayForwarding(st)
	m.syncTailscaleTUNState()
	go m.client.RunTrafficSampler(trafficCtx)
	go m.reconcileTailscale(st)
	return nil
}

func (m *Manager) reloadEmbeddedOrController(ctx context.Context, nextState config.AppState, tunChange bool) error {
	cfgPath, err := m.RenderAndWriteConfig(nextState)
	if err != nil {
		return err
	}
	m.mu.Lock()
	embedded := m.embedded
	m.mu.Unlock()

	if embedded != nil {
		if err := embedded.Reload(cfgPath); err != nil {
			return err
		}
	} else {
		if err := m.client.ReloadConfig(ctx, cfgPath); err != nil {
			return err
		}
	}

	m.mu.Lock()
	m.appliedSettings = nextState.Settings
	m.appliedTSUpstream = effectiveTSUpstreamKey(nextState)
	m.mu.Unlock()
	m.InvalidateDiagnosticsCache()
	if tunChange {
		m.AppendLog("daemon", "info", fmt.Sprintf("updated embedded mihomo TUN (tunFD=%d, stack=%s)", m.TUNFD(), nextState.Settings.TUNStack))
	} else {
		m.AppendLog("daemon", "info", fmt.Sprintf("reloaded embedded mihomo config (mode=%s, logLevel=%s)", nextState.Settings.Mode, nextState.Settings.LogLevel))
	}
	m.reconcileGatewayForwarding(nextState)
	m.syncTailscaleTUNState()
	go m.reconcileTailscale(nextState)
	return nil
}

// RefreshRuleProviders refreshes the specified Mihomo HTTP rule-providers with bounded concurrency.
func (m *Manager) RefreshRuleProviders(ctx context.Context, providerIDs []string) error {
	if !m.Status().Running {
		return errors.New("核心未运行，无法刷新规则集")
	}
	if len(providerIDs) == 0 {
		return nil
	}
	const maxWorkers = 4
	sem := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error
	var failedCount int

	for _, id := range providerIDs {
		pid := strings.TrimSpace(id)
		if pid == "" {
			continue
		}
		wg.Add(1)
		go func(providerID string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errMu.Lock()
				if firstErr == nil {
					firstErr = ctx.Err()
				}
				failedCount++
				errMu.Unlock()
				return
			}
			rCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := m.client.RefreshRuleProvider(rCtx, providerID)
			cancel()
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("刷新规则集 %s 失败: %w", providerID, err)
				}
				failedCount++
				errMu.Unlock()
			}
		}(pid)
	}
	wg.Wait()
	if firstErr != nil {
		if failedCount > 1 {
			return fmt.Errorf("%v（共 %d 个规则集刷新失败）", firstErr, failedCount)
		}
		return firstErr
	}
	m.AppendLog("daemon", "info", fmt.Sprintf("refreshed %d mihomo rule providers", len(providerIDs)))
	return nil
}

func (m *Manager) waitForController(ctx context.Context, doneCh <-chan struct{}) (string, error) {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-doneCh:
			m.mu.Lock()
			errMsg := m.lastError
			m.mu.Unlock()
			if errMsg == "" {
				errMsg = "mihomo exited during startup"
			}
			return "", errors.New(errMsg)
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}

		reqCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		ver, err := m.client.GetVersion(reqCtx)
		cancel()
		if err == nil {
			return ver, nil
		}
		time.Sleep(120 * time.Millisecond)
	}
	return "", errors.New("timed out waiting for mihomo controller API")
}

func (m *Manager) waitProcess(cmd *exec.Cmd, doneCh chan struct{}, trafficCancel context.CancelFunc) {
	defer close(doneCh)
	err := cmd.Wait()
	if trafficCancel != nil {
		trafficCancel()
	}
	m.client.ClearTraffic()
	m.InvalidateDiagnosticsCache()

	m.mu.Lock()
	wasStopping := m.stopping
	uptime := time.Since(m.startedAt)
	m.running = false
	m.cmd = nil
	m.pid = 0
	if !wasStopping && err != nil {
		m.lastError = fmt.Sprintf("mihomo exited unexpectedly: %v", err)
	} else if !wasStopping {
		m.lastError = "mihomo exited unexpectedly"
	}
	errMsg := m.lastError
	m.mu.Unlock()

	if !wasStopping {
		m.AppendLog("daemon", "error", errMsg)
		if uptime > 5*time.Second {
			// Guarded single auto-restart after an unexpected runtime crash.
			go func() {
				time.Sleep(1 * time.Second)
				m.mu.Lock()
				stopped := m.stopping
				running := m.running
				m.mu.Unlock()
				if !stopped && !running {
					m.AppendLog("daemon", "warning", "attempting guarded core auto-restart")
					_ = m.Start(context.Background())
				}
			}()
		}
	}
}

func (m *Manager) setLastError(msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastError = msg
}

var logLevelRe = regexp.MustCompile(`level=([a-zA-Z]+)`)

func (m *Manager) reconcileTailscale(st config.AppState) {
	if m.ts == nil {
		return
	}
	m.mu.Lock()
	upstreamPort := m.tsUpstreamPort
	m.mu.Unlock()
	m.ts.Reconcile(context.Background(), st, upstreamPort)
}

func (m *Manager) handleTailscaleRoutesChanged(_ []string) {
	m.handleMeshRoutesChanged()
}

func (m *Manager) handleMeshRoutesChanged() {
	m.routesReloadMu.Lock()
	defer m.routesReloadMu.Unlock()
	if m.routesReloadTimer != nil {
		m.routesReloadTimer.Reset(600 * time.Millisecond)
		return
	}
	m.routesReloadTimer = time.AfterFunc(600*time.Millisecond, func() {
		if !m.Status().Running {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cfgPath, err := m.RenderAndWriteConfig(m.store.GetState())
		if err != nil {
			m.AppendLog("daemon", "warning", fmt.Sprintf("render config for mesh routes failed: %v", err))
			return
		}
		m.mu.Lock()
		embedded := m.embedded
		m.mu.Unlock()
		if embedded != nil {
			err = embedded.Reload(cfgPath)
		} else {
			err = m.client.ReloadConfig(ctx, cfgPath)
		}
		if err != nil {
			m.AppendLog("daemon", "warning", fmt.Sprintf("hot-reload config for mesh routes failed: %v", err))
			return
		}
		m.AppendLog("daemon", "info", "reloaded mihomo config for mesh routes")
	})
}

// KickstartTailscale reconciles the in-process tsnet service and refreshes the OAuth login URL if needed.
func (m *Manager) KickstartTailscale() {
	if !m.Status().Running || m.ts == nil {
		return
	}
	st := m.store.GetState()
	m.reconcileTailscale(st)
	cur := m.ts.Status()
	if cur.State == "needs_login" && cur.AuthURL == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		_ = m.ts.RequestLogin(ctx)
		cancel()
	}
}

// TailscaleStatus returns the current live state of the in-process Tailscale service.
func (m *Manager) TailscaleStatus() TailscaleRuntime {
	st := m.store.GetState()
	enabled, upstream := config.ResolveTailscaleEffective(st.Settings)
	if !st.Settings.ProxyEnabled {
		upstream = "DIRECT"
	}
	hostname := strings.TrimSpace(st.Settings.Tailscale.Hostname)
	if hostname == "" {
		hostname = config.DefaultTailscaleHostname()
	}

	if !enabled {
		return TailscaleRuntime{
			Enabled:           false,
			State:             "disabled",
			Hostname:          hostname,
			EffectiveUpstream: "DIRECT",
			Peers:             []MeshPeer{},
		}
	}
	if !m.Status().Running {
		return TailscaleRuntime{
			Enabled:           true,
			State:             "stopped",
			Hostname:          hostname,
			EffectiveUpstream: upstream,
			Peers:             []MeshPeer{},
			Message:           "核心未运行",
		}
	}
	if m.ts == nil {
		return TailscaleRuntime{
			Enabled:           true,
			State:             "error",
			Hostname:          hostname,
			EffectiveUpstream: upstream,
			Peers:             []MeshPeer{},
			Message:           "Tailscale 服务未初始化",
		}
	}
	return m.ts.Status()
}

// TailscaleLogin requests a fresh interactive browser OAuth login URL from tsnet.
func (m *Manager) TailscaleLogin(ctx context.Context) error {
	if m.ts == nil {
		return errors.New("Tailscale 服务未初始化")
	}
	return m.ts.RequestLogin(ctx)
}

// SetTailscaleExitNode hot-switches the active Exit Node and persists the choice in state.json.
func (m *Manager) SetTailscaleExitNode(ctx context.Context, exitNode string) error {
	if m.ts == nil {
		return errors.New("Tailscale 服务未初始化")
	}
	if err := m.ts.SetExitNode(ctx, exitNode); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(exitNode)
	_, err := m.store.Update(func(st *config.AppState) error {
		st.Settings.Tailscale.ExitNode = trimmed
		return nil
	})
	return err
}

// PingTailscalePeer sends a Tailscale Disco ping to a peer IP.
func (m *Manager) PingTailscalePeer(ctx context.Context, addr string) (TailscalePingResult, error) {
	if m.ts == nil {
		return TailscalePingResult{Target: addr, Error: "Tailscale 服务未初始化"}, errors.New("Tailscale 服务未初始化")
	}
	return m.ts.PingPeer(ctx, addr)
}

// LogoutTailscale clears persisted AuthKey first, logs out of the control plane, wipes state, and restarts into needs_login.
func (m *Manager) LogoutTailscale(ctx context.Context) error {
	if m.ts == nil {
		return errors.New("Tailscale 服务未初始化")
	}
	return m.ts.Logout(ctx)
}

func (m *Manager) drainLogs(source string, r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 8192), 64*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		level := "info"
		if matches := logLevelRe.FindStringSubmatch(line); len(matches) == 2 {
			level = strings.ToLower(matches[1])
		} else if strings.Contains(strings.ToLower(line), "error") || strings.Contains(strings.ToLower(line), "fatal") {
			level = "error"
		} else if strings.Contains(strings.ToLower(line), "warn") {
			level = "warning"
		}
		m.AppendLog(source, level, line)
	}
}

func filteredCoreEnv(safeDir string) []string {
	var out []string
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "HTTP_PROXY=") ||
			strings.HasPrefix(upper, "HTTPS_PROXY=") ||
			strings.HasPrefix(upper, "ALL_PROXY=") ||
			strings.HasPrefix(upper, "SAFE_PATHS=") {
			continue
		}
		out = append(out, kv)
	}
	if trimmed := strings.TrimSpace(safeDir); trimmed != "" {
		out = append(out, "SAFE_PATHS="+trimmed)
	}
	return out
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func nonEmptyFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// ValidateGeoIPDatabase verifies that raw bytes represent a valid non-empty MaxMind/metadb database.
func ValidateGeoIPDatabase(data []byte) error {
	if len(data) == 0 {
		return errors.New("GeoIP 数据库文件为空")
	}
	if len(data) > MaxGeoIPBytes {
		return fmt.Errorf("GeoIP 数据库体积超过 %d MiB 限制", MaxGeoIPBytes>>20)
	}
	tailStart := max(0, len(data)-128*1024)
	if !bytes.Contains(data[tailStart:], mmdbMetadataMarker) {
		return errors.New("文件不是有效的 MaxMind GeoIP 数据库（缺少 MMDB 元数据标识）")
	}
	return nil
}

func (m *Manager) geoIPPath() string {
	return filepath.Join(m.runtimeCoreDir(), "geoip.metadb")
}

// GeoIPStatus returns current geoip.metadb status and auto-update preferences.
func (m *Manager) GeoIPStatus() GeoIPStatus {
	st := m.store.GetState().Settings
	target := m.geoIPPath()
	out := GeoIPStatus{
		FileName:          "geoip.metadb",
		Path:              target,
		Source:            geoIPSource,
		GeoAutoUpdate:     st.GeoAutoUpdate,
		GeoUpdateInterval: st.GeoUpdateInterval,
	}
	if info, err := os.Stat(target); err == nil && !info.IsDir() && info.Size() > 0 {
		mod := info.ModTime().UTC()
		out.Available = true
		out.Size = info.Size()
		out.UpdatedAt = &mod
	}
	return out
}

// UpdateGeoIP updates geoip.metadb via Mihomo's controller API when running, falling back to direct download.
func (m *Manager) UpdateGeoIP(ctx context.Context) (GeoIPStatus, error) {
	m.geoMu.Lock()
	defer m.geoMu.Unlock()

	if m.Status().Running {
		ctrlCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		err := m.client.UpdateGeoDatabases(ctrlCtx)
		cancel()
		if err == nil {
			if st := m.GeoIPStatus(); st.Available {
				m.AppendLog("daemon", "info", fmt.Sprintf("updated geoip.metadb via mihomo controller (%d bytes)", st.Size))
				return st, nil
			}
		} else {
			m.AppendLog("daemon", "warning", fmt.Sprintf("mihomo /configs/geo update failed (%v), falling back to direct download", err))
		}
	}

	dlURL := strings.TrimSpace(m.geoIPURL)
	if dlURL == "" {
		dlURL = DefaultGeoIPURL
	}

	dlCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, dlURL, nil)
	if err != nil {
		return m.GeoIPStatus(), fmt.Errorf("build geoip download request: %w", err)
	}
	req.Header.Set("User-Agent", "Clash.Meta/1.19.34 EgresscopeMac/1.0")

	dlClient := &http.Client{
		Timeout: 90 * time.Second,
		Transport: &http.Transport{
			Proxy:               nil, // Bypass system proxy during direct core asset downloads.
			MaxIdleConns:        2,
			TLSHandshakeTimeout: 10 * time.Second,
		},
	}
	resp, err := dlClient.Do(req)
	if err != nil {
		return m.GeoIPStatus(), fmt.Errorf("下载 geoip.metadb 失败：%w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return m.GeoIPStatus(), fmt.Errorf("下载 geoip.metadb 返回 HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxGeoIPBytes+1))
	if err != nil {
		return m.GeoIPStatus(), fmt.Errorf("读取 geoip.metadb 失败：%w", err)
	}
	if err := ValidateGeoIPDatabase(data); err != nil {
		return m.GeoIPStatus(), err
	}

	if err := m.writeAndReloadGeoIP(ctx, data); err != nil {
		return m.GeoIPStatus(), err
	}
	m.AppendLog("daemon", "info", fmt.Sprintf("updated geoip.metadb via direct download (%d bytes)", len(data)))
	return m.GeoIPStatus(), nil
}

// ImportGeoIP validates and writes an uploaded geoip.metadb / MMDB file, restarting Mihomo if active.
func (m *Manager) ImportGeoIP(ctx context.Context, data []byte) (GeoIPStatus, error) {
	m.geoMu.Lock()
	defer m.geoMu.Unlock()

	if err := ValidateGeoIPDatabase(data); err != nil {
		return m.GeoIPStatus(), err
	}
	if err := m.writeAndReloadGeoIP(ctx, data); err != nil {
		return m.GeoIPStatus(), err
	}
	m.AppendLog("daemon", "info", fmt.Sprintf("imported geoip.metadb (%d bytes)", len(data)))
	return m.GeoIPStatus(), nil
}

func (m *Manager) writeAndReloadGeoIP(ctx context.Context, data []byte) error {
	if err := m.store.EnsureDir(m.runtimeCoreDir(), 0o755); err != nil {
		return err
	}
	if err := m.store.WriteFileAtomic(m.geoIPPath(), data, 0o644); err != nil {
		return err
	}
	if m.Status().Running {
		// Full restart clears Mihomo's in-memory MMDB reader so the new file takes effect immediately.
		if err := m.ApplyState(ctx, m.store.GetState(), true); err != nil {
			return fmt.Errorf("写入 GeoIP 数据库成功但重启核心失败：%w", err)
		}
	}
	return nil
}

func fileSHA256(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
