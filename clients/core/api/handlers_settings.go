package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/authorize"
	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
	"github.com/Rhythmicc/Egresscope/clients/core/service"
)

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

	if (nextSettings.TUNEnabled || nextSettings.GatewayMode) && !h.canEnableTUN() {
		writeError(w, http.StatusConflict, "service_required", "TUN / Gateway mode requires privileged Service Mode (LaunchDaemon)")
		return
	}

	if nextSettings.GatewayMode && !prevState.Settings.GatewayMode {
		nextSettings.TUNEnabled = true
		nextSettings.ProxyEnabled = true
	} else if !nextSettings.TUNEnabled && prevState.Settings.TUNEnabled {
		nextSettings.GatewayMode = false
	}
	if nextSettings.GatewayMode {
		nextSettings.TUNEnabled = true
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
		if _, err := h.enableSysproxy(r.Context(), nextSettings); err != nil {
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
func (h *handler) handleServiceSelfUpgrade(w http.ResponseWriter, r *http.Request) {
	if principalFromContext(r.Context()) != principalGUI {
		writeError(w, http.StatusForbidden, "agent_forbidden", "AI Agent 不允许执行后台服务热升级")
		return
	}
	if !h.deps.Privileged || h.deps.Mode != "service" {
		writeError(w, http.StatusConflict, "service_not_active", "当前未运行在特权 Service Mode，无法执行免密自升级")
		return
	}
	var req struct {
		AppDaemonBin  string `json:"appDaemonBin"`
		AppSigPath    string `json:"appSigPath"`
		AppCoreDir    string `json:"appCoreDir"`
		AllowRollback bool   `json:"allowRollback,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if strings.TrimSpace(req.AppDaemonBin) == "" || strings.TrimSpace(req.AppSigPath) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "appDaemonBin and appSigPath are required")
		return
	}
	sigBytes, err := os.ReadFile(req.AppSigPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, "sig_missing", "读取签名文件失败："+err.Error())
		return
	}
	geoCandidate := ""
	if trimmedCore := strings.TrimSpace(req.AppCoreDir); trimmedCore != "" {
		geoCandidate = filepath.Join(trimmedCore, "geoip.metadb")
	}
	verifyOpts := authorize.VerifyOptions{
		TrustedKeysPath:    service.TrustedKeysPath,
		CandidateBinPath:   req.AppDaemonBin,
		SigText:            string(sigBytes),
		CurrentBuild:       authorize.ParseDaemonBuildNumber(service.DaemonVersion),
		TargetBinPath:      service.InstalledDaemonBin,
		CandidateGeoIPPath: geoCandidate,
		TargetGeoIPPath:    filepath.Join(service.InstalledCoreDir, "geoip.metadb"),
		ValidateGeoIPFn:    core.ValidateGeoIPDatabase,
		RequireRoot:        true,
		AllowRollback:      req.AllowRollback,
	}
	installer := authorize.VerifyAndInstall
	if h.deps.SelfUpgradeInstall != nil {
		installer = h.deps.SelfUpgradeInstall
	}
	installedBuild, err := installer(verifyOpts)
	if err != nil {
		switch {
		case errors.Is(err, authorize.ErrTrustNotEnrolled):
			writeError(w, http.StatusConflict, "trust_not_enrolled", err.Error())
		case errors.Is(err, authorize.ErrDowngradeRejected):
			writeError(w, http.StatusForbidden, "downgrade_rejected", err.Error())
		default:
			writeError(w, http.StatusForbidden, "invalid_signature", err.Error())
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"installedBuild": installedBuild,
	})
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}

	if h.deps.SelfUpgradeRestart != nil {
		h.deps.SelfUpgradeRestart()
		return
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		cmd := exec.Command("/bin/launchctl", "kickstart", "-k", "system/"+service.Label)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		_ = cmd.Start()
	}()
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
