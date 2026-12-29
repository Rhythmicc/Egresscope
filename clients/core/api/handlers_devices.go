package api

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
)

type gatewayDeviceUpsertRequest struct {
	ID               string `json:"id,omitempty"`
	MAC              string `json:"mac,omitempty"`
	IP               string `json:"ip,omitempty"`
	Name             string `json:"name,omitempty"`
	Hostname         string `json:"hostname,omitempty"`
	Vendor           string `json:"vendor,omitempty"`
	Icon             string `json:"icon,omitempty"`
	Policy           string `json:"policy"`
	Note             string `json:"note,omitempty"`
	CloseConnections *bool  `json:"closeConnections,omitempty"`
}

func (h *handler) handleListGatewayDevices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true") {
		ctx = core.WithForceDeviceRefresh(ctx)
	}
	writeJSON(w, http.StatusOK, h.deps.Core.ListGatewayDevices(ctx))
}

func (h *handler) handleUpsertGatewayDevice(w http.ResponseWriter, r *http.Request) {
	var req gatewayDeviceUpsertRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	h.saveGatewayDevice(w, r, "", req)
}

func (h *handler) handleUpdateGatewayDevice(w http.ResponseWriter, r *http.Request) {
	rawID, err := url.PathUnescape(r.PathValue("id"))
	if err != nil {
		rawID = r.PathValue("id")
	}
	var req gatewayDeviceUpsertRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	h.saveGatewayDevice(w, r, strings.TrimSpace(rawID), req)
}

func (h *handler) saveGatewayDevice(w http.ResponseWriter, r *http.Request, pathID string, req gatewayDeviceUpsertRequest) {
	prevState := h.deps.Store.GetState()
	now := time.Now().UTC()

	// Enrich missing IP/MAC from live runtime snapshot when updating an unsaved discovered device.
	liveSnap := h.deps.Core.ListGatewayDevices(r.Context())
	var liveMatch *config.GatewayDevice
	for _, d := range liveSnap.Devices {
		if matchesDeviceSelector(pathID, d.ID, d.MAC, d.IP) ||
			(req.ID != "" && d.ID == req.ID) ||
			(req.MAC != "" && d.MAC != "" && config.NormalizeMAC(req.MAC) == d.MAC) ||
			(req.IP != "" && d.IP == strings.TrimSpace(req.IP)) {
			cp := config.GatewayDevice{
				ID:        d.ID,
				MAC:       d.MAC,
				IP:        d.IP,
				Hostname:  d.Hostname,
				Vendor:    d.Vendor,
				Icon:      d.Icon,
				FirstSeen: d.FirstSeen,
				LastSeen:  d.LastSeen,
			}
			liveMatch = &cp
			break
		}
	}

	var existing *config.GatewayDevice
	existingIdx := -1
	for i, d := range prevState.Devices {
		if matchesDeviceSelector(pathID, d.ID, d.MAC, d.IP) ||
			(req.ID != "" && d.ID == req.ID) ||
			(req.MAC != "" && d.MAC != "" && config.NormalizeMAC(req.MAC) == config.NormalizeMAC(d.MAC)) ||
			(req.IP != "" && d.IP == strings.TrimSpace(req.IP)) {
			cp := d
			existing = &cp
			existingIdx = i
			break
		}
	}

	candidate := config.GatewayDevice{
		FirstSeen: now,
		LastSeen:  now,
	}
	if liveMatch != nil {
		candidate = *liveMatch
	}
	if existing != nil {
		candidate = *existing
		if liveMatch != nil {
			if candidate.MAC == "" && liveMatch.MAC != "" {
				candidate.MAC = liveMatch.MAC
			}
			if candidate.Vendor == "" && liveMatch.Vendor != "" {
				candidate.Vendor = liveMatch.Vendor
			}
			if candidate.Hostname == "" && liveMatch.Hostname != "" {
				candidate.Hostname = liveMatch.Hostname
			}
		}
	}

	if ip := strings.TrimSpace(req.IP); ip != "" {
		candidate.IP = ip
	} else if candidate.IP == "" && pathID != "" {
		if parsed := net.ParseIP(strings.TrimPrefix(pathID, "ip:")); parsed != nil {
			candidate.IP = parsed.String()
		}
	}
	if mac := strings.TrimSpace(req.MAC); mac != "" {
		candidate.MAC = mac
	}
	candidate.Name = req.Name
	if hName := strings.TrimSpace(req.Hostname); hName != "" {
		candidate.Hostname = hName
	}
	if v := strings.TrimSpace(req.Vendor); v != "" {
		candidate.Vendor = v
	}
	if ic := strings.TrimSpace(req.Icon); ic != "" {
		candidate.Icon = ic
	}
	prevPolicy := ""
	if existing != nil {
		prevPolicy = strings.TrimSpace(existing.Policy)
	}
	candidate.Policy = req.Policy
	candidate.Note = req.Note
	if candidate.FirstSeen.IsZero() {
		candidate.FirstSeen = now
	}
	candidate.LastSeen = now
	// Prefer canonical MAC ID once MAC is known so IP changes keep a single record.
	candidate.ID = config.CanonicalDeviceID(candidate.MAC, candidate.IP)

	normalized, err := config.ValidateGatewayDevice(candidate)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_device", err.Error())
		return
	}

	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		if existingIdx >= 0 && existingIdx < len(s.Devices) {
			s.Devices[existingIdx] = normalized
		} else {
			// Dedupe by canonical ID or IP before appending.
			replaced := false
			for i := range s.Devices {
				if s.Devices[i].ID == normalized.ID || s.Devices[i].IP == normalized.IP {
					s.Devices[i] = normalized
					replaced = true
					break
				}
			}
			if !replaced {
				s.Devices = append(s.Devices, normalized)
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	policyChanged := strings.TrimSpace(normalized.Policy) != prevPolicy
	if policyChanged && h.deps.Core.Status().Running && nextState.Settings.ProxyEnabled && (nextState.Settings.GatewayMode || nextState.Settings.AllowLAN) {
		if err := h.deps.Core.ReloadRenderedConfig(r.Context(), nextState); err != nil {
			_, _ = h.deps.Store.Update(func(s *config.AppState) error {
				s.Devices = prevState.Devices
				return nil
			})
			writeError(w, http.StatusInternalServerError, "core_reload_failed", err.Error())
			return
		}
		shouldClose := true
		if req.CloseConnections != nil {
			shouldClose = *req.CloseConnections
		}
		if shouldClose {
			closeCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			_, _ = h.deps.Core.DisconnectGatewayDevice(closeCtx, normalized.IP)
			cancel()
		}
	}

	writeJSON(w, http.StatusOK, h.deps.Core.ListGatewayDevices(r.Context()))
}

func (h *handler) handleDeleteGatewayDevice(w http.ResponseWriter, r *http.Request) {
	rawID, err := url.PathUnescape(r.PathValue("id"))
	if err != nil {
		rawID = r.PathValue("id")
	}
	target := strings.TrimSpace(rawID)
	if target == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "missing device id")
		return
	}

	prevState := h.deps.Store.GetState()
	var removedPolicy, removedIP string
	found := false

	nextState, err := h.deps.Store.Update(func(s *config.AppState) error {
		kept := make([]config.GatewayDevice, 0, len(s.Devices))
		for _, d := range s.Devices {
			if !found && matchesDeviceSelector(target, d.ID, d.MAC, d.IP) {
				found = true
				removedPolicy = strings.TrimSpace(d.Policy)
				removedIP = d.IP
				continue
			}
			kept = append(kept, d)
		}
		s.Devices = kept
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "state_save_failed", err.Error())
		return
	}

	if found && removedPolicy != "" && h.deps.Core.Status().Running && nextState.Settings.ProxyEnabled && (nextState.Settings.GatewayMode || nextState.Settings.AllowLAN) {
		if err := h.deps.Core.ReloadRenderedConfig(r.Context(), nextState); err != nil {
			_, _ = h.deps.Store.Update(func(s *config.AppState) error {
				s.Devices = prevState.Devices
				return nil
			})
			writeError(w, http.StatusInternalServerError, "core_reload_failed", err.Error())
			return
		}
		if removedIP != "" {
			closeCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			_, _ = h.deps.Core.DisconnectGatewayDevice(closeCtx, removedIP)
			cancel()
		}
	}

	writeJSON(w, http.StatusOK, h.deps.Core.ListGatewayDevices(r.Context()))
}

func (h *handler) handleDisconnectGatewayDevice(w http.ResponseWriter, r *http.Request) {
	rawID, err := url.PathUnescape(r.PathValue("id"))
	if err != nil {
		rawID = r.PathValue("id")
	}
	target := strings.TrimSpace(rawID)
	if target == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "missing device id or ip")
		return
	}

	targetIP := ""
	if parsed := net.ParseIP(strings.TrimPrefix(target, "ip:")); parsed != nil {
		targetIP = parsed.String()
	}
	if targetIP == "" {
		snap := h.deps.Core.ListGatewayDevices(r.Context())
		for _, d := range snap.Devices {
			if matchesDeviceSelector(target, d.ID, d.MAC, d.IP) {
				targetIP = d.IP
				break
			}
		}
	}
	if targetIP == "" {
		writeError(w, http.StatusNotFound, "device_not_found", "未找到对应的局域网设备")
		return
	}

	closed, err := h.deps.Core.DisconnectGatewayDevice(r.Context(), targetIP)
	if err != nil {
		writeError(w, http.StatusBadGateway, "controller_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"ip":          targetIP,
		"closedCount": closed,
	})
}

func matchesDeviceSelector(selector, id, mac, ip string) bool {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return false
	}
	if strings.EqualFold(sel, id) {
		return true
	}
	if ip != "" && (sel == ip || sel == "ip:"+ip) {
		return true
	}
	if normSelMAC := config.NormalizeMAC(strings.TrimPrefix(sel, "mac:")); normSelMAC != "" && mac != "" {
		return normSelMAC == config.NormalizeMAC(mac)
	}
	return false
}
