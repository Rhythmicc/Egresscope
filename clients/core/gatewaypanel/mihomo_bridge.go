package gatewaypanel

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
	"strings"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"

	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/common/utils"
	"github.com/metacubex/mihomo/component/profile/cachefile"
	"github.com/metacubex/mihomo/hub/executor"
	mlog "github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

// LiveConnectionMetadata is the normalized metadata shape matching Mihomo /connections.
type LiveConnectionMetadata struct {
	Network         string `json:"network"`
	Type            string `json:"type"`
	SourceIP        string `json:"sourceIP"`
	DestinationIP   string `json:"destinationIP"`
	SourcePort      string `json:"sourcePort"`
	DestinationPort string `json:"destinationPort"`
	Host            string `json:"host"`
	DNSMode         string `json:"dnsMode"`
	ProcessPath     string `json:"processPath"`
	Process         string `json:"process"`
}

// LiveConnection is one active connection from Mihomo (either in-process or external HTTP).
type LiveConnection struct {
	ID          string                 `json:"id"`
	Metadata    LiveConnectionMetadata `json:"metadata"`
	Upload      int64                  `json:"upload"`
	Download    int64                  `json:"download"`
	Start       string                 `json:"start"`
	Chains      []string               `json:"chains"`
	Rule        string                 `json:"rule"`
	RulePayload string                 `json:"rulePayload"`
}

// LiveConnectionsSnapshot matches Mihomo GET /connections.
type LiveConnectionsSnapshot struct {
	DownloadTotal int64            `json:"downloadTotal"`
	UploadTotal   int64            `json:"uploadTotal"`
	Memory        int64            `json:"memory"`
	Connections   []LiveConnection `json:"connections"`
}

// CoreBridge abstracts talking to Mihomo + Smart Engine in either:
//   - Unified in-process mode (embed=true): direct Go calls into mihomoengine.Engine & smart.Engine
//     with zero HTTP polling overhead and zero sidecar container.
//   - External controller mode (embed=false): HTTP client against MIHOMO_CONTROLLER_URL & EGRESSCOPE_SMART_URL.
type CoreBridge struct {
	embed         bool
	engine        *mihomoengine.Engine
	smartEngine   *smart.Engine
	controllerURL string
	smartURL      string
	secret        string
	httpClient    *http.Client
	mu            sync.RWMutex
	started       bool
}

// NewEmbeddedCoreBridge constructs an in-process unified bridge around mihomoengine.Engine + smart.Engine.
func NewEmbeddedCoreBridge(eng *mihomoengine.Engine, smartEng *smart.Engine) *CoreBridge {
	return &CoreBridge{
		embed:       true,
		engine:      eng,
		smartEngine: smartEng,
	}
}

// NewExternalCoreBridge constructs an HTTP bridge for external/legacy two-container setups.
func NewExternalCoreBridge(controllerURL, controllerSecret, smartURL string) *CoreBridge {
	tr := &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     30 * time.Second,
	}
	return &CoreBridge{
		embed:         false,
		controllerURL: strings.TrimRight(controllerURL, "/"),
		smartURL:      strings.TrimRight(smartURL, "/"),
		secret:        controllerSecret,
		httpClient: &http.Client{
			Timeout:   10 * time.Second,
			Transport: tr,
		},
	}
}

// IsEmbedded returns true when Mihomo runs in-process inside egresscope-gateway.
func (b *CoreBridge) IsEmbedded() bool {
	return b.embed
}

// MarkEmbeddedStarted marks the embedded engine as started and updates active secret.
func (b *CoreBridge) MarkEmbeddedStarted(secret string) {
	b.mu.Lock()
	b.started = true
	if strings.TrimSpace(secret) != "" {
		b.secret = strings.TrimSpace(secret)
	}
	b.mu.Unlock()
}

// EmbeddedStarted returns whether embedded Mihomo has successfully booted.
func (b *CoreBridge) EmbeddedStarted() bool {
	b.mu.RLock()
	ok := b.started
	b.mu.RUnlock()
	return ok
}

func (b *CoreBridge) doHTTPJSON(ctx context.Context, baseURL, method, path string, reqBody any, out any, timeout time.Duration) error {
	if baseURL == "" {
		return errors.New("controller endpoint not configured")
	}
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	if b.secret != "" {
		req.Header.Set("Authorization", "Bearer "+b.secret)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return &HTTPStatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(msg))}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// HTTPStatusError surfaces non-2xx HTTP responses from external controllers.
type HTTPStatusError struct {
	StatusCode int
	Body       string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Body)
}

// GetVersion returns {"version": "..."}.
func (b *CoreBridge) GetVersion(ctx context.Context) (map[string]any, error) {
	if b.embed {
		if !b.EmbeddedStarted() || b.engine == nil {
			return nil, errors.New("embedded mihomo not started")
		}
		return map[string]any{"version": b.engine.Version()}, nil
	}
	var out map[string]any
	if err := b.doHTTPJSON(ctx, b.controllerURL, http.MethodGet, "/version", nil, &out, 8*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

// GetConfigs returns the live Mihomo /configs map (exact schema match to Mihomo REST API).
func (b *CoreBridge) GetConfigs(ctx context.Context) (map[string]any, error) {
	if b.embed {
		if !b.EmbeddedStarted() {
			return nil, errors.New("embedded mihomo not started")
		}
		general := executor.GetGeneral()
		raw, err := json.Marshal(general)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	var out map[string]any
	if err := b.doHTTPJSON(ctx, b.controllerURL, http.MethodGet, "/configs", nil, &out, 8*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

// GetProxies returns {"proxies": {name: {...}}} matching Mihomo GET /proxies.
func (b *CoreBridge) GetProxies(ctx context.Context) (map[string]map[string]any, error) {
	if b.embed {
		if !b.EmbeddedStarted() {
			return nil, errors.New("embedded mihomo not started")
		}
		proxies := tunnel.Proxies()
		out := make(map[string]map[string]any, len(proxies))
		for name, p := range proxies {
			raw, err := json.Marshal(p)
			if err != nil {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err == nil {
				out[name] = m
			}
		}
		return out, nil
	}
	var res struct {
		Proxies map[string]map[string]any `json:"proxies"`
	}
	if err := b.doHTTPJSON(ctx, b.controllerURL, http.MethodGet, "/proxies", nil, &res, 8*time.Second); err != nil {
		return nil, err
	}
	if res.Proxies == nil {
		res.Proxies = map[string]map[string]any{}
	}
	return res.Proxies, nil
}

// GetConnections reads the live connections snapshot directly from statistic.DefaultManager (in-process)
// or via GET /connections (external mode).
func (b *CoreBridge) GetConnections(ctx context.Context) (LiveConnectionsSnapshot, error) {
	if b.embed {
		if !b.EmbeddedStarted() || statistic.DefaultManager == nil {
			return LiveConnectionsSnapshot{}, errors.New("embedded mihomo not started")
		}
		snap := statistic.DefaultManager.Snapshot()
		out := LiveConnectionsSnapshot{
			DownloadTotal: snap.DownloadTotal,
			UploadTotal:   snap.UploadTotal,
			Memory:        int64(snap.Memory),
			Connections:   make([]LiveConnection, 0, len(snap.Connections)),
		}
		for _, c := range snap.Connections {
			if c == nil {
				continue
			}
			lc := LiveConnection{
				ID:          c.UUID.String(),
				Upload:      c.UploadTotal.Load(),
				Download:    c.DownloadTotal.Load(),
				Start:       c.Start.UTC().Format(time.RFC3339Nano),
				Chains:      append([]string(nil), c.Chain...),
				Rule:        c.Rule,
				RulePayload: c.RulePayload,
			}
			if lc.Chains == nil {
				lc.Chains = []string{}
			}
			if c.Metadata != nil {
				md := c.Metadata
				srcIP := ""
				if md.SrcIP.IsValid() {
					srcIP = md.SrcIP.Unmap().String()
				}
				dstIP := ""
				if md.DstIP.IsValid() {
					dstIP = md.DstIP.Unmap().String()
				}
				lc.Metadata = LiveConnectionMetadata{
					Network:         strings.ToLower(md.NetWork.String()),
					Type:            md.Type.String(),
					SourceIP:        srcIP,
					DestinationIP:   dstIP,
					SourcePort:      fmt.Sprintf("%d", md.SrcPort),
					DestinationPort: fmt.Sprintf("%d", md.DstPort),
					Host:            md.Host,
					DNSMode:         md.DNSMode.String(),
					ProcessPath:     md.ProcessPath,
					Process:         md.Process,
				}
			}
			out.Connections = append(out.Connections, lc)
		}
		return out, nil
	}

	var out LiveConnectionsSnapshot
	if err := b.doHTTPJSON(ctx, b.controllerURL, http.MethodGet, "/connections", nil, &out, 8*time.Second); err != nil {
		return LiveConnectionsSnapshot{}, err
	}
	if out.Connections == nil {
		out.Connections = []LiveConnection{}
	}
	return out, nil
}

// Select chooses target member inside a selector group and persists selection in Mihomo's cachefile.
func (b *CoreBridge) Select(ctx context.Context, group, name string) error {
	if b.embed {
		if !b.EmbeddedStarted() {
			return errors.New("embedded mihomo not started")
		}
		proxies := tunnel.Proxies()
		p, ok := proxies[group]
		if !ok {
			return fmt.Errorf("策略组不存在: %s", group)
		}
		selector, ok := p.Adapter().(outboundgroup.SelectAble)
		if !ok {
			return fmt.Errorf("策略组 %s 不支持手动切换", group)
		}
		if err := selector.Set(name); err != nil {
			return err
		}
		cachefile.Cache().SetSelected(p.Name(), name)
		return nil
	}
	return b.doHTTPJSON(ctx, b.controllerURL, http.MethodPut, "/proxies/"+url.PathEscape(group), map[string]string{"name": name}, nil, 8*time.Second)
}

// TestDelay runs a URL latency test on a single proxy or group and returns delay in ms (0 if unreachable).
func (b *CoreBridge) TestDelay(ctx context.Context, name, testURL string, timeoutMs int) (int, error) {
	if testURL == "" {
		testURL = "https://www.gstatic.com/generate_204"
	}
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	if b.embed {
		if !b.EmbeddedStarted() {
			return 0, errors.New("embedded mihomo not started")
		}
		proxies := tunnel.Proxies()
		p, ok := proxies[name]
		if !ok {
			return 0, fmt.Errorf("proxy not found: %s", name)
		}
		tctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
		defer cancel()
		delay, err := p.URLTest(tctx, testURL, utils.IntRanges[uint16]{})
		if err != nil {
			return 0, err
		}
		return int(delay), nil
	}
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", fmt.Sprintf("%d", timeoutMs))
	var res struct {
		Delay int `json:"delay"`
	}
	if err := b.doHTTPJSON(ctx, b.controllerURL, http.MethodGet, fmt.Sprintf("/proxies/%s/delay?%s", url.PathEscape(name), q.Encode()), nil, &res, time.Duration(timeoutMs+3000)*time.Millisecond); err != nil {
		return 0, err
	}
	return res.Delay, nil
}

// ReloadConfig validates and hot-reloads raw Mihomo YAML (wrapping SmartGroups when embedded).
func (b *CoreBridge) ReloadConfig(ctx context.Context, payload, cfgPath string) error {
	if b.embed {
		if b.engine == nil {
			return errors.New("embedded engine is nil")
		}
		secret, _, err := b.engine.ReloadBytes([]byte(payload), cfgPath)
		if err != nil {
			return err
		}
		b.MarkEmbeddedStarted(secret)
		return nil
	}
	if b.smartURL != "" {
		err := b.doHTTPJSON(ctx, b.smartURL, http.MethodPut, "/reload", map[string]string{"payload": payload}, nil, 30*time.Second)
		if err == nil {
			return nil
		}
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode != http.StatusNotFound {
			return err
		}
	}
	return b.doHTTPJSON(ctx, b.controllerURL, http.MethodPut, "/configs?force=true", map[string]string{"payload": payload}, nil, 30*time.Second)
}

// RefreshRuleProvider updates one remote rule-provider by name.
func (b *CoreBridge) RefreshRuleProvider(ctx context.Context, provider string) error {
	if b.embed {
		if !b.EmbeddedStarted() {
			return errors.New("embedded mihomo not started")
		}
		providers := tunnel.RuleProviders()
		p, ok := providers[provider]
		if !ok {
			return fmt.Errorf("规则集提供者不存在: %s", provider)
		}
		return p.Update()
	}
	return b.doHTTPJSON(ctx, b.controllerURL, http.MethodPut, "/providers/rules/"+url.PathEscape(provider), nil, nil, 30*time.Second)
}

// CloseAllConnections terminates every active Mihomo connection.
func (b *CoreBridge) CloseAllConnections(ctx context.Context) error {
	if b.embed {
		if statistic.DefaultManager == nil {
			return nil
		}
		statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
			_ = c.Close()
			return true
		})
		return nil
	}
	return b.doHTTPJSON(ctx, b.controllerURL, http.MethodDelete, "/connections", nil, nil, 8*time.Second)
}

// CloseConnection terminates one active connection; returns (closed=false, nil) if already gone.
func (b *CoreBridge) CloseConnection(ctx context.Context, id string) (bool, error) {
	if b.embed {
		if statistic.DefaultManager == nil {
			return false, nil
		}
		t := statistic.DefaultManager.Get(id)
		if t == nil {
			return false, nil
		}
		_ = t.Close()
		return true, nil
	}
	err := b.doHTTPJSON(ctx, b.controllerURL, http.MethodDelete, "/connections/"+url.PathEscape(id), nil, nil, 8*time.Second)
	if err != nil {
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// CloseConnections closes a batch of connection IDs with bounded concurrency, returning (closed, failed).
func (b *CoreBridge) CloseConnections(ctx context.Context, ids []string) (int, int) {
	if len(ids) == 0 {
		return 0, 0
	}
	if b.embed {
		closed := 0
		for _, id := range ids {
			if ok, _ := b.CloseConnection(ctx, id); ok {
				closed++
			}
		}
		return closed, 0
	}
	sem := make(chan struct{}, 16)
	var mu sync.Mutex
	var wg sync.WaitGroup
	closed, failed := 0, 0
	for _, id := range ids {
		wg.Add(1)
		go func(connID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ok, err := b.CloseConnection(ctx, connID)
			mu.Lock()
			if err != nil {
				failed++
			} else if ok {
				closed++
			}
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	return closed, failed
}

// SmartStatus returns the Smart Routing snapshot.
func (b *CoreBridge) SmartStatus(ctx context.Context) (map[string]any, error) {
	if b.embed {
		if b.engine != nil {
			b.engine.SyncSmartHealth()
		}
		if b.smartEngine == nil {
			return nil, errors.New("smart engine not initialized")
		}
		raw, err := json.Marshal(b.smartEngine.Snapshot())
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	var out map[string]any
	if err := b.doHTTPJSON(ctx, b.smartURL, http.MethodGet, "/smart", nil, &out, 8*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

// SmartReset resets Smart Bandit statistics for one group (or all groups when group == "").
func (b *CoreBridge) SmartReset(ctx context.Context, group string) (map[string]any, error) {
	if b.embed {
		if b.smartEngine == nil {
			return nil, errors.New("smart engine not initialized")
		}
		if err := b.smartEngine.Reset(group); err != nil {
			return nil, err
		}
		if b.engine != nil {
			b.engine.SyncSmartHealth()
		}
		return map[string]any{
			"ok":       true,
			"snapshot": b.smartEngine.Snapshot(),
		}, nil
	}
	var out map[string]any
	if err := b.doHTTPJSON(ctx, b.smartURL, http.MethodPost, "/smart/reset", map[string]string{"group": group}, &out, 8*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

// SmartTelemetry returns telemetry bytes + contentType for format "jsonl" or "json".
func (b *CoreBridge) SmartTelemetry(ctx context.Context, format string) ([]byte, string, error) {
	fmtLower := strings.ToLower(strings.TrimSpace(format))
	if fmtLower == "" {
		fmtLower = "jsonl"
	}
	if b.embed {
		if b.smartEngine == nil {
			return nil, "", errors.New("smart engine not initialized")
		}
		if fmtLower == "jsonl" || fmtLower == "ndjson" {
			return b.smartEngine.ExportTelemetryJSONL(), "application/x-ndjson; charset=utf-8", nil
		}
		raw, err := json.Marshal(map[string]any{"records": b.smartEngine.ExportTelemetry()})
		return raw, "application/json; charset=utf-8", err
	}
	if b.smartURL == "" {
		return nil, "", errors.New("smart sidecar not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.smartURL+"/smart/telemetry?format="+url.QueryEscape(fmtLower), nil)
	if err != nil {
		return nil, "", err
	}
	if b.secret != "" {
		req.Header.Set("Authorization", "Bearer "+b.secret)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &HTTPStatusError{StatusCode: resp.StatusCode, Body: string(body)}
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/x-ndjson; charset=utf-8"
	}
	return body, ct, nil
}

// TraceRoute runs a dry-run DNS & rule trace without mutating Smart Bandit counters.
func (b *CoreBridge) TraceRoute(ctx context.Context, req mihomoengine.TraceRequest) (mihomoengine.TraceResult, error) {
	if b.embed {
		if b.engine == nil || !b.EmbeddedStarted() {
			return mihomoengine.TraceResult{}, errors.New("embedded mihomo not started")
		}
		return b.engine.TraceRoute(ctx, req, "", nil)
	}
	var res mihomoengine.TraceResult
	err := b.doHTTPJSON(ctx, b.smartURL, http.MethodPost, "/trace", req, &res, 10*time.Second)
	if err != nil {
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusBadRequest {
			var parsed struct {
				Error string `json:"error"`
			}
			if json.Unmarshal([]byte(statusErr.Body), &parsed) == nil && parsed.Error != "" {
				return mihomoengine.TraceResult{}, &TraceBadRequestError{Message: parsed.Error}
			}
			return mihomoengine.TraceResult{}, &TraceBadRequestError{Message: "分流诊断参数无效"}
		}
		return mihomoengine.TraceResult{}, err
	}
	return res, nil
}

// TraceBadRequestError distinguishes invalid user target syntax (HTTP 422) from core failure (HTTP 502).
type TraceBadRequestError struct {
	Message string
}

func (e *TraceBadRequestError) Error() string { return e.Message }

// SubscribeEmbeddedLogs subscribes directly to Mihomo's in-process log bus (zero WebSocket overhead).
func (b *CoreBridge) SubscribeEmbeddedLogs(ctx context.Context, onEvent func(level, message string)) {
	if !b.embed {
		return
	}
	sub := mlog.Subscribe()
	defer mlog.UnSubscribe(sub)
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-sub:
			if !ok {
				return
			}
			level := "info"
			switch evt.LogLevel {
			case mlog.ERROR:
				level = "error"
			case mlog.WARNING:
				level = "warning"
			case mlog.DEBUG:
				level = "debug"
			}
			onEvent(level, evt.Payload)
		}
	}
}

// BootEmbedded starts the embedded Mihomo engine using managedConfigPath if present, else configPath.
func (b *CoreBridge) BootEmbedded(settings Settings) (int, error) {
	if !b.embed || b.engine == nil {
		return 0, nil
	}
	cfgPath := settings.ConfigPath
	if st, err := os.Stat(settings.ManagedConfigPath); err == nil && st.Size() > 0 {
		cfgPath = settings.ManagedConfigPath
	}
	if _, err := os.Stat(cfgPath); err != nil {
		return 0, fmt.Errorf("mihomo config not found at %s (or %s): %w", settings.ManagedConfigPath, settings.ConfigPath, err)
	}
	secret, wrapped, err := b.engine.StartWithInfo(settings.MihomoHomeDir, cfgPath, settings.DataDir)
	if err != nil {
		return 0, err
	}
	b.MarkEmbeddedStarted(secret)
	return wrapped, nil
}
