package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"
	"github.com/metacubex/mihomo/hub/executor"
)

func TestSidecarAuthAndSmartEndpoints(t *testing.T) {
	smartEng := smart.NewEngine(smart.EngineOptions{RandSeed: 42})
	defer smartEng.Close()
	smartEng.SyncGroup("🇺🇸 美国智能", []string{"US-1", "US-2"})
	smartEng.RecordOutcome(smart.Observation{
		Group:       "🇺🇸 美国智能",
		Node:        "US-1",
		Site:        "example.com",
		Proto:       "tcp",
		DialMs:      60,
		TTFBMs:      135,
		Outcome:     smart.OutcomeSuccess,
		URLTestNode: "US-2",
		HashNode:    "US-1",
	})

	reloadCalls := 0
	state := &sidecarState{
		secret:      "test-secret",
		smartGroups: 1,
		smartEngine: smartEng,
		reloadConfig: func(raw []byte, path string) (string, int, error) {
			reloadCalls++
			cfg, err := executor.ParseWithBytes(raw)
			if err != nil {
				return "", 0, err
			}
			wrapped := mihomoengine.WrapSmartGroups(cfg, smartEng)
			return cfg.Controller.Secret, wrapped, nil
		},
	}
	handler := newSidecarHandler(state)

	// 1. /health is unauthenticated and reports smartGroups.
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/health status = %d, want 200", rec.Code)
	}

	// 2. /smart rejects missing Bearer token.
	req = httptest.NewRequest(http.MethodGet, "/smart", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("/smart without auth status = %d, want 401", rec.Code)
	}

	// 3. /smart returns snapshot with evaluation when authorized.
	req = httptest.NewRequest(http.MethodGet, "/smart", nil)
	req.Header.Set("Authorization", "Bearer test-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/smart status = %d, want 200", rec.Code)
	}
	var snap smart.StatusSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode /smart failed: %v", err)
	}
	if snap.Evaluation.Samples != 1 || len(snap.Groups) != 1 {
		t.Fatalf("unexpected /smart snapshot: %+v", snap)
	}

	// 4. /smart/telemetry?format=jsonl returns valid NDJSON.
	req = httptest.NewRequest(http.MethodGet, "/smart/telemetry?format=jsonl", nil)
	req.Header.Set("Authorization", "Bearer test-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/smart/telemetry status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "ndjson") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	lines := bytes.Split(bytes.TrimSpace(rec.Body.Bytes()), []byte("\n"))
	if len(lines) != 1 {
		t.Fatalf("expected 1 JSONL line, got %d", len(lines))
	}

	// 5. PUT /reload parses YAML, wraps SmartGroups, and updates controller secret.
	yamlCfg := `
secret: "rotated-secret"
proxies:
  - {name: "US-1", type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: "JP-1", type: ss, server: 198.51.100.2, port: 443, cipher: aes-128-gcm, password: p2}
proxy-groups:
  - {name: "🇺🇸 美国智能", type: url-test, proxies: ["US-1"], url: "https://www.gstatic.com/generate_204", interval: 300}
  - {name: "🇯🇵 日本智能", type: url-test, proxies: ["JP-1"], url: "https://www.gstatic.com/generate_204", interval: 300}
`
	body, _ := json.Marshal(map[string]string{"payload": yamlCfg})
	req = httptest.NewRequest(http.MethodPut, "/reload", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /reload status = %d body=%s", rec.Code, rec.Body.String())
	}
	if reloadCalls != 1 || state.getSmartGroups() != 2 || state.getSecret() != "rotated-secret" {
		t.Fatalf("reload did not update state: calls=%d groups=%d secret=%q", reloadCalls, state.getSmartGroups(), state.getSecret())
	}

	// 6. POST /smart/reset works with the rotated secret.
	req = httptest.NewRequest(http.MethodPost, "/smart/reset", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Authorization", "Bearer rotated-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /smart/reset status = %d", rec.Code)
	}
	if smartEng.Snapshot().Evaluation.Samples != 0 {
		t.Fatalf("expected 0 evaluation samples after reset")
	}

	// 7. POST /trace enforces auth, method, and engine readiness.
	req = httptest.NewRequest(http.MethodPost, "/trace", bytes.NewReader([]byte(`{"target":"chatgpt.com"}`)))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /trace status = %d, want 401", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/trace", nil)
	req.Header.Set("Authorization", "Bearer rotated-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /trace status = %d, want 405", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/trace", bytes.NewReader([]byte(`{"target":"chatgpt.com"}`)))
	req.Header.Set("Authorization", "Bearer rotated-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /trace with nil engine status = %d, want 503", rec.Code)
	}
}
