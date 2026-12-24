package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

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
