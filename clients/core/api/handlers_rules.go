package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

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
		Name      string `json:"name"`
		URL       string `json:"url"`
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
		Name      *string `json:"name"`
		URL       *string `json:"url"`
		Policy    *string `json:"policy"`
		Enabled   *bool   `json:"enabled"`
		Interval  *int    `json:"interval"`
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
