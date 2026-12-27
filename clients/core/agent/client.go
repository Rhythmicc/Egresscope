package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

// TargetKind identifies which Egresscope control plane the client talks to.
type TargetKind string

const (
	TargetMacOS  TargetKind = "macos"
	TargetDocker TargetKind = "docker"
)

// Options configures target discovery and safety headers for the unified Agent client.
type Options struct {
	GatewayURL          string
	Token               string
	DataDir             string
	VerifyURL           string
	DisableRollback     bool
	RequireConnectivity bool
	Timeout             time.Duration
}

// OptionsFromEnv populates default Options from environment variables.
func OptionsFromEnv() Options {
	return Options{
		GatewayURL: strings.TrimSpace(os.Getenv("EGRESSCOPE_GATEWAY_URL")),
		Token:      strings.TrimSpace(os.Getenv("EGRESSCOPE_AGENT_TOKEN")),
		DataDir:    strings.TrimSpace(os.Getenv("EGRESSCOPE_DATA_DIR")),
		VerifyURL:  strings.TrimSpace(os.Getenv("EGRESSCOPE_VERIFY_URL")),
		Timeout:    25 * time.Second,
	}
}

// APIError represents a structured HTTP error from either egresscoped or Docker Gateway.
type APIError struct {
	StatusCode int            `json:"statusCode"`
	Code       string         `json:"code,omitempty"`
	Message    string         `json:"error"`
	RolledBack bool           `json:"rolledBack,omitempty"`
	ProbeError string         `json:"probeError,omitempty"`
	Raw        map[string]any `json:"-"`
}

func (e *APIError) Error() string {
	var parts []string
	if e.Code != "" {
		parts = append(parts, fmt.Sprintf("[%s]", e.Code))
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", e.StatusCode)
	}
	parts = append(parts, msg)
	if e.RolledBack {
		parts = append(parts, "(已触发防断网自动回滚)")
	}
	if e.ProbeError != "" {
		parts = append(parts, "探测详情: "+e.ProbeError)
	}
	return strings.Join(parts, " ")
}

// Client talks to either a local macOS egresscoped daemon or a remote Docker Gateway.
type Client struct {
	kind       TargetKind
	baseURL    string
	token      string
	forceActor bool
	dataDir    string
	opts       Options
	httpClient *http.Client
}

// NewClient resolves the target endpoint & credentials from opts (and local runtime.json when targeting macOS).
func NewClient(opts Options) (*Client, error) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 25 * time.Second
	}

	if gw := strings.TrimSpace(opts.GatewayURL); gw != "" {
		parsed, err := url.Parse(gw)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("无效的 Docker 网关地址 %q（需为 http:// 或 https://）", gw)
		}
		tok := strings.TrimSpace(opts.Token)
		if tok == "" {
			return nil, errors.New("连接 Docker 网关需要提供 Agent 令牌（--token 或环境变量 EGRESSCOPE_AGENT_TOKEN）")
		}
		return &Client{
			kind:    TargetDocker,
			baseURL: strings.TrimRight(gw, "/"),
			token:   tok,
			opts:    opts,
			httpClient: &http.Client{
				Timeout: timeout,
			},
		}, nil
	}

	rt, resolvedDir, err := discoverLocalRuntime(opts.DataDir)
	if err != nil {
		return nil, err
	}
	tok := strings.TrimSpace(opts.Token)
	forceActor := false
	if tok == "" {
		if strings.TrimSpace(rt.AgentToken) != "" {
			tok = strings.TrimSpace(rt.AgentToken)
		} else {
			tok = strings.TrimSpace(rt.IPCToken)
			forceActor = true
		}
	}
	if tok == "" {
		return nil, fmt.Errorf("本地 runtime.json (%s) 未包含可用认证令牌", resolvedDir)
	}

	return &Client{
		kind:       TargetMacOS,
		baseURL:    "http://" + strings.TrimSpace(rt.IPCAddr),
		token:      tok,
		forceActor: forceActor,
		dataDir:    resolvedDir,
		opts:       opts,
		httpClient: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				Proxy: nil, // never route 127.0.0.1 IPC through HTTP_PROXY
			},
		},
	}, nil
}

// Kind returns TargetMacOS or TargetDocker.
func (c *Client) Kind() TargetKind { return c.kind }

// BaseURL returns the resolved control-plane base URL.
func (c *Client) BaseURL() string { return c.baseURL }

// DataDir returns the discovered macOS data directory (empty for Docker target).
func (c *Client) DataDir() string { return c.dataDir }

func discoverLocalRuntime(explicitDir string) (config.RuntimeInfo, string, error) {
	var candidates []string
	if trimmed := strings.TrimSpace(explicitDir); trimmed != "" {
		candidates = append(candidates, trimmed)
	} else {
		// Check privileged Service Mode directory first, then per-user User Mode directory.
		candidates = append(candidates, "/Library/Application Support/Egresscope")
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates, filepath.Join(home, "Library", "Application Support", "Egresscope"))
		}
	}

	probeClient := &http.Client{
		Timeout: 1200 * time.Millisecond,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}

	var lastErr error
	for _, dir := range candidates {
		rt, err := config.ReadRuntime(dir)
		if err != nil {
			lastErr = err
			continue
		}
		if strings.TrimSpace(rt.IPCAddr) == "" {
			continue
		}
		resp, err := probeClient.Get("http://" + rt.IPCAddr + "/health")
		if err != nil {
			lastErr = err
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return rt, dir, nil
		}
	}

	if lastErr != nil {
		return config.RuntimeInfo{}, "", fmt.Errorf("未检测到正在运行的本机 Egresscope 守护进程（请先启动 Egresscope.app，或通过 --gateway 指定远程 Docker 网关）：%w", lastErr)
	}
	return config.RuntimeInfo{}, "", errors.New("未检测到正在运行的本机 Egresscope 守护进程（请先启动 Egresscope.app，或通过 --gateway 指定远程 Docker 网关）")
}

// RequestOptions customizes per-call headers (e.g. VerifyURL override).
type RequestOptions struct {
	VerifyURL           string
	DisableRollback     bool
	RequireConnectivity bool
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody any, dst any, reqOpts *RequestOptions) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("encode request JSON: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	fullURL := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.forceActor {
		req.Header.Set("X-Egresscope-Actor", "agent")
	}

	verifyURL := c.opts.VerifyURL
	disableRollback := c.opts.DisableRollback
	requireConn := c.opts.RequireConnectivity
	if reqOpts != nil {
		if strings.TrimSpace(reqOpts.VerifyURL) != "" {
			verifyURL = strings.TrimSpace(reqOpts.VerifyURL)
		}
		if reqOpts.DisableRollback {
			disableRollback = true
		}
		if reqOpts.RequireConnectivity {
			requireConn = true
		}
	}
	if verifyURL != "" {
		req.Header.Set("X-Egresscope-Verify-URL", verifyURL)
	}
	if disableRollback {
		req.Header.Set("X-Egresscope-Rollback", "0")
	}
	if requireConn {
		req.Header.Set("X-Egresscope-Require-Connectivity", "1")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode >= 400 {
		apiErr := &APIError{StatusCode: resp.StatusCode}
		var errMap map[string]any
		if json.Unmarshal(rawResp, &errMap) == nil && errMap != nil {
			apiErr.Raw = errMap
			if code, ok := errMap["code"].(string); ok {
				apiErr.Code = code
			}
			if msg, ok := errMap["error"].(string); ok && msg != "" {
				apiErr.Message = msg
			} else if detail, ok := errMap["detail"].(string); ok && detail != "" {
				apiErr.Message = detail
			}
			if rb, ok := errMap["rolledBack"].(bool); ok {
				apiErr.RolledBack = rb
			}
			if pe, ok := errMap["probeError"].(string); ok {
				apiErr.ProbeError = pe
			}
		}
		if apiErr.Message == "" {
			apiErr.Message = strings.TrimSpace(string(rawResp))
		}
		return apiErr
	}

	if dst != nil && len(bytes.TrimSpace(rawResp)) > 0 {
		if err := json.Unmarshal(rawResp, dst); err != nil {
			return fmt.Errorf("decode response JSON from %s: %w", path, err)
		}
	}
	return nil
}
