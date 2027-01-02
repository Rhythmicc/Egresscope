package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/authorize"
	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
	"github.com/Rhythmicc/Egresscope/clients/core/profile"
	"github.com/Rhythmicc/Egresscope/clients/core/service"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"
	"github.com/Rhythmicc/Egresscope/clients/core/sysproxy"
)

// CoreController abstracts Mihomo lifecycle and controller queries for handlers and tests.
type CoreController interface {
	Status() core.RuntimeStatus
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	ApplyState(ctx context.Context, next config.AppState, forceRestart bool) error
	ReloadRenderedConfig(ctx context.Context, next config.AppState) error
	RefreshRuleProviders(ctx context.Context, providerIDs []string) error
	Logs() []core.LogEntry
	LatestTraffic() core.TrafficSample
	TrafficHistory() []core.TrafficSample
	GetProxies(ctx context.Context) (map[string]core.ProxyNode, error)
	SelectProxy(ctx context.Context, group, target string) error
	TestProxyDelay(ctx context.Context, name, testURL string, timeoutMs int) (int, error)
	TestGroupDelay(ctx context.Context, group, testURL string, timeoutMs int) (map[string]int, error)
	GetConnections(ctx context.Context) (core.ConnectionsSnapshot, error)
	GetConnectionsSummary(ctx context.Context) (core.ConnectionsSummary, error)
	CloseConnection(ctx context.Context, id string) error
	GeoIPStatus() core.GeoIPStatus
	UpdateGeoIP(ctx context.Context) (core.GeoIPStatus, error)
	ImportGeoIP(ctx context.Context, data []byte) (core.GeoIPStatus, error)
	TailscaleStatus() core.TailscaleRuntime
	KickstartTailscale()
	TailscaleLogin(ctx context.Context) error
	SetTailscaleExitNode(ctx context.Context, exitNode string) error
	PingTailscalePeer(ctx context.Context, addr string) (core.TailscalePingResult, error)
	LogoutTailscale(ctx context.Context) error
	CachedEgress() core.EgressInfo
	ProbeEgress(ctx context.Context, force bool) core.EgressInfo
	CachedServices() core.ServiceProbesSnapshot
	ProbeServices(ctx context.Context, force bool) core.ServiceProbesSnapshot
	InvalidateDiagnosticsCache()
	SmartStatus() smart.StatusSnapshot
	ResetSmart(group string) error
	SmartTelemetry() []smart.TelemetryRecord
	ListGatewayDevices(ctx context.Context) core.GatewayDevicesSnapshot
	DisconnectGatewayDevice(ctx context.Context, ip string) (int, error)
	TraceRoute(ctx context.Context, req core.TraceRequest) (core.TraceResult, error)
	OnNetworkChanged(ctx context.Context, networkKey string) error
	SetSuspended(suspended bool)
	TrimMemory()
}

// SysproxyController abstracts macOS system proxy configuration.
type SysproxyController interface {
	Enable(ctx context.Context, port int) ([]string, error)
	Disable(ctx context.Context) error
	ActiveServices() []string
}

// BypassAwareSysproxy is optionally implemented by desktop sysproxy controllers
// that support custom bypass lists (e.g. User Mode Tailscale forwarding).
type BypassAwareSysproxy interface {
	EnableWithBypass(ctx context.Context, port int, bypassDomains []string) ([]string, error)
}

// ProfileFetcher abstracts fetching and validating Clash/Mihomo profiles.
type ProfileFetcher interface {
	Fetch(ctx context.Context, rawURL string) (profile.Result, error)
}

// ConnectivityProber verifies outbound reachability (via local mixedPort when viaProxy is true,
// or direct when false) for baseline endpoints plus any caller-requested verifyTargets.
type ConnectivityProber func(ctx context.Context, mixedPort int, viaProxy bool, verifyTargets []string) error

// Dependencies wires all subsystem dependencies for the HTTP API server.
type Dependencies struct {
	Store              *config.Store
	Core               CoreController
	Sysproxy           SysproxyController
	Fetcher            ProfileFetcher
	Mode               string
	Privileged         bool
	IPCToken           string
	AgentToken         string
	IPCPort            int
	ServiceInspector   func(ctx context.Context, runningMode string) service.Status
	ConnectivityProber ConnectivityProber
	SelfUpgradeInstall func(authorize.VerifyOptions) (int, error)
	SelfUpgradeRestart func()
	OnShutdown         func()
}
type handler struct {
	deps       Dependencies
	svcCacheMu sync.Mutex
	svcCache   service.Status
	svcCacheAt time.Time
	leaseMu    sync.Mutex
	activeLease *agentLease
}

type authPrincipal string

const (
	principalGUI   authPrincipal = "gui"
	principalAgent authPrincipal = "agent"
)

type principalCtxKey struct{}

func principalFromContext(ctx context.Context) authPrincipal {
	if v, ok := ctx.Value(principalCtxKey{}).(authPrincipal); ok && v != "" {
		return v
	}
	return principalGUI
}

func (h *handler) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if !strings.HasPrefix(authHeader, prefix) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
			return
		}
		token := strings.TrimPrefix(authHeader, prefix)
		var principal authPrincipal
		switch {
		case h.deps.IPCToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(h.deps.IPCToken)) == 1:
			principal = principalGUI
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Egresscope-Actor")), "agent") {
				principal = principalAgent
			}
		case h.deps.AgentToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(h.deps.AgentToken)) == 1:
			principal = principalAgent
		default:
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid bearer token")
			return
		}
		ctx := context.WithValue(r.Context(), principalCtxKey{}, principal)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
func (h *handler) canEnableTUN() bool {
	return h.deps.Privileged || h.deps.Mode == "android" || h.deps.Mode == "ios-extension" || h.deps.Mode == "ios-app"
}
func (h *handler) enableSysproxy(ctx context.Context, settings config.Settings) ([]string, error) {
	if !h.deps.Privileged && settings.Tailscale.Enabled {
		if aware, ok := h.deps.Sysproxy.(BypassAwareSysproxy); ok {
			return aware.EnableWithBypass(ctx, settings.MixedPort, sysproxy.BypassDomainsForTailscaleUserMode())
		}
	}
	return h.deps.Sysproxy.Enable(ctx, settings.MixedPort)
}
func (h *handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       h.deps.Mode,
		"privileged": h.deps.Privileged,
		"pid":        os.Getpid(),
	})
}
func (h *handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	st := h.deps.Store.GetState()
	coreSt := h.deps.Core.Status()
	svcSt := h.inspectService(r.Context())

	isAgent := principalFromContext(r.Context()) == principalAgent
	activeProfiles := redactProfilesForPrincipal(st.ActiveProfiles(), isAgent)
	activeIDs := st.EffectiveActiveProfileIDs()
	var activeProfile *config.Profile
	if len(activeProfiles) > 0 {
		p := activeProfiles[0]
		activeProfile = &p
	}

	var memory, uploadTotal, downloadTotal int64
	var activeConnections int
	if coreSt.Running {
		connCtx, cancel := context.WithTimeout(r.Context(), 1*time.Second)
		if summary, err := h.deps.Core.GetConnectionsSummary(connCtx); err == nil {
			memory = summary.Memory
			uploadTotal = summary.UploadTotal
			downloadTotal = summary.DownloadTotal
			activeConnections = summary.Count
		}
		cancel()
	}

	trafficHistory := h.deps.Core.TrafficHistory()
	if trafficHistory == nil {
		trafficHistory = []core.TrafficSample{}
	}
	sysproxyServices := h.deps.Sysproxy.ActiveServices()
	if sysproxyServices == nil {
		sysproxyServices = []string{}
	}

	tunInterfaceActive := coreSt.Running && ((st.Settings.ProxyEnabled && st.Settings.TUNEnabled) || st.Settings.Tailscale.Enabled) && h.canEnableTUN()
	if coreSt.TUNKnown {
		tunInterfaceActive = coreSt.TUNActive
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"running":                   coreSt.Running,
		"proxyRunning":              coreSt.ProxyRunning,
		"mode":                      h.deps.Mode,
		"privileged":                h.deps.Privileged,
		"serviceInstalled":          svcSt.Installed,
		"serviceLoaded":             svcSt.Loaded,
		"daemonVersion":             service.DaemonVersion,
		"daemonPid":                 os.Getpid(),
		"corePid":                   coreSt.PID,
		"coreVersion":               coreSt.CoreVersion,
		"coreStartedAt":             coreSt.StartedAt,
		"lastError":                 coreSt.LastError,
		"settings":                  config.RedactSettings(st.Settings),
		"activeProfile":             activeProfile,
		"activeProfileIds":          activeIDs,
		"activeProfiles":            activeProfiles,
		"traffic":                   h.deps.Core.LatestTraffic(),
		"trafficHistory":            trafficHistory,
		"memory":                    memory,
		"uploadTotal":               uploadTotal,
		"downloadTotal":             downloadTotal,
		"activeConnections":         activeConnections,
		"sysproxyServices":          sysproxyServices,
		"tunInterfaceActive":        tunInterfaceActive,
		"tunDevice":                 coreSt.TUNDevice,
		"tunScope":                  coreSt.TUNScope,
		"gatewayActive":             coreSt.GatewayActive,
		"externalTailscaleDetected": coreSt.ExternalTailscale,
		"externalTailscaleIface":    coreSt.ExternalTailscaleIface,
		"geoip":                     h.deps.Core.GeoIPStatus(),
		"lanIp":                     core.DetectLANIP(),
		"tailscale":                 h.deps.Core.TailscaleStatus(),
		"rulesSummary":              config.SummarizeRules(st.Rules),
		"egress":                    h.deps.Core.CachedEgress(),
		"services":                  h.deps.Core.CachedServices(),
	})
}
func (h *handler) handleCoreStart(w http.ResponseWriter, r *http.Request) {
	prevState := h.deps.Store.GetState()
	if (prevState.Settings.TUNEnabled || prevState.Settings.GatewayMode) && !h.canEnableTUN() {
		writeError(w, http.StatusConflict, "service_required", "TUN / Gateway mode requires privileged Service Mode (LaunchDaemon)")
		return
	}
	wasRunning := h.deps.Core.Status().Running
	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		s.Settings.ProxyEnabled = true
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}
	if err := h.deps.Core.ApplyState(r.Context(), nextState, false); err != nil {
		_, _ = h.deps.Store.Update(func(s *config.AppState) error {
			s.Settings.ProxyEnabled = prevState.Settings.ProxyEnabled
			return nil
		})
		if !wasRunning && !prevState.Settings.Tailscale.Enabled {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			defer cancel()
			_ = h.deps.Core.Stop(ctx)
		}
		writeError(w, http.StatusInternalServerError, "core_start_failed", err.Error())
		return
	}
	if nextState.Settings.SystemProxy {
		if _, err := h.enableSysproxy(r.Context(), nextState.Settings); err != nil {
			writeError(w, http.StatusInternalServerError, "sysproxy_failed", err.Error())
			return
		}
	}
	h.handleStatus(w, r)
}
func (h *handler) handleCoreStop(w http.ResponseWriter, r *http.Request) {
	_ = h.deps.Sysproxy.Disable(r.Context())
	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		s.Settings.ProxyEnabled = false
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}
	if nextState.Settings.Tailscale.Enabled {
		if err := h.deps.Core.ApplyState(r.Context(), nextState, false); err != nil {
			writeError(w, http.StatusInternalServerError, "core_stop_failed", err.Error())
			return
		}
	} else {
		if err := h.deps.Core.Stop(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "core_stop_failed", err.Error())
			return
		}
	}
	h.handleStatus(w, r)
}
func (h *handler) handleCoreRestart(w http.ResponseWriter, r *http.Request) {
	st := h.deps.Store.GetState()
	if st.Settings.ProxyEnabled && st.Settings.TUNEnabled && !h.canEnableTUN() {
		writeError(w, http.StatusConflict, "service_required", "TUN mode requires privileged Service Mode (LaunchDaemon)")
		return
	}
	if err := h.deps.Core.ApplyState(r.Context(), st, true); err != nil {
		writeError(w, http.StatusInternalServerError, "core_restart_failed", err.Error())
		return
	}
	if st.Settings.ProxyEnabled && st.Settings.SystemProxy {
		if _, err := h.enableSysproxy(r.Context(), st.Settings); err != nil {
			writeError(w, http.StatusInternalServerError, "sysproxy_failed", err.Error())
			return
		}
	}
	h.handleStatus(w, r)
}
func (h *handler) handleDaemonShutdown(w http.ResponseWriter, r *http.Request) {
	_ = h.deps.Sysproxy.Disable(r.Context())
	_ = h.deps.Core.Stop(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	if h.deps.OnShutdown != nil {
		go func() {
			time.Sleep(100 * time.Millisecond)
			h.deps.OnShutdown()
		}()
	}
}
func decodeJSON(r *http.Request, dst any) error {
	return decodeJSONWithLimit(r, dst, 1<<20)
}
func decodeJSONWithLimit(r *http.Request, dst any, maxBytes int64) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBytes))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": msg,
		"code":  code,
	})
}
