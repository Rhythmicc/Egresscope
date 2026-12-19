package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// TrafficSample represents one second of upload/download byte rate from Mihomo.
type TrafficSample struct {
	Up        int64     `json:"up"`
	Down      int64     `json:"down"`
	Timestamp time.Time `json:"timestamp"`
}

// DelayHistoryPoint mirrors Mihomo's proxy latency history entry.
type DelayHistoryPoint struct {
	Time  string `json:"time"`
	Delay int    `json:"delay"`
}

// ProxyNode represents an item from Mihomo `/proxies`.
type ProxyNode struct {
	Name    string              `json:"name"`
	Type    string              `json:"type"`
	Now     string              `json:"now,omitempty"`
	All     []string            `json:"all,omitempty"`
	UDP     bool                `json:"udp,omitempty"`
	History []DelayHistoryPoint `json:"history,omitempty"`
	Extra   map[string]any      `json:"extra,omitempty"`
}

// ConnectionMetadata holds metadata fields returned by Mihomo `/connections`.
type ConnectionMetadata struct {
	Network           string `json:"network"`
	Type              string `json:"type"`
	SourceIP          string `json:"sourceIP"`
	DestinationIP     string `json:"destinationIP"`
	SourcePort        string `json:"sourcePort"`
	DestinationPort   string `json:"destinationPort"`
	Host              string `json:"host"`
	DNSMode           string `json:"dnsMode"`
	ProcessPath       string `json:"processPath"`
	Process           string `json:"process"`
	RemoteDestination string `json:"remoteDestination"`
}

// Connection represents one active connection in Mihomo `/connections`.
type Connection struct {
	ID          string             `json:"id"`
	Metadata    ConnectionMetadata `json:"metadata"`
	Upload      int64              `json:"upload"`
	Download    int64              `json:"download"`
	Start       string             `json:"start"`
	Chains      []string           `json:"chains"`
	Rule        string             `json:"rule"`
	RulePayload string             `json:"rulePayload"`
}

// ConnectionsSnapshot is the response shape of Mihomo `/connections`.
type ConnectionsSnapshot struct {
	DownloadTotal int64        `json:"downloadTotal"`
	UploadTotal   int64        `json:"uploadTotal"`
	Memory        int64        `json:"memory"`
	Connections   []Connection `json:"connections"`
}

// ConnectionsSummary holds cached totals and active count from `/connections`.
type ConnectionsSummary struct {
	Memory        int64
	UploadTotal   int64
	DownloadTotal int64
	Count         int
	UpdatedAt     time.Time
}

// Client talks to Mihomo's external-controller HTTP API with system proxy bypassed.
type Client struct {
	mu         sync.RWMutex
	baseURL    string
	secret     string
	httpClient *http.Client

	trafficMu sync.RWMutex
	latest    TrafficSample
	history   []TrafficSample

	summaryMu     sync.RWMutex
	cachedSummary ConnectionsSummary
}

const maxTrafficHistory = 60

// NewClient constructs a Mihomo controller API client.
func NewClient(controllerAddr, secret string) *Client {
	transport := &http.Transport{
		Proxy:               nil, // Never loop controller HTTP calls through the system proxy.
		MaxIdleConns:        10,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &Client{
		baseURL: "http://" + controllerAddr,
		secret:  secret,
		httpClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: transport,
		},
		latest:  TrafficSample{Timestamp: time.Now().UTC()},
		history: make([]TrafficSample, 0, maxTrafficHistory),
	}
}

// Configure updates controller address and secret dynamically.
func (c *Client) Configure(controllerAddr, secret string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.baseURL = "http://" + controllerAddr
	c.secret = secret
}

func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	c.mu.RLock()
	baseURL := c.baseURL
	secret := c.secret
	c.mu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody any, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := c.newRequest(ctx, method, path, bodyReader)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("mihomo controller %s %s returned HTTP %d: %s", method, path, resp.StatusCode, string(bytes.TrimSpace(msg)))
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// GetVersion fetches Mihomo controller version string.
func (c *Client) GetVersion(ctx context.Context) (string, error) {
	var res struct {
		Version string `json:"version"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/version", nil, &res); err != nil {
		return "", err
	}
	return res.Version, nil
}

// GetProxies returns all proxy nodes and groups keyed by name.
func (c *Client) GetProxies(ctx context.Context) (map[string]ProxyNode, error) {
	var res struct {
		Proxies map[string]ProxyNode `json:"proxies"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/proxies", nil, &res); err != nil {
		return nil, err
	}
	if res.Proxies == nil {
		res.Proxies = map[string]ProxyNode{}
	}
	return res.Proxies, nil
}

// SelectProxy selects a target node in a selector group.
func (c *Client) SelectProxy(ctx context.Context, group, target string) error {
	escapedGroup := url.PathEscape(group)
	return c.doJSON(ctx, http.MethodPut, "/proxies/"+escapedGroup, map[string]string{"name": target}, nil)
}

// TestProxyDelay runs a URL latency test on a single proxy node.
func (c *Client) TestProxyDelay(ctx context.Context, name, testURL string, timeoutMs int) (int, error) {
	if testURL == "" {
		testURL = "https://www.gstatic.com/generate_204"
	}
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", fmt.Sprintf("%d", timeoutMs))
	path := fmt.Sprintf("/proxies/%s/delay?%s", url.PathEscape(name), q.Encode())

	var res struct {
		Delay int `json:"delay"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &res); err != nil {
		return 0, err
	}
	return res.Delay, nil
}

// TestGroupDelay tests latency for all members of a proxy group.
func (c *Client) TestGroupDelay(ctx context.Context, group, testURL string, timeoutMs int) (map[string]int, error) {
	if testURL == "" {
		testURL = "https://www.gstatic.com/generate_204"
	}
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", fmt.Sprintf("%d", timeoutMs))
	path := fmt.Sprintf("/group/%s/delay?%s", url.PathEscape(group), q.Encode())

	var res map[string]int
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	if res == nil {
		res = map[string]int{}
	}
	return res, nil
}

// GetConnections fetches current active connections and totals.
func (c *Client) GetConnections(ctx context.Context) (ConnectionsSnapshot, error) {
	var res ConnectionsSnapshot
	if err := c.doJSON(ctx, http.MethodGet, "/connections", nil, &res); err != nil {
		return ConnectionsSnapshot{}, err
	}
	if res.Connections == nil {
		res.Connections = []Connection{}
	}
	for i := range res.Connections {
		if res.Connections[i].Chains == nil {
			res.Connections[i].Chains = []string{}
		}
	}
	c.summaryMu.Lock()
	c.cachedSummary = ConnectionsSummary{
		Memory:        res.Memory,
		UploadTotal:   res.UploadTotal,
		DownloadTotal: res.DownloadTotal,
		Count:         len(res.Connections),
		UpdatedAt:     time.Now(),
	}
	c.summaryMu.Unlock()
	return res, nil
}

// GetConnectionsSummary returns a recently sampled summary (within 900ms) or fetches `/connections`.
func (c *Client) GetConnectionsSummary(ctx context.Context) (ConnectionsSummary, error) {
	c.summaryMu.RLock()
	cached := c.cachedSummary
	c.summaryMu.RUnlock()
	if !cached.UpdatedAt.IsZero() && time.Since(cached.UpdatedAt) < 900*time.Millisecond {
		return cached, nil
	}
	if _, err := c.GetConnections(ctx); err != nil {
		return ConnectionsSummary{}, err
	}
	c.summaryMu.RLock()
	out := c.cachedSummary
	c.summaryMu.RUnlock()
	return out, nil
}

// CloseConnection terminates one active connection (or all connections when id is empty).
func (c *Client) CloseConnection(ctx context.Context, id string) error {
	path := "/connections"
	if id != "" {
		path += "/" + url.PathEscape(id)
	}
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// ReloadConfig asks Mihomo to hot-reload configPath from disk.
func (c *Client) ReloadConfig(ctx context.Context, configPath string) error {
	return c.doJSON(ctx, http.MethodPut, "/configs?force=true", map[string]string{
		"path": configPath,
	}, nil)
}

// RefreshRuleProvider asks Mihomo to re-fetch one HTTP rule-provider by provider ID.
func (c *Client) RefreshRuleProvider(ctx context.Context, providerID string) error {
	return c.doJSON(ctx, http.MethodPut, "/providers/rules/"+url.PathEscape(providerID), nil, nil)
}

// UpdateGeoDatabases triggers Mihomo's native GeoIP/GeoSite update endpoint (`POST /configs/geo`).
func (c *Client) UpdateGeoDatabases(ctx context.Context) error {
	req, err := c.newRequest(ctx, http.MethodPost, "/configs/geo", bytes.NewReader([]byte("{}")))
	if err != nil {
		return err
	}
	geoClient := &http.Client{
		Timeout:   90 * time.Second,
		Transport: c.httpClient.Transport,
	}
	resp, err := geoClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("mihomo controller POST /configs/geo returned HTTP %d: %s", resp.StatusCode, string(bytes.TrimSpace(msg)))
	}
	return nil
}

// PatchMode updates Mihomo's running mode in memory.
func (c *Client) PatchMode(ctx context.Context, mode string) error {
	return c.doJSON(ctx, http.MethodPatch, "/configs", map[string]string{
		"mode": mode,
	}, nil)
}

// LatestTraffic returns the most recent sampled byte/s rate.
func (c *Client) LatestTraffic() TrafficSample {
	c.trafficMu.RLock()
	defer c.trafficMu.RUnlock()
	return c.latest
}

// TrafficHistory returns up to 60 recent 1s traffic samples in chronological order.
func (c *Client) TrafficHistory() []TrafficSample {
	c.trafficMu.RLock()
	defer c.trafficMu.RUnlock()
	out := make([]TrafficSample, len(c.history))
	copy(out, c.history)
	return out
}

func (c *Client) recordTraffic(sample TrafficSample) {
	c.trafficMu.Lock()
	defer c.trafficMu.Unlock()
	c.latest = sample
	if len(c.history) >= maxTrafficHistory {
		copy(c.history, c.history[1:])
		c.history[len(c.history)-1] = sample
		return
	}
	c.history = append(c.history, sample)
}

// ClearTraffic resets the live rate readout when Mihomo stops.
func (c *Client) ClearTraffic() {
	c.trafficMu.Lock()
	defer c.trafficMu.Unlock()
	c.latest = TrafficSample{Timestamp: time.Now()}
}

// RunTrafficSampler streams Mihomo's `/traffic` endpoint until ctx is cancelled.
func (c *Client) RunTrafficSampler(ctx context.Context) {
	streamClient := &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
		},
	}

	for {
		if ctx.Err() != nil {
			return
		}
		err := c.consumeTrafficStream(ctx, streamClient)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			c.ClearTraffic()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1 * time.Second):
		}
	}
}

func (c *Client) consumeTrafficStream(ctx context.Context, streamClient *http.Client) error {
	req, err := c.newRequest(ctx, http.MethodGet, "/traffic", nil)
	if err != nil {
		return err
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("traffic stream HTTP %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 8192), 64*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		}
		var tick struct {
			Up   int64 `json:"up"`
			Down int64 `json:"down"`
		}
		if json.Unmarshal(line, &tick) == nil {
			c.recordTraffic(TrafficSample{
				Up:        tick.Up,
				Down:      tick.Down,
				Timestamp: time.Now().UTC(),
			})
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}
