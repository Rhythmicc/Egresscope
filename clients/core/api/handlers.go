package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
	"github.com/Rhythmicc/Egresscope/clients/core/profile"
	"github.com/Rhythmicc/Egresscope/clients/core/service"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"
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
}

// SysproxyController abstracts macOS system proxy configuration.
type SysproxyController interface {
	Enable(ctx context.Context, port int) ([]string, error)
	Disable(ctx context.Context) error
	ActiveServices() []string
}

// ProfileFetcher abstracts fetching and validating Clash/Mihomo profiles.
type ProfileFetcher interface {
	Fetch(ctx context.Context, rawURL string) (profile.Result, error)
}

// Dependencies wires all subsystem dependencies for the HTTP API server.
type Dependencies struct {
	Store            *config.Store
	Core             CoreController
	Sysproxy         SysproxyController
	Fetcher          ProfileFetcher
	Mode             string
	Privileged       bool
	IPCToken         string
	IPCPort          int
	ServiceInspector func(ctx context.Context, runningMode string) service.Status
	OnShutdown       func()
}

type handler struct {
	deps       Dependencies
	svcCacheMu sync.Mutex
	svcCache   service.Status
	svcCacheAt time.Time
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
		if subtle.ConstantTimeCompare([]byte(token), []byte(h.deps.IPCToken)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handler) canEnableTUN() bool {
	return h.deps.Privileged || h.deps.Mode == "android"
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

	activeProfiles := redactProfiles(st.ActiveProfiles())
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
	if prevState.Settings.TUNEnabled && !h.canEnableTUN() {
		writeError(w, http.StatusConflict, "service_required", "TUN mode requires privileged Service Mode (LaunchDaemon)")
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
		if _, err := h.deps.Sysproxy.Enable(r.Context(), nextState.Settings.MixedPort); err != nil {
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
		if _, err := h.deps.Sysproxy.Enable(r.Context(), st.Settings.MixedPort); err != nil {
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

func (h *handler) handleListProfiles(w http.ResponseWriter, _ *http.Request) {
	st := h.deps.Store.GetState()
	writeJSON(w, http.StatusOK, map[string]any{
		"activeProfileId":  st.ActiveProfileID,
		"activeProfileIds": st.EffectiveActiveProfileIDs(),
		"profiles":         redactProfiles(st.Profiles),
	})
}

func (h *handler) handleAddProfile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name              string  `json:"name"`
		URL               string  `json:"url"`
		YAML              string  `json:"yaml"`
		Kind              string  `json:"kind"`
		Activate          *bool   `json:"activate"`
		TailscaleUpstream *string `json:"tailscaleUpstream"`
		TailscaleDisabled *bool   `json:"tailscaleDisabled"`
	}
	if err := decodeJSONWithLimit(r, &req, 18<<20); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	rawURL := strings.TrimSpace(req.URL)
	rawYAMLText := strings.TrimSpace(req.YAML)
	if rawURL != "" && rawYAMLText != "" {
		writeError(w, http.StatusBadRequest, "bad_request", "请提供订阅链接或本地 YAML 内容，不要同时填写两项")
		return
	}

	reqKind := strings.ToLower(strings.TrimSpace(req.Kind))
	var res profile.Result
	var kind string
	if rawYAMLText != "" {
		switch reqKind {
		case "", "local_yaml":
			kind = "local_yaml"
		default:
			writeError(w, http.StatusBadRequest, "bad_request", "不支持的本地配置类型")
			return
		}
		parsed, err := profile.ParseLocalYAML([]byte(req.YAML), "本地 Clash 配置")
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_yaml", err.Error())
			return
		}
		res = parsed
	} else {
		if rawURL == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "请填写订阅地址或导入本地 YAML 配置")
			return
		}
		switch reqKind {
		case "", "subscription":
			kind = "subscription"
		default:
			writeError(w, http.StatusBadRequest, "bad_request", "不支持的订阅配置类型")
			return
		}
		fetched, err := h.deps.Fetcher.Fetch(r.Context(), rawURL)
		if err != nil {
			writeError(w, http.StatusBadGateway, "profile_fetch_failed", err.Error())
			return
		}
		res = fetched
	}

	id := config.GenerateRandomHex(8)
	rawFile, err := h.deps.Store.SaveProfileYAML(id, res.RawYAML)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "profile_save_failed", err.Error())
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = res.SuggestedName
	}

	activate := true
	if req.Activate != nil {
		activate = *req.Activate
	}

	nodeCount := res.NodeCount
	if nodes, extractErr := config.ExtractProxyNodes(res.RawYAML); extractErr == nil && len(nodes) > 0 {
		nodeCount = len(nodes)
	}

	prof := config.Profile{
		ID:                id,
		Name:              name,
		URL:               rawURL,
		Kind:              kind,
		SourceHint:        res.SourceHint,
		UpdatedAt:         time.Now().UTC(),
		NodeCount:         nodeCount,
		Upload:            res.Upload,
		Download:          res.Download,
		Total:             res.Total,
		Expire:            res.Expire,
		RawFile:           rawFile,
		TailscaleUpstream: strings.TrimSpace(derefString(req.TailscaleUpstream)),
		TailscaleDisabled: derefBool(req.TailscaleDisabled),
	}

	var previousActive string
	var previousActiveIDs []string
	var previousProxyEnabled bool
	nextState, err := h.deps.Store.Update(func(st *config.AppState) error {
		previousActive = st.ActiveProfileID
		previousActiveIDs = append([]string(nil), st.EffectiveActiveProfileIDs()...)
		previousProxyEnabled = st.Settings.ProxyEnabled
		st.Profiles = append(st.Profiles, prof)
		if activate || len(previousActiveIDs) == 0 {
			nextIDs := append([]string(nil), previousActiveIDs...)
			nextIDs = append(nextIDs, prof.ID)
			st.ActiveProfileIDs = nextIDs
			st.ActiveProfileID = nextIDs[0]
			st.Settings.ProxyEnabled = true
		}
		return nil
	})
	if err != nil {
		_ = h.deps.Store.DeleteProfileYAML(id)
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	if nextState.IsProfileActive(prof.ID) {
		wasRunning := h.deps.Core.Status().Running
		if applyErr := h.deps.Core.ApplyState(r.Context(), nextState, false); applyErr != nil {
			restored, restoreErr := h.deps.Store.Update(func(st *config.AppState) error {
				if i := findProfileIndex(st.Profiles, id); i >= 0 {
					st.Profiles = append(st.Profiles[:i], st.Profiles[i+1:]...)
				}
				st.ActiveProfileIDs = previousActiveIDs
				st.ActiveProfileID = previousActive
				st.Settings.ProxyEnabled = previousProxyEnabled
				return nil
			})
			if restoreErr == nil {
				_ = h.deps.Store.DeleteProfileYAML(id)
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
				defer cancel()
				if wasRunning {
					_ = h.deps.Core.ApplyState(ctx, restored, false)
				} else {
					_ = h.deps.Core.Stop(ctx)
				}
			}
			writeError(w, http.StatusInternalServerError, "core_apply_failed", "无法加载新配置，已自动回退到先前配置")
			return
		}
	}

	writeJSON(w, http.StatusCreated, redactProfile(prof))
}

func (h *handler) handleEditProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st := h.deps.Store.GetState()
	idx := findProfileIndex(st.Profiles, id)
	if idx < 0 {
		writeError(w, http.StatusNotFound, "not_found", "profile not found")
		return
	}
	target := st.Profiles[idx]

	var req struct {
		Name              string  `json:"name"`
		URL               string  `json:"url"`
		YAML              string  `json:"yaml"`
		TailscaleUpstream *string `json:"tailscaleUpstream"`
		TailscaleDisabled *bool   `json:"tailscaleDisabled"`
	}
	if err := decodeJSONWithLimit(r, &req, 18<<20); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	nextName := strings.TrimSpace(req.Name)
	if nextName == "" {
		nextName = target.Name
	}
	rawURL := strings.TrimSpace(req.URL)
	rawYAMLText := strings.TrimSpace(req.YAML)
	if rawURL != "" && rawYAMLText != "" {
		writeError(w, http.StatusBadRequest, "bad_request", "请提供订阅链接或本地 YAML 内容，不要同时填写两项")
		return
	}

	isLocal := target.Kind == "local_yaml" || strings.TrimSpace(target.URL) == ""
	if isLocal && rawURL != "" {
		writeError(w, http.StatusBadRequest, "invalid_operation", "本地 YAML 配置不支持设置订阅链接")
		return
	}
	if !isLocal && rawYAMLText != "" {
		writeError(w, http.StatusBadRequest, "invalid_operation", "订阅配置不支持直接替换为本地 YAML")
		return
	}

	// Case C: metadata-only edit (name / per-profile Tailscale overrides) without network fetch.
	if rawURL == "" && rawYAMLText == "" {
		prevProfile := target
		var updated config.Profile
		var tsChanged bool
		nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
			i := findProfileIndex(s.Profiles, id)
			if i < 0 {
				return os.ErrNotExist
			}
			prevProfile = s.Profiles[i]
			s.Profiles[i].Name = nextName
			if req.TailscaleUpstream != nil {
				nextUp := strings.TrimSpace(*req.TailscaleUpstream)
				if s.Profiles[i].TailscaleUpstream != nextUp {
					s.Profiles[i].TailscaleUpstream = nextUp
					tsChanged = true
				}
			}
			if req.TailscaleDisabled != nil {
				if s.Profiles[i].TailscaleDisabled != *req.TailscaleDisabled {
					s.Profiles[i].TailscaleDisabled = *req.TailscaleDisabled
					tsChanged = true
				}
			}
			updated = s.Profiles[i]
			return nil
		})
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, http.StatusNotFound, "not_found", "profile not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
			return
		}
		nameChanged := nextName != prevProfile.Name
		shouldReload := nextState.IsProfileActive(id) && h.deps.Core.Status().Running &&
			((tsChanged && nextState.Settings.Tailscale.Enabled) ||
				(nameChanged && len(nextState.EffectiveActiveProfileIDs()) >= 2))
		if shouldReload {
			if applyErr := h.deps.Core.ApplyState(r.Context(), nextState, false); applyErr != nil {
				if restored, restoreErr := h.deps.Store.Update(func(s *config.AppState) error {
					if i := findProfileIndex(s.Profiles, id); i >= 0 {
						s.Profiles[i] = prevProfile
					}
					return nil
				}); restoreErr == nil {
					ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
					defer cancel()
					_ = h.deps.Core.ApplyState(ctx, restored, false)
				}
				writeError(w, http.StatusInternalServerError, "core_apply_failed", "更新配置失败，已自动保留原配置")
				return
			}
		}
		writeJSON(w, http.StatusOK, redactProfile(updated))
		return
	}

	prevYAML, _ := h.deps.Store.ReadProfileYAML(target.ID)
	prevProfile := target

	var res profile.Result
	if rawURL != "" {
		// Case A: new subscription URL provided.
		fetched, err := h.deps.Fetcher.Fetch(r.Context(), rawURL)
		if err != nil {
			writeError(w, http.StatusBadGateway, "profile_fetch_failed", err.Error())
			return
		}
		res = fetched
	} else {
		// Case B: replacement local YAML provided.
		parsed, err := profile.ParseLocalYAML([]byte(req.YAML), nextName)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_yaml", err.Error())
			return
		}
		res = parsed
	}

	rawFile, err := h.deps.Store.SaveProfileYAML(target.ID, res.RawYAML)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "profile_save_failed", err.Error())
		return
	}

	nodeCount := res.NodeCount
	if nodes, extractErr := config.ExtractProxyNodes(res.RawYAML); extractErr == nil && len(nodes) > 0 {
		nodeCount = len(nodes)
	}

	var updated config.Profile
	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		i := findProfileIndex(s.Profiles, id)
		if i < 0 {
			return os.ErrNotExist
		}
		prevProfile = s.Profiles[i]
		s.Profiles[i].Name = nextName
		s.Profiles[i].NodeCount = nodeCount
		s.Profiles[i].UpdatedAt = time.Now().UTC()
		s.Profiles[i].RawFile = rawFile
		if req.TailscaleUpstream != nil {
			s.Profiles[i].TailscaleUpstream = strings.TrimSpace(*req.TailscaleUpstream)
		}
		if req.TailscaleDisabled != nil {
			s.Profiles[i].TailscaleDisabled = *req.TailscaleDisabled
		}
		if rawURL != "" {
			s.Profiles[i].URL = rawURL
			s.Profiles[i].SourceHint = res.SourceHint
			s.Profiles[i].Upload = res.Upload
			s.Profiles[i].Download = res.Download
			s.Profiles[i].Total = res.Total
			s.Profiles[i].Expire = res.Expire
		}
		updated = s.Profiles[i]
		return nil
	})
	if err != nil {
		if len(prevYAML) > 0 {
			_, _ = h.deps.Store.SaveProfileYAML(target.ID, prevYAML)
		}
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "not_found", "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	if nextState.IsProfileActive(id) && h.deps.Core.Status().Running {
		if applyErr := h.deps.Core.ApplyState(r.Context(), nextState, false); applyErr != nil {
			if len(prevYAML) > 0 {
				_, _ = h.deps.Store.SaveProfileYAML(target.ID, prevYAML)
			}
			if restored, restoreErr := h.deps.Store.Update(func(s *config.AppState) error {
				if i := findProfileIndex(s.Profiles, id); i >= 0 {
					s.Profiles[i] = prevProfile
				}
				return nil
			}); restoreErr == nil {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
				defer cancel()
				_ = h.deps.Core.ApplyState(ctx, restored, false)
			}
			writeError(w, http.StatusInternalServerError, "core_apply_failed", "更新后的配置加载失败，已自动保留原可用配置")
			return
		}
	}

	writeJSON(w, http.StatusOK, redactProfile(updated))
}

func (h *handler) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st := h.deps.Store.GetState()
	idx := findProfileIndex(st.Profiles, id)
	if idx < 0 {
		writeError(w, http.StatusNotFound, "not_found", "profile not found")
		return
	}
	target := st.Profiles[idx]
	if target.Kind == "local_yaml" || strings.TrimSpace(target.URL) == "" {
		writeError(w, http.StatusBadRequest, "invalid_operation", "本地 YAML 配置不支持在线刷新，请重新导入更新")
		return
	}

	prevYAML, _ := h.deps.Store.ReadProfileYAML(target.ID)
	prevProfile := target

	res, err := h.deps.Fetcher.Fetch(r.Context(), target.URL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "profile_fetch_failed", err.Error())
		return
	}
	rawFile, err := h.deps.Store.SaveProfileYAML(target.ID, res.RawYAML)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "profile_save_failed", err.Error())
		return
	}

	nodeCount := res.NodeCount
	if nodes, extractErr := config.ExtractProxyNodes(res.RawYAML); extractErr == nil && len(nodes) > 0 {
		nodeCount = len(nodes)
	}

	var updated config.Profile
	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		i := findProfileIndex(s.Profiles, id)
		if i < 0 {
			return errors.New("profile disappeared")
		}
		s.Profiles[i].UpdatedAt = time.Now().UTC()
		s.Profiles[i].NodeCount = nodeCount
		s.Profiles[i].Upload = res.Upload
		s.Profiles[i].Download = res.Download
		s.Profiles[i].Total = res.Total
		s.Profiles[i].Expire = res.Expire
		s.Profiles[i].RawFile = rawFile
		if res.SourceHint != "" {
			s.Profiles[i].SourceHint = res.SourceHint
		}
		updated = s.Profiles[i]
		return nil
	})
	if err != nil {
		if len(prevYAML) > 0 {
			_, _ = h.deps.Store.SaveProfileYAML(target.ID, prevYAML)
		}
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	if nextState.IsProfileActive(id) && h.deps.Core.Status().Running {
		if applyErr := h.deps.Core.ApplyState(r.Context(), nextState, false); applyErr != nil {
			if len(prevYAML) > 0 {
				_, _ = h.deps.Store.SaveProfileYAML(target.ID, prevYAML)
			}
			if restored, restoreErr := h.deps.Store.Update(func(s *config.AppState) error {
				if i := findProfileIndex(s.Profiles, id); i >= 0 {
					s.Profiles[i] = prevProfile
				}
				return nil
			}); restoreErr == nil {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
				defer cancel()
				_ = h.deps.Core.ApplyState(ctx, restored, false)
			}
			writeError(w, http.StatusInternalServerError, "core_apply_failed", "刷新后的配置加载失败，已自动保留原可用配置")
			return
		}
	}

	writeJSON(w, http.StatusOK, redactProfile(updated))
}

func (h *handler) handleActivateProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var previousActive string
	var previousActiveIDs []string
	var previousProxyEnabled bool
	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		idx := findProfileIndex(s.Profiles, id)
		if idx < 0 {
			return os.ErrNotExist
		}
		previousActive = s.ActiveProfileID
		previousActiveIDs = append([]string(nil), s.EffectiveActiveProfileIDs()...)
		previousProxyEnabled = s.Settings.ProxyEnabled
		s.ActiveProfileIDs = []string{id}
		s.ActiveProfileID = id
		s.Settings.ProxyEnabled = true
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "not_found", "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	if err := h.deps.Core.ApplyState(r.Context(), nextState, false); err != nil {
		if restored, restoreErr := h.deps.Store.Update(func(s *config.AppState) error {
			s.ActiveProfileIDs = previousActiveIDs
			s.ActiveProfileID = previousActive
			s.Settings.ProxyEnabled = previousProxyEnabled
			return nil
		}); restoreErr == nil {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
			defer cancel()
			_ = h.deps.Core.ApplyState(ctx, restored, false)
		}
		writeError(w, http.StatusInternalServerError, "core_apply_failed", "切换配置失败，已自动回退到先前配置")
		return
	}
	if nextState.Settings.ProxyEnabled && nextState.Settings.SystemProxy {
		if _, err := h.deps.Sysproxy.Enable(r.Context(), nextState.Settings.MixedPort); err != nil {
			writeError(w, http.StatusInternalServerError, "sysproxy_failed", err.Error())
			return
		}
	}

	h.handleStatus(w, r)
}

func (h *handler) handleToggleProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if r.Body != nil {
		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if len(strings.TrimSpace(string(bodyBytes))) > 0 {
			if err := json.Unmarshal(bodyBytes, &req); err != nil {
				writeError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
		}
	}

	var previousActive string
	var previousActiveIDs []string
	var nextEnabled bool
	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		if findProfileIndex(s.Profiles, id) < 0 {
			return os.ErrNotExist
		}
		previousActive = s.ActiveProfileID
		previousActiveIDs = append([]string(nil), s.EffectiveActiveProfileIDs()...)
		currentlyActive := s.IsProfileActive(id)
		if req.Enabled != nil {
			nextEnabled = *req.Enabled
		} else {
			nextEnabled = !currentlyActive
		}
		nextIDs := make([]string, 0, len(previousActiveIDs)+1)
		if nextEnabled {
			nextIDs = append(nextIDs, previousActiveIDs...)
			if !currentlyActive {
				nextIDs = append(nextIDs, id)
			}
			s.Settings.ProxyEnabled = true
		} else {
			for _, existing := range previousActiveIDs {
				if existing != id {
					nextIDs = append(nextIDs, existing)
				}
			}
		}
		s.ActiveProfileIDs = nextIDs
		if len(nextIDs) > 0 {
			s.ActiveProfileID = nextIDs[0]
			s.Settings.ProxyEnabled = true
		} else {
			s.ActiveProfileID = ""
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "not_found", "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	wasRunning := h.deps.Core.Status().Running
	shouldApply := nextEnabled || wasRunning
	if shouldApply {
		if err := h.deps.Core.ApplyState(r.Context(), nextState, false); err != nil {
			if restored, restoreErr := h.deps.Store.Update(func(s *config.AppState) error {
				s.ActiveProfileIDs = previousActiveIDs
				s.ActiveProfileID = previousActive
				return nil
			}); restoreErr == nil {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
				defer cancel()
				if wasRunning {
					_ = h.deps.Core.ApplyState(ctx, restored, false)
				}
			}
			writeError(w, http.StatusInternalServerError, "core_apply_failed", "更新节点池失败，已自动回退到先前配置")
			return
		}
		if nextEnabled && nextState.Settings.ProxyEnabled && nextState.Settings.SystemProxy {
			if _, err := h.deps.Sysproxy.Enable(r.Context(), nextState.Settings.MixedPort); err != nil {
				writeError(w, http.StatusInternalServerError, "sysproxy_failed", err.Error())
				return
			}
		}
	}

	h.handleStatus(w, r)
}

func (h *handler) handleSetActiveProfiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProfileIDs []string `json:"profileIds"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	var previousActive string
	var previousActiveIDs []string
	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		seen := make(map[string]bool, len(req.ProfileIDs))
		nextIDs := make([]string, 0, len(req.ProfileIDs))
		for _, rawID := range req.ProfileIDs {
			id := strings.TrimSpace(rawID)
			if id == "" || seen[id] {
				continue
			}
			if findProfileIndex(s.Profiles, id) < 0 {
				return os.ErrNotExist
			}
			seen[id] = true
			nextIDs = append(nextIDs, id)
		}
		previousActive = s.ActiveProfileID
		previousActiveIDs = append([]string(nil), s.EffectiveActiveProfileIDs()...)
		s.ActiveProfileIDs = nextIDs
		if len(nextIDs) > 0 {
			s.ActiveProfileID = nextIDs[0]
			s.Settings.ProxyEnabled = true
		} else {
			s.ActiveProfileID = ""
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "not_found", "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	wasRunning := h.deps.Core.Status().Running
	if len(nextState.EffectiveActiveProfileIDs()) > 0 || wasRunning {
		if err := h.deps.Core.ApplyState(r.Context(), nextState, false); err != nil {
			if restored, restoreErr := h.deps.Store.Update(func(s *config.AppState) error {
				s.ActiveProfileIDs = previousActiveIDs
				s.ActiveProfileID = previousActive
				return nil
			}); restoreErr == nil {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
				defer cancel()
				if wasRunning {
					_ = h.deps.Core.ApplyState(ctx, restored, false)
				}
			}
			writeError(w, http.StatusInternalServerError, "core_apply_failed", "更新节点池失败，已自动回退到先前配置")
			return
		}
		if len(nextState.EffectiveActiveProfileIDs()) > 0 && nextState.Settings.ProxyEnabled && nextState.Settings.SystemProxy {
			if _, err := h.deps.Sysproxy.Enable(r.Context(), nextState.Settings.MixedPort); err != nil {
				writeError(w, http.StatusInternalServerError, "sysproxy_failed", err.Error())
				return
			}
		}
	}

	h.handleStatus(w, r)
}

func (h *handler) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var wasActive bool
	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		idx := findProfileIndex(s.Profiles, id)
		if idx < 0 {
			return os.ErrNotExist
		}
		wasActive = s.IsProfileActive(id)
		prevIDs := s.EffectiveActiveProfileIDs()
		s.Profiles = append(s.Profiles[:idx], s.Profiles[idx+1:]...)
		nextIDs := make([]string, 0, len(prevIDs))
		for _, existing := range prevIDs {
			if existing != id {
				nextIDs = append(nextIDs, existing)
			}
		}
		if wasActive && len(nextIDs) == 0 && len(s.Profiles) > 0 {
			nextIDs = []string{s.Profiles[0].ID}
		}
		s.ActiveProfileIDs = nextIDs
		if len(nextIDs) > 0 {
			s.ActiveProfileID = nextIDs[0]
			s.Settings.ProxyEnabled = true
		} else {
			s.ActiveProfileID = ""
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "not_found", "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}
	_ = h.deps.Store.DeleteProfileYAML(id)

	if wasActive && h.deps.Core.Status().Running {
		if applyErr := h.deps.Core.ApplyState(r.Context(), nextState, false); applyErr != nil {
			writeError(w, http.StatusInternalServerError, "core_apply_failed", applyErr.Error())
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"activeProfileId":  nextState.ActiveProfileID,
		"activeProfileIds": nextState.EffectiveActiveProfileIDs(),
		"profiles":         redactProfiles(nextState.Profiles),
	})
}

func (h *handler) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, config.RedactSettings(h.deps.Store.GetState().Settings))
}

func (h *handler) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	prevState := h.deps.Store.GetState()
	rawReq := prevState.Settings
	if err := decodeJSON(r, &rawReq); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if strings.TrimSpace(rawReq.Tailscale.AuthKey) == "" {
		rawReq.Tailscale.AuthKey = prevState.Settings.Tailscale.AuthKey
	}
	nextSettings, err := config.ValidateSettings(rawReq)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_settings", err.Error())
		return
	}

	if nextSettings.TUNEnabled && !h.canEnableTUN() {
		writeError(w, http.StatusConflict, "service_required", "TUN mode requires privileged Service Mode (LaunchDaemon)")
		return
	}

	// Keep TUN and desktop System Proxy mutually exclusive so Electron/CLI apps (e.g. Codex)
	// do not silently route through macOS HTTP/SOCKS5 system proxy while TUN is active.
	if h.deps.Sysproxy != nil && h.deps.Mode != "android" && h.deps.Mode != "ios-app" && h.deps.Mode != "ios-extension" {
		if nextSettings.TUNEnabled && !prevState.Settings.TUNEnabled {
			nextSettings.SystemProxy = false
		} else if nextSettings.SystemProxy && !prevState.Settings.SystemProxy && nextSettings.TUNEnabled {
			nextSettings.TUNEnabled = false
		}
	}

	if (nextSettings.TUNEnabled && !prevState.Settings.TUNEnabled) ||
		(nextSettings.SystemProxy && !prevState.Settings.SystemProxy) {
		nextSettings.ProxyEnabled = true
	}

	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		s.Settings = nextSettings
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	rollback := func() {
		_, _ = h.deps.Store.Update(func(s *config.AppState) error {
			s.Settings = prevState.Settings
			return nil
		})
	}

	wasRunning := h.deps.Core.Status().Running
	if nextSettings.ProxyEnabled || nextSettings.Tailscale.Enabled {
		if err := h.deps.Core.ApplyState(r.Context(), nextState, false); err != nil {
			rollback()
			writeError(w, http.StatusInternalServerError, "core_apply_failed", err.Error())
			return
		}
	} else if wasRunning {
		if err := h.deps.Core.Stop(r.Context()); err != nil {
			rollback()
			writeError(w, http.StatusInternalServerError, "core_stop_failed", err.Error())
			return
		}
	}

	if nextSettings.ProxyEnabled && nextSettings.SystemProxy {
		if _, err := h.deps.Sysproxy.Enable(r.Context(), nextSettings.MixedPort); err != nil {
			rollback()
			writeError(w, http.StatusInternalServerError, "sysproxy_failed", err.Error())
			return
		}
	} else if prevState.Settings.SystemProxy || len(h.deps.Sysproxy.ActiveServices()) > 0 {
		if err := h.deps.Sysproxy.Disable(r.Context()); err != nil {
			rollback()
			writeError(w, http.StatusInternalServerError, "sysproxy_failed", err.Error())
			return
		}
	}

	h.handleStatus(w, r)
}

func (h *handler) handleGetGeoIP(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.deps.Core.GeoIPStatus())
}

func (h *handler) handleGetTailscale(w http.ResponseWriter, _ *http.Request) {
	st := h.deps.Store.GetState()
	writeJSON(w, http.StatusOK, map[string]any{
		"config":  config.RedactSettings(st.Settings).Tailscale,
		"runtime": h.deps.Core.TailscaleStatus(),
	})
}

func (h *handler) handlePutTailscale(w http.ResponseWriter, r *http.Request) {
	prevState := h.deps.Store.GetState()
	var req struct {
		config.TailscaleConfig
		ClearAuthKey bool `json:"clearAuthKey"`
	}
	req.TailscaleConfig = prevState.Settings.Tailscale
	req.TailscaleConfig.AuthKey = ""
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	nextTS := req.TailscaleConfig
	if req.ClearAuthKey {
		nextTS.AuthKey = ""
	} else if strings.TrimSpace(nextTS.AuthKey) == "" {
		nextTS.AuthKey = prevState.Settings.Tailscale.AuthKey
	}

	nextSettings := prevState.Settings
	nextSettings.Tailscale = nextTS
	validated, err := config.ValidateSettings(nextSettings)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_settings", err.Error())
		return
	}

	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		s.Settings = validated
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	wasRunning := h.deps.Core.Status().Running
	if nextState.Settings.Tailscale.Enabled {
		if err := h.deps.Core.ApplyState(r.Context(), nextState, false); err != nil {
			_, _ = h.deps.Store.Update(func(s *config.AppState) error {
				s.Settings = prevState.Settings
				return nil
			})
			if !wasRunning {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
				defer cancel()
				_ = h.deps.Core.Stop(ctx)
			}
			writeError(w, http.StatusInternalServerError, "core_apply_failed", err.Error())
			return
		}
	} else if wasRunning {
		if !nextState.Settings.ProxyEnabled {
			// Neither proxy nor Tailscale are active: return cleanly to standby.
			if err := h.deps.Core.Stop(r.Context()); err != nil {
				writeError(w, http.StatusInternalServerError, "core_stop_failed", err.Error())
				return
			}
		} else if err := h.deps.Core.ApplyState(r.Context(), nextState, false); err != nil {
			_, _ = h.deps.Store.Update(func(s *config.AppState) error {
				s.Settings = prevState.Settings
				return nil
			})
			writeError(w, http.StatusInternalServerError, "core_apply_failed", err.Error())
			return
		}
	}

	h.handleStatus(w, r)
}

func (h *handler) handleConnectTailscale(w http.ResponseWriter, r *http.Request) {
	st := h.deps.Store.GetState()
	if st.Settings.Tailscale.Enabled {
		if !h.deps.Core.Status().Running {
			if err := h.deps.Core.ApplyState(r.Context(), st, false); err != nil {
				writeError(w, http.StatusInternalServerError, "core_apply_failed", err.Error())
				return
			}
		} else {
			go h.deps.Core.KickstartTailscale()
		}
	}
	h.handleStatus(w, r)
}

func (h *handler) handleLoginTailscale(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "core_stopped", "mihomo core is not running")
		return
	}
	if err := h.deps.Core.TailscaleLogin(r.Context()); err != nil {
		writeError(w, http.StatusBadGateway, "tailscale_login_failed", err.Error())
		return
	}
	h.handleStatus(w, r)
}

func (h *handler) handleSetTailscaleExitNode(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "core_stopped", "mihomo core is not running")
		return
	}
	var req struct {
		ExitNode string `json:"exitNode"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := h.deps.Core.SetTailscaleExitNode(r.Context(), req.ExitNode); err != nil {
		writeError(w, http.StatusBadGateway, "tailscale_exit_node_failed", err.Error())
		return
	}
	h.handleStatus(w, r)
}

func (h *handler) handlePingTailscale(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "core_stopped", "mihomo core is not running")
		return
	}
	var req struct {
		Addr string `json:"addr"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Addr) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "peer addr is required")
		return
	}
	res, err := h.deps.Core.PingTailscalePeer(r.Context(), req.Addr)
	if err != nil {
		writeError(w, http.StatusBadGateway, "tailscale_ping_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *handler) handleLogoutTailscale(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Core.LogoutTailscale(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "tailscale_logout_failed", err.Error())
		return
	}
	h.handleStatus(w, r)
}

type customRuleView struct {
	config.CustomRule
	Type      string `json:"type"`
	Payload   string `json:"payload"`
	Policy    string `json:"policy"`
	NoResolve bool   `json:"noResolve"`
}

type ruleSetView struct {
	config.RuleSet
	ProviderID string `json:"providerId"`
}

type rulesWorkspaceResponse struct {
	CustomRules       []customRuleView    `json:"customRules"`
	RuleSets          []ruleSetView       `json:"ruleSets"`
	AvailablePolicies []string            `json:"availablePolicies"`
	FallbackRules     []string            `json:"fallbackRules"`
	Summary           config.RulesSummary `json:"summary"`
}

func (h *handler) activeProfileEntries(st config.AppState) []config.NamedProfileYAML {
	active := st.ActiveProfiles()
	if len(active) == 0 {
		return nil
	}
	entries := make([]config.NamedProfileYAML, 0, len(active))
	for _, p := range active {
		raw, err := h.deps.Store.ReadProfileYAML(p.ID)
		if err != nil {
			continue
		}
		entries = append(entries, config.NamedProfileYAML{
			Profile: p,
			RawYAML: raw,
		})
	}
	return entries
}

func (h *handler) buildRulesWorkspace(st config.AppState) rulesWorkspaceResponse {
	entries := h.activeProfileEntries(st)
	mergedNodes, _ := config.ExtractMergedProxyNodes(entries)
	customViews := make([]customRuleView, 0, len(st.Rules.CustomRules))
	for _, r := range st.Rules.CustomRules {
		p := config.ParseRuleContent(r.Content)
		customViews = append(customViews, customRuleView{
			CustomRule: r,
			Type:       p.Type,
			Payload:    p.Payload,
			Policy:     p.Policy,
			NoResolve:  p.NoResolve,
		})
	}
	setViews := make([]ruleSetView, 0, len(st.Rules.RuleSets))
	for _, rs := range st.Rules.RuleSets {
		setViews = append(setViews, ruleSetView{
			RuleSet:    rs,
			ProviderID: config.RuleProviderID(rs),
		})
	}
	fallback := []string{"MATCH,DIRECT"}
	if len(mergedNodes) > 0 {
		fallback = []string{
			"GEOIP,CN," + config.DirectPolicy,
			"MATCH," + config.FinalPolicy,
		}
	}
	return rulesWorkspaceResponse{
		CustomRules:       customViews,
		RuleSets:          setViews,
		AvailablePolicies: config.AvailablePoliciesFromNodes(mergedNodes, st.Settings),
		FallbackRules:     fallback,
		Summary:           config.SummarizeRules(st.Rules),
	}
}

type ruleValidationError struct {
	msg string
}

func (e ruleValidationError) Error() string { return e.msg }

func (h *handler) mutateRulesAndReload(w http.ResponseWriter, r *http.Request, mutate func(rules *config.RulesConfig) error) {
	prevState := h.deps.Store.GetState()
	entries := h.activeProfileEntries(prevState)
	mergedNodes, _ := config.ExtractMergedProxyNodes(entries)

	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		if err := mutate(&s.Rules); err != nil {
			return err
		}
		if err := config.ValidateRulesAgainstNodes(s.Rules, mergedNodes, s.Settings); err != nil {
			return ruleValidationError{msg: err.Error()}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "not_found", "规则不存在")
			return
		}
		var valErr ruleValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, "invalid_rule", valErr.msg)
			return
		}
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	if reloadErr := h.deps.Core.ReloadRenderedConfig(r.Context(), nextState); reloadErr != nil {
		restored, restoreErr := h.deps.Store.Update(func(s *config.AppState) error {
			s.Rules = config.CloneRulesConfig(prevState.Rules)
			return nil
		})
		if restoreErr == nil {
			rbCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
			_ = h.deps.Core.ReloadRenderedConfig(rbCtx, restored)
			cancel()
		}
		writeError(w, http.StatusBadRequest, "rules_reload_failed", "规则加载失败，已自动回滚："+reloadErr.Error())
		return
	}

	writeJSON(w, http.StatusOK, h.buildRulesWorkspace(nextState))
}

func (h *handler) handleGetRules(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.buildRulesWorkspace(h.deps.Store.GetState()))
}

func (h *handler) handleAddCustomRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content   string `json:"content"`
		Placement string `json:"placement"`
		Note      string `json:"note"`
		Enabled   *bool  `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	candidate, err := config.ValidateCustomRule(config.CustomRule{
		ID:        "cr-" + config.GenerateRandomHex(6),
		Enabled:   enabled,
		Content:   req.Content,
		Placement: req.Placement,
		Note:      req.Note,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_rule", err.Error())
		return
	}
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		rules.CustomRules = append(rules.CustomRules, candidate)
		return nil
	})
}

func (h *handler) handleUpdateCustomRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Content   *string `json:"content"`
		Placement *string `json:"placement"`
		Note      *string `json:"note"`
		Enabled   *bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		idx := -1
		for i := range rules.CustomRules {
			if rules.CustomRules[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return os.ErrNotExist
		}
		next := rules.CustomRules[idx]
		if req.Content != nil {
			next.Content = *req.Content
		}
		if req.Placement != nil {
			next.Placement = *req.Placement
		}
		if req.Note != nil {
			next.Note = *req.Note
		}
		if req.Enabled != nil {
			next.Enabled = *req.Enabled
		}
		validated, err := config.ValidateCustomRule(next)
		if err != nil {
			return ruleValidationError{msg: err.Error()}
		}
		rules.CustomRules[idx] = validated
		return nil
	})
}

func (h *handler) handleDeleteCustomRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		idx := -1
		for i := range rules.CustomRules {
			if rules.CustomRules[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return os.ErrNotExist
		}
		rules.CustomRules = append(rules.CustomRules[:idx], rules.CustomRules[idx+1:]...)
		return nil
	})
}

func (h *handler) handleMoveCustomRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Direction string `json:"direction"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	dir := strings.ToLower(strings.TrimSpace(req.Direction))
	if dir != "up" && dir != "down" {
		writeError(w, http.StatusBadRequest, "bad_request", "direction must be up or down")
		return
	}
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		idx := -1
		for i := range rules.CustomRules {
			if rules.CustomRules[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return os.ErrNotExist
		}
		placement := rules.CustomRules[idx].Placement
		target := -1
		if dir == "up" {
			for i := idx - 1; i >= 0; i-- {
				if rules.CustomRules[i].Placement == placement {
					target = i
					break
				}
			}
		} else {
			for i := idx + 1; i < len(rules.CustomRules); i++ {
				if rules.CustomRules[i].Placement == placement {
					target = i
					break
				}
			}
		}
		if target >= 0 && target != idx {
			rules.CustomRules[idx], rules.CustomRules[target] = rules.CustomRules[target], rules.CustomRules[idx]
		}
		return nil
	})
}

func (h *handler) handleAddRuleSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		Policy    string `json:"policy"`
		Enabled   *bool  `json:"enabled"`
		Interval  int    `json:"interval"`
		Behavior  string `json:"behavior"`
		Format    string `json:"format"`
		NoResolve *bool  `json:"noResolve"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	noResolve := false
	if req.NoResolve != nil {
		noResolve = *req.NoResolve
	}
	candidate, err := config.ValidateRuleSet(config.RuleSet{
		ID:        "rs-" + config.GenerateRandomHex(6),
		Name:      req.Name,
		URL:       req.URL,
		Policy:    req.Policy,
		Enabled:   enabled,
		Interval:  req.Interval,
		Behavior:  req.Behavior,
		Format:    req.Format,
		NoResolve: noResolve,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_rule_set", err.Error())
		return
	}
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		rules.RuleSets = append(rules.RuleSets, candidate)
		return nil
	})
}

func (h *handler) handleUpdateRuleSet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Name     *string `json:"name"`
		URL      *string `json:"url"`
		Policy   *string `json:"policy"`
		Enabled  *bool   `json:"enabled"`
		Interval *int    `json:"interval"`
		Behavior  *string `json:"behavior"`
		Format    *string `json:"format"`
		NoResolve *bool   `json:"noResolve"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		idx := -1
		for i := range rules.RuleSets {
			if rules.RuleSets[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return os.ErrNotExist
		}
		next := rules.RuleSets[idx]
		if req.Name != nil {
			next.Name = *req.Name
		}
		if req.URL != nil {
			next.URL = *req.URL
		}
		if req.Policy != nil {
			next.Policy = *req.Policy
		}
		if req.Enabled != nil {
			next.Enabled = *req.Enabled
		}
		if req.Interval != nil {
			next.Interval = *req.Interval
		}
		if req.Behavior != nil {
			next.Behavior = *req.Behavior
		}
		if req.Format != nil {
			next.Format = *req.Format
		}
		if req.NoResolve != nil {
			next.NoResolve = *req.NoResolve
		}
		validated, err := config.ValidateRuleSet(next)
		if err != nil {
			return ruleValidationError{msg: err.Error()}
		}
		rules.RuleSets[idx] = validated
		return nil
	})
}

func (h *handler) handleDeleteRuleSet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		idx := -1
		for i := range rules.RuleSets {
			if rules.RuleSets[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return os.ErrNotExist
		}
		rules.RuleSets = append(rules.RuleSets[:idx], rules.RuleSets[idx+1:]...)
		return nil
	})
}

func (h *handler) handleMoveRuleSet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Direction string `json:"direction"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	dir := strings.ToLower(strings.TrimSpace(req.Direction))
	if dir != "up" && dir != "down" {
		writeError(w, http.StatusBadRequest, "bad_request", "direction must be up or down")
		return
	}
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		idx := -1
		for i := range rules.RuleSets {
			if rules.RuleSets[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return os.ErrNotExist
		}
		target := idx - 1
		if dir == "down" {
			target = idx + 1
		}
		if target >= 0 && target < len(rules.RuleSets) && target != idx {
			rules.RuleSets[idx], rules.RuleSets[target] = rules.RuleSets[target], rules.RuleSets[idx]
		}
		return nil
	})
}

func (h *handler) handleRefreshRuleSets(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "core_stopped", "核心未运行，无法刷新规则源")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &req)
	}
	st := h.deps.Store.GetState()
	providerIDs := make([]string, 0, len(st.Rules.RuleSets))
	targetID := strings.TrimSpace(req.ID)
	for _, rs := range st.Rules.RuleSets {
		if !rs.Enabled {
			continue
		}
		if targetID != "" && rs.ID != targetID {
			continue
		}
		providerIDs = append(providerIDs, config.RuleProviderID(rs))
	}
	if len(providerIDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "refreshed": 0})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if err := h.deps.Core.RefreshRuleProviders(ctx, providerIDs); err != nil {
		writeError(w, http.StatusBadGateway, "rules_refresh_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "refreshed": len(providerIDs)})
}

func (h *handler) handleResetRuleSets(w http.ResponseWriter, r *http.Request) {
	h.mutateRulesAndReload(w, r, func(rules *config.RulesConfig) error {
		rules.Initialized = true
		rules.CatalogVersion = config.CurrentRuleCatalogVersion
		rules.RuleSets = config.DefaultRuleSets()
		return nil
	})
}

func (h *handler) handleGetEgress(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.deps.Core.ProbeEgress(r.Context(), false))
}

func (h *handler) handleRefreshEgress(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.deps.Core.ProbeEgress(r.Context(), true))
}

func (h *handler) handleGetServices(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.deps.Core.ProbeServices(r.Context(), false))
}

func (h *handler) handleCheckServices(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.deps.Core.ProbeServices(r.Context(), true))
}

func (h *handler) handleUpdateGeoIP(w http.ResponseWriter, r *http.Request) {
	st, err := h.deps.Core.UpdateGeoIP(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "geoip_update_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *handler) handleImportGeoIP(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, core.MaxGeoIPBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusBadRequest, "invalid_geoip", "GeoIP 数据库体积超出限制")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_geoip", "读取 GeoIP 文件失败："+err.Error())
		return
	}
	if err := core.ValidateGeoIPDatabase(data); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_geoip", err.Error())
		return
	}
	st, err := h.deps.Core.ImportGeoIP(r.Context(), data)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "geoip_import_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *handler) handleGetProxies(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "core_stopped", "mihomo core is not running")
		return
	}
	proxies, err := h.deps.Core.GetProxies(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "controller_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proxies": proxies})
}

func (h *handler) handleSelectProxy(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "core_stopped", "mihomo core is not running")
		return
	}
	group := r.PathValue("group")
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "target proxy name is required")
		return
	}
	if err := h.deps.Core.SelectProxy(r.Context(), group, req.Name); err != nil {
		writeError(w, http.StatusBadGateway, "controller_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) handleProxyDelay(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "core_stopped", "mihomo core is not running")
		return
	}
	name := r.PathValue("name")
	testURL := r.URL.Query().Get("url")
	timeoutMs, _ := strconv.Atoi(r.URL.Query().Get("timeout"))
	delay, err := h.deps.Core.TestProxyDelay(r.Context(), name, testURL, timeoutMs)
	if err != nil {
		writeError(w, http.StatusBadGateway, "delay_test_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"delay": delay})
}

func (h *handler) handleGroupDelay(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "core_stopped", "mihomo core is not running")
		return
	}
	name := r.PathValue("name")
	testURL := r.URL.Query().Get("url")
	timeoutMs, _ := strconv.Atoi(r.URL.Query().Get("timeout"))
	delays, err := h.deps.Core.TestGroupDelay(r.Context(), name, testURL, timeoutMs)
	if err != nil {
		writeError(w, http.StatusBadGateway, "delay_test_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, delays)
}

func (h *handler) handleConnections(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeJSON(w, http.StatusOK, core.ConnectionsSnapshot{Connections: []core.Connection{}})
		return
	}
	snap, err := h.deps.Core.GetConnections(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "controller_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *handler) handleCloseAllConnections(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err := h.deps.Core.CloseConnection(r.Context(), ""); err != nil {
		writeError(w, http.StatusBadGateway, "controller_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) handleCloseConnection(w http.ResponseWriter, r *http.Request) {
	if !h.deps.Core.Status().Running {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	id := r.PathValue("id")
	if err := h.deps.Core.CloseConnection(r.Context(), id); err != nil {
		writeError(w, http.StatusBadGateway, "controller_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) handleLogs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"logs": h.deps.Core.Logs(),
	})
}

func (h *handler) handleServiceStatus(w http.ResponseWriter, r *http.Request) {
	h.invalidateServiceCache()
	writeJSON(w, http.StatusOK, h.inspectService(r.Context()))
}

func (h *handler) handleServiceScripts(w http.ResponseWriter, r *http.Request) {
	h.invalidateServiceCache()
	var req service.InstallParams
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if strings.TrimSpace(req.DataDir) == "" {
		req.DataDir = h.deps.Store.DataDir()
	}
	if req.OwnerUID == 0 && !h.deps.Privileged {
		req.OwnerUID = os.Getuid()
	}
	if req.OwnerGID == 0 && !h.deps.Privileged {
		req.OwnerGID = os.Getgid()
	}
	if req.IPCPort <= 0 {
		req.IPCPort = h.deps.IPCPort
	}

	plist, err := service.BuildPlist(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_params", err.Error())
		return
	}
	installScript, err := service.BuildInstallScript(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_params", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plist":           plist,
		"installScript":   installScript,
		"uninstallScript": service.BuildUninstallScript(),
	})
}

func (h *handler) invalidateServiceCache() {
	h.svcCacheMu.Lock()
	h.svcCacheAt = time.Time{}
	h.svcCacheMu.Unlock()
}

func (h *handler) inspectService(ctx context.Context) service.Status {
	if h.deps.ServiceInspector != nil {
		return h.deps.ServiceInspector(ctx, h.deps.Mode)
	}
	h.svcCacheMu.Lock()
	defer h.svcCacheMu.Unlock()
	if !h.svcCacheAt.IsZero() && time.Since(h.svcCacheAt) < 15*time.Second {
		return h.svcCache
	}
	st := service.InspectStatus(ctx, h.deps.Mode)
	h.svcCache = st
	h.svcCacheAt = time.Now()
	return st
}

func (h *handler) handleGetSmart(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.deps.Core.SmartStatus())
}

func (h *handler) handleResetSmart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Group string `json:"group"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &body)
	}
	if err := h.deps.Core.ResetSmart(body.Group); err != nil {
		writeError(w, http.StatusInternalServerError, "smart_reset_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.deps.Core.SmartStatus())
}

func (h *handler) handleGetSmartTelemetry(w http.ResponseWriter, _ *http.Request) {
	recs := h.deps.Core.SmartTelemetry()
	if recs == nil {
		recs = []smart.TelemetryRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"records": recs,
	})
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefBool(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}

func findProfileIndex(profiles []config.Profile, id string) int {
	for i := range profiles {
		if profiles[i].ID == id {
			return i
		}
	}
	return -1
}

func redactProfile(p config.Profile) config.Profile {
	if p.URL != "" {
		p.URL = profile.SanitizeDisplayURL(p.URL)
	}
	return p
}

func redactProfiles(profiles []config.Profile) []config.Profile {
	out := make([]config.Profile, len(profiles))
	for i := range profiles {
		out[i] = redactProfile(profiles[i])
	}
	return out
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
