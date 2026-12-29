package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Rhythmicc/Egresscope/clients/core/core"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"
)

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

func (h *handler) handleTraceRoute(w http.ResponseWriter, r *http.Request) {
	var req core.TraceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := h.deps.Core.TraceRoute(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "trace_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *handler) handleRuntimeNetworkChange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NetworkKey string `json:"networkKey"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &req)
	}
	if err := h.deps.Core.OnNetworkChanged(r.Context(), req.NetworkKey); err != nil {
		writeError(w, http.StatusInternalServerError, "network_change_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) handleRuntimeSuspend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Suspended bool `json:"suspended"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	h.deps.Core.SetSuspended(req.Suspended)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "suspended": req.Suspended})
}

func (h *handler) handleRuntimeTrimMemory(w http.ResponseWriter, _ *http.Request) {
	h.deps.Core.TrimMemory()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
