package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

func newMockMacOSDaemon(t *testing.T) (string, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ega_mocktoken" {
			http.Error(w, `{"code":"unauthorized","error":"bad token"}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"running":           true,
			"proxyRunning":      true,
			"mode":              "service",
			"privileged":        true,
			"coreVersion":       "v1.19.34",
			"activeConnections": 1,
			"settings": map[string]any{
				"proxyEnabled": true,
				"mode":         "rule",
				"mixedPort":    7890,
				"systemProxy":  true,
				"tunEnabled":   true,
			},
			"activeProfiles": []map[string]any{
				{"id": "p1", "name": "HybridMain", "nodeCount": 42, "kind": "subscription"},
			},
			"tailscale": map[string]any{
				"enabled":     true,
				"state":       "connected",
				"tailscaleIp": "100.64.0.11",
				"hostname":    "lcc-mbp",
				"onlineCount": 3,
			},
		})
	})
	mux.HandleFunc("GET /api/v1/smart", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"algorithm":      "contextual-bandit-v1",
			"totalDecisions": 128,
			"totalFailovers": 2,
			"trackedSites":   19,
			"groups": []map[string]any{
				{
					"name":       "🇺🇸 美国智能",
					"activeCity": "Los Angeles",
					"activeBest": "US-LA-01",
					"decisions":  90,
					"failovers":  1,
					"sites": []map[string]any{
						{"site": "openai.com", "preferredNode": "US-LA-01", "ttfbMs": 145, "successRate": 99.2, "samples": 40},
					},
				},
			},
		})
	})
	mux.HandleFunc("GET /api/v1/smart/telemetry", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"records": []map[string]any{
				{"site": "api.openai.com", "node": "US-LA-01", "ttfbMs": 145},
			},
		})
	})
	mux.HandleFunc("GET /api/v1/agent/policy", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"principal": "agent",
			"agent":     config.DefaultAgentAccessConfig(),
		})
	})
	mux.HandleFunc("GET /api/v1/connections", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"connections": []map[string]any{
				{
					"id":          "c-1",
					"rule":        "DOMAIN-SUFFIX",
					"rulePayload": "openai.com",
					"chains":      []string{"🇺🇸 美国智能", "US-LA-01"},
					"upload":      1024,
					"download":    4096,
					"metadata": map[string]any{
						"host":    "api.openai.com",
						"process": "codex",
						"network": "tcp",
					},
				},
			},
		})
	})
	mux.HandleFunc("GET /api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"customRules": []map[string]any{
				{"id": "cr-1", "content": "DOMAIN-SUFFIX,openai.com,🇺🇸 美国智能", "enabled": true, "placement": "before"},
			},
			"ruleSets": []map[string]any{
				{"id": "rs-ai", "name": "AI Services", "policy": "🇺🇸 美国智能", "enabled": true, "url": "https://long.url/ignore.list"},
			},
			"availablePolicies": []string{"DIRECT", "REJECT", "🇺🇸 美国智能"},
			"summary":           map[string]any{"customCount": 1},
		})
	})
	mux.HandleFunc("POST /api/v1/rules/custom", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"summary": map[string]any{"customCount": 2, "lastAdded": req["content"], "verifyHeader": r.Header.Get("X-Egresscope-Verify-URL")},
		})
	})
	mux.HandleFunc("GET /api/v1/logs", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"logs": []map[string]any{
				{"level": "info", "source": "mihomo", "message": "codex connected via US-LA-01"},
			},
		})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: mux}}
	srv.Start()
	t.Cleanup(srv.Close)

	dataDir := t.TempDir()
	store, err := config.NewStore(dataDir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.WriteRuntime(config.RuntimeInfo{
		PID:        os.Getpid(),
		IPCAddr:    ln.Addr().String(),
		IPCToken:   "gui_token",
		AgentToken: "ega_mocktoken",
		Mode:       "service",
		Privileged: true,
		StartedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("WriteRuntime: %v", err)
	}
	return dataDir, srv
}

func TestCLIOverviewDiagnoseAndRules(t *testing.T) {
	dataDir, _ := newMockMacOSDaemon(t)

	// 1. overview
	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"overview", "--data-dir", dataDir}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("overview failed (%d): %s", code, errBuf.String())
	}
	var overview map[string]any
	if err := json.Unmarshal(out.Bytes(), &overview); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	if overview["target"] != "macos" || overview["proxyRunning"] != true {
		t.Fatalf("unexpected overview: %v", overview)
	}

	// 2. diagnose with trailing global flag
	out.Reset()
	errBuf.Reset()
	code = RunCLI(context.Background(), []string{"diagnose", "--target", "codex", "--data-dir", dataDir}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("diagnose failed (%d): %s", code, errBuf.String())
	}
	var diag map[string]any
	_ = json.Unmarshal(out.Bytes(), &diag)
	conns, _ := diag["connections"].(map[string]any)
	if conns["matchedCount"] != float64(1) {
		t.Fatalf("expected 1 matched connection for codex, got %v", diag)
	}

	// 3. structured rules add with --verify-url
	out.Reset()
	errBuf.Reset()
	code = RunCLI(context.Background(), []string{
		"rules", "add",
		"--type", "DOMAIN-SUFFIX",
		"--matcher", "anthropic.com",
		"--policy", "🇺🇸 美国智能",
		"--verify-url", "https://api.anthropic.com",
		"--data-dir", dataDir,
	}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("rules add failed (%d): %s", code, errBuf.String())
	}
	var ruleRes map[string]any
	_ = json.Unmarshal(out.Bytes(), &ruleRes)
	if ruleRes["added"] != "DOMAIN-SUFFIX,anthropic.com,🇺🇸 美国智能" {
		t.Fatalf("unexpected added rule: %v", ruleRes)
	}

	// 4. subcommand --help exits 0 with usage
	out.Reset()
	errBuf.Reset()
	if hCode := RunCLI(context.Background(), []string{"egress", "mode", "--help"}, strings.NewReader(""), &out, &errBuf); hCode != 0 || !strings.Contains(out.String(), "--action <start|restart|stop>") {
		t.Fatalf("expected egress mode --help exit 0 with usage, got code=%d out=%q err=%q", hCode, out.String(), errBuf.String())
	}
}

func TestMCPNewlineAndContentLengthFraming(t *testing.T) {
	dataDir, _ := newMockMacOSDaemon(t)
	opts := Options{DataDir: dataDir}

	// A. Standard newline-delimited MCP JSON-RPC
	ndInput := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"egresscope_get_overview","arguments":{}}}`,
	}, "\n") + "\n"

	var ndOut bytes.Buffer
	if err := ServeMCP(context.Background(), opts, strings.NewReader(ndInput), &ndOut); err != nil {
		t.Fatalf("ServeMCP newline failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(ndOut.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 RPC responses (notification produces none), got %d: %s", len(lines), ndOut.String())
	}
	var listResp struct {
		Result struct {
			Tools []mcpToolDef `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 6 {
		t.Fatalf("expected 6 slim MCP tools, got %d", len(listResp.Result.Tools))
	}

	// B. Content-Length framed MCP JSON-RPC
	body := `{"jsonrpc":"2.0","id":99,"method":"ping"}`
	clInput := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
	var clOut bytes.Buffer
	if err := ServeMCP(context.Background(), opts, strings.NewReader(clInput), &clOut); err != nil {
		t.Fatalf("ServeMCP Content-Length failed: %v", err)
	}
	if !strings.HasPrefix(clOut.String(), "Content-Length:") {
		t.Fatalf("expected Content-Length framed reply, got %q", clOut.String())
	}
}

func TestDockerTargetRuleAddAndApply(t *testing.T) {
	applied := false
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/rules/custom", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ega_dockertok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"rule": map[string]any{"id": "r1", "content": "DOMAIN,docker.test,DIRECT"},
		})
	})
	mux.HandleFunc("POST /api/rules/apply", func(w http.ResponseWriter, _ *http.Request) {
		applied = true
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "revision": 2})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{
		"rules", "add",
		"--gateway", srv.URL,
		"--token", "ega_dockertok",
		"--content", "DOMAIN,docker.test,DIRECT",
	}, strings.NewReader(""), &out, &errBuf)
	if code != 0 || !applied {
		t.Fatalf("docker rules add+apply failed (%d, applied=%v): %s", code, applied, errBuf.String())
	}
}

func TestSkillInstallAndCatalogSync(t *testing.T) {
	home := t.TempDir()
	fakeBin := filepath.Join(home, "egresscoped")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fakeBin: %v", err)
	}

	res, err := InstallAgentIntegration(home, fakeBin)
	if err != nil {
		t.Fatalf("InstallAgentIntegration: %v", err)
	}
	if res["fullyInstalled"] != true {
		t.Fatalf("expected fullyInstalled=true, got %v", res)
	}

	// Ensure embedded SKILL.md stays in sync with repo skills/egresscope/SKILL.md.
	repoSkill := filepath.Join("..", "..", "..", "skills", "egresscope", "SKILL.md")
	if raw, err := os.ReadFile(repoSkill); err == nil {
		if string(raw) != EmbeddedSkillMarkdown {
			t.Fatalf("skills/egresscope/SKILL.md drifted from clients/core/agent/SKILL.md")
		}
	}
}
