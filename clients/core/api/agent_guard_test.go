package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
)

type agentTestEnv struct {
	srv        *httptest.Server
	store      *config.Store
	fc         *fakeCore
	sp         *fakeSysproxy
	guiToken   string
	agentToken string
	probeFn    func(ctx context.Context, mixedPort int, viaProxy bool, verifyTargets []string) error
}

func newAgentTestEnv(t *testing.T) *agentTestEnv {
	t.Helper()
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	sampleYAML := []byte(`
proxies:
  - { name: "US-01", type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: "secret" }
  - { name: "JP-01", type: ss, server: 2.2.2.2, port: 443, cipher: aes-128-gcm, password: "secret" }
`)
	if _, err := store.SaveProfileYAML("p1", sampleYAML); err != nil {
		t.Fatalf("SaveProfileYAML p1: %v", err)
	}
	if _, err := store.SaveProfileYAML("p2", sampleYAML); err != nil {
		t.Fatalf("SaveProfileYAML p2: %v", err)
	}
	_, err = store.Update(func(st *config.AppState) error {
		st.Profiles = []config.Profile{
			{ID: "p1", Name: "Primary", URL: "https://sub.example.com/clash?token=supersecret", Kind: "subscription", NodeCount: 2, RawFile: "p1.yaml"},
			{ID: "p2", Name: "Backup", URL: "https://cdn.example.co/?L2Rvd25sb2FkQmFzZTY0QmFja3VwU2VjcmV0==", Kind: "subscription", NodeCount: 2, RawFile: "p2.yaml"},
		}
		st.ActiveProfileID = "p1"
		st.ActiveProfileIDs = []string{"p1", "p2"}
		st.Settings.ProxyEnabled = true
		st.Settings.SystemProxy = true
		st.Settings.Tailscale.Enabled = true
		return nil
	})
	if err != nil {
		t.Fatalf("seed Store: %v", err)
	}

	fc := &fakeCore{
		running:      true,
		proxyRunning: true,
		proxies: map[string]core.ProxyNode{
			"节点选择": {
				Name: "节点选择",
				Type: "Selector",
				Now:  "US-01",
				All:  []string{"US-01", "JP-01", "DIRECT"},
			},
		},
	}
	sp := &fakeSysproxy{enabled: true, port: 7890, services: []string{"Wi-Fi"}}
	env := &agentTestEnv{
		store:      store,
		fc:         fc,
		sp:         sp,
		guiToken:   "gui-secret-token",
		agentToken: "ega_test_agent_token",
	}

	router := loopbackGuardMiddleware(NewRouter(Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   sp,
		Fetcher:    &fakeFetcher{},
		Mode:       "service",
		Privileged: true,
		IPCToken:   env.guiToken,
		AgentToken: env.agentToken,
		IPCPort:    19098,
		ConnectivityProber: func(ctx context.Context, mixedPort int, viaProxy bool, verifyTargets []string) error {
			if env.probeFn != nil {
				return env.probeFn(ctx, mixedPort, viaProxy, verifyTargets)
			}
			return nil
		},
	}))
	env.srv = httptest.NewServer(router)
	t.Cleanup(env.srv.Close)
	return env
}

func (e *agentTestEnv) doAgentReq(t *testing.T, method, path string, body any, headers map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	return e.doReqWithToken(t, e.agentToken, method, path, body, headers)
}

func (e *agentTestEnv) doGUIReq(t *testing.T, method, path string, body any) (*http.Response, map[string]any) {
	t.Helper()
	return e.doReqWithToken(t, e.guiToken, method, path, body, nil)
}

func (e *agentTestEnv) doReqWithToken(t *testing.T, token, method, path string, body any, headers map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var payload map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&payload)
	return resp, payload
}

func TestAgentMasterSwitchAndSecretRedaction(t *testing.T) {
	env := newAgentTestEnv(t)

	// 1. Enabled by default: status & profiles work and strip secrets.
	resp, status := env.doAgentReq(t, http.MethodGet, "/api/v1/status", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 status, got %d (%v)", resp.StatusCode, status)
	}
	resp, profs := env.doAgentReq(t, http.MethodGet, "/api/v1/profiles", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 profiles, got %d", resp.StatusCode)
	}
	rawJSON, _ := json.Marshal(profs)
	if bytes.Contains(rawJSON, []byte("supersecret")) || bytes.Contains(rawJSON, []byte("L2Rvd25sb2Fk")) {
		t.Fatalf("agent profiles endpoint leaked raw subscription secret: %s", string(rawJSON))
	}
	if !bytes.Contains(rawJSON, []byte("https://cdn.example.co/••••")) {
		t.Fatalf("expected strict host-only masking for agent profiles, got: %s", string(rawJSON))
	}

	// 2. Disable agent via GUI settings -> Agent gets 403 agent_disabled while GUI still gets 200.
	nextSettings := env.store.GetState().Settings
	nextSettings.Agent.Enabled = false
	guiResp, _ := env.doGUIReq(t, http.MethodPut, "/api/v1/settings", nextSettings)
	if guiResp.StatusCode != http.StatusOK {
		t.Fatalf("GUI failed to disable agent: %d", guiResp.StatusCode)
	}

	agResp, agPayload := env.doAgentReq(t, http.MethodGet, "/api/v1/status", nil, nil)
	if agResp.StatusCode != http.StatusForbidden || agPayload["code"] != "agent_disabled" {
		t.Fatalf("expected 403 agent_disabled, got %d (%v)", agResp.StatusCode, agPayload)
	}

	guiStatusResp, _ := env.doGUIReq(t, http.MethodGet, "/api/v1/status", nil)
	if guiStatusResp.StatusCode != http.StatusOK {
		t.Fatalf("GUI status should still succeed when agent is disabled, got %d", guiStatusResp.StatusCode)
	}
}

func TestAgentTieredPermissionsAndNoSelfEscalation(t *testing.T) {
	env := newAgentTestEnv(t)

	// Daily safe writes succeed when AllowHighRisk == false:
	// - Adding custom rule
	resp, _ := env.doAgentReq(t, http.MethodPost, "/api/v1/rules/custom", map[string]any{
		"content":   "DOMAIN-SUFFIX,openai.com,DIRECT",
		"placement": "before",
		"note":      "Agent test rule",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected custom rule add to succeed in daily mode, got %d", resp.StatusCode)
	}

	// - Switching mode to global via PUT /api/v1/settings
	safeSettings := env.store.GetState().Settings
	safeSettings.Mode = "global"
	resp, _ = env.doAgentReq(t, http.MethodPut, "/api/v1/settings", safeSettings, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected mode switch to succeed in daily mode, got %d", resp.StatusCode)
	}

	// High-risk operations blocked when AllowHighRisk == false:
	highRiskChecks := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/core/stop", nil},
		{http.MethodDelete, "/api/v1/profiles/p2", nil},
		{http.MethodPost, "/api/v1/tailscale/logout", nil},
		{http.MethodPost, "/api/v1/rules/sets/reset", nil},
		{http.MethodPost, "/api/v1/rules/sets", map[string]any{
			"name": "Untrusted", "url": "https://evil.example.com/rules.txt", "policy": "DIRECT",
		}},
		{http.MethodPut, "/api/v1/profiles/active", map[string]any{"profileIds": []string{}}},
	}
	for _, tc := range highRiskChecks {
		r, payload := env.doAgentReq(t, tc.method, tc.path, tc.body, nil)
		if r.StatusCode != http.StatusForbidden || payload["code"] != "agent_high_risk_blocked" {
			t.Fatalf("%s %s: expected 403 agent_high_risk_blocked, got %d (%v)", tc.method, tc.path, r.StatusCode, payload)
		}
	}

	// Agent attempting to turn off systemProxy or change mixedPort is blocked:
	badSettings := env.store.GetState().Settings
	badSettings.SystemProxy = false
	r, payload := env.doAgentReq(t, http.MethodPut, "/api/v1/settings", badSettings, nil)
	if r.StatusCode != http.StatusForbidden || payload["code"] != "agent_high_risk_blocked" {
		t.Fatalf("expected disabling systemProxy to be blocked, got %d (%v)", r.StatusCode, payload)
	}

	// Self-escalation check: Agent attempting to flip AllowHighRisk = true is ALWAYS blocked.
	escalate := env.store.GetState().Settings
	escalate.Agent.AllowHighRisk = true
	r, payload = env.doAgentReq(t, http.MethodPut, "/api/v1/settings", escalate, nil)
	if r.StatusCode != http.StatusForbidden || payload["code"] != "agent_policy_immutable" {
		t.Fatalf("expected self-escalation to fail with 403 agent_policy_immutable, got %d (%v)", r.StatusCode, payload)
	}

	// Now GUI enables AllowHighRisk -> high-risk profile deletion succeeds, while daemon shutdown & self-policy edit remain blocked!
	guiSet := env.store.GetState().Settings
	guiSet.Agent.AllowHighRisk = true
	guiResp, _ := env.doGUIReq(t, http.MethodPut, "/api/v1/settings", guiSet)
	if guiResp.StatusCode != http.StatusOK {
		t.Fatalf("GUI failed to enable AllowHighRisk: %d", guiResp.StatusCode)
	}

	delResp, _ := env.doAgentReq(t, http.MethodDelete, "/api/v1/profiles/p2", nil, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected profile delete to succeed after GUI enabled AllowHighRisk, got %d", delResp.StatusCode)
	}

	shutResp, shutPayload := env.doAgentReq(t, http.MethodPost, "/api/v1/daemon/shutdown", nil, nil)
	if shutResp.StatusCode != http.StatusForbidden || shutPayload["code"] != "agent_forbidden" {
		t.Fatalf("daemon shutdown must remain forbidden for agent, got %d (%v)", shutResp.StatusCode, shutPayload)
	}

	disableRollback := env.store.GetState().Settings
	disableRollback.Agent.AutoRollback = false
	escResp, escPayload := env.doAgentReq(t, http.MethodPut, "/api/v1/settings", disableRollback, nil)
	if escResp.StatusCode != http.StatusForbidden || escPayload["code"] != "agent_policy_immutable" {
		t.Fatalf("agent disabling AutoRollback must remain forbidden, got %d (%v)", escResp.StatusCode, escPayload)
	}
}

func TestAgentConnectivityFailureTriggersAutomaticRollback(t *testing.T) {
	env := newAgentTestEnv(t)

	// Simulate: network is healthy before mutation, then becomes broken when custom rule or bad node is active.
	var probeCalls atomic.Int32
	env.probeFn = func(_ context.Context, _ int, _ bool, _ []string) error {
		n := probeCalls.Add(1)
		if n == 1 {
			return nil // pre-probe healthy
		}
		return errors.New("TLS handshake timeout through mutated proxy")
	}

	resp, payload := env.doAgentReq(t, http.MethodPost, "/api/v1/rules/custom", map[string]any{
		"content":   "DOMAIN-SUFFIX,anthropic.com,REJECT",
		"placement": "before",
		"note":      "Bad rule breaking LLM connectivity",
	}, map[string]string{
		"X-Egresscope-Verify-URL": "https://api.anthropic.com",
	})
	if resp.StatusCode != http.StatusConflict || payload["code"] != "connectivity_rollback" {
		t.Fatalf("expected 409 connectivity_rollback, got %d (%v)", resp.StatusCode, payload)
	}
	if payload["rolledBack"] != true {
		t.Fatalf("expected rolledBack=true, got %v", payload)
	}
	if got := len(env.store.GetState().Rules.CustomRules); got != 0 {
		t.Fatalf("expected custom rules rolled back to 0, got %d", got)
	}

	// Test proxy group selection rollback as well:
	probeCalls.Store(0)
	resp, payload = env.doAgentReq(t, http.MethodPut, "/api/v1/proxies/节点选择", map[string]any{
		"name": "JP-01",
	}, nil)
	if resp.StatusCode != http.StatusConflict || payload["code"] != "connectivity_rollback" {
		t.Fatalf("expected 409 connectivity_rollback on dead proxy switch, got %d (%v)", resp.StatusCode, payload)
	}
	if restored := env.fc.selected["节点选择"]; restored != "US-01" {
		t.Fatalf("expected selector rolled back to US-01, got %q", restored)
	}
}

func TestAgentDeadMansSwitchLeaseRollbackAndConfirm(t *testing.T) {
	env := newAgentTestEnv(t)

	// Create a lease and manually roll it back after mutating a rule (with per-request rollback off).
	resp, leasePayload := env.doAgentReq(t, http.MethodPost, "/api/v1/agent/lease", map[string]any{
		"ttlSeconds": 5,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create lease failed: %d (%v)", resp.StatusCode, leasePayload)
	}
	leaseID, _ := leasePayload["leaseId"].(string)
	if leaseID == "" {
		t.Fatalf("missing leaseId in %v", leasePayload)
	}

	addResp, _ := env.doAgentReq(t, http.MethodPost, "/api/v1/rules/custom", map[string]any{
		"content":   "DOMAIN,test.internal,DIRECT",
		"placement": "before",
	}, map[string]string{"X-Egresscope-Rollback": "0"})
	if addResp.StatusCode != http.StatusOK || len(env.store.GetState().Rules.CustomRules) != 1 {
		t.Fatalf("expected 1 custom rule before lease rollback")
	}

	rbResp, rbPayload := env.doAgentReq(t, http.MethodPost, "/api/v1/agent/lease/rollback", map[string]any{
		"leaseId": leaseID,
	}, nil)
	if rbResp.StatusCode != http.StatusOK || rbPayload["rolledBack"] != true {
		t.Fatalf("manual lease rollback failed: %d (%v)", rbResp.StatusCode, rbPayload)
	}
	if got := len(env.store.GetState().Rules.CustomRules); got != 0 {
		t.Fatalf("expected lease rollback to restore 0 rules, got %d", got)
	}

	// Confirming a lease keeps changes permanently.
	resp2, lease2 := env.doAgentReq(t, http.MethodPost, "/api/v1/agent/lease", map[string]any{"ttlSeconds": 5}, nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("create lease2 failed: %d", resp2.StatusCode)
	}
	id2, _ := lease2["leaseId"].(string)
	_, _ = env.doAgentReq(t, http.MethodPost, "/api/v1/rules/custom", map[string]any{
		"content":   "DOMAIN,keep.internal,DIRECT",
		"placement": "before",
	}, nil)
	confResp, _ := env.doAgentReq(t, http.MethodPost, "/api/v1/agent/lease/confirm", map[string]any{"leaseId": id2}, nil)
	if confResp.StatusCode != http.StatusOK {
		t.Fatalf("confirm lease failed: %d", confResp.StatusCode)
	}
	time.Sleep(50 * time.Millisecond)
	if got := len(env.store.GetState().Rules.CustomRules); got != 1 {
		t.Fatalf("expected confirmed rule to remain, got %d", got)
	}
}
