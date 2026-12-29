package mihomoengine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/smart"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/common/buf"
	N "github.com/metacubex/mihomo/common/net"
	"github.com/metacubex/mihomo/common/utils"
	mconfig "github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
)

const (
	fastFailoverDialTimeout = 2500 * time.Millisecond
	postWriteStallTimeout   = 1800 * time.Millisecond
	stallProbeCooldown      = 5 * time.Second
	stallProbeTimeout       = 3500 * time.Millisecond
	smartGroupSuffix        = "智能"
	preferredHTTPSTestURL   = "https://www.gstatic.com/generate_204"
)

// SmartGroup wraps an official Mihomo ProxyGroup in-place with Egresscope's online
// Contextual Bandit router, real-traffic TTFB/failure telemetry, and Fast Failover.
type SmartGroup struct {
	outboundgroup.ProxyGroup
	engine  *smart.Engine
	testURL string

	mu     sync.RWMutex
	pinned string

	stallProbeMu   sync.Mutex
	lastStallProbe map[string]time.Time
}

var (
	_ outboundgroup.ProxyGroup = (*SmartGroup)(nil)
	_ outboundgroup.SelectAble = (*SmartGroup)(nil)
)

// NewSmartGroup wraps base with smart routing powered by engine.
func NewSmartGroup(base outboundgroup.ProxyGroup, engine *smart.Engine, testURL string) *SmartGroup {
	if strings.TrimSpace(testURL) == "" {
		testURL = C.DefaultTestURL
	}
	sg := &SmartGroup{
		ProxyGroup:     base,
		engine:         engine,
		testURL:        testURL,
		lastStallProbe: make(map[string]time.Time),
	}
	sg.syncMembers()
	return sg
}

// WrapSmartGroups scans cfg.Proxies and replaces every "*智能" group's ProxyAdapter in-place
// with a SmartGroup backed by engine, requiring zero fork or patch to official Mihomo.
func WrapSmartGroups(cfg *mconfig.Config, engine *smart.Engine) int {
	return len(wrapSmartGroupsCollect(cfg, engine))
}

func wrapSmartGroupsCollect(cfg *mconfig.Config, engine *smart.Engine) []*SmartGroup {
	if cfg == nil || engine == nil {
		return nil
	}
	var collected []*SmartGroup
	for name, proxy := range cfg.Proxies {
		if !strings.HasSuffix(name, smartGroupSuffix) {
			continue
		}
		ap, ok := proxy.(*adapter.Proxy)
		if !ok || ap == nil {
			continue
		}
		if existing, already := ap.Adapter().(*SmartGroup); already {
			existing.syncMembers()
			collected = append(collected, existing)
			continue
		}
		pg, ok := ap.Adapter().(outboundgroup.ProxyGroup)
		if !ok || pg == nil {
			continue
		}
		sg := NewSmartGroup(pg, engine, extractGroupTestURL(pg))
		ap.ProxyAdapter = sg
		collected = append(collected, sg)
	}
	return collected
}

func extractGroupTestURL(pg outboundgroup.ProxyGroup) string {
	if pg == nil {
		return C.DefaultTestURL
	}
	raw, err := pg.MarshalJSON()
	if err == nil && len(raw) > 0 {
		var meta struct {
			TestURL string `json:"testUrl"`
		}
		if json.Unmarshal(raw, &meta) == nil {
			if u := strings.TrimSpace(meta.TestURL); u != "" {
				return u
			}
		}
	}
	return C.DefaultTestURL
}

func lastDelayIfAlive(alive bool, hist []C.DelayHistory) uint16 {
	if !alive || len(hist) == 0 {
		return 0
	}
	d := hist[len(hist)-1].Delay
	if d == 0 || d >= 0xffff {
		return 0
	}
	return d
}

// probeProxyHealth resolves a proxy's live alive status and delay, prioritizing the group's
// configured testURL and falling back to HTTPS/default/most-recent delay test records.
func probeProxyHealth(p C.Proxy, preferredURL string) (alive bool, delay uint16) {
	if p == nil {
		return false, 0
	}
	extra := p.ExtraDelayHistories()
	if preferredURL != "" {
		if st, ok := extra[preferredURL]; ok && (len(st.History) > 0 || !st.Alive) {
			return st.Alive, lastDelayIfAlive(st.Alive, st.History)
		}
	}
	for _, fallbackURL := range []string{preferredHTTPSTestURL, C.DefaultTestURL} {
		if fallbackURL == preferredURL {
			continue
		}
		if st, ok := extra[fallbackURL]; ok && (len(st.History) > 0 || !st.Alive) {
			return st.Alive, lastDelayIfAlive(st.Alive, st.History)
		}
	}
	var newestTime time.Time
	var newestState C.ProxyState
	foundNewest := false
	for _, st := range extra {
		if len(st.History) == 0 {
			continue
		}
		t := st.History[len(st.History)-1].Time
		if !foundNewest || t.After(newestTime) {
			newestTime = t
			newestState = st
			foundNewest = true
		}
	}
	if foundNewest {
		return newestState.Alive, lastDelayIfAlive(newestState.Alive, newestState.History)
	}
	if hist := p.DelayHistory(); len(hist) > 0 {
		a := p.AliveForTestUrl(preferredURL)
		return a, lastDelayIfAlive(a, hist)
	}
	return p.AliveForTestUrl(preferredURL), 0
}

// SyncLiveHealth pushes fresh Mihomo proxy alive/delay states into the Smart Engine.
func (g *SmartGroup) SyncLiveHealth() {
	if g.engine == nil {
		return
	}
	g.engine.SyncCandidates(g.Name(), g.buildCandidates(g.ProxyGroup.Proxies()))
}

// URLTest overrides ProxyGroup.URLTest so Mihomo health-check results sync into the Smart Engine immediately.
func (g *SmartGroup) URLTest(ctx context.Context, url string, expectedStatus utils.IntRanges[uint16]) (map[string]uint16, error) {
	if strings.TrimSpace(url) == "" {
		url = g.testURL
	}
	mp, err := g.ProxyGroup.URLTest(ctx, url, expectedStatus)
	g.SyncLiveHealth()
	return mp, err
}

func (g *SmartGroup) scheduleStallProbe(proxyName string) {
	if proxyName == "" {
		return
	}
	now := time.Now()
	g.stallProbeMu.Lock()
	if g.lastStallProbe == nil {
		g.lastStallProbe = make(map[string]time.Time)
	}
	if last, ok := g.lastStallProbe[proxyName]; ok && now.Sub(last) < stallProbeCooldown {
		g.stallProbeMu.Unlock()
		return
	}
	g.lastStallProbe[proxyName] = now
	g.stallProbeMu.Unlock()

	var target C.Proxy
	for _, p := range g.ProxyGroup.Proxies() {
		if p != nil && p.Name() == proxyName {
			target = p
			break
		}
	}
	if target == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), stallProbeTimeout)
		defer cancel()
		_, _ = target.URLTest(ctx, g.testURL, utils.IntRanges[uint16]{})
		g.SyncLiveHealth()
	}()
}

func (g *SmartGroup) syncMembers() {
	if g.engine == nil {
		return
	}
	proxies := g.ProxyGroup.Proxies()
	names := make([]string, 0, len(proxies))
	for _, p := range proxies {
		if p != nil && p.Name() != "" {
			names = append(names, p.Name())
		}
	}
	g.engine.SyncGroup(g.Name(), names)
}

func (g *SmartGroup) getPinned() string {
	g.mu.RLock()
	p := g.pinned
	g.mu.RUnlock()
	return p
}

// Set implements outboundgroup.SelectAble so users can pin a specific node inside a SmartGroup.
func (g *SmartGroup) Set(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		g.ForceSet("")
		return nil
	}
	for _, p := range g.ProxyGroup.Proxies() {
		if p.Name() == trimmed {
			g.ForceSet(trimmed)
			return nil
		}
	}
	return errors.New("proxy not exist")
}

// ForceSet implements outboundgroup.SelectAble.
func (g *SmartGroup) ForceSet(name string) {
	trimmed := strings.TrimSpace(name)
	g.mu.Lock()
	g.pinned = trimmed
	g.mu.Unlock()
	if g.engine != nil {
		g.engine.SetPinned(g.Name(), trimmed)
	}
}

// Now returns the current highest-scoring (or manually pinned) member node name.
func (g *SmartGroup) Now() string {
	proxies := g.ProxyGroup.Proxies()
	if len(proxies) == 0 {
		return g.ProxyGroup.Now()
	}
	if g.engine == nil {
		return proxies[0].Name()
	}
	cands := g.buildCandidates(proxies)
	if best := g.engine.BestNode(g.Name(), cands, g.getPinned()); best != "" {
		return best
	}
	return proxies[0].Name()
}

// MarshalJSON implements C.ProxyAdapter, reporting type "Smart" for Egresscope UIs and REST API.
func (g *SmartGroup) MarshalJSON() ([]byte, error) {
	proxies := g.ProxyGroup.Proxies()
	all := make([]string, 0, len(proxies))
	for _, p := range proxies {
		all = append(all, p.Name())
	}
	var testURL string
	if g.testURL != "" && g.testURL != C.DefaultTestURL {
		testURL = g.testURL
	}
	return json.Marshal(map[string]any{
		"type":    "Smart",
		"now":     g.Now(),
		"all":     all,
		"testUrl": testURL,
		"hidden":  g.Hidden(),
		"icon":    g.Icon(),
		"smart":   true,
	})
}

func (g *SmartGroup) buildCandidates(proxies []C.Proxy) []smart.CandidateInput {
	cands := make([]smart.CandidateInput, 0, len(proxies))
	for _, p := range proxies {
		alive, delay := probeProxyHealth(p, g.testURL)
		cands = append(cands, smart.CandidateInput{
			Name:           p.Name(),
			Alive:          alive,
			URLTestDelayMs: delay,
		})
	}
	return cands
}

func (g *SmartGroup) selectProxies(metadata *C.Metadata, proto string, touch bool) ([]C.Proxy, string, smart.ShadowDecision) {
	if touch {
		g.Touch()
	}
	proxies := g.ProxyGroup.Proxies()
	if len(proxies) == 0 {
		return nil, "", smart.ShadowDecision{}
	}
	site := extractSiteFromMetadata(metadata)
	if g.engine == nil {
		return []C.Proxy{proxies[0]}, site, smart.ShadowDecision{SmartNode: proxies[0].Name()}
	}

	byName := make(map[string]C.Proxy, len(proxies))
	cands := make([]smart.CandidateInput, 0, len(proxies))
	for _, p := range proxies {
		byName[p.Name()] = p
		alive, delay := probeProxyHealth(p, g.testURL)
		cands = append(cands, smart.CandidateInput{
			Name:           p.Name(),
			Alive:          alive,
			URLTestDelayMs: delay,
		})
	}

	req := smart.RequestContext{
		Site:  site,
		Proto: proto,
		Now:   time.Now(),
	}
	selections, shadow := g.engine.SelectWithShadow(g.Name(), cands, req, g.getPinned())
	out := make([]C.Proxy, 0, len(selections))
	for _, sel := range selections {
		if p, ok := byName[sel.Node]; ok {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = append(out, proxies[0])
	}
	return out, site, shadow
}

// Unwrap implements C.ProxyAdapter.
func (g *SmartGroup) Unwrap(metadata *C.Metadata, touch bool) C.Proxy {
	if !touch {
		proxies := g.ProxyGroup.Proxies()
		if len(proxies) == 0 {
			return g.ProxyGroup.Unwrap(metadata, false)
		}
		if g.engine != nil {
			best := g.engine.BestNode(g.Name(), g.buildCandidates(proxies), g.getPinned())
			for _, p := range proxies {
				if p.Name() == best {
					return p
				}
			}
		}
		return proxies[0]
	}
	selected, _, _ := g.selectProxies(metadata, "tcp", true)
	if len(selected) > 0 {
		return selected[0]
	}
	return g.ProxyGroup.Unwrap(metadata, touch)
}

// DialContext implements C.ProxyAdapter with real-traffic telemetry and automatic Fast Failover.
func (g *SmartGroup) DialContext(ctx context.Context, metadata *C.Metadata) (C.Conn, error) {
	selected, site, shadow := g.selectProxies(metadata, "tcp", true)
	if len(selected) == 0 {
		return g.ProxyGroup.DialContext(ctx, metadata)
	}

	var lastErr error
	for attempt, proxy := range selected {
		if ctx.Err() != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, ctx.Err()
		}

		// Bound dial time on non-final attempts so blackholed nodes fail over swiftly.
		attemptCtx := ctx
		var cancel context.CancelFunc
		if attempt < len(selected)-1 {
			attemptCtx, cancel = boundedDialContext(ctx, fastFailoverDialTimeout)
		}

		if g.engine != nil {
			g.engine.BeginAttempt(g.Name(), proxy.Name())
		}
		start := time.Now()
		conn, err := proxy.DialContext(attemptCtx, metadata)
		dialMs := float64(time.Since(start).Microseconds()) / 1000.0
		if cancel != nil {
			cancel()
		}

		if err != nil {
			lastErr = err
			if g.engine != nil {
				g.engine.EndAttempt(g.Name(), proxy.Name())
				outcome := smart.OutcomeDialFail
				if errors.Is(err, context.DeadlineExceeded) || isTimeoutErr(err) {
					outcome = smart.OutcomeTimeout
				}
				g.engine.RecordOutcome(smart.Observation{
					Group:           g.Name(),
					Node:            proxy.Name(),
					Site:            site,
					Proto:           "tcp",
					DialMs:          dialMs,
					Outcome:         outcome,
					FailoverAttempt: attempt,
					URLTestNode:     shadow.URLTestNode,
					HashNode:        shadow.HashNode,
					Timestamp:       time.Now(),
				})
				if attempt < len(selected)-1 {
					g.engine.RecordFailover(g.Name())
				}
			}
			continue
		}

		conn.AppendToChains(g)
		if g.engine == nil {
			return conn, nil
		}
		return &telemetryConn{
			Conn:        conn,
			engine:      g.engine,
			group:       g.Name(),
			node:        proxy.Name(),
			site:        site,
			urlTestNode: shadow.URLTestNode,
			hashNode:    shadow.HashNode,
			dialedAt:    time.Now(),
			dialMs:      dialMs,
			attemptIdx:  attempt,
			onTimeout:   g.scheduleStallProbe,
		}, nil
	}

	return nil, lastErr
}

// ListenPacketContext implements C.ProxyAdapter with UDP-context scoring and first-reply telemetry.
func (g *SmartGroup) ListenPacketContext(ctx context.Context, metadata *C.Metadata) (C.PacketConn, error) {
	selected, site, shadow := g.selectProxies(metadata, "udp", true)
	if len(selected) == 0 {
		return g.ProxyGroup.ListenPacketContext(ctx, metadata)
	}

	var lastErr error
	for attempt, proxy := range selected {
		if ctx.Err() != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, ctx.Err()
		}
		if g.engine != nil {
			g.engine.BeginAttempt(g.Name(), proxy.Name())
		}
		start := time.Now()
		pc, err := proxy.ListenPacketContext(ctx, metadata)
		dialMs := float64(time.Since(start).Microseconds()) / 1000.0
		if err != nil {
			lastErr = err
			if g.engine != nil {
				g.engine.EndAttempt(g.Name(), proxy.Name())
				g.engine.RecordOutcome(smart.Observation{
					Group:           g.Name(),
					Node:            proxy.Name(),
					Site:            site,
					Proto:           "udp",
					DialMs:          dialMs,
					Outcome:         smart.OutcomeUDPError,
					FailoverAttempt: attempt,
					URLTestNode:     shadow.URLTestNode,
					HashNode:        shadow.HashNode,
					Timestamp:       time.Now(),
				})
				if attempt < len(selected)-1 {
					g.engine.RecordFailover(g.Name())
				}
			}
			continue
		}
		pc.AppendToChains(g)
		if g.engine == nil {
			return pc, nil
		}
		return &telemetryPacketConn{
			PacketConn:  pc,
			engine:      g.engine,
			group:       g.Name(),
			node:        proxy.Name(),
			site:        site,
			urlTestNode: shadow.URLTestNode,
			hashNode:    shadow.HashNode,
			openedAt:    time.Now(),
			dialMs:      dialMs,
			attemptIdx:  attempt,
		}, nil
	}
	return nil, lastErr
}

// SupportUDP implements C.ProxyAdapter.
func (g *SmartGroup) SupportUDP() bool {
	return g.ProxyGroup.SupportUDP()
}

// IsL3Protocol implements C.ProxyAdapter.
func (g *SmartGroup) IsL3Protocol(metadata *C.Metadata) bool {
	if p := g.Unwrap(metadata, false); p != nil {
		return p.IsL3Protocol(metadata)
	}
	return g.ProxyGroup.IsL3Protocol(metadata)
}

func extractSiteFromMetadata(metadata *C.Metadata) string {
	if metadata == nil {
		return ""
	}
	dstIP := ""
	if metadata.DstIP.IsValid() {
		dstIP = metadata.DstIP.String()
	}
	return smart.ExtractSiteKey(metadata.Host, dstIP)
}

func boundedDialContext(parent context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := parent.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining <= limit {
			return parent, nil
		}
	}
	return context.WithTimeout(parent, limit)
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// telemetryConn wraps a C.Conn to capture exact real TTFB, early stalls/errors, and throughput
// while unlocking zero-copy splice once the first write and first read have been observed.
type telemetryConn struct {
	C.Conn
	engine      *smart.Engine
	group       string
	node        string
	site        string
	urlTestNode string
	hashNode    string
	dialedAt    time.Time
	dialMs      float64
	attemptIdx  int
	onTimeout   func(node string)

	mu             sync.Mutex
	firstWriteAt   time.Time
	firstReadAt    time.Time
	bytesRead      int64
	bytesWritten   int64
	firstWriteDone atomic.Bool
	firstReadDone  atomic.Bool
	outcomeSent    bool
	closed         bool
}

var _ N.ExtendedConn = (*telemetryConn)(nil)

func (c *telemetryConn) Upstream() any {
	return c.Conn
}

func (c *telemetryConn) ReaderReplaceable() bool {
	return c.firstReadDone.Load()
}

func (c *telemetryConn) WriterReplaceable() bool {
	return c.firstWriteDone.Load()
}

func (c *telemetryConn) Write(b []byte) (int, error) {
	c.markFirstWrite()
	n, err := c.Conn.Write(b)
	c.onWriteResult(n, err)
	return n, err
}

func (c *telemetryConn) WriteBuffer(buffer *buf.Buffer) error {
	c.markFirstWrite()
	size := 0
	if buffer != nil {
		size = buffer.Len()
	}
	err := c.Conn.WriteBuffer(buffer)
	if err == nil {
		c.onWriteResult(size, nil)
	} else {
		c.onWriteResult(0, err)
	}
	return err
}

func (c *telemetryConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.onReadResult(n, err)
	return n, err
}

func (c *telemetryConn) ReadBuffer(buffer *buf.Buffer) error {
	before := 0
	if buffer != nil {
		before = buffer.Len()
	}
	err := c.Conn.ReadBuffer(buffer)
	got := 0
	if buffer != nil {
		got = buffer.Len() - before
	}
	c.onReadResult(got, err)
	return err
}

func (c *telemetryConn) markFirstWrite() {
	if c.firstWriteDone.CompareAndSwap(false, true) {
		c.mu.Lock()
		c.firstWriteAt = time.Now()
		c.mu.Unlock()
	}
}

func (c *telemetryConn) onWriteResult(n int, err error) {
	c.mu.Lock()
	c.bytesWritten += int64(max(n, 0))
	shouldFail := err != nil && !c.outcomeSent && !c.firstReadDone.Load()
	if shouldFail {
		c.outcomeSent = true
	}
	c.mu.Unlock()

	if shouldFail {
		outcome := smart.OutcomeEarlyError
		if isTimeoutErr(err) {
			outcome = smart.OutcomeTimeout
		}
		c.engine.RecordOutcome(smart.Observation{
			Group:           c.group,
			Node:            c.node,
			Site:            c.site,
			Proto:           "tcp",
			DialMs:          c.dialMs,
			Outcome:         outcome,
			FailoverAttempt: c.attemptIdx,
			URLTestNode:     c.urlTestNode,
			HashNode:        c.hashNode,
			Timestamp:       time.Now(),
		})
	}
}

func (c *telemetryConn) onReadResult(n int, err error) {
	if n > 0 {
		now := time.Now()
		var ttfbMs float64
		sendSuccess := false

		c.mu.Lock()
		c.bytesRead += int64(n)
		if !c.firstReadDone.Swap(true) {
			c.firstReadAt = now
			ref := c.firstWriteAt
			if ref.IsZero() {
				ref = c.dialedAt
			}
			ttfbMs = float64(now.Sub(ref).Microseconds()) / 1000.0
			if ttfbMs < 1.0 {
				ttfbMs = c.dialMs
			}
			if !c.outcomeSent {
				c.outcomeSent = true
				sendSuccess = true
			}
		}
		c.mu.Unlock()

		if sendSuccess {
			c.engine.RecordOutcome(smart.Observation{
				Group:           c.group,
				Node:            c.node,
				Site:            c.site,
				Proto:           "tcp",
				DialMs:          c.dialMs,
				TTFBMs:          ttfbMs,
				BytesRead:       int64(n),
				Outcome:         smart.OutcomeSuccess,
				FailoverAttempt: c.attemptIdx,
				URLTestNode:     c.urlTestNode,
				HashNode:        c.hashNode,
				Timestamp:       now,
			})
		}
		return
	}

	if err != nil {
		c.mu.Lock()
		shouldFail := !c.outcomeSent && !c.firstReadDone.Load() && c.firstWriteDone.Load()
		ref := c.firstWriteAt
		if ref.IsZero() {
			ref = c.dialedAt
		}
		if shouldFail {
			c.outcomeSent = true
		}
		c.mu.Unlock()

		if shouldFail {
			elapsed := time.Since(ref)
			outcome := smart.OutcomeEarlyError
			if isTimeoutErr(err) || errors.Is(err, context.DeadlineExceeded) || elapsed >= postWriteStallTimeout {
				outcome = smart.OutcomeTimeout
			}
			c.engine.RecordOutcome(smart.Observation{
				Group:           c.group,
				Node:            c.node,
				Site:            c.site,
				Proto:           "tcp",
				DialMs:          c.dialMs,
				Outcome:         outcome,
				FailoverAttempt: c.attemptIdx,
				URLTestNode:     c.urlTestNode,
				HashNode:        c.hashNode,
				Timestamp:       time.Now(),
			})
			if outcome == smart.OutcomeTimeout && c.onTimeout != nil {
				c.onTimeout(c.node)
			}
		}
	}
}

func (c *telemetryConn) Close() error {
	err := c.Conn.Close()
	c.mu.Lock()
	alreadyClosed := c.closed
	c.closed = true
	bytesRead := c.bytesRead
	bytesWritten := c.bytesWritten
	hadRead := c.firstReadDone.Load()
	hadWrite := c.firstWriteDone.Load()
	ref := c.firstWriteAt
	if ref.IsZero() {
		ref = c.dialedAt
	}
	outcomeSent := c.outcomeSent
	c.outcomeSent = true
	c.mu.Unlock()

	if !alreadyClosed {
		c.engine.EndAttempt(c.group, c.node)
		// If connection transferred significant data after initial TTFB, feed throughput sample.
		if hadRead && bytesRead >= 64*1024 {
			durMs := float64(time.Since(c.dialedAt).Microseconds()) / 1000.0
			c.engine.RecordOutcome(smart.Observation{
				Group:          c.group,
				Node:           c.node,
				Site:           c.site,
				Proto:          "tcp",
				BytesRead:      bytesRead,
				BytesWritten:   bytesWritten,
				DurationMs:     durMs,
				Outcome:        smart.OutcomeSuccess,
				ThroughputOnly: true,
				Timestamp:      time.Now(),
			})
		} else if !outcomeSent && hadWrite && !hadRead {
			// Closed after sending payload without ever receiving a reply byte (silent stall).
			elapsed := time.Since(ref)
			outcome := smart.OutcomeEarlyError
			if elapsed >= postWriteStallTimeout {
				outcome = smart.OutcomeTimeout
			}
			c.engine.RecordOutcome(smart.Observation{
				Group:           c.group,
				Node:            c.node,
				Site:            c.site,
				Proto:           "tcp",
				DialMs:          c.dialMs,
				Outcome:         outcome,
				FailoverAttempt: c.attemptIdx,
				URLTestNode:     c.urlTestNode,
				HashNode:        c.hashNode,
				Timestamp:       time.Now(),
			})
			if outcome == smart.OutcomeTimeout && c.onTimeout != nil {
				c.onTimeout(c.node)
			}
		}
	}
	return err
}

// telemetryPacketConn wraps C.PacketConn to measure UDP first-reply latency and failures.
type telemetryPacketConn struct {
	C.PacketConn
	engine      *smart.Engine
	group       string
	node        string
	site        string
	urlTestNode string
	hashNode    string
	openedAt    time.Time
	dialMs      float64
	attemptIdx  int

	mu          sync.Mutex
	firstWrite  time.Time
	outcomeSent bool
	closed      bool
}

func (pc *telemetryPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	pc.mu.Lock()
	if pc.firstWrite.IsZero() {
		pc.firstWrite = time.Now()
	}
	pc.mu.Unlock()
	return pc.PacketConn.WriteTo(p, addr)
}

func (pc *telemetryPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := pc.PacketConn.ReadFrom(p)
	pc.recordRead(n, err)
	return n, addr, err
}

func (pc *telemetryPacketConn) WaitReadFrom() ([]byte, func(), net.Addr, error) {
	data, put, addr, err := pc.PacketConn.WaitReadFrom()
	pc.recordRead(len(data), err)
	return data, put, addr, err
}

func (pc *telemetryPacketConn) recordRead(n int, err error) {
	pc.mu.Lock()
	if pc.outcomeSent {
		pc.mu.Unlock()
		return
	}
	if n > 0 {
		pc.outcomeSent = true
		ref := pc.firstWrite
		if ref.IsZero() {
			ref = pc.openedAt
		}
		ttfbMs := float64(time.Since(ref).Microseconds()) / 1000.0
		pc.mu.Unlock()
		pc.engine.RecordOutcome(smart.Observation{
			Group:           pc.group,
			Node:            pc.node,
			Site:            pc.site,
			Proto:           "udp",
			DialMs:          pc.dialMs,
			TTFBMs:          ttfbMs,
			BytesRead:       int64(n),
			Outcome:         smart.OutcomeSuccess,
			FailoverAttempt: pc.attemptIdx,
			URLTestNode:     pc.urlTestNode,
			HashNode:        pc.hashNode,
			Timestamp:       time.Now(),
		})
		return
	}
	if err != nil && !pc.firstWrite.IsZero() {
		pc.outcomeSent = true
		pc.mu.Unlock()
		pc.engine.RecordOutcome(smart.Observation{
			Group:           pc.group,
			Node:            pc.node,
			Site:            pc.site,
			Proto:           "udp",
			DialMs:          pc.dialMs,
			Outcome:         smart.OutcomeUDPError,
			FailoverAttempt: pc.attemptIdx,
			URLTestNode:     pc.urlTestNode,
			HashNode:        pc.hashNode,
			Timestamp:       time.Now(),
		})
		return
	}
	pc.mu.Unlock()
}

func (pc *telemetryPacketConn) Close() error {
	err := pc.PacketConn.Close()
	pc.mu.Lock()
	alreadyClosed := pc.closed
	pc.closed = true
	pc.mu.Unlock()
	if !alreadyClosed {
		pc.engine.EndAttempt(pc.group, pc.node)
	}
	return err
}
