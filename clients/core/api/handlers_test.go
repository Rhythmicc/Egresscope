package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/authorize"
	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
	"github.com/Rhythmicc/Egresscope/clients/core/profile"
	"github.com/Rhythmicc/Egresscope/clients/core/service"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"
)

type fakeCore struct {
	running       bool
	proxyRunning  bool
	applyErr      error
	applyFn       func(config.AppState) error
	applied       []config.AppState
	proxies       map[string]core.ProxyNode
	selected      map[string]string
	delayResp     int
	geoip         core.GeoIPStatus
	geoErr        error
	tsRuntime     core.TailscaleRuntime
	tsLoginCalls  int
	tsExitNode    string
	tsPingResp    core.TailscalePingResult
	tsLogoutCalls int
	reloadErr     error
	reloadCalls   int
	refreshedIDs  []string
	egress        core.EgressInfo
	services      core.ServiceProbesSnapshot
	forceRestarts int
	smartStatus   smart.StatusSnapshot
	smartResetGrp string
	smartResetCnt int
	smartRecords  []smart.TelemetryRecord
}

func (f *fakeCore) Status() core.RuntimeStatus {
	return core.RuntimeStatus{Running: f.running, ProxyRunning: f.running && f.proxyRunning, CoreVersion: "v1.19.34", PID: 999}
}
func (f *fakeCore) Start(_ context.Context) error { f.running = true; return nil }
func (f *fakeCore) Stop(_ context.Context) error {
	f.running = false
	f.proxyRunning = false
	return nil
}
func (f *fakeCore) ApplyState(_ context.Context, next config.AppState, forceRestart bool) error {
	f.applied = append(f.applied, next)
	if forceRestart {
		f.forceRestarts++
	}
	if f.applyFn != nil {
		if err := f.applyFn(next); err != nil {
			return err
		}
	}
	if f.applyErr != nil {
		return f.applyErr
	}
	f.running = true
	f.proxyRunning = next.Settings.ProxyEnabled
	return nil
}
func (f *fakeCore) ReloadRenderedConfig(_ context.Context, next config.AppState) error {
	f.reloadCalls++
	f.applied = append(f.applied, next)
	if f.reloadErr != nil {
		err := f.reloadErr
		f.reloadErr = nil
		return err
	}
	return nil
}
func (f *fakeCore) RefreshRuleProviders(_ context.Context, providerIDs []string) error {
	f.refreshedIDs = append([]string(nil), providerIDs...)
	return nil
}
func (f *fakeCore) Logs() []core.LogEntry {
	return []core.LogEntry{{Timestamp: time.Now(), Source: "daemon", Level: "info", Message: "ready"}}
}
func (f *fakeCore) LatestTraffic() core.TrafficSample { return core.TrafficSample{Up: 10, Down: 20} }
func (f *fakeCore) TrafficHistory() []core.TrafficSample {
	return []core.TrafficSample{{Up: 10, Down: 20}}
}
func (f *fakeCore) GetProxies(_ context.Context) (map[string]core.ProxyNode, error) {
	return f.proxies, nil
}
func (f *fakeCore) SelectProxy(_ context.Context, group, target string) error {
	if f.selected == nil {
		f.selected = map[string]string{}
	}
	f.selected[group] = target
	return nil
}
func (f *fakeCore) TestProxyDelay(_ context.Context, _, _ string, _ int) (int, error) {
	return f.delayResp, nil
}
func (f *fakeCore) TestGroupDelay(_ context.Context, _, _ string, _ int) (map[string]int, error) {
	return map[string]int{"NodeA": f.delayResp}, nil
}
func (f *fakeCore) GetConnections(_ context.Context) (core.ConnectionsSnapshot, error) {
	return core.ConnectionsSnapshot{Memory: 1234, Connections: []core.Connection{}}, nil
}
func (f *fakeCore) GetConnectionsSummary(_ context.Context) (core.ConnectionsSummary, error) {
	return core.ConnectionsSummary{Memory: 1234, Count: 0, UpdatedAt: time.Now()}, nil
}
func (f *fakeCore) CloseConnection(_ context.Context, _ string) error { return nil }
func (f *fakeCore) SmartStatus() smart.StatusSnapshot {
	if f.smartStatus.Algorithm == "" {
		return smart.StatusSnapshot{
			Algorithm: "contextual-bandit-v1",
			Groups:    []smart.GroupSnapshot{},
		}
	}
	return f.smartStatus
}
func (f *fakeCore) ResetSmart(group string) error {
	f.smartResetGrp = group
	f.smartResetCnt++
	f.smartStatus.TotalDecisions = 0
	f.smartStatus.TotalFailovers = 0
	return nil
}
func (f *fakeCore) SmartTelemetry() []smart.TelemetryRecord {
	if f.smartRecords == nil {
		return []smart.TelemetryRecord{}
	}
	return f.smartRecords
}
func (f *fakeCore) ListGatewayDevices(_ context.Context) core.GatewayDevicesSnapshot {
	return core.GatewayDevicesSnapshot{
		AvailablePolicies: []string{"DIRECT", "🚀 节点选择", "🇺🇸 美国", "🇯🇵 日本", "REJECT"},
		Devices:           []core.GatewayDeviceRuntime{},
		AppMode:           "rule",
	}
}
func (f *fakeCore) DisconnectGatewayDevice(_ context.Context, _ string) (int, error) {
	return 2, nil
}
func (f *fakeCore) TraceRoute(_ context.Context, req core.TraceRequest) (core.TraceResult, error) {
	return core.TraceResult{
		Target:        req.Target,
		Host:          req.Target,
		DNSMode:       "fake-ip",
		MatchedRule:   "MATCH,🚀 节点选择",
		Policy:        "🚀 节点选择",
		Chains:        []string{"🚀 节点选择", "US-01"},
		FinalOutbound: "US-01",
		Steps:         []core.TraceStep{},
	}, nil
}
func (f *fakeCore) OnNetworkChanged(_ context.Context, _ string) error { return nil }
func (f *fakeCore) SetSuspended(_ bool)                                {}
func (f *fakeCore) TrimMemory()                                        {}
func (f *fakeCore) GeoIPStatus() core.GeoIPStatus {
	if f.geoip.FileName == "" {
		return core.GeoIPStatus{
			Available:         true,
			FileName:          "geoip.metadb",
			Path:              "/tmp/core/geoip.metadb",
			Size:              4096,
			Source:            "MetaCubeX/meta-rules-dat",
			GeoAutoUpdate:     true,
			GeoUpdateInterval: 24,
		}
	}
	return f.geoip
}
func (f *fakeCore) UpdateGeoIP(_ context.Context) (core.GeoIPStatus, error) {
	if f.geoErr != nil {
		return f.GeoIPStatus(), f.geoErr
	}
	now := time.Now().UTC()
	st := f.GeoIPStatus()
	st.Available = true
	st.Size = 8192
	st.UpdatedAt = &now
	f.geoip = st
	return st, nil
}
func (f *fakeCore) ImportGeoIP(_ context.Context, data []byte) (core.GeoIPStatus, error) {
	if err := core.ValidateGeoIPDatabase(data); err != nil {
		return f.GeoIPStatus(), err
	}
	now := time.Now().UTC()
	st := f.GeoIPStatus()
	st.Available = true
	st.Size = int64(len(data))
	st.UpdatedAt = &now
	f.geoip = st
	return st, nil
}
func (f *fakeCore) TailscaleStatus() core.TailscaleRuntime {
	if f.tsRuntime.State == "" {
		return core.TailscaleRuntime{State: "disabled", EffectiveUpstream: "DIRECT"}
	}
	return f.tsRuntime
}
func (f *fakeCore) KickstartTailscale() {}
func (f *fakeCore) TailscaleLogin(_ context.Context) error {
	f.tsLoginCalls++
	f.tsRuntime.LoginState = "fetching"
	return nil
}
func (f *fakeCore) SetTailscaleExitNode(_ context.Context, exitNode string) error {
	f.tsExitNode = exitNode
	f.tsRuntime.ExitNode = exitNode
	return nil
}
func (f *fakeCore) PingTailscalePeer(_ context.Context, addr string) (core.TailscalePingResult, error) {
	if f.tsPingResp.Path != "" {
		return f.tsPingResp, nil
	}
	return core.TailscalePingResult{Target: addr, LatencyMs: 12.5, Path: "direct", Via: "192.168.1.10:41641"}, nil
}
func (f *fakeCore) LogoutTailscale(_ context.Context) error {
	f.tsLogoutCalls++
	f.tsRuntime = core.TailscaleRuntime{State: "starting", EffectiveUpstream: "DIRECT"}
	return nil
}
func (f *fakeCore) CachedEgress() core.EgressInfo { return f.egress }
func (f *fakeCore) ProbeEgress(_ context.Context, _ bool) core.EgressInfo {
	return f.egress
}
func (f *fakeCore) CachedServices() core.ServiceProbesSnapshot {
	if f.services.Services == nil {
		return core.ServiceProbesSnapshot{Services: []core.ServiceProbe{}}
	}
	return f.services
}
func (f *fakeCore) ProbeServices(_ context.Context, _ bool) core.ServiceProbesSnapshot {
	return f.CachedServices()
}
func (f *fakeCore) InvalidateDiagnosticsCache() {}

type fakeSysproxy struct {
	enabled  bool
	port     int
	services []string
}

func (s *fakeSysproxy) Enable(_ context.Context, port int) ([]string, error) {
	s.enabled = true
	s.port = port
	s.services = []string{"Wi-Fi"}
	return s.services, nil
}
func (s *fakeSysproxy) Disable(_ context.Context) error {
	s.enabled = false
	s.services = nil
	return nil
}
func (s *fakeSysproxy) ActiveServices() []string { return s.services }

type fakeFetcher struct {
	res     profile.Result
	err     error
	calls   int
	lastURL string
}

func (f *fakeFetcher) Fetch(_ context.Context, rawURL string) (profile.Result, error) {
	f.calls++
	f.lastURL = rawURL
	return f.res, f.err
}

func TestAPIRoutesAndTUNGuard(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{
		running:   true,
		delayResp: 42,
		proxies: map[string]core.ProxyNode{
			"Proxy": {Name: "Proxy", Type: "Selector", Now: "NodeA", All: []string{"NodeA", "NodeB"}},
		},
	}
	fs := &fakeSysproxy{}
	ff := &fakeFetcher{
		res: profile.Result{
			RawYAML:       []byte("proxies:\n  - {name: NodeA, type: direct}\nrules:\n  - MATCH,DIRECT\n"),
			SuggestedName: "Lab-Sub",
			NodeCount:     1,
			Total:         1024,
		},
	}

	router := NewRouter(Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   fs,
		Fetcher:    ff,
		Mode:       "user",
		Privileged: false,
		IPCToken:   "secret-token",
		IPCPort:    19098,
		ServiceInspector: func(_ context.Context, mode string) service.Status {
			return service.Status{RunningMode: mode, Label: service.Label}
		},
	})

	// 1. /health works without bearer token.
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /health, got %d", rec.Code)
	}

	// 2. /api/v1/status requires bearer token.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	authedReq := func(method, target string, body any) *httptest.ResponseRecorder {
		var rBody *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rBody = bytes.NewReader(raw)
		} else {
			rBody = bytes.NewReader(nil)
		}
		rq := httptest.NewRequest(method, target, rBody)
		rq.Header.Set("Authorization", "Bearer secret-token")
		rc := httptest.NewRecorder()
		router.ServeHTTP(rc, rq)
		return rc
	}

	// 2b. Authenticated /api/v1/status encodes non-null empty arrays when sysproxy is inactive.
	rec = authedReq(http.MethodGet, "/api/v1/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on authenticated /api/v1/status, got %d: %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"sysproxyServices":[]`)) {
		t.Fatalf("expected sysproxyServices to encode as [], got: %s", rec.Body.String())
	}

	// 3. Import profile.
	rec = authedReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"url": "http://192.0.2.10:8080/sub/tok/clash.yaml",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating profile, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Attempting to enable TUN while unprivileged returns 409 service_required.
	st := store.GetState().Settings
	st.TUNEnabled = true
	rec = authedReq(http.MethodPut, "/api/v1/settings", st)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 service_required when enabling TUN unprivileged, got %d: %s", rec.Code, rec.Body.String())
	}
	var errResp map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if errResp["code"] != "service_required" {
		t.Fatalf("expected error code service_required, got %+v", errResp)
	}
	if store.GetState().Settings.TUNEnabled {
		t.Fatal("TUNEnabled must not persist when rejected with 409")
	}

	// 5. Enabling System Proxy updates settings and calls sysproxy.Enable.
	st.TUNEnabled = false
	st.SystemProxy = true
	st.Mode = "global"
	rec = authedReq(http.MethodPut, "/api/v1/settings", st)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling sysproxy, got %d: %s", rec.Code, rec.Body.String())
	}
	if !fs.enabled || fs.port != st.MixedPort {
		t.Fatalf("expected fake sysproxy enabled on port %d, got enabled=%v port=%d", st.MixedPort, fs.enabled, fs.port)
	}

	// 6. Select proxy node.
	rec = authedReq(http.MethodPut, "/api/v1/proxies/Proxy", map[string]string{"name": "NodeB"})
	if rec.Code != http.StatusOK || fc.selected["Proxy"] != "NodeB" {
		t.Fatalf("proxy select failed: code=%d selected=%+v", rec.Code, fc.selected)
	}

	// 7. Partial PUT /api/v1/settings preserves GeoAutoUpdate & GeoUpdateInterval.
	rec = authedReq(http.MethodPut, "/api/v1/settings", map[string]any{
		"mode":           "rule",
		"mixedPort":      7890,
		"allowLan":       false,
		"systemProxy":    false,
		"tunEnabled":     false,
		"tunStack":       "mixed",
		"logLevel":       "debug",
		"controllerAddr": "127.0.0.1:9090",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("partial PUT /api/v1/settings failed: %d: %s", rec.Code, rec.Body.String())
	}
	if !store.GetState().Settings.GeoAutoUpdate || store.GetState().Settings.GeoUpdateInterval != 24 {
		t.Fatalf("expected partial settings update to preserve GeoAutoUpdate=true, got %+v", store.GetState().Settings)
	}

	// 8. GeoIP status, update, and import validation.
	rec = authedReq(http.MethodGet, "/api/v1/geoip", nil)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"geoip.metadb"`)) {
		t.Fatalf("GET /api/v1/geoip unexpected response: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = authedReq(http.MethodPost, "/api/v1/geoip/update", nil)
	if rec.Code != http.StatusOK || fc.geoip.Size != 8192 {
		t.Fatalf("POST /api/v1/geoip/update unexpected response: code=%d body=%s", rec.Code, rec.Body.String())
	}

	badImportReq := httptest.NewRequest(http.MethodPost, "/api/v1/geoip/import", bytes.NewReader([]byte("not-mmdb")))
	badImportReq.Header.Set("Authorization", "Bearer secret-token")
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badImportReq)
	if badRec.Code != http.StatusBadRequest || !bytes.Contains(badRec.Body.Bytes(), []byte(`"invalid_geoip"`)) {
		t.Fatalf("expected 400 invalid_geoip on bad payload, got %d: %s", badRec.Code, badRec.Body.String())
	}

	validPayload := append([]byte("MOCK"), []byte("\xab\xcd\xefMaxMind.com\x00")...)
	goodImportReq := httptest.NewRequest(http.MethodPost, "/api/v1/geoip/import", bytes.NewReader(validPayload))
	goodImportReq.Header.Set("Authorization", "Bearer secret-token")
	goodRec := httptest.NewRecorder()
	router.ServeHTTP(goodRec, goodImportReq)
	if goodRec.Code != http.StatusOK || fc.geoip.Size != int64(len(validPayload)) {
		t.Fatalf("expected 200 on valid geoip import, got %d: %s", goodRec.Code, goodRec.Body.String())
	}
}

func TestSubscriptionAndLocalYAMLRedactionAndRollback(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{
		running: true,
		proxies: map[string]core.ProxyNode{
			"Proxy": {Name: "Proxy", Type: "Selector", Now: "JP-01", All: []string{"JP-01", "SG-02"}},
		},
	}
	fs := &fakeSysproxy{}
	ff := &fakeFetcher{
		res: profile.Result{
			RawYAML:       []byte("proxies:\n  - {name: JP-01, type: anytls, server: jp.example.net, port: 443, password: p1}\nrules:\n  - MATCH,DIRECT\n"),
			SuggestedName: "Clash Official",
			SourceHint:    "sub.example.net",
			NodeCount:     1,
			Total:         1024 * 1024,
		},
	}

	router := NewRouter(Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   fs,
		Fetcher:    ff,
		Mode:       "user",
		Privileged: false,
		IPCToken:   "tok-sub",
		IPCPort:    19098,
		ServiceInspector: func(_ context.Context, mode string) service.Status {
			return service.Status{RunningMode: mode, Label: service.Label}
		},
	})

	authedReq := func(method, target string, body any) *httptest.ResponseRecorder {
		var rBody *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rBody = bytes.NewReader(raw)
		} else {
			rBody = bytes.NewReader(nil)
		}
		rq := httptest.NewRequest(method, target, rBody)
		rq.Header.Set("Authorization", "Bearer tok-sub")
		rc := httptest.NewRecorder()
		router.ServeHTTP(rc, rq)
		return rc
	}

	// 1. Reject local YAML whose proxies only point to loopback (127.0.0.1).
	rec := authedReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name": "BadLoopbackYAML",
		"kind": "local_yaml",
		"yaml": "proxies:\n  - {name: Loopback-Node, type: socks5, server: 127.0.0.1, port: 7891}\nrules:\n  - MATCH,DIRECT\n",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting loopback-only YAML, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Reject providing both url and yaml.
	rec = authedReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"url":  "https://sub.example.net/sub/secret/clash.yaml",
		"yaml": "rules:\n  - MATCH,DIRECT\n",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when providing both url and yaml, got %d", rec.Code)
	}

	// 3. Add a subscription URL with sensitive token -> verify token NEVER echoed in API responses.
	const secretTok = "super_secret_sub_token_987654321"
	rec = authedReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name": "主订阅",
		"kind": "subscription",
		"url":  "https://sub.example.net/sub/" + secretTok + "/clash.yaml?token=" + secretTok,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 adding subscription, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretTok) {
		t.Fatalf("POST /api/v1/profiles leaked subscription token: %s", rec.Body.String())
	}
	var subProf config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &subProf)
	if subProf.Kind != "subscription" || subProf.SourceHint != "sub.example.net" {
		t.Fatalf("unexpected subscription metadata: %+v", subProf)
	}

	for _, ep := range []string{"/api/v1/profiles", "/api/v1/status"} {
		chk := authedReq(http.MethodGet, ep, nil)
		if chk.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d", ep, chk.Code)
		}
		if strings.Contains(chk.Body.String(), secretTok) {
			t.Fatalf("GET %s leaked subscription token: %s", ep, chk.Body.String())
		}
	}

	// Check state.json & private YAML have 0600 permissions.
	if fi, err := os.Stat(store.StatePath()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected state.json perm 0600, err=%v mode=%v", err, fi)
	}
	yamlPath, err := store.ProfilePath(subProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(yamlPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected private YAML perm 0600, err=%v mode=%v", err, fi)
	}

	// 4. Import a local YAML file directly (no URL).
	localYAML := "proxies:\n  - {name: SG-VLESS, type: vless, server: sg.example.net, port: 443, uuid: 00000000-0000-0000-0000-000000000001}\nrules:\n  - MATCH,DIRECT\n"
	rec = authedReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name": "本地导入配置",
		"kind": "local_yaml",
		"yaml": localYAML,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 adding local_yaml, got %d: %s", rec.Code, rec.Body.String())
	}
	var localProf config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &localProf)
	if localProf.Kind != "local_yaml" || localProf.SourceHint != "本地 YAML" {
		t.Fatalf("unexpected local YAML metadata: %+v", localProf)
	}

	// Reject online refresh on local YAML.
	rec = authedReq(http.MethodPost, "/api/v1/profiles/"+localProf.ID+"/update", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 refreshing local YAML, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Switch back to subscription, then test refresh automatic rollback when refreshed YAML fails ApplyState.
	rec = authedReq(http.MethodPost, "/api/v1/profiles/"+subProf.ID+"/activate", nil)
	if rec.Code != http.StatusOK || store.GetState().ActiveProfileID != subProf.ID {
		t.Fatalf("activate subProf failed: code=%d active=%s", rec.Code, store.GetState().ActiveProfileID)
	}
	origBytes, _ := os.ReadFile(yamlPath)
	ff.res.RawYAML = []byte("proxies:\n  - {name: Broken-Refreshed, type: vless, server: broken.example.net, port: 443}\nrules:\n  - MATCH,DIRECT\n")
	failOnce := true
	fc.applyFn = func(st config.AppState) error {
		if failOnce {
			failOnce = false
			return errors.New("simulated mihomo reload error")
		}
		return nil
	}
	rec = authedReq(http.MethodPost, "/api/v1/profiles/"+subProf.ID+"/update", nil)
	fc.applyFn = nil
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on failed refresh apply, got %d", rec.Code)
	}
	afterRollbackBytes, _ := os.ReadFile(yamlPath)
	if !bytes.Equal(origBytes, afterRollbackBytes) {
		t.Fatalf("expected previous YAML restored after failed refresh")
	}

	// 6. Automatic rollback when activate fails ApplyState.
	failOnce = true
	fc.applyFn = func(st config.AppState) error {
		if failOnce {
			failOnce = false
			return errors.New("activate failed")
		}
		return nil
	}
	rec = authedReq(http.MethodPost, "/api/v1/profiles/"+localProf.ID+"/activate", nil)
	fc.applyFn = nil
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on failed activate, got %d", rec.Code)
	}
	if store.GetState().ActiveProfileID != subProf.ID {
		t.Fatalf("expected ActiveProfileID rolled back to %s, got %s", subProf.ID, store.GetState().ActiveProfileID)
	}

	// 7. Delete active profile -> automatic fallback to remaining profile.
	rec = authedReq(http.MethodDelete, "/api/v1/profiles/"+subProf.ID, nil)
	if rec.Code != http.StatusOK || store.GetState().ActiveProfileID != localProf.ID {
		t.Fatalf("expected fallback to localProf after deleting active profile, got code=%d active=%s", rec.Code, store.GetState().ActiveProfileID)
	}
	if _, err := os.Stat(yamlPath); !os.IsNotExist(err) {
		t.Fatalf("expected deleted YAML removed, err=%v", err)
	}
}

func TestEditProfile(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{
		running: true,
		proxies: map[string]core.ProxyNode{
			"Proxy": {Name: "Proxy", Type: "Selector", Now: "JP-01", All: []string{"JP-01"}},
		},
	}
	fs := &fakeSysproxy{}
	ff := &fakeFetcher{
		res: profile.Result{
			RawYAML:       []byte("proxies:\n  - {name: JP-01, type: anytls, server: jp.example.net, port: 443, password: p1}\nrules:\n  - MATCH,DIRECT\n"),
			SuggestedName: "Initial Sub",
			SourceHint:    "old.example.net",
			NodeCount:     1,
			Upload:        10,
			Download:      20,
			Total:         1000,
			Expire:        1800000000,
		},
	}

	router := NewRouter(Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   fs,
		Fetcher:    ff,
		Mode:       "user",
		Privileged: false,
		IPCToken:   "tok-edit",
		IPCPort:    19098,
		ServiceInspector: func(_ context.Context, mode string) service.Status {
			return service.Status{RunningMode: mode, Label: service.Label}
		},
	})

	authedReq := func(method, target string, body any) *httptest.ResponseRecorder {
		var rBody *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rBody = bytes.NewReader(raw)
		} else {
			rBody = bytes.NewReader(nil)
		}
		rq := httptest.NewRequest(method, target, rBody)
		rq.Header.Set("Authorization", "Bearer tok-edit")
		rc := httptest.NewRecorder()
		router.ServeHTTP(rc, rq)
		return rc
	}

	// 1. Unknown ID -> 404 not_found.
	rec := authedReq(http.MethodPut, "/api/v1/profiles/unknown-id", map[string]any{"name": "Renamed"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown profile id, got %d: %s", rec.Code, rec.Body.String())
	}
	var errResp map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if errResp["code"] != "not_found" {
		t.Fatalf("expected error code not_found, got %+v", errResp)
	}

	// Seed a subscription profile (active) and a local YAML profile (inactive).
	const oldSecret = "old_secret_sub_token_111111"
	oldRawURL := "https://old.example.net/sub/" + oldSecret + "/clash.yaml?token=" + oldSecret
	rec = authedReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name":     "主订阅",
		"kind":     "subscription",
		"url":      oldRawURL,
		"activate": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed subscription failed: %d %s", rec.Code, rec.Body.String())
	}
	var subProf config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &subProf)

	localV1 := "proxies:\n  - {name: Local-V1, type: vless, server: sg.example.net, port: 443, uuid: 00000000-0000-0000-0000-000000000001}\nrules:\n  - MATCH,DIRECT\n"
	rec = authedReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name":     "本地配置",
		"kind":     "local_yaml",
		"yaml":     localV1,
		"activate": false,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed local_yaml failed: %d %s", rec.Code, rec.Body.String())
	}
	var localProf config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &localProf)

	// 2. Rename-only on subscription: no network fetch, no Mihomo ApplyState, redacts token.
	callsBefore := ff.calls
	appliedBefore := len(fc.applied)
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+subProf.ID, map[string]any{
		"name": "  主订阅-改名  ",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("rename-only failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), oldSecret) {
		t.Fatalf("rename response leaked secret token: %s", rec.Body.String())
	}
	if ff.calls != callsBefore {
		t.Fatalf("expected rename-only not to fetch, calls went %d -> %d", callsBefore, ff.calls)
	}
	if len(fc.applied) != appliedBefore {
		t.Fatalf("expected rename-only not to reload core, applied went %d -> %d", appliedBefore, len(fc.applied))
	}
	var renamedSub config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &renamedSub)
	if renamedSub.Name != "主订阅-改名" {
		t.Fatalf("expected trimmed name 主订阅-改名, got %q", renamedSub.Name)
	}
	// Stored URL must stay intact for future refreshes.
	if stored := store.GetState().Profiles[0]; stored.URL != oldRawURL || stored.Name != "主订阅-改名" {
		t.Fatalf("unexpected stored subscription after rename: %+v", stored)
	}

	// Blank name keeps existing name.
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+subProf.ID, map[string]any{"name": "   "})
	if rec.Code != http.StatusOK {
		t.Fatalf("empty name edit failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &renamedSub)
	if renamedSub.Name != "主订阅-改名" {
		t.Fatalf("expected empty name to preserve existing name, got %q", renamedSub.Name)
	}

	// 3. Reject providing both url and yaml (400 bad_request).
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+subProf.ID, map[string]any{
		"name": "Conflict",
		"url":  "https://new.example.net/sub/abc/clash.yaml",
		"yaml": localV1,
	})
	errResp = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if rec.Code != http.StatusBadRequest || errResp["code"] != "bad_request" {
		t.Fatalf("expected 400 bad_request when both url and yaml set, got %d %+v", rec.Code, errResp)
	}

	// 4. Cross-kind rejections (400 invalid_operation).
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+subProf.ID, map[string]any{
		"name": "SubWithYAML",
		"yaml": localV1,
	})
	errResp = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if rec.Code != http.StatusBadRequest || errResp["code"] != "invalid_operation" {
		t.Fatalf("expected 400 invalid_operation for yaml on subscription, got %d %+v", rec.Code, errResp)
	}

	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+localProf.ID, map[string]any{
		"name": "LocalWithURL",
		"url":  "https://new.example.net/sub/abc/clash.yaml",
	})
	errResp = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if rec.Code != http.StatusBadRequest || errResp["code"] != "invalid_operation" {
		t.Fatalf("expected 400 invalid_operation for url on local_yaml, got %d %+v", rec.Code, errResp)
	}

	// 5. Subscription URL edit + redaction + live ApplyState.
	const newSecret = "new_secret_sub_token_222222"
	newRawURL := "https://newsub.example.net/sub/" + newSecret + "/clash.yaml?token=" + newSecret
	newSubYAML := []byte("proxies:\n  - {name: US-01, type: vless, server: us.example.net, port: 443, uuid: 00000000-0000-0000-0000-000000000002}\n  - {name: DE-02, type: trojan, server: de.example.net, port: 443, password: pw2}\nrules:\n  - MATCH,DIRECT\n")
	ff.res = profile.Result{
		RawYAML:       newSubYAML,
		SuggestedName: "New Sub",
		SourceHint:    "newsub.example.net",
		NodeCount:     1, // Verify ExtractProxyNodes overrides with clean count 2.
		Upload:        100,
		Download:      200,
		Total:         5000,
		Expire:        1999999999,
	}
	callsBefore = ff.calls
	appliedBefore = len(fc.applied)
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+subProf.ID, map[string]any{
		"name": "新主订阅",
		"url":  newRawURL,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("subscription url edit failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), newSecret) || strings.Contains(rec.Body.String(), oldSecret) {
		t.Fatalf("PUT subscription response leaked secret token: %s", rec.Body.String())
	}
	if ff.calls != callsBefore+1 || ff.lastURL != newRawURL {
		t.Fatalf("expected fetch of newRawURL, calls=%d lastURL=%q", ff.calls, ff.lastURL)
	}
	if len(fc.applied) != appliedBefore+1 {
		t.Fatalf("expected ApplyState on active subscription edit, applied=%d", len(fc.applied))
	}
	var editedSub config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &editedSub)
	if editedSub.Name != "新主订阅" || editedSub.SourceHint != "newsub.example.net" || editedSub.NodeCount != 2 ||
		editedSub.Upload != 100 || editedSub.Download != 200 || editedSub.Total != 5000 || editedSub.Expire != 1999999999 {
		t.Fatalf("unexpected edited subscription metadata: %+v", editedSub)
	}
	for _, ep := range []string{"/api/v1/profiles", "/api/v1/status"} {
		chk := authedReq(http.MethodGet, ep, nil)
		if chk.Code != http.StatusOK || strings.Contains(chk.Body.String(), newSecret) {
			t.Fatalf("GET %s leaked new secret token or failed: %d %s", ep, chk.Code, chk.Body.String())
		}
	}
	subYAMLPath, err := store.ProfilePath(subProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	gotSubYAML, err := os.ReadFile(subYAMLPath)
	if err != nil || !bytes.Equal(gotSubYAML, newSubYAML) {
		t.Fatalf("expected updated subscription YAML saved on disk, err=%v", err)
	}
	if stored := store.GetState().Profiles[0]; stored.URL != newRawURL {
		t.Fatalf("expected stored raw URL updated to newRawURL, got %q", stored.URL)
	}

	// 6. Subscription URL edit rollback on ApplyState error.
	beforeRollbackProfile := store.GetState().Profiles[0]
	beforeRollbackYAML, _ := os.ReadFile(subYAMLPath)
	ff.res = profile.Result{
		RawYAML:       []byte("proxies:\n  - {name: Broken-Sub, type: vless, server: broken.example.net, port: 443, uuid: 00000000-0000-0000-0000-000000000099}\nrules:\n  - MATCH,DIRECT\n"),
		SuggestedName: "Broken Sub",
		SourceHint:    "broken.example.net",
		NodeCount:     1,
		Total:         9999,
	}
	failOnce := true
	fc.applyFn = func(st config.AppState) error {
		if failOnce {
			failOnce = false
			return errors.New("simulated mihomo reload error")
		}
		return nil
	}
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+subProf.ID, map[string]any{
		"name": "失败配置",
		"url":  "https://broken.example.net/sub/broken_secret_333333/clash.yaml",
	})
	fc.applyFn = nil
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on failed ApplyState, got %d: %s", rec.Code, rec.Body.String())
	}
	afterRollbackYAML, _ := os.ReadFile(subYAMLPath)
	if !bytes.Equal(beforeRollbackYAML, afterRollbackYAML) {
		t.Fatalf("expected previous subscription YAML restored after rollback")
	}
	afterRollbackProfile := store.GetState().Profiles[0]
	if afterRollbackProfile.Name != beforeRollbackProfile.Name ||
		afterRollbackProfile.URL != beforeRollbackProfile.URL ||
		afterRollbackProfile.SourceHint != beforeRollbackProfile.SourceHint ||
		afterRollbackProfile.NodeCount != beforeRollbackProfile.NodeCount ||
		afterRollbackProfile.Total != beforeRollbackProfile.Total {
		t.Fatalf("expected subscription metadata rolled back to %+v, got %+v", beforeRollbackProfile, afterRollbackProfile)
	}

	// 7. Local YAML edit: invalid YAML rejection, inactive edit (no ApplyState), and active edit + rollback.
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+localProf.ID, map[string]any{
		"name": "坏本地配置",
		"yaml": "proxies:\n  - {name: Loopback, type: socks5, server: 127.0.0.1, port: 7891}\nrules:\n  - MATCH,DIRECT\n",
	})
	errResp = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if rec.Code != http.StatusBadRequest || errResp["code"] != "invalid_yaml" {
		t.Fatalf("expected 400 invalid_yaml for loopback local YAML, got %d %+v", rec.Code, errResp)
	}

	localV2 := "proxies:\n  - {name: Local-HK, type: trojan, server: hk.example.net, port: 443, password: p1}\n  - {name: Local-JP, type: ss, server: jp2.example.net, port: 8388, cipher: aes-128-gcm, password: p2}\nrules:\n  - MATCH,DIRECT\n"
	appliedBefore = len(fc.applied)
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+localProf.ID, map[string]any{
		"name": "本地配置-V2",
		"yaml": localV2,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("inactive local YAML edit failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(fc.applied) != appliedBefore {
		t.Fatalf("expected no ApplyState when editing inactive local profile")
	}
	var editedLocal config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &editedLocal)
	if editedLocal.Name != "本地配置-V2" || editedLocal.NodeCount != 2 {
		t.Fatalf("unexpected edited local YAML metadata: %+v", editedLocal)
	}
	localYAMLPath, err := store.ProfilePath(localProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	gotLocalYAML, _ := os.ReadFile(localYAMLPath)
	if string(gotLocalYAML) != localV2 {
		t.Fatalf("expected updated local YAML saved on disk")
	}

	// Activate local profile, then test active local YAML edit rollback and success.
	rec = authedReq(http.MethodPost, "/api/v1/profiles/"+localProf.ID+"/activate", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate localProf failed: %d %s", rec.Code, rec.Body.String())
	}
	failOnce = true
	fc.applyFn = func(st config.AppState) error {
		if failOnce {
			failOnce = false
			return errors.New("simulated local yaml reload error")
		}
		return nil
	}
	localV3 := "proxies:\n  - {name: Local-US, type: trojan, server: us2.example.net, port: 443, password: p3}\nrules:\n  - MATCH,DIRECT\n"
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+localProf.ID, map[string]any{
		"name": "本地配置-失败",
		"yaml": localV3,
	})
	fc.applyFn = nil
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on failed active local YAML edit, got %d", rec.Code)
	}
	gotLocalYAML, _ = os.ReadFile(localYAMLPath)
	if string(gotLocalYAML) != localV2 {
		t.Fatalf("expected local YAML rolled back to localV2")
	}
	if storedLocal := store.GetState().Profiles[1]; storedLocal.Name != "本地配置-V2" || storedLocal.NodeCount != 2 {
		t.Fatalf("expected local profile metadata rolled back, got %+v", storedLocal)
	}

	appliedBefore = len(fc.applied)
	rec = authedReq(http.MethodPut, "/api/v1/profiles/"+localProf.ID, map[string]any{
		"name": "本地配置-V3",
		"yaml": localV3,
	})
	if rec.Code != http.StatusOK || len(fc.applied) != appliedBefore+1 {
		t.Fatalf("expected active local YAML edit to succeed and call ApplyState, got code=%d applied=%d", rec.Code, len(fc.applied))
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &editedLocal)
	if editedLocal.Name != "本地配置-V3" || editedLocal.NodeCount != 1 {
		t.Fatalf("unexpected active edited local profile: %+v", editedLocal)
	}
}

func TestTailscaleAndDiagnosticsEndpoints(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{
		running: true,
		tsRuntime: core.TailscaleRuntime{
			Enabled:           true,
			State:             "connected",
			TailscaleIP:       "100.64.1.9",
			EffectiveUpstream: config.MainPolicy,
		},
		egress: core.EgressInfo{IP: "203.0.113.5", CountryCode: "US", Org: "Example Cloud"},
		services: core.ServiceProbesSnapshot{
			Services: []core.ServiceProbe{{ID: "google", Name: "Google", DelayMs: 88, OK: true}},
		},
	}
	router := NewRouter(Dependencies{
		Store:    store,
		Core:     fc,
		Sysproxy: &fakeSysproxy{},
		Fetcher:  &fakeFetcher{},
		Mode:     "user",
		IPCToken: "tok-ts",
		ServiceInspector: func(_ context.Context, mode string) service.Status {
			return service.Status{RunningMode: mode}
		},
	})

	reqJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer tok-ts")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Save Tailscale config with authKey -> response must redact authKey and mark authKeyConfigured=true.
	rec := reqJSON(http.MethodPut, "/api/v1/tailscale", map[string]any{
		"enabled":         true,
		"hostname":        "macbook",
		"authKey":         "tskey-auth-super-secret",
		"defaultUpstream": config.MainPolicy,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/tailscale failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "tskey-auth-super-secret") {
		t.Fatalf("plaintext authKey leaked in PUT /api/v1/tailscale response")
	}
	var stResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &stResp)
	settingsMap := stResp["settings"].(map[string]any)
	tsMap := settingsMap["tailscale"].(map[string]any)
	if tsMap["authKeyConfigured"] != true {
		t.Fatalf("expected authKeyConfigured=true, got %+v", tsMap)
	}
	if stResp["egress"].(map[string]any)["ip"] != "203.0.113.5" {
		t.Fatalf("expected egress ip in status, got %+v", stResp["egress"])
	}

	// 2. Updating unrelated settings preserves stored authKey.
	rec = reqJSON(http.MethodPut, "/api/v1/settings", map[string]any{"logLevel": "debug"})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/settings failed: %d %s", rec.Code, rec.Body.String())
	}
	if store.GetState().Settings.Tailscale.AuthKey != "tskey-auth-super-secret" {
		t.Fatalf("expected stored authKey preserved after PUT /api/v1/settings")
	}

	// 3. Clearing authKey explicitly removes it.
	rec = reqJSON(http.MethodPut, "/api/v1/tailscale", map[string]any{"clearAuthKey": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/tailscale clearAuthKey failed: %d %s", rec.Code, rec.Body.String())
	}
	if store.GetState().Settings.Tailscale.AuthKey != "" {
		t.Fatalf("expected authKey cleared when clearAuthKey=true")
	}

	// 4. Login, exit-node, ping, and logout endpoints.
	rec = reqJSON(http.MethodPost, "/api/v1/tailscale/login", nil)
	if rec.Code != http.StatusOK || fc.tsLoginCalls != 1 {
		t.Fatalf("expected login call=1, got code=%d calls=%d body=%s", rec.Code, fc.tsLoginCalls, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/v1/tailscale/exit-node", map[string]any{"exitNode": "node-exit-1"})
	if rec.Code != http.StatusOK || fc.tsExitNode != "node-exit-1" {
		t.Fatalf("expected exitNode=node-exit-1, got code=%d exit=%q body=%s", rec.Code, fc.tsExitNode, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/v1/tailscale/ping", map[string]any{"addr": "100.64.1.9"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"direct"`) {
		t.Fatalf("expected direct ping response, got code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/v1/tailscale/ping", map[string]any{"addr": ""})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty ping addr, got %d", rec.Code)
	}
	rec = reqJSON(http.MethodPost, "/api/v1/tailscale/logout", nil)
	if rec.Code != http.StatusOK || fc.tsLogoutCalls != 1 {
		t.Fatalf("expected logout call=1, got code=%d calls=%d", rec.Code, fc.tsLogoutCalls)
	}

	// 5. Updating global defaultUpstream via PUT /api/v1/tailscale persists and applies state.
	appliedBefore := len(fc.applied)
	rec = reqJSON(http.MethodPut, "/api/v1/tailscale", map[string]any{
		"defaultUpstream": "🇺🇸 美国",
	})
	if rec.Code != http.StatusOK || len(fc.applied) != appliedBefore+1 {
		t.Fatalf("expected ApplyState on tailscale defaultUpstream change, got code=%d applied=%d", rec.Code, len(fc.applied))
	}
	if store.GetState().Settings.Tailscale.DefaultUpstream != "🇺🇸 美国" {
		t.Fatalf("expected defaultUpstream persisted, got %+v", store.GetState().Settings.Tailscale)
	}
}

func TestRulesEndpointsCRUDAndRollback(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{running: true}
	router := NewRouter(Dependencies{
		Store:    store,
		Core:     fc,
		Sysproxy: &fakeSysproxy{},
		Fetcher:  &fakeFetcher{},
		Mode:     "user",
		IPCToken: "tok-rules",
	})

	reqJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		var rBody io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rBody = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rBody)
		req.Header.Set("Authorization", "Bearer tok-rules")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Initial GET /api/v1/rules returns default rule-sets.
	rec := reqJSON(http.MethodGet, "/api/v1/rules", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/rules failed: %d %s", rec.Code, rec.Body.String())
	}
	var ws rulesWorkspaceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ws); err != nil {
		t.Fatal(err)
	}
	if len(ws.RuleSets) == 0 || len(ws.CustomRules) != 0 {
		t.Fatalf("unexpected initial rules workspace: sets=%d custom=%d", len(ws.RuleSets), len(ws.CustomRules))
	}

	// 2. Add two custom rules & reorder.
	rec = reqJSON(http.MethodPost, "/api/v1/rules/custom", map[string]any{
		"content":   "DOMAIN-SUFFIX,first.example.com,DIRECT",
		"placement": "before",
		"note":      "first",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST custom rule 1 failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/v1/rules/custom", map[string]any{
		"content":   "DOMAIN-SUFFIX,second.example.com,REJECT",
		"placement": "before",
		"note":      "second",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST custom rule 2 failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ws)
	if len(ws.CustomRules) != 2 {
		t.Fatalf("expected 2 custom rules, got %d", len(ws.CustomRules))
	}
	secondID := ws.CustomRules[1].ID

	rec = reqJSON(http.MethodPost, "/api/v1/rules/custom/"+secondID+"/move", map[string]any{"direction": "up"})
	if rec.Code != http.StatusOK {
		t.Fatalf("move custom rule failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ws)
	if ws.CustomRules[0].ID != secondID {
		t.Fatalf("expected %s moved to index 0, got %s", secondID, ws.CustomRules[0].ID)
	}

	// 3. Reload error triggers atomic rollback (state preserved cleanly).
	fc.reloadErr = errors.New("simulated mihomo syntax rejection")
	rec = reqJSON(http.MethodPost, "/api/v1/rules/custom", map[string]any{
		"content":   "DOMAIN-SUFFIX,rollback.example.com,DIRECT",
		"placement": "before",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on reload error, got %d %s", rec.Code, rec.Body.String())
	}
	if len(store.GetState().Rules.CustomRules) != 2 {
		t.Fatalf("expected rollback to keep 2 custom rules, got %d", len(store.GetState().Rules.CustomRules))
	}

	// 4. Add & refresh rule-sets, then reset rule-sets (preserving custom rules).
	rec = reqJSON(http.MethodPost, "/api/v1/rules/sets", map[string]any{
		"name":     "Custom Demo",
		"url":      "https://rules.example.com/demo.txt",
		"policy":   "DIRECT",
		"interval": 3600,
		"behavior": "classical",
		"format":   "text",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/rules/sets failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/v1/rules/sets/refresh", nil)
	if rec.Code != http.StatusOK || len(fc.refreshedIDs) == 0 {
		t.Fatalf("refresh rule-sets failed: code=%d refreshed=%d", rec.Code, len(fc.refreshedIDs))
	}
	rec = reqJSON(http.MethodPost, "/api/v1/rules/sets/reset", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset rule-sets failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(store.GetState().Rules.CustomRules) != 2 {
		t.Fatalf("expected reset rule-sets to preserve 2 custom rules, got %d", len(store.GetState().Rules.CustomRules))
	}
}

func TestAddProfileStartsStandbyCoreWithoutAutoConnecting(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	fc := &fakeCore{running: false}
	fs := &fakeSysproxy{}
	router := NewRouter(Dependencies{
		Store:    store,
		Core:     fc,
		Sysproxy: fs,
		Fetcher:  profile.NewFetcher(5 * time.Second),
		Mode:     "android",
		IPCToken: "tok-standby",
	})

	payload, _ := json.Marshal(map[string]any{
		"name": "FirstSub",
		"kind": "local_yaml",
		"yaml": "proxies:\n  - {name: US-1, type: socks5, server: 198.51.100.11, port: 1080}\n",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer tok-standby")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/profiles failed: %d %s", rec.Code, rec.Body.String())
	}
	if !fc.running || len(fc.applied) != 1 {
		t.Fatalf("expected importing first profile to start core in standby: running=%v applied=%d", fc.running, len(fc.applied))
	}
	st := store.GetState()
	if st.Settings.TUNEnabled || st.Settings.SystemProxy || fs.enabled {
		t.Fatalf("importing first profile must NOT auto-enable TUN or system proxy: settings=%+v sysproxy=%v", st.Settings, fs.enabled)
	}
}

func TestSmartRoutingEndpoints(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	fc := &fakeCore{
		running: true,
		smartStatus: smart.StatusSnapshot{
			Algorithm:      "contextual-bandit-v1",
			TotalDecisions: 42,
			TotalFailovers: 3,
			TrackedSites:   5,
			Groups: []smart.GroupSnapshot{
				{Name: "🇺🇸 美国智能", ActiveBest: "US-1", MemberCount: 2, Decisions: 42, Failovers: 3},
			},
		},
		smartRecords: []smart.TelemetryRecord{
			{Group: "🇺🇸 美国智能", Node: "US-1", SiteHash: "abc123def456", Proto: "tcp", TTFBMs: 120, Outcome: smart.OutcomeSuccess},
		},
	}
	router := NewRouter(Dependencies{
		Store:    store,
		Core:     fc,
		Sysproxy: &fakeSysproxy{},
		Fetcher:  profile.NewFetcher(5 * time.Second),
		Mode:     "user",
		IPCToken: "tok-smart",
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/smart", nil)
	req.Header.Set("Authorization", "Bearer tok-smart")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/smart failed: %d %s", rec.Code, rec.Body.String())
	}
	var snap smart.StatusSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode smart status: %v", err)
	}
	if snap.Algorithm != "contextual-bandit-v1" || snap.TotalDecisions != 42 || len(snap.Groups) != 1 {
		t.Fatalf("unexpected smart status: %+v", snap)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/smart/telemetry", nil)
	req.Header.Set("Authorization", "Bearer tok-smart")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "abc123def456") {
		t.Fatalf("GET /api/v1/smart/telemetry failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/smart/reset", strings.NewReader(`{"group":"🇺🇸 美国智能"}`))
	req.Header.Set("Authorization", "Bearer tok-smart")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || fc.smartResetCnt != 1 || fc.smartResetGrp != "🇺🇸 美国智能" {
		t.Fatalf("POST /api/v1/smart/reset failed: code=%d cnt=%d grp=%q", rec.Code, fc.smartResetCnt, fc.smartResetGrp)
	}
}

func TestTUNAndSystemProxyIndependentAndCoexistent(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{running: true}
	fs := &fakeSysproxy{}
	router := NewRouter(Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   fs,
		Fetcher:    profile.NewFetcher(5 * time.Second),
		Mode:       "service",
		Privileged: true,
		IPCToken:   "tok-tun",
		ServiceInspector: func(_ context.Context, mode string) service.Status {
			return service.Status{RunningMode: mode, Installed: true, Loaded: true, Privileged: true, Label: service.Label}
		},
	})

	putSettings := func(s config.Settings) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(s)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer tok-tun")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Enable System Proxy first.
	st := store.GetState().Settings
	st.SystemProxy = true
	st.TUNEnabled = false
	rec := putSettings(st)
	if rec.Code != http.StatusOK || !fs.enabled {
		t.Fatalf("expected SystemProxy enabled, code=%d enabled=%v", rec.Code, fs.enabled)
	}

	// 2. Enabling TUN while System Proxy is ON keeps BOTH enabled.
	st = store.GetState().Settings
	st.TUNEnabled = true
	rec = putSettings(st)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling TUN alongside SystemProxy, got %d: %s", rec.Code, rec.Body.String())
	}
	cur := store.GetState().Settings
	if !cur.TUNEnabled || !cur.SystemProxy || !fs.enabled {
		t.Fatalf("expected TUN=true & SystemProxy=true (coexistent), got settings=%+v sysproxy=%v", cur, fs.enabled)
	}
	var statusResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if _, ok := statusResp["daemonVersion"]; !ok {
		t.Fatalf("expected daemonVersion in /api/v1/status, got %v", statusResp)
	}
	if _, ok := statusResp["tunDevice"]; !ok {
		t.Fatalf("expected tunDevice in /api/v1/status, got %v", statusResp)
	}

	// 3. Disabling System Proxy while TUN is ON turns off only System Proxy.
	st = store.GetState().Settings
	st.SystemProxy = false
	rec = putSettings(st)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling SystemProxy while TUN ON, got %d: %s", rec.Code, rec.Body.String())
	}
	cur = store.GetState().Settings
	if !cur.TUNEnabled || cur.SystemProxy || fs.enabled {
		t.Fatalf("expected TUN=true & SystemProxy=false, got settings=%+v sysproxy=%v", cur, fs.enabled)
	}

	// 4. Re-enabling System Proxy while TUN is ON keeps BOTH enabled again.
	st = store.GetState().Settings
	st.SystemProxy = true
	rec = putSettings(st)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 re-enabling SystemProxy alongside TUN, got %d: %s", rec.Code, rec.Body.String())
	}
	cur = store.GetState().Settings
	if !cur.TUNEnabled || !cur.SystemProxy || !fs.enabled {
		t.Fatalf("expected TUN=true & SystemProxy=true, got settings=%+v sysproxy=%v", cur, fs.enabled)
	}

	// 5. Disabling TUN while System Proxy is ON turns off only TUN.
	st = store.GetState().Settings
	st.TUNEnabled = false
	rec = putSettings(st)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling TUN while SystemProxy ON, got %d: %s", rec.Code, rec.Body.String())
	}
	cur = store.GetState().Settings
	if cur.TUNEnabled || !cur.SystemProxy || !fs.enabled {
		t.Fatalf("expected TUN=false & SystemProxy=true, got settings=%+v sysproxy=%v", cur, fs.enabled)
	}
}

func TestMultiProfileToggleAndSetActive(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{}
	fs := &fakeSysproxy{}
	ff := &fakeFetcher{}
	router := NewRouter(Dependencies{
		Store:    store,
		Core:     fc,
		Sysproxy: fs,
		Fetcher:  ff,
		Mode:     "user",
		IPCToken: "tok-multi",
	})

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Authorization", "Bearer tok-multi")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Add two profiles with activate=false so core starts stopped.
	rec := doReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name":     "Alpha",
		"kind":     "local_yaml",
		"activate": false,
		"yaml":     "proxies:\n  - {name: '🇺🇸 US-1', type: ss, server: 198.51.100.1, port: 443}\n",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("add alpha failed: %d %s", rec.Code, rec.Body.String())
	}
	var profA config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &profA)

	rec = doReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name":     "Beta",
		"kind":     "local_yaml",
		"activate": false,
		"yaml":     "proxies:\n  - {name: '🇯🇵 JP-1', type: ss, server: 198.51.100.2, port: 443}\n",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("add beta failed: %d %s", rec.Code, rec.Body.String())
	}
	var profB config.Profile
	_ = json.Unmarshal(rec.Body.Bytes(), &profB)

	// First profile was auto-activated because pool was empty. Toggle second ON -> hybrid pool.
	rec = doReq(http.MethodPost, "/api/v1/profiles/"+profB.ID+"/toggle", map[string]any{"enabled": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle beta on failed: %d %s", rec.Code, rec.Body.String())
	}
	var stResp struct {
		ActiveProfileIDs []string         `json:"activeProfileIds"`
		ActiveProfiles   []config.Profile `json:"activeProfiles"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &stResp)
	if len(stResp.ActiveProfileIDs) != 2 || len(stResp.ActiveProfiles) != 2 {
		t.Fatalf("expected 2 active profiles in hybrid pool, got %+v", stResp)
	}

	// Rollback when toggle fails ApplyState.
	fc.applyFn = func(config.AppState) error { return errors.New("boom") }
	rec = doReq(http.MethodPost, "/api/v1/profiles/"+profA.ID+"/toggle", map[string]any{"enabled": false})
	fc.applyFn = nil
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on failed toggle rollback, got %d", rec.Code)
	}
	if len(store.GetState().EffectiveActiveProfileIDs()) != 2 {
		t.Fatalf("expected rollback to keep 2 active profiles, got %v", store.GetState().EffectiveActiveProfileIDs())
	}

	// Toggle first OFF -> back to single profile (Beta).
	rec = doReq(http.MethodPost, "/api/v1/profiles/"+profA.ID+"/toggle", map[string]any{"enabled": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle alpha off failed: %d %s", rec.Code, rec.Body.String())
	}
	if got := store.GetState().EffectiveActiveProfileIDs(); len(got) != 1 || got[0] != profB.ID {
		t.Fatalf("expected only [Beta], got %v", got)
	}

	// PUT /api/v1/profiles/active sets exact pool; disabling all while stopped does not call ApplyState.
	fc.running = false
	applyCount := 0
	fc.applyFn = func(config.AppState) error {
		applyCount++
		return nil
	}
	rec = doReq(http.MethodPut, "/api/v1/profiles/active", map[string]any{"profileIds": []string{}})
	fc.applyFn = nil
	if rec.Code != http.StatusOK {
		t.Fatalf("set active empty failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(store.GetState().EffectiveActiveProfileIDs()) != 0 || applyCount != 0 {
		t.Fatalf("expected empty pool and 0 apply calls while stopped, got ids=%v applyCount=%d", store.GetState().EffectiveActiveProfileIDs(), applyCount)
	}

	// Set both active via PUT.
	rec = doReq(http.MethodPut, "/api/v1/profiles/active", map[string]any{"profileIds": []string{profB.ID, profA.ID}})
	if rec.Code != http.StatusOK {
		t.Fatalf("set active both failed: %d %s", rec.Code, rec.Body.String())
	}
	if got := store.GetState().EffectiveActiveProfileIDs(); len(got) != 2 || got[0] != profB.ID || got[1] != profA.ID {
		t.Fatalf("expected [%s %s], got %v", profB.ID, profA.ID, got)
	}
}

func TestTailscaleIndependentEnableAndDisableWithZeroProfiles(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{}
	fs := &fakeSysproxy{}
	router := NewRouter(Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   fs,
		Fetcher:    &fakeFetcher{},
		Mode:       "service",
		Privileged: true,
		IPCToken:   "tok-ts-only",
	})

	putTS := func(enabled bool) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{"enabled": enabled})
		req := httptest.NewRequest(http.MethodPut, "/api/v1/tailscale", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer tok-ts-only")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Enable Tailscale with 0 profiles and TUNEnabled=false -> legal, starts core.
	rec := putTS(true)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling Tailscale with 0 profiles, got %d: %s", rec.Code, rec.Body.String())
	}
	if !fc.running || !store.GetState().Settings.Tailscale.Enabled {
		t.Fatalf("expected core running and tailscale enabled, running=%v ts=%v", fc.running, store.GetState().Settings.Tailscale.Enabled)
	}
	var stResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if _, ok := stResp["tunScope"]; !ok {
		t.Fatalf("expected tunScope in status response, got %v", stResp)
	}

	// Disable Tailscale with 0 profiles -> cleanly stops core back to standby.
	rec = putTS(false)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling Tailscale with 0 profiles, got %d: %s", rec.Code, rec.Body.String())
	}
	if fc.running || store.GetState().Settings.Tailscale.Enabled {
		t.Fatalf("expected core stopped back to standby, running=%v ts=%v", fc.running, store.GetState().Settings.Tailscale.Enabled)
	}
}

func TestOrthogonalProxyAndTailscaleWithSavedProfiles(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCore{}
	fs := &fakeSysproxy{}
	router := NewRouter(Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   fs,
		Fetcher:    &fakeFetcher{},
		Mode:       "service",
		Privileged: true,
		IPCToken:   "tok-ortho",
	})

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Authorization", "Bearer tok-ortho")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Import 2 subscriptions into hybrid pool, then stop proxy so we start from (Proxy=OFF, TS=OFF) with 2 saved profiles.
	rec := doReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name": "G94Cloud", "kind": "local_yaml",
		"yaml": "proxies:\n  - {name: '🇭🇰 HK-1', type: ss, server: 198.51.100.1, port: 443}\n",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("add profile 1 failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/api/v1/profiles", map[string]any{
		"name": "Nexitally", "kind": "local_yaml",
		"yaml": "proxies:\n  - {name: '🇺🇸 US-1', type: ss, server: 198.51.100.2, port: 443}\n",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("add profile 2 failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/api/v1/core/stop", nil)
	if rec.Code != http.StatusOK || fc.running || fc.proxyRunning {
		t.Fatalf("expected stopped after core/stop with TS off: code=%d running=%v proxyRunning=%v", rec.Code, fc.running, fc.proxyRunning)
	}
	if len(store.GetState().EffectiveActiveProfileIDs()) != 2 {
		t.Fatalf("expected 2 saved active profiles preserved, got %v", store.GetState().EffectiveActiveProfileIDs())
	}

	// 1. Enable Tailscale while Proxy=OFF -> engine runs for Tailscale ONLY, proxyRunning=false, 2 profiles preserved.
	rec = doReq(http.MethodPut, "/api/v1/tailscale", map[string]any{"enabled": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/tailscale true failed: %d %s", rec.Code, rec.Body.String())
	}
	if !fc.running || fc.proxyRunning || store.GetState().Settings.ProxyEnabled || !store.GetState().Settings.Tailscale.Enabled {
		t.Fatalf("expected Tailscale-only state: running=%v proxyRunning=%v proxyEnabled=%v ts=%v",
			fc.running, fc.proxyRunning, store.GetState().Settings.ProxyEnabled, store.GetState().Settings.Tailscale.Enabled)
	}
	if fs.enabled {
		t.Fatalf("sysproxy must stay off when Proxy=OFF")
	}

	// 2. Start Proxy (POST /api/v1/core/start) -> (Proxy=ON, TS=ON).
	rec = doReq(http.MethodPost, "/api/v1/core/start", nil)
	if rec.Code != http.StatusOK || !fc.running || !fc.proxyRunning || !store.GetState().Settings.ProxyEnabled {
		t.Fatalf("expected Proxy=ON + TS=ON: code=%d running=%v proxyRunning=%v", rec.Code, fc.running, fc.proxyRunning)
	}

	// 3. Stop Proxy (POST /api/v1/core/stop) -> MUST NOT kill Tailscale! (Proxy=OFF, TS=ON), 2 profiles still preserved.
	rec = doReq(http.MethodPost, "/api/v1/core/stop", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/core/stop failed: %d %s", rec.Code, rec.Body.String())
	}
	if !fc.running || fc.proxyRunning || store.GetState().Settings.ProxyEnabled || !store.GetState().Settings.Tailscale.Enabled {
		t.Fatalf("stopping proxy must keep Tailscale alive: running=%v proxyRunning=%v proxyEnabled=%v ts=%v",
			fc.running, fc.proxyRunning, store.GetState().Settings.ProxyEnabled, store.GetState().Settings.Tailscale.Enabled)
	}
	if len(store.GetState().EffectiveActiveProfileIDs()) != 2 {
		t.Fatalf("expected 2 saved profiles preserved after stopping proxy")
	}

	// 4. Simulate core stopped with Tailscale enabled -> POST /api/v1/tailscale/connect must recover and start core!
	fc.running = false
	rec = doReq(http.MethodPost, "/api/v1/tailscale/connect", nil)
	if rec.Code != http.StatusOK || !fc.running || fc.proxyRunning {
		t.Fatalf("tailscale/connect from stopped must bring Tailscale up without proxy: code=%d running=%v proxyRunning=%v",
			rec.Code, fc.running, fc.proxyRunning)
	}

	// 5. Turn Tailscale OFF while Proxy=OFF -> cleanly returns to standby (running=false).
	rec = doReq(http.MethodPut, "/api/v1/tailscale", map[string]any{"enabled": false})
	if rec.Code != http.StatusOK || fc.running || fc.proxyRunning {
		t.Fatalf("expected full standby when both OFF: code=%d running=%v proxyRunning=%v", rec.Code, fc.running, fc.proxyRunning)
	}
}

func TestLoopbackGuardBlocksCrossOriginAndForeignHost(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewHTTPServer("127.0.0.1:19098", Dependencies{
		Store:    store,
		Core:     &fakeCore{},
		Sysproxy: &fakeSysproxy{},
		Fetcher:  profile.NewFetcher(5 * time.Second),
		Mode:     "user",
		IPCToken: "tok-guard",
	})

	// Cross-origin request must be blocked even on /health.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:19098/health", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Origin header, got %d: %s", rec.Code, rec.Body.String())
	}

	// DNS-rebinding Host header must be blocked.
	req = httptest.NewRequest(http.MethodGet, "http://evil.example:19098/health", nil)
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign Host header, got %d: %s", rec.Code, rec.Body.String())
	}

	// Valid loopback Host headers must pass.
	for _, host := range []string{"127.0.0.1:19098", "localhost:19098", "[::1]:19098"} {
		req = httptest.NewRequest(http.MethodGet, "http://"+host+"/health", nil)
		rec = httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for loopback host %s, got %d: %s", host, rec.Code, rec.Body.String())
		}
	}
}

func TestCanEnableTUNIncludesIOSModes(t *testing.T) {
	for _, mode := range []string{"android", "ios-extension", "ios-app"} {
		h := &handler{deps: Dependencies{Mode: mode, Privileged: false}}
		if !h.canEnableTUN() {
			t.Fatalf("expected canEnableTUN=true for mode=%q", mode)
		}
	}
	unprivDesktop := &handler{deps: Dependencies{Mode: "user", Privileged: false}}
	if unprivDesktop.canEnableTUN() {
		t.Fatal("expected canEnableTUN=false for unprivileged desktop user mode")
	}
}

func TestGatewayModePrivilegeAndCoupling(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	fc := &fakeCore{}
	fsp := &fakeSysproxy{}

	// 1. Unprivileged daemon must reject gatewayMode=true with 409 service_required.
	unprivSrv := NewHTTPServer("127.0.0.1:0", Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   fsp,
		Fetcher:    profile.NewFetcher(5 * time.Second),
		Mode:       "user",
		Privileged: false,
		IPCToken:   "gui-tok",
		AgentToken: "agent-tok",
	})
	body := strings.NewReader(`{"gatewayMode":true}`)
	req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:19098/api/v1/settings", body)
	req.Header.Set("Authorization", "Bearer gui-tok")
	rec := httptest.NewRecorder()
	unprivSrv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for unprivileged gatewayMode, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Privileged daemon auto-enables TUN & Proxy when gatewayMode=true, and clears gatewayMode when TUN is disabled.
	privSrv := NewHTTPServer("127.0.0.1:0", Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   fsp,
		Fetcher:    profile.NewFetcher(5 * time.Second),
		Mode:       "service",
		Privileged: true,
		IPCToken:   "gui-tok",
		AgentToken: "agent-tok",
	})
	req = httptest.NewRequest(http.MethodPut, "http://127.0.0.1:19098/api/v1/settings", strings.NewReader(`{"gatewayMode":true}`))
	req.Header.Set("Authorization", "Bearer gui-tok")
	rec = httptest.NewRecorder()
	privSrv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling gatewayMode in service mode, got %d: %s", rec.Code, rec.Body.String())
	}
	st := store.GetState()
	if !st.Settings.GatewayMode || !st.Settings.TUNEnabled || !st.Settings.ProxyEnabled {
		t.Fatalf("expected gatewayMode/tunEnabled/proxyEnabled all true, got %+v", st.Settings)
	}

	// Agent without allowHighRisk cannot toggle gatewayMode.
	req = httptest.NewRequest(http.MethodPut, "http://127.0.0.1:19098/api/v1/settings", strings.NewReader(`{"gatewayMode":false,"tunEnabled":true,"proxyEnabled":true}`))
	req.Header.Set("Authorization", "Bearer agent-tok")
	rec = httptest.NewRecorder()
	privSrv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent toggling gatewayMode without allowHighRisk, got %d: %s", rec.Code, rec.Body.String())
	}

	// GUI disabling TUN automatically clears gatewayMode.
	req = httptest.NewRequest(http.MethodPut, "http://127.0.0.1:19098/api/v1/settings", strings.NewReader(`{"tunEnabled":false,"gatewayMode":true,"proxyEnabled":true}`))
	req.Header.Set("Authorization", "Bearer gui-tok")
	rec = httptest.NewRecorder()
	privSrv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling TUN, got %d: %s", rec.Code, rec.Body.String())
	}
	st = store.GetState()
	if st.Settings.TUNEnabled || st.Settings.GatewayMode {
		t.Fatalf("expected tunEnabled=false and gatewayMode=false, got %+v", st.Settings)
	}
}

func TestGatewayDevicesAPILifecycle(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	_, _ = store.Update(func(st *config.AppState) error {
		st.Settings.ProxyEnabled = true
		st.Settings.TUNEnabled = true
		st.Settings.GatewayMode = true
		return nil
	})
	fc := &fakeCore{running: true, proxyRunning: true}
	srv := NewHTTPServer("127.0.0.1:0", Dependencies{
		Store:      store,
		Core:       fc,
		Sysproxy:   &fakeSysproxy{},
		Fetcher:    profile.NewFetcher(5 * time.Second),
		Mode:       "service",
		Privileged: true,
		IPCToken:   "gui-tok",
		AgentToken: "agent-tok",
	})

	// 1. Add device via POST /api/v1/gateway/devices
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19098/api/v1/gateway/devices", strings.NewReader(`{"ip":"192.168.31.120","mac":"a4:5e:60:1:2:3","name":"客厅 Apple TV","icon":"tv","policy":"🇯🇵 日本"}`))
	req.Header.Set("Authorization", "Bearer gui-tok")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST device, got %d: %s", rec.Code, rec.Body.String())
	}
	if fc.reloadCalls != 1 {
		t.Fatalf("expected ReloadRenderedConfig called on policy add, got %d", fc.reloadCalls)
	}
	if len(store.GetState().Devices) != 1 || store.GetState().Devices[0].ID != "mac:a4:5e:60:01:02:03" {
		t.Fatalf("unexpected persisted devices: %+v", store.GetState().Devices)
	}

	// 2. Disconnect device connections
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19098/api/v1/gateway/devices/192.168.31.120/disconnect", nil)
	req.Header.Set("Authorization", "Bearer agent-tok")
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on disconnect, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Delete device & verify hot-reload triggered
	req = httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:19098/api/v1/gateway/devices/192.168.31.120", nil)
	req.Header.Set("Authorization", "Bearer gui-tok")
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on DELETE device, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.GetState().Devices) != 0 || fc.reloadCalls != 2 {
		t.Fatalf("expected devices cleared and reloadCalls=2, got len=%d reloads=%d", len(store.GetState().Devices), fc.reloadCalls)
	}
}

func TestServiceSelfUpgradeRollbackAndAgentGuard(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	candBin := filepath.Join(dir, "cand-egresscoped")
	sigPath := filepath.Join(dir, "egresscoped.sig")
	trustPath := filepath.Join(dir, "trusted_keys.pub")
	targetBin := filepath.Join(dir, "installed-egresscoped")
	if err := os.WriteFile(candBin, []byte("signed-core-v24"), 0o755); err != nil {
		t.Fatal(err)
	}
	sig24, pubHex, err := authorize.SignBinaryFile(candBin, 24, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigPath, []byte(sig24), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trustPath, []byte(pubHex), 0o600); err != nil {
		t.Fatal(err)
	}

	restarts := 0
	var lastOpts authorize.VerifyOptions
	srv := NewHTTPServer("127.0.0.1:0", Dependencies{
		Store:      store,
		Core:       &fakeCore{running: true},
		Sysproxy:   &fakeSysproxy{},
		Fetcher:    profile.NewFetcher(5 * time.Second),
		Mode:       "service",
		Privileged: true,
		IPCToken:   "gui-tok",
		AgentToken: "agent-tok",
		SelfUpgradeInstall: func(opts authorize.VerifyOptions) (int, error) {
			lastOpts = opts
			opts.TrustedKeysPath = trustPath
			opts.TargetBinPath = targetBin
			opts.CurrentBuild = 179890500
			opts.RequireRoot = false
			return authorize.VerifyAndInstall(opts)
		},
		SelfUpgradeRestart: func() {
			restarts++
		},
	})

	bodyNoRollback, _ := json.Marshal(map[string]any{
		"appDaemonBin": candBin,
		"appSigPath":   sigPath,
	})
	bodyWithRollback, _ := json.Marshal(map[string]any{
		"appDaemonBin":  candBin,
		"appSigPath":    sigPath,
		"allowRollback": true,
	})

	// 1. Agent token must be rejected with 403.
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19098/api/v1/service/self-upgrade", bytes.NewReader(bodyWithRollback))
	req.Header.Set("Authorization", "Bearer agent-tok")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent principal on self-upgrade, got %d: %s", rec.Code, rec.Body.String())
	}
	if restarts != 0 {
		t.Fatalf("expected 0 restarts after agent rejection, got %d", restarts)
	}

	// 2. GUI without allowRollback rejects build 24 < 179890500.
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19098/api/v1/service/self-upgrade", bytes.NewReader(bodyNoRollback))
	req.Header.Set("Authorization", "Bearer gui-tok")
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "downgrade_rejected") {
		t.Fatalf("expected 403 downgrade_rejected without allowRollback, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. GUI with allowRollback=true passes Ed25519 verification and restarts service.
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19098/api/v1/service/self-upgrade", bytes.NewReader(bodyWithRollback))
	req.Header.Set("Authorization", "Bearer gui-tok")
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !lastOpts.AllowRollback || restarts != 1 {
		t.Fatalf("expected 200 on verified GUI rollback, got code=%d allowRollback=%v restarts=%d body=%s", rec.Code, lastOpts.AllowRollback, restarts, rec.Body.String())
	}
}
