package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/profile"
)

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
