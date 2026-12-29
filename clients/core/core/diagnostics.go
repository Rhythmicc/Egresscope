package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	egressCacheTTL   = 60 * time.Second
	servicesCacheTTL = 45 * time.Second
	probeTimeout     = 6500 * time.Millisecond
)

// EgressInfo describes the detected public exit IP and geolocation/ASN metadata.
type EgressInfo struct {
	IP          string     `json:"ip"`
	Country     string     `json:"country"`
	CountryCode string     `json:"countryCode"`
	Region      string     `json:"region,omitempty"`
	City        string     `json:"city,omitempty"`
	Org         string     `json:"org,omitempty"`
	ASN         string     `json:"asn,omitempty"`
	ISPType     string     `json:"ispType,omitempty"`
	ViaProxy    bool       `json:"viaProxy"`
	CheckedAt   *time.Time `json:"checkedAt,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// ServiceProbe holds the reachability result for one quick-check service target.
type ServiceProbe struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	DelayMs int    `json:"delayMs"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
}

// ServiceProbesSnapshot groups all 4 service connectivity probe results.
type ServiceProbesSnapshot struct {
	Services  []ServiceProbe `json:"services"`
	CheckedAt *time.Time     `json:"checkedAt,omitempty"`
}

type serviceTarget struct {
	id          string
	name        string
	url         string
	fallbackURL string
}

var defaultServiceTargets = []serviceTarget{
	{id: "google", name: "Google", url: "https://www.google.com/generate_204"},
	{id: "github", name: "GitHub", url: "https://github.com/favicon.ico"},
	{id: "youtube", name: "YouTube", url: "https://www.youtube.com/generate_204"},
	{id: "openai", name: "OpenAI", url: "https://chatgpt.com/favicon.ico", fallbackURL: "https://api.openai.com/v1/models"},
}

var cgnatNet = func() *net.IPNet {
	_, n, _ := net.ParseCIDR("100.64.0.0/10")
	return n
}()

var linkLocalNet = func() *net.IPNet {
	_, n, _ := net.ParseCIDR("169.254.0.0/16")
	return n
}()

// DetectLANIP returns the primary active non-loopback LAN IPv4 address on this host.
func DetectLANIP() string {
	if runtime.GOOS == "android" {
		// Android 11+ SELinux blocks netlink RTM_GETLINK for untrusted apps.
		return ""
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	bestScore := -1
	bestIP := ""

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		if strings.HasPrefix(name, "utun") ||
			strings.HasPrefix(name, "awdl") ||
			strings.HasPrefix(name, "llw") ||
			strings.HasPrefix(name, "lo") ||
			strings.HasPrefix(name, "bridge") ||
			strings.HasPrefix(name, "ap") ||
			strings.HasPrefix(name, "gif") ||
			strings.HasPrefix(name, "stf") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		score := 1
		if name == "en0" {
			score = 10
		} else if name == "en1" {
			score = 8
		} else if strings.HasPrefix(name, "en") {
			score = 5
		}

		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || linkLocalNet.Contains(ip4) || cgnatNet.Contains(ip4) {
				continue
			}
			if ip4.IsPrivate() {
				if score > bestScore {
					bestScore = score
					bestIP = ip4.String()
				}
			} else if fallback == "" {
				fallback = ip4.String()
			}
		}
	}
	if bestIP != "" {
		return bestIP
	}
	return fallback
}

// InvalidateDiagnosticsCache clears cached egress IP and service probe results.
func (m *Manager) InvalidateDiagnosticsCache() {
	m.diagMu.Lock()
	m.egressCache = EgressInfo{}
	m.servicesCache = ServiceProbesSnapshot{}
	m.diagMu.Unlock()
}

func (m *Manager) buildProbeClient() (*http.Client, bool) {
	st := m.store.GetState()
	running := m.Status().Running
	viaProxy := false
	transport := &http.Transport{
		Proxy:               nil,
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: 4 * time.Second,
		DialContext: (&net.Dialer{
			Timeout: 3500 * time.Millisecond,
		}).DialContext,
	}
	if running && st.Settings.ProxyEnabled && st.Settings.MixedPort > 0 {
		proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", st.Settings.MixedPort))
		if err == nil {
			transport.Proxy = http.ProxyURL(proxyURL)
			viaProxy = true
		}
	}
	return &http.Client{
		Timeout:   probeTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, viaProxy
}

// CachedEgress returns the cached exit IP info immediately and triggers a background refresh when stale.
func (m *Manager) CachedEgress() EgressInfo {
	m.diagMu.Lock()
	cached := m.egressCache
	probing := m.egressProbing
	stale := cached.CheckedAt == nil || (cached.IP == "" && cached.Error == "") || time.Since(*cached.CheckedAt) >= egressCacheTTL
	shouldRefresh := stale && !probing && m.Status().ProxyRunning
	if shouldRefresh {
		m.egressProbing = true
	}
	m.diagMu.Unlock()

	if shouldRefresh {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			m.runEgressProbe(ctx)
		}()
	}
	return cached
}

// ProbeEgress returns exit IP info, forcing a fresh probe when force is true or cache is expired.
func (m *Manager) ProbeEgress(ctx context.Context, force bool) EgressInfo {
	m.diagMu.Lock()
	cached := m.egressCache
	fresh := !force && cached.CheckedAt != nil && cached.IP != "" && time.Since(*cached.CheckedAt) < egressCacheTTL
	if fresh {
		m.diagMu.Unlock()
		return cached
	}
	m.egressProbing = true
	m.diagMu.Unlock()

	return m.runEgressProbe(ctx)
}

func (m *Manager) runEgressProbe(ctx context.Context) EgressInfo {
	defer func() {
		m.diagMu.Lock()
		m.egressProbing = false
		m.diagMu.Unlock()
	}()

	client, viaProxy := m.buildProbeClient()
	var lastErr string

	if info, err := fetchIPSb(ctx, client); err == nil && info.IP != "" {
		now := time.Now().UTC()
		info.ViaProxy = viaProxy
		info.ISPType = classifyISPType(info.Org)
		info.CheckedAt = &now
		m.diagMu.Lock()
		m.egressCache = info
		m.diagMu.Unlock()
		return info
	} else if err != nil {
		lastErr = err.Error()
	}

	if info, err := fetchIPWhoIs(ctx, client); err == nil && info.IP != "" {
		now := time.Now().UTC()
		info.ViaProxy = viaProxy
		info.ISPType = classifyISPType(info.Org)
		info.CheckedAt = &now
		m.diagMu.Lock()
		m.egressCache = info
		m.diagMu.Unlock()
		return info
	} else if err != nil {
		lastErr = err.Error()
	}

	if info, err := fetchIPInfo(ctx, client); err == nil && info.IP != "" {
		now := time.Now().UTC()
		info.ViaProxy = viaProxy
		info.ISPType = classifyISPType(info.Org)
		info.CheckedAt = &now
		m.diagMu.Lock()
		m.egressCache = info
		m.diagMu.Unlock()
		return info
	} else if err != nil {
		lastErr = err.Error()
	}

	now := time.Now().UTC()
	out := EgressInfo{
		ViaProxy:  viaProxy,
		CheckedAt: &now,
		Error:     lastErr,
	}
	m.diagMu.Lock()
	m.egressCache = out
	m.diagMu.Unlock()
	return out
}

func doJSONGet(ctx context.Context, client *http.Client, rawURL string, dst any) error {
	reqCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "EgresscopeMac/1.0")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func fetchIPSb(ctx context.Context, client *http.Client) (EgressInfo, error) {
	var payload struct {
		IP              string `json:"ip"`
		Country         string `json:"country"`
		CountryCode     string `json:"country_code"`
		Region          string `json:"region"`
		City            string `json:"city"`
		Organization    string `json:"organization"`
		ASNOrganization string `json:"asn_organization"`
		ASN             int    `json:"asn"`
	}
	if err := doJSONGet(ctx, client, "https://api.ip.sb/geoip", &payload); err != nil {
		return EgressInfo{}, err
	}
	org := strings.TrimSpace(payload.ASNOrganization)
	if org == "" {
		org = strings.TrimSpace(payload.Organization)
	}
	asn := ""
	if payload.ASN > 0 {
		asn = fmt.Sprintf("AS%d", payload.ASN)
	}
	return EgressInfo{
		IP:          strings.TrimSpace(payload.IP),
		Country:     strings.TrimSpace(payload.Country),
		CountryCode: strings.ToUpper(strings.TrimSpace(payload.CountryCode)),
		Region:      strings.TrimSpace(payload.Region),
		City:        strings.TrimSpace(payload.City),
		Org:         org,
		ASN:         asn,
	}, nil
}

func fetchIPWhoIs(ctx context.Context, client *http.Client) (EgressInfo, error) {
	var payload struct {
		Success     bool   `json:"success"`
		IP          string `json:"ip"`
		Country     string `json:"country"`
		CountryCode string `json:"country_code"`
		Region      string `json:"region"`
		City        string `json:"city"`
		Connection  struct {
			ASN int    `json:"asn"`
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"connection"`
	}
	if err := doJSONGet(ctx, client, "https://ipwho.is/", &payload); err != nil {
		return EgressInfo{}, err
	}
	if !payload.Success || strings.TrimSpace(payload.IP) == "" {
		return EgressInfo{}, fmt.Errorf("ipwho.is unsuccessful")
	}
	org := strings.TrimSpace(payload.Connection.Org)
	if org == "" {
		org = strings.TrimSpace(payload.Connection.ISP)
	}
	asn := ""
	if payload.Connection.ASN > 0 {
		asn = fmt.Sprintf("AS%d", payload.Connection.ASN)
	}
	return EgressInfo{
		IP:          strings.TrimSpace(payload.IP),
		Country:     strings.TrimSpace(payload.Country),
		CountryCode: strings.ToUpper(strings.TrimSpace(payload.CountryCode)),
		Region:      strings.TrimSpace(payload.Region),
		City:        strings.TrimSpace(payload.City),
		Org:         org,
		ASN:         asn,
	}, nil
}

func fetchIPInfo(ctx context.Context, client *http.Client) (EgressInfo, error) {
	var payload struct {
		IP      string `json:"ip"`
		Country string `json:"country"`
		Region  string `json:"region"`
		City    string `json:"city"`
		Org     string `json:"org"`
	}
	if err := doJSONGet(ctx, client, "https://ipinfo.io/json", &payload); err != nil {
		return EgressInfo{}, err
	}
	org := strings.TrimSpace(payload.Org)
	asn := ""
	if strings.HasPrefix(strings.ToUpper(org), "AS") {
		if parts := strings.SplitN(org, " ", 2); len(parts) == 2 {
			asn = parts[0]
			org = strings.TrimSpace(parts[1])
		}
	}
	return EgressInfo{
		IP:          strings.TrimSpace(payload.IP),
		Country:     strings.ToUpper(strings.TrimSpace(payload.Country)),
		CountryCode: strings.ToUpper(strings.TrimSpace(payload.Country)),
		Region:      strings.TrimSpace(payload.Region),
		City:        strings.TrimSpace(payload.City),
		Org:         org,
		ASN:         asn,
	}, nil
}

var datacenterKeywords = []string{
	"amazon", "aws", "google", "microsoft", "azure", "digitalocean", "vultr",
	"linode", "akamai", "cloudflare", "hetzner", "ovh", "oracle", "alibaba",
	"aliyun", "tencent", "choopa", "racknerd", "bandwagon", "it7", "cluster",
	"hosting", "datacenter", "data center", "server", "cloud", "vps", "dmit",
	"misaka", "zenlayer", "gcore", "m247", "leaseweb", "contabo", "scaleway",
}

func classifyISPType(org string) string {
	lower := strings.ToLower(strings.TrimSpace(org))
	if lower == "" {
		return ""
	}
	for _, kw := range datacenterKeywords {
		if strings.Contains(lower, kw) {
			return "机房"
		}
	}
	return "普通"
}

// CachedServices returns the cached 4-service probe snapshot and triggers an async probe when stale.
func (m *Manager) CachedServices() ServiceProbesSnapshot {
	m.diagMu.Lock()
	cached := cloneServicesSnapshot(m.servicesCache)
	probing := m.servicesProbing
	stale := cached.CheckedAt == nil || len(cached.Services) == 0 || time.Since(*cached.CheckedAt) >= servicesCacheTTL
	shouldRefresh := stale && !probing && m.Status().ProxyRunning
	if shouldRefresh {
		m.servicesProbing = true
	}
	m.diagMu.Unlock()

	if shouldRefresh {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			m.runServicesProbe(ctx)
		}()
	}
	return cached
}

// ProbeServices concurrently checks the 4 dashboard service targets through Mihomo's mixed-port.
func (m *Manager) ProbeServices(ctx context.Context, force bool) ServiceProbesSnapshot {
	m.diagMu.Lock()
	cached := cloneServicesSnapshot(m.servicesCache)
	fresh := !force && cached.CheckedAt != nil && len(cached.Services) > 0 && time.Since(*cached.CheckedAt) < servicesCacheTTL
	if fresh {
		m.diagMu.Unlock()
		return cached
	}
	m.servicesProbing = true
	m.diagMu.Unlock()

	return m.runServicesProbe(ctx)
}

func (m *Manager) runServicesProbe(ctx context.Context) ServiceProbesSnapshot {
	defer func() {
		m.diagMu.Lock()
		m.servicesProbing = false
		m.diagMu.Unlock()
	}()

	results := make([]ServiceProbe, len(defaultServiceTargets))
	var wg sync.WaitGroup
	for i, target := range defaultServiceTargets {
		wg.Add(1)
		go func(idx int, t serviceTarget) {
			defer wg.Done()
			results[idx] = m.probeOneService(ctx, t)
		}(i, target)
	}
	wg.Wait()

	now := time.Now().UTC()
	snap := ServiceProbesSnapshot{
		Services:  results,
		CheckedAt: &now,
	}
	m.diagMu.Lock()
	m.servicesCache = cloneServicesSnapshot(snap)
	m.diagMu.Unlock()
	return snap
}

func (m *Manager) probeOneService(ctx context.Context, t serviceTarget) ServiceProbe {
	urls := []string{t.url}
	if t.fallbackURL != "" {
		urls = append(urls, t.fallbackURL)
	}
	var lastErr string
	for _, rawURL := range urls {
		for attempt := 0; attempt < 2; attempt++ {
			if attempt > 0 {
				if ctx.Err() != nil {
					break
				}
				select {
				case <-ctx.Done():
					break
				case <-time.After(120 * time.Millisecond):
				}
			}
			client, _ := m.buildProbeClient()
			reqCtx, cancel := context.WithTimeout(ctx, probeTimeout)
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
			if err != nil {
				cancel()
				lastErr = err.Error()
				break
			}
			req.Header.Set("User-Agent", "EgresscopeMac/1.0")
			start := time.Now()
			resp, err := client.Do(req)
			elapsed := int(time.Since(start).Milliseconds())
			if err == nil && resp != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
			}
			cancel()
			if err != nil {
				lastErr = err.Error()
				continue
			}
			if resp.StatusCode >= 200 && resp.StatusCode < 500 {
				if elapsed <= 0 {
					elapsed = 1
				}
				return ServiceProbe{
					ID:      t.id,
					Name:    t.name,
					URL:     t.url,
					DelayMs: elapsed,
					OK:      true,
				}
			}
			lastErr = fmt.Sprintf("HTTP %d", resp.StatusCode)
			break
		}
	}
	return ServiceProbe{
		ID:    t.id,
		Name:  t.name,
		URL:   t.url,
		OK:    false,
		Error: lastErr,
	}
}

func cloneServicesSnapshot(s ServiceProbesSnapshot) ServiceProbesSnapshot {
	out := s
	if len(s.Services) > 0 {
		out.Services = make([]ServiceProbe, len(s.Services))
		copy(out.Services, s.Services)
	} else {
		out.Services = []ServiceProbe{}
	}
	return out
}
