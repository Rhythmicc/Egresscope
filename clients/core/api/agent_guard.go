package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

const maxAgentRequestBodyBytes = 2 << 20

var defaultBaselineProbeURLs = []string{
	"https://www.gstatic.com/generate_204",
	"https://cp.cloudflare.com/generate_204",
}

type agentDeniedError struct {
	code string
	msg  string
}

func (e agentDeniedError) Error() string { return e.msg }

type rollbackSnapshot struct {
	state              config.AppState
	wasRunning         bool
	wasProxyRunning    bool
	wasSysproxyActive  bool
	proxyGroup         string
	prevGroupSelection string
}

type agentLease struct {
	id        string
	createdAt time.Time
	expiresAt time.Time
	snapshot  rollbackSnapshot
	timer     *time.Timer
}

type bufferedResponseWriter struct {
	header     http.Header
	body       bytes.Buffer
	statusCode int
}

func newBufferedResponseWriter() *bufferedResponseWriter {
	return &bufferedResponseWriter{
		header:     make(http.Header),
		statusCode: http.StatusOK,
	}
}

func (b *bufferedResponseWriter) Header() http.Header { return b.header }

func (b *bufferedResponseWriter) WriteHeader(statusCode int) {
	b.statusCode = statusCode
}

func (b *bufferedResponseWriter) Write(p []byte) (int, error) {
	return b.body.Write(p)
}

func (b *bufferedResponseWriter) flushTo(w http.ResponseWriter) {
	dst := w.Header()
	for k, vals := range b.header {
		dst.Del(k)
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
	w.WriteHeader(b.statusCode)
	_, _ = w.Write(b.body.Bytes())
}

// agentGuardMiddleware enforces Settings.Agent access controls and post-mutation connectivity
// auto-rollback whenever a request authenticates as principalAgent.
func (h *handler) agentGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principalFromContext(r.Context()) != principalAgent {
			next.ServeHTTP(w, r)
			return
		}

		st := h.deps.Store.GetState()
		if !st.Settings.Agent.Enabled {
			writeError(w, http.StatusForbidden, "agent_disabled", "AI Agent 接入已在 Egresscope 设置中关闭；如需使用，请在「设置 -> AI Agent 接入」中开启")
			return
		}

		var bodyBytes []byte
		if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
			var err error
			bodyBytes, err = io.ReadAll(http.MaxBytesReader(nil, r.Body, maxAgentRequestBodyBytes))
			_ = r.Body.Close()
			if err != nil {
				writeError(w, http.StatusBadRequest, "bad_request", "请求体过大或读取失败："+err.Error())
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		}

		if denyErr := h.authorizeAgentRequest(r, st, bodyBytes); denyErr != nil {
			var denied agentDeniedError
			if errors.As(denyErr, &denied) {
				writeError(w, http.StatusForbidden, denied.code, denied.msg)
				return
			}
			writeError(w, http.StatusForbidden, "agent_forbidden", denyErr.Error())
			return
		}

		if !shouldGuardAgentMutation(r) || !h.shouldAutoRollback(r, st) {
			next.ServeHTTP(w, r)
			return
		}

		verifyTargets, err := parseVerifyTargetsHeader(r.Header.Get("X-Egresscope-Verify-URL"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_verify_url", err.Error())
			return
		}

		snap := h.captureRollbackSnapshot(r.Context(), r, st)
		preHealthy := false
		if snap.wasProxyRunning {
			preCtx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
			preHealthy = h.probeConnectivity(preCtx, st.Settings.MixedPort, true, verifyTargets) == nil
			cancel()
		}
		requireConnectivity := strings.TrimSpace(r.Header.Get("X-Egresscope-Require-Connectivity")) == "1"

		rec := newBufferedResponseWriter()
		next.ServeHTTP(rec, r)

		if rec.statusCode >= 400 {
			rec.flushTo(w)
			return
		}

		if preHealthy || requireConnectivity {
			afterState := h.deps.Store.GetState()
			afterCore := h.deps.Core.Status()
			postErr := h.probeConnectivityWithRetry(r.Context(), afterState.Settings.MixedPort, afterCore.ProxyRunning, verifyTargets)
			if postErr != nil {
				rbCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 12*time.Second)
				rbErr := h.restoreRollbackSnapshot(rbCtx, snap)
				cancel()
				msg := "变更后连通性自检失败，已自动回滚至变更前安全状态以防 Agent 断网失联"
				if rbErr != nil {
					msg += "（回滚附加提示：" + rbErr.Error() + "）"
				}
				writeJSON(w, http.StatusConflict, map[string]any{
					"code":       "connectivity_rollback",
					"error":      msg,
					"rolledBack": rbErr == nil,
					"probeError": postErr.Error(),
				})
				return
			}
			rec.Header().Set("X-Egresscope-Connectivity-Verified", "true")
		}

		rec.flushTo(w)
	})
}

func (h *handler) shouldAutoRollback(r *http.Request, st config.AppState) bool {
	hdr := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Egresscope-Rollback")))
	switch hdr {
	case "0", "false", "off":
		return false
	case "1", "true", "on":
		return true
	default:
		return st.Settings.Agent.AutoRollback
	}
}

func shouldGuardAgentMutation(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/api/v1/agent/"):
		return false
	case strings.HasPrefix(p, "/api/v1/diagnostics/"):
		return false
	case strings.HasPrefix(p, "/api/v1/runtime/"):
		return false
	case p == "/api/v1/tailscale/ping" || p == "/api/v1/tailscale/login":
		return false
	case p == "/api/v1/rules/sets/refresh":
		return false
	case p == "/api/v1/smart/reset":
		return false
	case strings.HasPrefix(p, "/api/v1/connections"):
		return false
	case strings.HasPrefix(p, "/api/v1/gateway/devices/") && strings.HasSuffix(p, "/disconnect"):
		return false
	case strings.HasPrefix(p, "/api/v1/geoip"):
		return false
	default:
		return true
	}
}

func (h *handler) authorizeAgentRequest(r *http.Request, st config.AppState, body []byte) error {
	p := r.URL.Path
	m := r.Method

	// Never permitted for AI Agents regardless of AllowHighRisk.
	if (m == http.MethodPost && p == "/api/v1/daemon/shutdown") ||
		(m == http.MethodPost && p == "/api/v1/service/scripts") ||
		(m == http.MethodPost && p == "/api/v1/service/self-upgrade") ||
		(m == http.MethodPost && p == "/api/v1/runtime/suspend") ||
		(m == http.MethodPost && p == "/api/v1/geoip/import") {
		return agentDeniedError{
			code: "agent_forbidden",
			msg:  "该系统级操作不允许由 AI Agent 执行，请在 Egresscope App 内手动操作",
		}
	}

	// Self-escalation check on PUT /api/v1/settings (always enforced, even when AllowHighRisk is true).
	if m == http.MethodPut && p == "/api/v1/settings" {
		candidate := st.Settings
		if len(body) > 0 {
			if err := json.Unmarshal(body, &candidate); err != nil {
				return nil // let handler return 400 bad_request
			}
		}
		if candidate.Agent != st.Settings.Agent {
			return agentDeniedError{
				code: "agent_policy_immutable",
				msg:  "AI Agent 不能修改自身的授权与回滚安全策略，请在 Egresscope「设置 -> AI Agent 接入」中手动调整",
			}
		}
		if !st.Settings.Agent.AllowHighRisk {
			if (st.Settings.ProxyEnabled && !candidate.ProxyEnabled) ||
				(st.Settings.SystemProxy && !candidate.SystemProxy) ||
				(st.Settings.TUNEnabled && !candidate.TUNEnabled) {
				return highRiskDenied("关闭代理或系统流量接管")
			}
			if st.Settings.Tailscale.Enabled && !candidate.Tailscale.Enabled {
				return highRiskDenied("关闭 Tailscale 组网")
			}
			if candidate.MixedPort != st.Settings.MixedPort ||
				candidate.AllowLAN != st.Settings.AllowLAN ||
				candidate.GatewayMode != st.Settings.GatewayMode ||
				strings.TrimSpace(candidate.ControllerAddr) != strings.TrimSpace(st.Settings.ControllerAddr) ||
				!strings.EqualFold(strings.TrimSpace(candidate.TUNStack), strings.TrimSpace(st.Settings.TUNStack)) {
				return highRiskDenied("修改代理监听端口、局域网网关/共享或控制器地址")
			}
			if strings.TrimSpace(candidate.Tailscale.ControlURL) != strings.TrimSpace(st.Settings.Tailscale.ControlURL) ||
				(strings.TrimSpace(candidate.Tailscale.AuthKey) != "" && candidate.Tailscale.AuthKey != st.Settings.Tailscale.AuthKey) {
				return highRiskDenied("修改 Tailscale 控制面地址或密钥")
			}
		}
		return nil
	}

	if st.Settings.Agent.AllowHighRisk {
		return nil
	}

	// Tiered High-Risk gates when AllowHighRisk == false.
	switch {
	case m == http.MethodPost && p == "/api/v1/core/stop":
		return highRiskDenied("停止网络代理")

	case m == http.MethodPost && p == "/api/v1/tailscale/logout":
		return highRiskDenied("登出 Tailscale 组网节点")

	case m == http.MethodPut && p == "/api/v1/tailscale":
		var req struct {
			config.TailscaleConfig
			ClearAuthKey bool `json:"clearAuthKey"`
		}
		req.TailscaleConfig = st.Settings.Tailscale
		req.TailscaleConfig.AuthKey = ""
		if len(body) > 0 && json.Unmarshal(body, &req) == nil {
			if st.Settings.Tailscale.Enabled && !req.Enabled {
				return highRiskDenied("关闭 Tailscale 组网")
			}
			if req.ClearAuthKey || strings.TrimSpace(req.AuthKey) != "" ||
				strings.TrimSpace(req.ControlURL) != strings.TrimSpace(st.Settings.Tailscale.ControlURL) {
				return highRiskDenied("修改或清空 Tailscale 认证密钥与控制服务器")
			}
		}

	case m == http.MethodDelete && strings.HasPrefix(p, "/api/v1/profiles/"):
		return highRiskDenied("删除订阅配置")

	case m == http.MethodPut && p == "/api/v1/profiles/active":
		var req struct {
			ProfileIDs []string `json:"profileIds"`
		}
		if len(body) > 0 && json.Unmarshal(body, &req) == nil {
			nonEmpty := 0
			for _, id := range req.ProfileIDs {
				if strings.TrimSpace(id) != "" {
					nonEmpty++
				}
			}
			if len(st.EffectiveActiveProfileIDs()) > 0 && nonEmpty == 0 {
				return highRiskDenied("清空全部活跃订阅")
			}
		}

	case m == http.MethodPost && strings.HasPrefix(p, "/api/v1/profiles/") && strings.HasSuffix(p, "/toggle"):
		trimmed := strings.TrimSuffix(strings.TrimPrefix(p, "/api/v1/profiles/"), "/toggle")
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		_ = json.Unmarshal(body, &req)
		activeIDs := st.EffectiveActiveProfileIDs()
		if len(activeIDs) == 1 && activeIDs[0] == trimmed && (req.Enabled == nil || !*req.Enabled) {
			return highRiskDenied("停用最后一个活跃订阅")
		}

	case m == http.MethodPut && strings.HasPrefix(p, "/api/v1/profiles/") && p != "/api/v1/profiles/active":
		var req struct {
			URL  *string `json:"url"`
			YAML *string `json:"yaml"`
		}
		if len(body) > 0 && json.Unmarshal(body, &req) == nil {
			if (req.URL != nil && strings.TrimSpace(*req.URL) != "") ||
				(req.YAML != nil && strings.TrimSpace(*req.YAML) != "") {
				return highRiskDenied("覆盖已有订阅源地址或 YAML 内容")
			}
		}

	case m == http.MethodPost && p == "/api/v1/rules/sets/reset":
		return highRiskDenied("重置全部规则集")

	case m == http.MethodPost && p == "/api/v1/rules/sets":
		return highRiskDenied("新增外部远程规则集 URL")

	case m == http.MethodDelete && strings.HasPrefix(p, "/api/v1/rules/sets/"):
		return highRiskDenied("删除规则集")

	case m == http.MethodPut && strings.HasPrefix(p, "/api/v1/rules/sets/"):
		id := strings.TrimPrefix(p, "/api/v1/rules/sets/")
		var req struct {
			URL *string `json:"url"`
		}
		if len(body) > 0 && json.Unmarshal(body, &req) == nil && req.URL != nil {
			for _, rs := range st.Rules.RuleSets {
				if rs.ID == id && strings.TrimSpace(*req.URL) != strings.TrimSpace(rs.URL) {
					return highRiskDenied("修改远程规则集下载 URL")
				}
			}
		}
	}

	return nil
}

func highRiskDenied(action string) error {
	return agentDeniedError{
		code: "agent_high_risk_blocked",
		msg:  fmt.Sprintf("AI Agent 当前未获准执行高危操作（%s）；如确需授权，请在 Egresscope「设置 -> AI Agent 接入」中开启「允许高危变更」", action),
	}
}

func parseVerifyTargetsHeader(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		u := strings.TrimSpace(part)
		if u == "" {
			continue
		}
		parsed, err := url.Parse(u)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("无效的连通性校验 URL %q（仅支持 http:// 或 https://）", u)
		}
		out = append(out, u)
	}
	return out, nil
}

func (h *handler) captureRollbackSnapshot(ctx context.Context, r *http.Request, st config.AppState) rollbackSnapshot {
	coreSt := h.deps.Core.Status()
	snap := rollbackSnapshot{
		state:             st,
		wasRunning:        coreSt.Running,
		wasProxyRunning:   coreSt.ProxyRunning,
		wasSysproxyActive: len(h.deps.Sysproxy.ActiveServices()) > 0,
	}
	if r != nil && r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/v1/proxies/") && coreSt.Running {
		rawGroup := strings.TrimPrefix(r.URL.Path, "/api/v1/proxies/")
		if decoded, err := url.PathUnescape(rawGroup); err == nil {
			rawGroup = decoded
		}
		qCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		if proxies, err := h.deps.Core.GetProxies(qCtx); err == nil {
			if node, ok := proxies[rawGroup]; ok && strings.TrimSpace(node.Now) != "" {
				snap.proxyGroup = rawGroup
				snap.prevGroupSelection = node.Now
			}
		}
		cancel()
	}
	return snap
}

func (h *handler) restoreRollbackSnapshot(ctx context.Context, snap rollbackSnapshot) error {
	if err := h.deps.Store.Save(snap.state); err != nil {
		return fmt.Errorf("restore state.json: %w", err)
	}

	var firstErr error
	if snap.wasRunning || snap.state.Settings.ProxyEnabled || snap.state.Settings.Tailscale.Enabled {
		if err := h.deps.Core.ApplyState(ctx, snap.state, false); err != nil && firstErr == nil {
			firstErr = err
		}
	} else if h.deps.Core.Status().Running {
		if err := h.deps.Core.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if snap.proxyGroup != "" && snap.prevGroupSelection != "" && h.deps.Core.Status().Running {
		if err := h.deps.Core.SelectProxy(ctx, snap.proxyGroup, snap.prevGroupSelection); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if snap.wasSysproxyActive && snap.state.Settings.ProxyEnabled && snap.state.Settings.SystemProxy {
		if _, err := h.enableSysproxy(ctx, snap.state.Settings); err != nil && firstErr == nil {
			firstErr = err
		}
	} else if !snap.wasSysproxyActive && len(h.deps.Sysproxy.ActiveServices()) > 0 {
		if err := h.deps.Sysproxy.Disable(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (h *handler) probeConnectivityWithRetry(ctx context.Context, mixedPort int, viaProxy bool, verifyTargets []string) error {
	const attempts = 2
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(350 * time.Millisecond):
			}
		} else {
			time.Sleep(180 * time.Millisecond)
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
		err := h.probeConnectivity(attemptCtx, mixedPort, viaProxy, verifyTargets)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func (h *handler) probeConnectivity(ctx context.Context, mixedPort int, viaProxy bool, verifyTargets []string) error {
	if h.deps.ConnectivityProber != nil {
		return h.deps.ConnectivityProber(ctx, mixedPort, viaProxy, verifyTargets)
	}
	return defaultConnectivityProbe(ctx, mixedPort, viaProxy, verifyTargets)
}

func defaultConnectivityProbe(ctx context.Context, mixedPort int, viaProxy bool, verifyTargets []string) error {
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
	}
	if viaProxy && mixedPort > 0 {
		proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", mixedPort))
		if err == nil {
			tr.Proxy = http.ProxyURL(proxyURL)
		}
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. At least one baseline internet probe must succeed (2xx/3xx).
	baseCtx, cancelBase := context.WithCancel(ctx)
	var wg sync.WaitGroup
	okCh := make(chan struct{}, len(defaultBaselineProbeURLs))
	errCh := make(chan error, len(defaultBaselineProbeURLs))
	for _, target := range defaultBaselineProbeURLs {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(baseCtx, http.MethodGet, u, nil)
			if err != nil {
				errCh <- err
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				select {
				case okCh <- struct{}{}:
					cancelBase()
				default:
				}
				return
			}
			errCh <- fmt.Errorf("%s HTTP %d", u, resp.StatusCode)
		}(target)
	}
	go func() {
		wg.Wait()
		close(okCh)
		close(errCh)
	}()

	baselineOK := false
	for range okCh {
		baselineOK = true
		break
	}
	cancelBase()
	if !baselineOK {
		var msgs []string
		for e := range errCh {
			if e != nil {
				msgs = append(msgs, e.Error())
			}
		}
		if len(msgs) == 0 {
			return errors.New("基础外网连通性探测超时")
		}
		return fmt.Errorf("基础外网探测失败：%s", strings.Join(msgs, "; "))
	}

	// 2. Every caller-specified verify target must complete TLS/HTTP handshake (< 502).
	for _, target := range verifyTargets {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("目标 %s 无法连通：%w", target, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 502 {
			return fmt.Errorf("目标 %s 返回网关错误 HTTP %d", target, resp.StatusCode)
		}
	}
	return nil
}

func (h *handler) handleGetAgentPolicy(w http.ResponseWriter, r *http.Request) {
	st := h.deps.Store.GetState()
	h.leaseMu.Lock()
	var activeLeaseInfo map[string]any
	if h.activeLease != nil {
		activeLeaseInfo = map[string]any{
			"leaseId":   h.activeLease.id,
			"createdAt": h.activeLease.createdAt,
			"expiresAt": h.activeLease.expiresAt,
		}
	}
	h.leaseMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"principal":   string(principalFromContext(r.Context())),
		"agent":       st.Settings.Agent,
		"activeLease": activeLeaseInfo,
	})
}

func (h *handler) handleCreateAgentLease(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TTLSeconds int `json:"ttlSeconds"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &req)
	}
	if req.TTLSeconds <= 0 {
		req.TTLSeconds = 20
	}
	if req.TTLSeconds < 5 {
		req.TTLSeconds = 5
	}
	if req.TTLSeconds > 180 {
		req.TTLSeconds = 180
	}

	st := h.deps.Store.GetState()
	snap := h.captureRollbackSnapshot(r.Context(), nil, st)
	now := time.Now().UTC()
	leaseID := "lease-" + config.GenerateRandomHex(8)
	ttl := time.Duration(req.TTLSeconds) * time.Second

	h.leaseMu.Lock()
	if h.activeLease != nil && h.activeLease.timer != nil {
		h.activeLease.timer.Stop()
	}
	lease := &agentLease{
		id:        leaseID,
		createdAt: now,
		expiresAt: now.Add(ttl),
		snapshot:  snap,
	}
	lease.timer = time.AfterFunc(ttl, func() {
		h.leaseMu.Lock()
		if h.activeLease == nil || h.activeLease.id != leaseID {
			h.leaseMu.Unlock()
			return
		}
		snapToRestore := h.activeLease.snapshot
		h.activeLease = nil
		h.leaseMu.Unlock()

		rbCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		_ = h.restoreRollbackSnapshot(rbCtx, snapToRestore)
	})
	h.activeLease = lease
	h.leaseMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"leaseId":    leaseID,
		"ttlSeconds": req.TTLSeconds,
		"expiresAt":  lease.expiresAt,
	})
}

func (h *handler) handleConfirmAgentLease(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LeaseID string `json:"leaseId"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &req)
	}
	h.leaseMu.Lock()
	if h.activeLease == nil || (req.LeaseID != "" && h.activeLease.id != req.LeaseID) {
		h.leaseMu.Unlock()
		writeError(w, http.StatusNotFound, "lease_not_found", "未找到待确认的回滚事务（可能已确认或已超时自动回滚）")
		return
	}
	confirmedID := h.activeLease.id
	if h.activeLease.timer != nil {
		h.activeLease.timer.Stop()
	}
	h.activeLease = nil
	h.leaseMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"leaseId": confirmedID,
		"status":  "confirmed",
	})
}

func (h *handler) handleRollbackAgentLease(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LeaseID string `json:"leaseId"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &req)
	}
	h.leaseMu.Lock()
	if h.activeLease == nil || (req.LeaseID != "" && h.activeLease.id != req.LeaseID) {
		h.leaseMu.Unlock()
		writeError(w, http.StatusNotFound, "lease_not_found", "未找到可回滚的事务快照")
		return
	}
	target := h.activeLease
	if target.timer != nil {
		target.timer.Stop()
	}
	h.activeLease = nil
	h.leaseMu.Unlock()

	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 12*time.Second)
	err := h.restoreRollbackSnapshot(rbCtx, target.snapshot)
	cancel()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "rollback_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"leaseId":    target.id,
		"rolledBack": true,
	})
}
