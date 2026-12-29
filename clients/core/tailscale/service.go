package tailscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/metacubex/tailscale/client/local"
	"github.com/metacubex/tailscale/envknob"
	"github.com/metacubex/tailscale/ipn"
	"github.com/metacubex/tailscale/ipn/ipnstate"
	"github.com/metacubex/tailscale/tailcfg"
	"github.com/metacubex/tailscale/tsnet"
)

func init() {
	envknob.SetNoLogsNoSupport()
}

// Service owns an in-process Tailscale tsnet.Server, LocalClient, IPN Bus watcher,
// loopback SOCKS5 bridge, and MagicDNS UDP forwarder.
type Service struct {
	store           *config.Store
	stateDir        string
	logFn           func(source, level, msg string)
	onRoutesChanged func(routes []string)

	// reconcileMu serializes Start/Stop/Reconcile/Logout lifecycle transitions.
	reconcileMu sync.Mutex

	bridgeMu     sync.Mutex
	bridge       *socksBridge
	dnsFwd       *dnsForwarder
	localIPCPort int

	mu               sync.RWMutex
	tsServer         *tsnet.Server
	lc               *local.Client
	runCancel        context.CancelFunc
	sig              string
	lastUpstreamPort int
	tunActive        bool
	acceptRoutes     bool
	loginRequested   bool
	status           RuntimeStatus
	peerRoutes       []string
	extraPrefixes    []netip.Prefix
	magicDNSSuffix   string
}

// NewService creates a Tailscale Service rooted at <dataDir>/tailscale.
func NewService(
	store *config.Store,
	logFn func(source, level, msg string),
	onRoutesChanged func(routes []string),
) *Service {
	if logFn == nil {
		logFn = func(string, string, string) {}
	}
	return &Service{
		store:           store,
		stateDir:        filepath.Join(store.DataDir(), "tailscale"),
		logFn:           logFn,
		onRoutesChanged: onRoutesChanged,
		status: RuntimeStatus{
			State:             "disabled",
			EffectiveUpstream: "DIRECT",
			Peers:             []MeshPeer{},
		},
	}
}

func (s *Service) ensureListeners() error {
	s.bridgeMu.Lock()
	defer s.bridgeMu.Unlock()
	if s.bridge == nil {
		b, err := newSocksBridge(s.dialTailnet)
		if err != nil {
			return err
		}
		s.bridge = b
		s.logFn("tailscale", "info", fmt.Sprintf("SOCKS5 bridge listening on 127.0.0.1:%d", b.Port()))
	}
	if s.dnsFwd == nil {
		f, err := newDNSForwarder(s.queryMagicDNS, s.lookupPeerAddrs)
		if err != nil {
			return err
		}
		s.dnsFwd = f
		s.logFn("tailscale", "info", fmt.Sprintf("MagicDNS forwarder listening on 127.0.0.1:%d", f.Port()))
	}
	return nil
}

// BridgePort returns the stable loopback SOCKS5 bridge port (starting the listener lazily).
func (s *Service) BridgePort() int {
	if err := s.ensureListeners(); err != nil {
		s.logFn("tailscale", "error", err.Error())
		return 0
	}
	s.bridgeMu.Lock()
	defer s.bridgeMu.Unlock()
	if s.bridge == nil {
		return 0
	}
	return s.bridge.Port()
}

// DNSPort returns the stable loopback MagicDNS UDP forwarder port.
func (s *Service) DNSPort() int {
	if err := s.ensureListeners(); err != nil {
		s.logFn("tailscale", "error", err.Error())
		return 0
	}
	s.bridgeMu.Lock()
	defer s.bridgeMu.Unlock()
	if s.dnsFwd == nil {
		return 0
	}
	return s.dnsFwd.Port()
}

// PeerRoutes returns a copy of accepted subnet CIDRs advertised by tailnet peers.
func (s *Service) PeerRoutes() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.peerRoutes) == 0 {
		return nil
	}
	return append([]string(nil), s.peerRoutes...)
}

// MagicDNSSuffix returns the current tailnet's MagicDNS suffix (without trailing dot).
func (s *Service) MagicDNSSuffix() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.magicDNSSuffix
}

// Status returns a deep-copied snapshot of the current Tailscale mesh status.
func (s *Service) Status() RuntimeStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneStatus(s.status)
}

func (s *Service) dialTailnet(ctx context.Context, network, addr string) (net.Conn, error) {
	s.mu.RLock()
	srv := s.tsServer
	s.mu.RUnlock()
	if srv == nil {
		return nil, errors.New("tailscale is not running")
	}
	return srv.Dial(ctx, network, addr)
}

func (s *Service) queryMagicDNS(ctx context.Context, name, qtype string) ([]byte, error) {
	s.mu.RLock()
	lc := s.lc
	s.mu.RUnlock()
	if lc == nil {
		return nil, errors.New("tailscale is not running")
	}
	resp, _, err := lc.QueryDNS(ctx, name, qtype)
	return resp, err
}

func (s *Service) lookupPeerAddrs(name string) ([]netip.Addr, bool) {
	target := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	if target == "" {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	suffix := strings.ToLower(strings.Trim(strings.TrimSpace(s.magicDNSSuffix), "."))
	matchPeer := func(p MeshPeer) ([]netip.Addr, bool) {
		dnsName := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(p.DNSName), "."))
		hostName := strings.ToLower(strings.TrimSpace(p.Name))
		matched := (dnsName != "" && dnsName == target) ||
			(hostName != "" && suffix != "" && hostName+"."+suffix == target)
		if !matched {
			return nil, false
		}
		addrs := make([]netip.Addr, 0, len(p.Addrs))
		for _, raw := range p.Addrs {
			if ip, err := netip.ParseAddr(strings.TrimSpace(raw)); err == nil {
				addrs = append(addrs, ip.Unmap())
			}
		}
		return addrs, true
	}

	if s.status.Self != nil {
		if addrs, ok := matchPeer(*s.status.Self); ok {
			return addrs, true
		}
	}
	for _, p := range s.status.Peers {
		if addrs, ok := matchPeer(p); ok {
			return addrs, true
		}
	}
	return nil, false
}

func buildRestartSig(tsCfg config.TailscaleConfig, hostname, upstream string, upstreamPort int, bindBypass bool) string {
	b, _ := json.Marshal(struct {
		H string `json:"h"`
		K string `json:"k"`
		C string `json:"c"`
		E bool   `json:"e"`
		U string `json:"u"`
		P int    `json:"p"`
		B bool   `json:"b,omitempty"`
	}{
		H: hostname,
		K: tsCfg.AuthKey,
		C: tsCfg.ControlURL,
		E: tsCfg.Ephemeral,
		U: upstream,
		P: upstreamPort,
		B: bindBypass,
	})
	return string(b)
}

var (
	tailscaleCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleULAPrefix   = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// SetTUNActive records whether Mihomo TUN is currently active so macOS direct-mode tsnet
// can rebind its UDP sockets to the physical default interface when TUN transitions.
func (s *Service) SetTUNActive(active bool) {
	s.mu.Lock()
	s.tunActive = active
	s.mu.Unlock()
}

// SetLocalIPCPort records egresscoped's local loopback HTTP IPC port so inbound tailnet
// TCP forwarding never exposes the local control API to remote tailnet peers.
func (s *Service) SetLocalIPCPort(port int) {
	s.bridgeMu.Lock()
	s.localIPCPort = port
	s.bridgeMu.Unlock()
}

func (s *Service) isProtectedLocalPort(port uint16) bool {
	if port == 0 {
		return true
	}
	p := int(port)
	s.bridgeMu.Lock()
	ipcPort := s.localIPCPort
	var bridgePort, dnsPort int
	if s.bridge != nil {
		bridgePort = s.bridge.Port()
	}
	if s.dnsFwd != nil {
		dnsPort = s.dnsFwd.Port()
	}
	s.bridgeMu.Unlock()

	if ipcPort <= 0 {
		ipcPort = 19098
	}
	if p == ipcPort || (bridgePort > 0 && p == bridgePort) || (dnsPort > 0 && p == dnsPort) {
		return true
	}

	s.mu.RLock()
	upstreamPort := s.lastUpstreamPort
	s.mu.RUnlock()
	if upstreamPort > 0 && p == upstreamPort {
		return true
	}

	if s.store != nil {
		settings := s.store.GetState().Settings
		if host, portStr, err := net.SplitHostPort(strings.TrimSpace(settings.ControllerAddr)); err == nil {
			var cPort int
			if _, scanErr := fmt.Sscanf(portStr, "%d", &cPort); scanErr == nil && p == cPort {
				h := strings.TrimSpace(host)
				if h == "" || h == "127.0.0.1" || h == "::1" || strings.EqualFold(h, "localhost") {
					return true
				}
			}
		}
		if settings.MixedPort > 0 && p == settings.MixedPort && !settings.AllowLAN && !settings.GatewayMode {
			return true
		}
	}
	return false
}

func (s *Service) bridgeInboundTCPToLocalhost(srv *tsnet.Server, src, dst netip.AddrPort, tailConn net.Conn) {
	defer tailConn.Close()

	ip4, ip6 := srv.TailscaleIPs()
	dstAddr := dst.Addr().Unmap()
	if dstAddr != ip4 && dstAddr != ip6 {
		return
	}
	if s.isProtectedLocalPort(dst.Port()) {
		return
	}

	targetAddr := fmt.Sprintf("127.0.0.1:%d", dst.Port())
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	localConn, err := dialer.Dial("tcp", targetAddr)
	if err != nil {
		return
	}
	defer localConn.Close()
	if tc, ok := localConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	type closeWriter interface {
		CloseWrite() error
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(localConn, tailConn)
		if cw, ok := localConn.(closeWriter); ok {
			_ = cw.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(tailConn, localConn)
		if cw, ok := tailConn.(closeWriter); ok {
			_ = cw.CloseWrite()
		}
	}()
	wg.Wait()
}

// ShouldHandleICMP reports whether dst belongs to the joined Tailscale mesh (100.64.0.0/10,
// fd7a:115c:a1e0::/48, accepted peer subnet routes, or configured extra CIDR routes) and
// built-in Tailscale is running.
func (s *Service) ShouldHandleICMP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	ip := addr.Unmap()
	if ip.IsLoopback() {
		return false
	}

	s.mu.RLock()
	lc := s.lc
	peerRoutes := s.peerRoutes
	extraPrefixes := s.extraPrefixes
	s.mu.RUnlock()

	if lc == nil {
		return false
	}
	if tailscaleCGNATPrefix.Contains(ip) || tailscaleULAPrefix.Contains(ip) {
		return true
	}
	for _, raw := range peerRoutes {
		if pfx, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil && pfx.Contains(ip) {
			return true
		}
	}
	for _, pfx := range extraPrefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// PingICMP sends a real WireGuard/DERP ICMP Echo Request via tsnet LocalClient.Ping(PingICMP).
// Returns nil error ONLY when the target genuinely replies (never fabricates fake replies).
func (s *Service) PingICMP(ctx context.Context, addr netip.Addr) (time.Duration, error) {
	if !addr.IsValid() {
		return 0, errors.New("invalid IP address")
	}
	ip := addr.Unmap()

	s.mu.RLock()
	lc := s.lc
	self := s.status.Self
	s.mu.RUnlock()

	if lc == nil {
		return 0, errors.New("tailscale is not running")
	}
	if self != nil {
		for _, raw := range self.Addrs {
			if selfIP, err := netip.ParseAddr(strings.TrimSpace(raw)); err == nil && selfIP.Unmap() == ip {
				return 0, nil
			}
		}
	}

	res, err := lc.Ping(ctx, ip, tailcfg.PingICMP)
	if err != nil {
		return 0, err
	}
	if res == nil {
		return 0, errors.New("empty ping response")
	}
	if strings.TrimSpace(res.Err) != "" {
		return 0, errors.New(res.Err)
	}
	return time.Duration(res.LatencySeconds * float64(time.Second)), nil
}

func parseRoutePrefixes(entries []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(entries))
	for _, raw := range entries {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if pfx, err := netip.ParsePrefix(trimmed); err == nil {
			out = append(out, pfx.Masked())
			continue
		}
		if ip, err := netip.ParseAddr(trimmed); err == nil {
			ip = ip.Unmap()
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
		}
	}
	return out
}

// Reconcile brings the in-process tsnet.Server in line with persisted settings.
func (s *Service) Reconcile(ctx context.Context, st config.AppState, upstreamPort int) {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	s.reconcileLocked(ctx, st, upstreamPort)
}

func (s *Service) reconcileLocked(ctx context.Context, st config.AppState, upstreamPort int) {
	enabled, upstream := config.ResolveTailscaleEffective(st.Settings)
	tsCfg := st.Settings.Tailscale
	hostname := strings.TrimSpace(tsCfg.Hostname)
	if hostname == "" {
		hostname = config.DefaultTailscaleHostname()
	}

	if !enabled {
		s.stopServerLocked("disabled", hostname, "DIRECT", "")
		return
	}

	if upstream == "DIRECT" {
		upstreamPort = 0
	}
	if err := s.ensureListeners(); err != nil {
		s.setErrorState(hostname, upstream, fmt.Sprintf("启动本地桥接失败: %v", err))
		return
	}

	s.mu.RLock()
	tunActive := s.tunActive
	s.mu.RUnlock()
	bindBypass := tunActive && upstream == "DIRECT" && runtime.GOOS == "darwin"
	sig := buildRestartSig(tsCfg, hostname, upstream, upstreamPort, bindBypass)

	extraPrefixes := parseRoutePrefixes(tsCfg.ExtraRoutes)
	s.mu.Lock()
	alreadyRunning := s.tsServer != nil && s.lc != nil && s.sig == sig
	lc := s.lc
	s.acceptRoutes = tsCfg.AcceptRoutes
	s.lastUpstreamPort = upstreamPort
	s.extraPrefixes = extraPrefixes
	s.mu.Unlock()

	if alreadyRunning {
		// Same identity & upstream — only update live prefs without dropping tailnet!
		prefCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.applyPrefsLocked(prefCtx, lc, tsCfg)
		s.mu.Lock()
		s.status.Enabled = true
		s.status.Hostname = hostname
		s.status.EffectiveUpstream = upstream
		s.mu.Unlock()
		return
	}

	s.stopServerLocked("starting", hostname, upstream, "")

	if err := s.store.EnsureDir(s.stateDir, 0o700); err != nil {
		s.setErrorState(hostname, upstream, fmt.Sprintf("创建 Tailscale 状态目录失败: %v", err))
		return
	}
	s.ensureCleanControlPlaneState(tsCfg.ControlURL)

	srv := &tsnet.Server{
		Dir:        s.stateDir,
		Hostname:   hostname,
		AuthKey:    tsCfg.AuthKey,
		ControlURL: tsCfg.ControlURL,
		Ephemeral:  tsCfg.Ephemeral,
		UserLogf: func(format string, args ...any) {
			s.logFn("tailscale", "info", fmt.Sprintf(format, args...))
		},
		Logf: func(format string, args ...any) {
			msg := fmt.Sprintf(format, args...)
			lower := strings.ToLower(msg)
			if strings.Contains(lower, "error") || strings.Contains(lower, "failed") || strings.Contains(lower, "warn") {
				s.logFn("tailscale", "warning", msg)
			}
		},
	}

	if upstream != "DIRECT" && upstreamPort > 0 {
		proxyAddr := fmt.Sprintf("127.0.0.1:%d", upstreamPort)
		srv.SystemDialer = func(dCtx context.Context, network, address string) (net.Conn, error) {
			return dialViaSOCKS5(dCtx, proxyAddr, address)
		}
		s.logFn("tailscale", "info", fmt.Sprintf("starting tsnet via upstream %s (%s)", upstream, proxyAddr))
	} else {
		srv.SystemDialer = dialDirectBypassTUN
		srv.SystemPacketListener = listenPacketDirectBypassTUN
		srv.LookupHook = lookupDirectBypassTUN
		s.logFn("tailscale", "info", fmt.Sprintf("starting tsnet directly (DIRECT, tunBypass=%v)", bindBypass))
	}

	srv.RegisterFallbackTCPHandler(func(src, dst netip.AddrPort) (func(net.Conn), bool) {
		if s.isProtectedLocalPort(dst.Port()) {
			return nil, true
		}
		return func(tailConn net.Conn) {
			s.bridgeInboundTCPToLocalhost(srv, src, dst, tailConn)
		}, true
	})

	if err := srv.Start(); err != nil {
		s.setErrorState(hostname, upstream, fmt.Sprintf("启动 Tailscale 失败: %v", err))
		return
	}

	localClient, err := srv.LocalClient()
	if err != nil {
		_ = srv.Close()
		s.setErrorState(hostname, upstream, fmt.Sprintf("初始化 Tailscale 控制客户端失败: %v", err))
		return
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	s.mu.Lock()
	s.tsServer = srv
	s.lc = localClient
	s.runCancel = runCancel
	s.sig = sig
	s.loginRequested = false
	s.status = RuntimeStatus{
		Enabled:           true,
		State:             "starting",
		LoginState:        "idle",
		Hostname:          hostname,
		EffectiveUpstream: upstream,
		Peers:             []MeshPeer{},
		UpdatedAt:         &now,
	}
	s.mu.Unlock()

	go s.watchIPNBus(runCtx, localClient, tsCfg)
}

// Stop pauses the running tsnet.Server while keeping the local bridge listeners ready.
func (s *Service) Stop() {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	s.mu.RLock()
	enabled := s.status.Enabled
	hostname := s.status.Hostname
	upstream := s.status.EffectiveUpstream
	s.mu.RUnlock()
	state := "disabled"
	if enabled {
		state = "stopped"
	}
	s.stopServerLocked(state, hostname, upstream, "")
}

// Close stops tsnet.Server and closes the local SOCKS5 bridge and DNS forwarder.
func (s *Service) Close() {
	s.Stop()
	s.bridgeMu.Lock()
	if s.bridge != nil {
		_ = s.bridge.Close()
		s.bridge = nil
	}
	if s.dnsFwd != nil {
		_ = s.dnsFwd.Close()
		s.dnsFwd = nil
	}
	s.bridgeMu.Unlock()
}

// normalizeControlURL canonicalizes control plane URLs for change detection.
// Official Tailscale default URLs canonicalize to "".
func normalizeControlURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimRight(trimmed, "/")
	var out string
	if idx := strings.Index(trimmed, "://"); idx > 0 {
		scheme := strings.ToLower(trimmed[:idx])
		rest := trimmed[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			out = scheme + "://" + strings.ToLower(rest[:slash]) + rest[slash:]
		} else {
			out = scheme + "://" + strings.ToLower(rest)
		}
	} else {
		out = strings.ToLower(trimmed)
	}
	if out == "https://controlplane.tailscale.com" || out == "https://login.tailscale.com" {
		return ""
	}
	return out
}

func extractObjControlURL(blob []byte) (string, bool) {
	var obj struct {
		ControlURL string `json:"ControlURL"`
	}
	if err := json.Unmarshal(blob, &obj); err != nil {
		return "", false
	}
	return normalizeControlURL(obj.ControlURL), true
}

// detectStoredControlURL inspects an existing tsnet FileStore tailscaled.state file to determine
// which control plane URL its active profile belongs to.
func detectStoredControlURL(statePath string) (normURL string, hasProfile bool, parseOK bool) {
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return "", false, false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", false, true
	}
	var entries map[string][]byte
	if err := json.Unmarshal(raw, &entries); err != nil {
		return "", false, false
	}

	curKey := strings.TrimSpace(string(entries["_current-profile"]))
	if curKey != "" {
		if blob, ok := entries[curKey]; ok {
			if u, ok := extractObjControlURL(blob); ok {
				return u, true, true
			}
		}
	}
	if blob, ok := entries["_daemon"]; ok {
		if u, ok := extractObjControlURL(blob); ok {
			return u, true, true
		}
	}
	if blob, ok := entries["_profiles"]; ok {
		var profs map[string]struct {
			Key        string `json:"Key"`
			ControlURL string `json:"ControlURL"`
		}
		if json.Unmarshal(blob, &profs) == nil && len(profs) > 0 {
			for _, p := range profs {
				if curKey != "" && p.Key == curKey {
					return normalizeControlURL(p.ControlURL), true, true
				}
			}
			for _, p := range profs {
				return normalizeControlURL(p.ControlURL), true, true
			}
		}
	}
	return "", false, true
}

// ensureCleanControlPlaneState wipes stale tailscaled.state whenever the user switches
// between official Tailscale ("") and a self-hosted Headscale server (or between two servers),
// while preserving authenticated legacy installs upgrading from pre-marker builds.
func (s *Service) ensureCleanControlPlaneState(controlURL string) {
	norm := normalizeControlURL(controlURL)
	markerPath := filepath.Join(s.stateDir, ".control_url")
	statePath := filepath.Join(s.stateDir, "tailscaled.state")

	markerBytes, markerErr := os.ReadFile(markerPath)
	_, stateStatErr := os.Stat(statePath)
	stateExists := stateStatErr == nil

	shouldWipe := false
	if markerErr == nil {
		if normalizeControlURL(string(markerBytes)) != norm {
			shouldWipe = true
		}
	} else if stateExists {
		storedNorm, hasProfile, parseOK := detectStoredControlURL(statePath)
		switch {
		case !parseOK:
			// Unknown/unparseable legacy state without marker: fail-safe and preserve it.
			shouldWipe = false
		case hasProfile:
			shouldWipe = storedNorm != norm
		default:
			// Unauthenticated stub (e.g. _machinekey only): safe to clear for custom Headscale.
			shouldWipe = norm != ""
		}
	}

	if shouldWipe {
		if entries, err := os.ReadDir(s.stateDir); err == nil {
			for _, ent := range entries {
				name := ent.Name()
				if name == "tailscaled.state" || strings.HasPrefix(name, "tailscaled.state.") {
					_ = os.Remove(filepath.Join(s.stateDir, name))
				}
			}
		}
		s.logFn("tailscale", "info", "control plane URL changed; cleared previous tailscaled.state for clean registration")
	}
	if s.store != nil {
		_ = s.store.WriteFileAtomic(markerPath, []byte(norm+"\n"), 0o600)
	} else {
		_ = os.WriteFile(markerPath, []byte(norm+"\n"), 0o600)
	}
}

func (s *Service) stopServerLocked(nextState, hostname, upstream, msg string) {
	s.mu.Lock()
	cancel := s.runCancel
	srv := s.tsServer
	s.runCancel = nil
	s.tsServer = nil
	s.lc = nil
	s.sig = ""
	s.loginRequested = false
	prevRoutes := s.peerRoutes
	s.peerRoutes = nil
	prevMagicSuffix := s.magicDNSSuffix
	s.magicDNSSuffix = ""
	now := time.Now().UTC()
	s.status = RuntimeStatus{
		Enabled:           nextState != "disabled",
		State:             nextState,
		LoginState:        "idle",
		Hostname:          hostname,
		EffectiveUpstream: upstream,
		Peers:             []MeshPeer{},
		Message:           msg,
		UpdatedAt:         &now,
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if srv != nil {
		done := make(chan struct{})
		go func() {
			_ = srv.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			s.logFn("tailscale", "warning", "timed out waiting for tsnet.Server.Close()")
		}
	}
	if (len(prevRoutes) > 0 || prevMagicSuffix != "") && s.onRoutesChanged != nil {
		s.onRoutesChanged(nil)
	}
}

func (s *Service) setErrorState(hostname, upstream, msg string) {
	now := time.Now().UTC()
	s.mu.Lock()
	s.status = RuntimeStatus{
		Enabled:           true,
		State:             "error",
		LoginState:        "failed",
		Hostname:          hostname,
		EffectiveUpstream: upstream,
		Peers:             []MeshPeer{},
		Message:           msg,
		UpdatedAt:         &now,
	}
	s.mu.Unlock()
	s.logFn("tailscale", "error", msg)
}

func (s *Service) watchIPNBus(ctx context.Context, lc *local.Client, initialCfg config.TailscaleConfig) {
	mask := ipn.NotifyInitialState | ipn.NotifyInitialNetMap | ipn.NotifyInitialPrefs
	watcher, err := lc.WatchIPNBus(ctx, mask)
	if err != nil {
		if ctx.Err() == nil {
			s.mu.Lock()
			h, u := s.status.Hostname, s.status.EffectiveUpstream
			s.mu.Unlock()
			s.setErrorState(h, u, fmt.Sprintf("订阅 Tailscale 状态总线失败: %v", err))
		}
		return
	}
	defer watcher.Close()

	// Apply initial preferences in background once watcher is established.
	go func() {
		pCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		_ = s.applyPrefsLocked(pCtx, lc, initialCfg)
	}()

	// Periodic refresh while connected for fresh online flags and byte counters.
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.mu.RLock()
				connected := s.status.State == "connected"
				s.mu.RUnlock()
				if connected {
					rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
					s.refreshStatus(rCtx, lc)
					cancel()
				}
			}
		}
	}()

	for {
		n, err := watcher.Next()
		if err != nil {
			if ctx.Err() == nil {
				s.logFn("tailscale", "warning", fmt.Sprintf("IPN bus closed: %v", err))
			}
			return
		}
		s.handleNotify(ctx, lc, n)
	}
}

func (s *Service) handleNotify(ctx context.Context, lc *local.Client, n ipn.Notify) {
	var shouldTriggerLogin bool
	var shouldRefresh bool
	now := time.Now().UTC()

	s.mu.Lock()
	if n.State != nil {
		switch *n.State {
		case ipn.NoState, ipn.InUseOtherUser, ipn.Starting:
			s.status.State = "starting"
			s.status.LoginState = "idle"
		case ipn.NeedsLogin:
			s.status.State = "needs_login"
			if !s.loginRequested && s.status.AuthURL == "" {
				s.loginRequested = true
				s.status.LoginState = "fetching"
				shouldTriggerLogin = true
			}
		case ipn.NeedsMachineAuth:
			s.status.State = "needs_approval"
			s.status.AuthURL = ""
			s.status.LoginState = "idle"
		case ipn.Running:
			s.status.State = "connected"
			s.status.AuthURL = ""
			s.status.LoginError = ""
			s.status.LoginState = "idle"
			s.status.Message = ""
			s.loginRequested = false
			shouldRefresh = true
		case ipn.Stopped:
			s.status.State = "stopped"
			s.status.LoginState = "idle"
		}
		s.status.UpdatedAt = &now
	}

	if n.BrowseToURL != nil && strings.TrimSpace(*n.BrowseToURL) != "" {
		s.status.AuthURL = strings.TrimSpace(*n.BrowseToURL)
		s.status.LoginState = "ready"
		s.status.LoginError = ""
		if s.status.State != "connected" {
			s.status.State = "needs_login"
		}
		s.status.UpdatedAt = &now
	}

	if n.ErrMessage != nil && strings.TrimSpace(*n.ErrMessage) != "" {
		errText := strings.TrimSpace(*n.ErrMessage)
		s.status.LoginError = errText
		s.status.Message = errText
		if s.status.LoginState == "fetching" {
			s.status.LoginState = "failed"
		}
		if s.status.State == "starting" {
			s.status.State = "error"
		}
		s.status.UpdatedAt = &now
	}

	if n.NetMap != nil || n.Prefs != nil {
		shouldRefresh = true
	}
	s.mu.Unlock()

	if shouldTriggerLogin {
		go func() {
			lCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if err := lc.StartLoginInteractive(lCtx); err != nil && ctx.Err() == nil {
				s.mu.Lock()
				if s.status.LoginState == "fetching" {
					s.status.LoginState = "failed"
					s.status.LoginError = err.Error()
				}
				s.mu.Unlock()
			}
		}()
	}

	if shouldRefresh {
		rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		s.refreshStatus(rCtx, lc)
		cancel()
	}
}

func (s *Service) refreshStatus(ctx context.Context, lc *local.Client) {
	st, err := lc.Status(ctx)
	if err != nil || st == nil {
		return
	}

	s.mu.RLock()
	acceptRoutes := s.acceptRoutes
	s.mu.RUnlock()

	tailnetName := ""
	if st.CurrentTailnet != nil {
		tailnetName = strings.TrimSpace(st.CurrentTailnet.Name)
	}
	magicSuffix := strings.TrimSuffix(strings.TrimSpace(st.MagicDNSSuffix), ".")

	var selfPeer *MeshPeer
	var selfIPv4 string
	if st.Self != nil {
		sp := mapPeerStatus(st.Self, false, false)
		selfPeer = &sp
		for _, a := range sp.Addrs {
			if !strings.Contains(a, ":") {
				selfIPv4 = a
				break
			}
		}
		if selfIPv4 == "" && len(sp.Addrs) > 0 {
			selfIPv4 = sp.Addrs[0]
		}
	}

	routeSet := make(map[string]struct{})
	peers := make([]MeshPeer, 0, len(st.Peer))
	onlineCount := 0
	activeExitID := ""
	for _, p := range st.Peer {
		if p == nil {
			continue
		}
		mp := mapPeerStatus(p, acceptRoutes, p.ExitNode)
		if mp.Online {
			onlineCount++
		}
		if p.ExitNode {
			activeExitID = mp.ID
		}
		for _, r := range mp.Routes {
			routeSet[r] = struct{}{}
		}
		peers = append(peers, mp)
	}
	sortPeers(peers)

	routes := make([]string, 0, len(routeSet))
	for r := range routeSet {
		routes = append(routes, r)
	}
	slices.Sort(routes)

	now := time.Now().UTC()
	s.mu.Lock()
	s.status.TailnetName = tailnetName
	s.status.MagicDNSSuffix = magicSuffix
	s.status.Self = selfPeer
	if selfIPv4 != "" {
		s.status.TailscaleIP = selfIPv4
	}
	s.status.Peers = peers
	s.status.OnlineCount = onlineCount
	s.status.ExitNode = activeExitID
	if st.BackendState == "Running" {
		s.status.State = "connected"
		s.status.AuthURL = ""
		s.status.LoginState = "idle"
		s.status.LoginError = ""
		s.status.Message = ""
	} else if st.AuthURL != "" && s.status.AuthURL == "" {
		s.status.AuthURL = st.AuthURL
		s.status.LoginState = "ready"
		s.status.State = "needs_login"
	}
	s.status.UpdatedAt = &now
	magicSuffixChanged := s.magicDNSSuffix != magicSuffix
	if magicSuffixChanged {
		s.magicDNSSuffix = magicSuffix
	}
	routesChanged := !slices.Equal(s.peerRoutes, routes)
	if routesChanged {
		s.peerRoutes = routes
	}
	cb := s.onRoutesChanged
	s.mu.Unlock()

	if (routesChanged || magicSuffixChanged) && cb != nil {
		cb(append([]string(nil), routes...))
	}
}

func mapPeerStatus(p *ipnstate.PeerStatus, includeRoutes, isExit bool) MeshPeer {
	addrs := make([]string, 0, len(p.TailscaleIPs))
	for _, a := range p.TailscaleIPs {
		addrs = append(addrs, a.String())
	}
	var routes []string
	if includeRoutes && p.PrimaryRoutes != nil {
		for _, r := range p.PrimaryRoutes.All() {
			if r.Bits() == 0 {
				continue // skip default 0.0.0.0/0 / ::/0 exit-node routes
			}
			if r.IsSingleIP() && slices.Contains(p.TailscaleIPs, r.Addr()) {
				continue
			}
			routes = append(routes, r.Masked().String())
		}
		slices.Sort(routes)
	}
	var lastSeen, keyExpiry string
	if !p.LastSeen.IsZero() {
		lastSeen = p.LastSeen.UTC().Format(time.RFC3339)
	}
	if p.KeyExpiry != nil && !p.KeyExpiry.IsZero() {
		keyExpiry = p.KeyExpiry.UTC().Format(time.RFC3339)
	}
	return MeshPeer{
		ID:         string(p.ID),
		Name:       strings.TrimSpace(p.HostName),
		DNSName:    strings.TrimSuffix(strings.TrimSpace(p.DNSName), "."),
		Addrs:      addrs,
		OS:         strings.TrimSpace(p.OS),
		Online:     p.Online,
		ExitOption: p.ExitNodeOption,
		IsExitNode: isExit,
		LastSeen:   lastSeen,
		KeyExpiry:  keyExpiry,
		Routes:     routes,
		RxBytes:    p.RxBytes,
		TxBytes:    p.TxBytes,
	}
}

func sortPeers(peers []MeshPeer) {
	slices.SortFunc(peers, func(a, b MeshPeer) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		na := strings.ToLower(a.Name)
		nb := strings.ToLower(b.Name)
		if na != nb {
			return strings.Compare(na, nb)
		}
		return strings.Compare(a.ID, b.ID)
	})
}

func (s *Service) applyPrefsLocked(ctx context.Context, lc *local.Client, cfg config.TailscaleConfig) error {
	mp := &ipn.MaskedPrefs{
		Prefs: ipn.Prefs{
			CorpDNS:                cfg.AcceptDNS,
			RouteAll:               cfg.AcceptRoutes,
			ExitNodeAllowLANAccess: cfg.ExitNodeAllowLAN,
		},
		CorpDNSSet:                true,
		RouteAllSet:               true,
		ExitNodeAllowLANAccessSet: true,
	}
	if exit := strings.TrimSpace(cfg.ExitNode); exit != "" {
		if st, err := lc.Status(ctx); err == nil && st != nil {
			matchedID := false
			for _, p := range st.Peer {
				if p != nil && string(p.ID) == exit {
					mp.ExitNodeID = p.ID
					mp.ExitNodeIDSet = true
					matchedID = true
					break
				}
			}
			if !matchedID {
				if err := mp.SetExitNodeIP(exit, st); err == nil {
					mp.ExitNodeIPSet = true
					mp.ExitNodeIDSet = true
				}
			}
		}
	}
	_, err := lc.EditPrefs(ctx, mp)
	return err
}

// RequestLogin asks tsnet for a fresh interactive browser OAuth login URL.
func (s *Service) RequestLogin(ctx context.Context) error {
	s.mu.Lock()
	lc := s.lc
	if lc == nil {
		s.mu.Unlock()
		return errors.New("Tailscale 尚未启动")
	}
	prevURL := strings.TrimSpace(s.status.AuthURL)
	s.status.LoginState = "fetching"
	s.status.LoginError = ""
	s.loginRequested = true
	s.mu.Unlock()

	lCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := lc.StartLoginInteractive(lCtx); err != nil {
		s.mu.Lock()
		s.status.LoginState = "failed"
		s.status.LoginError = err.Error()
		s.mu.Unlock()
		return err
	}

	// Wait briefly for BrowseToURL on the IPN bus (with lc.Status fallback) so the
	// HTTP response immediately carries the fresh authUrl whenever control responds quickly.
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()

	ticks := 0
waitLoop:
	for {
		s.mu.RLock()
		curState := s.status.State
		curLoginState := s.status.LoginState
		curURL := strings.TrimSpace(s.status.AuthURL)
		s.mu.RUnlock()

		if curState == "connected" || curState == "needs_approval" || curLoginState == "failed" {
			break
		}
		if curURL != "" && (prevURL == "" || curURL != prevURL) {
			break
		}

		select {
		case <-ctx.Done():
			break waitLoop
		case <-deadline.C:
			break waitLoop
		case <-ticker.C:
			ticks++
			if ticks == 4 || ticks == 10 || ticks == 20 {
				pollCtx, pollCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				st, err := lc.Status(pollCtx)
				if err == nil && st != nil {
					if st.BackendState == "Running" {
						s.refreshStatus(pollCtx, lc)
						pollCancel()
						break waitLoop
					}
					if u := strings.TrimSpace(st.AuthURL); u != "" {
						now := time.Now().UTC()
						s.mu.Lock()
						s.status.AuthURL = u
						s.status.LoginState = "ready"
						s.status.State = "needs_login"
						s.status.LoginError = ""
						s.status.UpdatedAt = &now
						s.mu.Unlock()
						pollCancel()
						break waitLoop
					}
				}
				pollCancel()
			}
		}
	}

	s.mu.Lock()
	if strings.TrimSpace(s.status.AuthURL) != "" && s.status.LoginState == "fetching" {
		s.status.LoginState = "ready"
	}
	s.mu.Unlock()
	return nil
}

// SetExitNode hot-switches the active Tailnet Exit Node via EditPrefs without restarting tsnet or Mihomo.
func (s *Service) SetExitNode(ctx context.Context, exitNode string) error {
	s.mu.RLock()
	lc := s.lc
	s.mu.RUnlock()
	if lc == nil {
		return errors.New("Tailscale 尚未连接")
	}

	target := strings.TrimSpace(exitNode)
	mp := &ipn.MaskedPrefs{}
	if target == "" {
		mp.ExitNodeID = ""
		mp.ExitNodeIP = netip.Addr{}
		mp.ExitNodeIDSet = true
		mp.ExitNodeIPSet = true
	} else {
		st, err := lc.Status(ctx)
		if err != nil || st == nil {
			return fmt.Errorf("获取 Tailscale 状态失败: %w", err)
		}
		matched := false
		for _, p := range st.Peer {
			if p != nil && string(p.ID) == target {
				mp.ExitNodeID = p.ID
				mp.ExitNodeIDSet = true
				matched = true
				break
			}
		}
		if !matched {
			if err := mp.SetExitNodeIP(target, st); err != nil {
				return fmt.Errorf("无效的 Exit Node %q: %w", target, err)
			}
			mp.ExitNodeIPSet = true
			mp.ExitNodeIDSet = true
		}
	}

	if _, err := lc.EditPrefs(ctx, mp); err != nil {
		return fmt.Errorf("切换 Exit Node 失败: %w", err)
	}
	rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	s.refreshStatus(rCtx, lc)
	cancel()
	return nil
}

// PingPeer sends a Tailscale Disco ping to a peer's Tailscale IP and returns path + latency.
func (s *Service) PingPeer(ctx context.Context, addr string) (PingResult, error) {
	s.mu.RLock()
	lc := s.lc
	s.mu.RUnlock()
	if lc == nil {
		return PingResult{Target: addr, Error: "Tailscale 尚未连接"}, errors.New("Tailscale 尚未连接")
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(addr))
	if err != nil {
		return PingResult{Target: addr, Error: "无效的 IP 地址"}, fmt.Errorf("invalid IP %q: %w", addr, err)
	}
	pCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	res, err := lc.Ping(pCtx, ip, tailcfg.PingDisco)
	if err != nil {
		return PingResult{Target: addr, Error: err.Error()}, err
	}
	if res.Err != "" {
		return PingResult{Target: addr, Error: res.Err}, errors.New(res.Err)
	}

	out := PingResult{
		Target:    addr,
		LatencyMs: res.LatencySeconds * 1000.0,
	}
	switch {
	case res.Endpoint != "":
		out.Path = "direct"
		out.Via = res.Endpoint
	case res.PeerRelay != "":
		out.Path = "peer"
		out.Via = res.PeerRelay
	default:
		out.Path = "relay"
		if res.DERPRegionCode != "" {
			out.Via = res.DERPRegionCode
		} else if res.DERPRegionID > 0 {
			out.Via = fmt.Sprintf("DERP-%d", res.DERPRegionID)
		}
	}
	return out, nil
}

// Logout retires any persisted AuthKey FIRST, calls LocalClient.Logout to unregister from
// the control plane, wipes local state, and restarts into needs_login if still enabled.
func (s *Service) Logout(ctx context.Context) error {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()

	// Clear saved authKey first so a restart during logout cannot auto-rejoin.
	nextState, err := s.store.Update(func(st *config.AppState) error {
		st.Settings.Tailscale.AuthKey = ""
		st.Settings.Tailscale.AuthKeyConfigured = false
		st.Settings.Tailscale.ExitNode = ""
		return nil
	})
	if err != nil {
		return err
	}

	s.mu.RLock()
	lc := s.lc
	upstreamPort := s.lastUpstreamPort
	s.mu.RUnlock()

	if lc != nil {
		lCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		if lErr := lc.Logout(lCtx); lErr != nil {
			s.logFn("tailscale", "warning", fmt.Sprintf("control-plane logout returned: %v", lErr))
		}
		cancel()
	}

	hostname := strings.TrimSpace(nextState.Settings.Tailscale.Hostname)
	if hostname == "" {
		hostname = config.DefaultTailscaleHostname()
	}
	s.stopServerLocked("disabled", hostname, "DIRECT", "")

	if err := os.RemoveAll(s.stateDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove tailscale state dir: %w", err)
	}
	s.logFn("tailscale", "info", "logged out and cleared Tailscale state")

	if enabled, _ := config.ResolveTailscaleEffective(nextState.Settings); enabled {
		s.reconcileLocked(ctx, nextState, upstreamPort)
	}
	return nil
}
