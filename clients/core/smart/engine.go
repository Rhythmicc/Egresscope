package smart

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	mrand "math/rand"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

// Outcome describes the observed lifecycle result of a proxied connection attempt.
type Outcome string

const (
	OutcomeSuccess    Outcome = "success"
	OutcomeDialFail   Outcome = "dial_fail"
	OutcomeTimeout    Outcome = "timeout"
	OutcomeEarlyError Outcome = "early_error"
	OutcomeUDPError   Outcome = "udp_error"
)

const (
	defaultGlobalHalfLife  = 10 * time.Minute
	defaultSiteHalfLife    = 30 * time.Minute
	defaultPriorAlpha      = 3.0
	defaultPriorBeta       = 0.5
	maxSitesPerGroup       = 2000
	maxTelemetryRecords    = 2000
	circuitTripThreshold   = 3
	baseCircuitCooldown    = 15 * time.Second
	maxCircuitCooldown     = 120 * time.Second
	maxSelectCandidates    = 3
	persistFlushInterval   = 60 * time.Second
	ewmaAlphaFast          = 0.28
	ewmaAlphaSlow          = 0.20
	persistedSchemaVersion = 1
)

// CandidateInput is supplied by the caller (e.g., SmartGroup) for each member node.
type CandidateInput struct {
	Name           string
	Alive          bool
	URLTestDelayMs uint16
}

// Selection represents one ranked candidate returned by Engine.SelectOrdered.
type Selection struct {
	Node        string
	Quality     float64
	RankScore   float64
	Reason      string
	HalfOpen    bool
	CircuitOpen bool
}

// Observation records real-traffic feedback for one connection or packet session.
type Observation struct {
	Group           string
	Node            string
	Site            string
	Proto           string // "tcp" or "udp"
	DialMs          float64
	TTFBMs          float64
	BytesRead       int64
	BytesWritten    int64
	DurationMs      float64
	Outcome         Outcome
	FailoverAttempt int
	Timestamp       time.Time
}

// TelemetryRecord is a desensitized event stored in a bounded ring buffer for offline evaluation/training.
type TelemetryRecord struct {
	Timestamp time.Time `json:"timestamp"`
	Group     string    `json:"group"`
	Node      string    `json:"node"`
	SiteHash  string    `json:"siteHash"`
	Proto     string    `json:"proto"`
	DialMs    float64   `json:"dialMs"`
	TTFBMs    float64   `json:"ttfbMs"`
	Bytes     int64     `json:"bytes"`
	Outcome   Outcome   `json:"outcome"`
	Failover  int       `json:"failover"`
}

// NodeSnapshot is the JSON-serializable telemetry summary for one node inside a smart group.
type NodeSnapshot struct {
	Name        string  `json:"name"`
	Score       float64 `json:"score"`
	TTFBMs      float64 `json:"ttfbMs"`
	DialMs      float64 `json:"dialMs"`
	URLTestMs   uint16  `json:"urlTestMs"`
	SuccessRate float64 `json:"successRate"`
	Samples     int64   `json:"samples"`
	ActiveConns int     `json:"activeConns"`
	CircuitOpen bool    `json:"circuitOpen"`
	CooldownSec int     `json:"cooldownSec"`
	Reason      string  `json:"reason"`
	Pinned      bool    `json:"pinned"`
}

// SiteSnapshot is the JSON-serializable per-site learned preference entry.
type SiteSnapshot struct {
	Site          string    `json:"site"`
	PreferredNode string    `json:"preferredNode"`
	TTFBMs        float64   `json:"ttfbMs"`
	SuccessRate   float64   `json:"successRate"`
	Samples       int64     `json:"samples"`
	LastUsedAt    time.Time `json:"lastUsedAt"`
}

// GroupSnapshot summarizes one smart policy group for IPC and UI display.
type GroupSnapshot struct {
	Name        string         `json:"name"`
	ActiveBest  string         `json:"activeBest"`
	Pinned      string         `json:"pinned,omitempty"`
	MemberCount int            `json:"memberCount"`
	Decisions   int64          `json:"decisions"`
	Failovers   int64          `json:"failovers"`
	SiteCount   int            `json:"siteCount"`
	Nodes       []NodeSnapshot `json:"nodes"`
	Sites       []SiteSnapshot `json:"sites"`
}

// StatusSnapshot is the top-level JSON payload returned by GET /api/v1/smart.
type StatusSnapshot struct {
	Algorithm      string          `json:"algorithm"`
	TotalDecisions int64           `json:"totalDecisions"`
	TotalFailovers int64           `json:"totalFailovers"`
	TrackedSites   int             `json:"trackedSites"`
	TelemetryCount int             `json:"telemetryCount"`
	PersistedAt    *time.Time      `json:"persistedAt,omitempty"`
	Groups         []GroupSnapshot `json:"groups"`
}

// EngineOptions configures a Smart Engine instance.
type EngineOptions struct {
	StatePath string
	Scorer    Scorer
	NowFn     func() time.Time
	RandSeed  int64
}

type nodeStats struct {
	Alpha               float64   `json:"alpha"`
	Beta                float64   `json:"beta"`
	Samples             int64     `json:"samples"`
	EWMATTFBMs          float64   `json:"ewmaTtfbMs"`
	EWMADialMs          float64   `json:"ewmaDialMs"`
	EWMAJitterMs        float64   `json:"ewmaJitterMs"`
	EWMAThroughputKBps  float64   `json:"ewmaThroughputKbps"`
	UDPTTFBMs           float64   `json:"udpTtfbMs"`
	UDPSamples          int64     `json:"udpSamples"`
	LastURLTestMs       uint16    `json:"lastUrlTestMs"`
	LastAlive           bool      `json:"lastAlive"`
	ConsecutiveFailures int       `json:"consecutiveFailures"`
	TripCount           int       `json:"tripCount"`
	CircuitUntil        time.Time `json:"circuitUntil,omitempty"`
	HalfOpenInFlight    bool      `json:"-"`
	ActiveConns         int       `json:"-"`
	LastDecayAt         time.Time `json:"lastDecayAt"`
	LastUpdatedAt       time.Time `json:"lastUpdatedAt"`
}

type siteNodeStats struct {
	Alpha               float64   `json:"alpha"`
	Beta                float64   `json:"beta"`
	Samples             int64     `json:"samples"`
	EWMATTFBMs          float64   `json:"ewmaTtfbMs"`
	ConsecutiveFailures int       `json:"consecutiveFailures"`
	LastDecayAt         time.Time `json:"lastDecayAt"`
	LastUsedAt          time.Time `json:"lastUsedAt"`
}

type siteEntry struct {
	PreferredNode string                    `json:"preferredNode"`
	Nodes         map[string]*siteNodeStats `json:"nodes"`
	LastUsedAt    time.Time                 `json:"lastUsedAt"`
}

type groupState struct {
	Members   []string              `json:"members"`
	Pinned    string                `json:"pinned,omitempty"`
	Decisions int64                 `json:"decisions"`
	Failovers int64                 `json:"failovers"`
	Nodes     map[string]*nodeStats `json:"nodes"`
	Sites     map[string]*siteEntry `json:"sites"`
}

type persistedState struct {
	Version        int                    `json:"version"`
	Salt           string                 `json:"salt"`
	SavedAt        time.Time              `json:"savedAt"`
	TotalDecisions int64                  `json:"totalDecisions"`
	TotalFailovers int64                  `json:"totalFailovers"`
	Groups         map[string]*groupState `json:"groups"`
}

// Engine manages online smart routing state, scoring, failover tracking, telemetry, and persistence.
type Engine struct {
	mu             sync.Mutex
	statePath      string
	scorer         Scorer
	nowFn          func() time.Time
	rng            *mrand.Rand
	salt           string
	totalDecisions int64
	totalFailovers int64
	groups         map[string]*groupState
	telemetry      []TelemetryRecord
	dirty          bool
	persistedAt    *time.Time
	stopCh         chan struct{}
	closed         bool
}

// NewEngine creates an online Smart Routing Engine and loads any persisted state from StatePath.
func NewEngine(opts EngineOptions) *Engine {
	sc := opts.Scorer
	if sc == nil {
		sc = NewContextualBanditScorer()
	}
	nowFn := opts.NowFn
	if nowFn == nil {
		nowFn = time.Now
	}
	seed := opts.RandSeed
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	e := &Engine{
		statePath: strings.TrimSpace(opts.StatePath),
		scorer:    sc,
		nowFn:     nowFn,
		rng:       mrand.New(mrand.NewSource(seed)),
		salt:      randomSalt(),
		groups:    make(map[string]*groupState),
		telemetry: make([]TelemetryRecord, 0, 256),
		stopCh:    make(chan struct{}),
	}
	if e.statePath != "" {
		e.loadFromDisk()
		go e.flushLoop()
	}
	return e
}

// SetScorer swaps the active scoring model at runtime.
func (e *Engine) SetScorer(s Scorer) {
	if s == nil {
		return
	}
	e.mu.Lock()
	e.scorer = s
	e.mu.Unlock()
}

// SyncGroup registers or refreshes a smart group's member list while preserving stats for retained nodes.
func (e *Engine) SyncGroup(groupName string, members []string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	g := e.ensureGroupLocked(groupName)
	cleaned := make([]string, 0, len(members))
	memberSet := make(map[string]bool, len(members))
	for _, m := range members {
		name := strings.TrimSpace(m)
		if name == "" || memberSet[name] {
			continue
		}
		memberSet[name] = true
		cleaned = append(cleaned, name)
		e.ensureNodeLocked(g, name, e.nowFn())
	}
	g.Members = cleaned
	if g.Pinned != "" && !memberSet[g.Pinned] {
		g.Pinned = ""
	}
	for nodeName := range g.Nodes {
		if !memberSet[nodeName] {
			delete(g.Nodes, nodeName)
		}
	}
	for siteKey, se := range g.Sites {
		if se.PreferredNode != "" && !memberSet[se.PreferredNode] {
			se.PreferredNode = ""
		}
		for nodeName := range se.Nodes {
			if !memberSet[nodeName] {
				delete(se.Nodes, nodeName)
			}
		}
		if len(se.Nodes) == 0 {
			delete(g.Sites, siteKey)
		}
	}
}

// SetPinned records or clears a manual node pin for a smart group.
func (e *Engine) SetPinned(groupName, node string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g := e.ensureGroupLocked(groupName)
	g.Pinned = strings.TrimSpace(node)
	e.dirty = true
}

// SelectOrdered ranks candidate nodes for a request and returns up to 3 choices (primary + backups for Fast Failover).
func (e *Engine) SelectOrdered(groupName string, candidates []CandidateInput, req RequestContext, pinned string) []Selection {
	if len(candidates) == 0 {
		return nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := req.Now
	if now.IsZero() {
		now = e.nowFn()
		req.Now = now
	}
	if req.Proto == "" {
		req.Proto = "tcp"
	}

	g := e.ensureGroupLocked(groupName)
	if pinned == "" {
		pinned = g.Pinned
	}

	var siteEnt *siteEntry
	if req.Site != "" {
		siteEnt = g.Sites[req.Site]
	}

	healthy := make([]Selection, 0, len(candidates))
	tripped := make([]Selection, 0, len(candidates))
	var pinnedSel *Selection

	for _, cand := range candidates {
		ns := e.ensureNodeLocked(g, cand.Name, now)
		decayNodeLocked(ns, now)
		ns.LastAlive = cand.Alive
		if cand.URLTestDelayMs > 0 && cand.URLTestDelayMs < 0xffff {
			ns.LastURLTestMs = cand.URLTestDelayMs
		}

		// Evaluate circuit breaker state & half-open probe eligibility.
		circuitOpen := !ns.CircuitUntil.IsZero() && now.Before(ns.CircuitUntil)
		halfOpen := false
		if !ns.CircuitUntil.IsZero() && !now.Before(ns.CircuitUntil) {
			if !ns.HalfOpenInFlight {
				halfOpen = true
				circuitOpen = false
			} else {
				// Another probe is already testing this node; treat as cooling down.
				circuitOpen = true
			}
		}

		feat := buildCandidateFeatures(cand, ns, siteEnt, now, circuitOpen)
		res := e.scorer.Score(req, feat, e.rng)
		sel := Selection{
			Node:        cand.Name,
			Quality:     res.Quality,
			RankScore:   res.RankScore,
			Reason:      res.Reason,
			HalfOpen:    halfOpen,
			CircuitOpen: circuitOpen,
		}
		if halfOpen {
			sel.Reason = "半开恢复探测"
		}

		if pinned != "" && cand.Name == pinned {
			sel.Reason = "手动固定"
			c := sel
			pinnedSel = &c
			continue
		}
		if circuitOpen {
			tripped = append(tripped, sel)
		} else {
			healthy = append(healthy, sel)
		}
	}

	sort.SliceStable(healthy, func(i, j int) bool {
		return healthy[i].RankScore > healthy[j].RankScore
	})
	sort.SliceStable(tripped, func(i, j int) bool {
		return tripped[i].RankScore > tripped[j].RankScore
	})

	ordered := make([]Selection, 0, min(maxSelectCandidates, len(candidates)))
	if pinnedSel != nil {
		ordered = append(ordered, *pinnedSel)
	}
	for _, s := range healthy {
		if len(ordered) >= maxSelectCandidates {
			break
		}
		ordered = append(ordered, s)
	}
	for _, s := range tripped {
		if len(ordered) >= maxSelectCandidates {
			break
		}
		ordered = append(ordered, s)
	}

	// Mark half-open in-flight if primary is a half-open probe.
	if len(ordered) > 0 && ordered[0].HalfOpen {
		if ns := g.Nodes[ordered[0].Node]; ns != nil {
			ns.HalfOpenInFlight = true
		}
	}

	g.Decisions++
	e.totalDecisions++
	return ordered
}

// BestNode returns the deterministic highest-quality node name without counting a decision or adding exploration noise.
func (e *Engine) BestNode(groupName string, candidates []CandidateInput, pinned string) string {
	if len(candidates) == 0 {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	g := e.ensureGroupLocked(groupName)
	if pinned == "" {
		pinned = g.Pinned
	}
	if pinned != "" {
		for _, c := range candidates {
			if c.Name == pinned {
				return pinned
			}
		}
	}

	now := e.nowFn()
	bestName := candidates[0].Name
	bestScore := -1.0
	for _, cand := range candidates {
		ns := e.ensureNodeLocked(g, cand.Name, now)
		decayNodeLocked(ns, now)
		circuitOpen := !ns.CircuitUntil.IsZero() && now.Before(ns.CircuitUntil)
		feat := buildCandidateFeatures(cand, ns, nil, now, circuitOpen)
		res := e.scorer.Score(RequestContext{Proto: "tcp", Now: now}, feat, nil)
		if res.Quality > bestScore {
			bestScore = res.Quality
			bestName = cand.Name
		}
	}
	return bestName
}

// BeginAttempt increments active concurrency tracking for a node.
func (e *Engine) BeginAttempt(groupName, node string) {
	e.mu.Lock()
	g := e.ensureGroupLocked(groupName)
	ns := e.ensureNodeLocked(g, node, e.nowFn())
	ns.ActiveConns++
	e.mu.Unlock()
}

// EndAttempt decrements active concurrency tracking for a node.
func (e *Engine) EndAttempt(groupName, node string) {
	e.mu.Lock()
	if g, ok := e.groups[groupName]; ok {
		if ns, ok := g.Nodes[node]; ok && ns.ActiveConns > 0 {
			ns.ActiveConns--
		}
	}
	e.mu.Unlock()
}

// RecordFailover increments automatic failover counters for observability.
func (e *Engine) RecordFailover(groupName string) {
	e.mu.Lock()
	g := e.ensureGroupLocked(groupName)
	g.Failovers++
	e.totalFailovers++
	e.dirty = true
	e.mu.Unlock()
}

// RecordOutcome ingests real connection telemetry and updates global/per-site posteriors and circuit breakers.
func (e *Engine) RecordOutcome(obs Observation) {
	if obs.Group == "" || obs.Node == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	now := obs.Timestamp
	if now.IsZero() {
		now = e.nowFn()
	}
	if obs.Proto == "" {
		obs.Proto = "tcp"
	}

	g := e.ensureGroupLocked(obs.Group)
	ns := e.ensureNodeLocked(g, obs.Node, now)
	decayNodeLocked(ns, now)
	ns.Samples++
	ns.LastUpdatedAt = now
	ns.HalfOpenInFlight = false

	isSuccess := obs.Outcome == OutcomeSuccess
	if isSuccess {
		ns.Alpha += 1.0
		ns.ConsecutiveFailures = 0
		ns.TripCount = 0
		ns.CircuitUntil = time.Time{}
		ns.LastAlive = true

		if obs.DialMs > 0 {
			ns.EWMADialMs = updateEWMA(ns.EWMADialMs, obs.DialMs, ewmaAlphaFast)
		}
		if obs.TTFBMs > 0 {
			if ns.EWMATTFBMs > 0 {
				dev := math.Abs(obs.TTFBMs - ns.EWMATTFBMs)
				ns.EWMAJitterMs = updateEWMA(ns.EWMAJitterMs, dev, ewmaAlphaSlow)
			}
			ns.EWMATTFBMs = updateEWMA(ns.EWMATTFBMs, obs.TTFBMs, ewmaAlphaFast)
			if obs.Proto == "udp" {
				ns.UDPTTFBMs = updateEWMA(ns.UDPTTFBMs, obs.TTFBMs, ewmaAlphaFast)
				ns.UDPSamples++
			}
		}
		if obs.BytesRead >= 32*1024 && obs.DurationMs >= 50 {
			kbps := (float64(obs.BytesRead) / 1024.0) / (obs.DurationMs / 1000.0)
			if kbps > 0 && kbps < 1024*1024 {
				ns.EWMAThroughputKBps = updateEWMA(ns.EWMAThroughputKBps, kbps, ewmaAlphaSlow)
			}
		}
	} else {
		// Weight dial/timeout failures slightly heavier than UDP misses.
		penalty := 1.0
		if obs.Outcome == OutcomeDialFail || obs.Outcome == OutcomeTimeout {
			penalty = 1.5
		}
		ns.Beta += penalty
		ns.ConsecutiveFailures++
		if obs.Outcome == OutcomeDialFail {
			ns.LastAlive = false
		}
		if ns.ConsecutiveFailures >= circuitTripThreshold {
			ns.TripCount++
			cooldown := baseCircuitCooldown * time.Duration(1<<min(ns.TripCount-1, 3))
			if cooldown > maxCircuitCooldown {
				cooldown = maxCircuitCooldown
			}
			ns.CircuitUntil = now.Add(cooldown)
		}
	}

	// Update per-site memory.
	if obs.Site != "" {
		se := g.Sites[obs.Site]
		if se == nil {
			if len(g.Sites) >= maxSitesPerGroup {
				evictOldestSiteLocked(g)
			}
			se = &siteEntry{
				Nodes:      make(map[string]*siteNodeStats),
				LastUsedAt: now,
			}
			g.Sites[obs.Site] = se
		}
		se.LastUsedAt = now
		sn := se.Nodes[obs.Node]
		if sn == nil {
			sn = &siteNodeStats{
				Alpha:       defaultPriorAlpha * 0.5,
				Beta:        defaultPriorBeta * 0.5,
				LastDecayAt: now,
				LastUsedAt:  now,
			}
			se.Nodes[obs.Node] = sn
		}
		decaySiteNodeLocked(sn, now)
		sn.Samples++
		sn.LastUsedAt = now
		if isSuccess {
			sn.Alpha += 1.0
			sn.ConsecutiveFailures = 0
			if obs.TTFBMs > 0 {
				sn.EWMATTFBMs = updateEWMA(sn.EWMATTFBMs, obs.TTFBMs, ewmaAlphaFast)
			}
		} else {
			sn.Beta += 1.5
			sn.ConsecutiveFailures++
		}
		recomputeSitePreferredLocked(se, g.Nodes, now)
	}

	// Append desensitized telemetry record to ring buffer.
	rec := TelemetryRecord{
		Timestamp: now.UTC(),
		Group:     obs.Group,
		Node:      obs.Node,
		SiteHash:  e.hashSiteLocked(obs.Site),
		Proto:     obs.Proto,
		DialMs:    math.Round(obs.DialMs*10) / 10,
		TTFBMs:    math.Round(obs.TTFBMs*10) / 10,
		Bytes:     obs.BytesRead + obs.BytesWritten,
		Outcome:   obs.Outcome,
		Failover:  obs.FailoverAttempt,
	}
	if len(e.telemetry) >= maxTelemetryRecords {
		copy(e.telemetry, e.telemetry[1:])
		e.telemetry[len(e.telemetry)-1] = rec
	} else {
		e.telemetry = append(e.telemetry, rec)
	}

	e.dirty = true
}

// Snapshot builds a JSON-ready observability snapshot of all smart groups, node rankings, and learned sites.
func (e *Engine) Snapshot() StatusSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.nowFn()
	groupNames := make([]string, 0, len(e.groups))
	for name := range e.groups {
		groupNames = append(groupNames, name)
	}
	sort.Strings(groupNames)

	totalSites := 0
	groups := make([]GroupSnapshot, 0, len(groupNames))
	for _, name := range groupNames {
		g := e.groups[name]
		totalSites += len(g.Sites)

		memberList := g.Members
		if len(memberList) == 0 {
			memberList = make([]string, 0, len(g.Nodes))
			for n := range g.Nodes {
				memberList = append(memberList, n)
			}
			sort.Strings(memberList)
		}

		nodeSnaps := make([]NodeSnapshot, 0, len(memberList))
		for _, nodeName := range memberList {
			ns := e.ensureNodeLocked(g, nodeName, now)
			decayNodeLocked(ns, now)
			circuitOpen := !ns.CircuitUntil.IsZero() && now.Before(ns.CircuitUntil)
			cooldownSec := 0
			if circuitOpen {
				cooldownSec = int(math.Ceil(ns.CircuitUntil.Sub(now).Seconds()))
			}
			cand := CandidateInput{
				Name:           nodeName,
				Alive:          ns.LastAlive || ns.Samples == 0,
				URLTestDelayMs: ns.LastURLTestMs,
			}
			feat := buildCandidateFeatures(cand, ns, nil, now, circuitOpen)
			res := e.scorer.Score(RequestContext{Proto: "tcp", Now: now}, feat, nil)
			sr := ns.Alpha / math.Max(ns.Alpha+ns.Beta, 1.0)
			if g.Pinned == nodeName {
				res.Reason = "手动固定"
			}
			nodeSnaps = append(nodeSnaps, NodeSnapshot{
				Name:        nodeName,
				Score:       res.Quality,
				TTFBMs:      math.Round(ns.EWMATTFBMs*10) / 10,
				DialMs:      math.Round(ns.EWMADialMs*10) / 10,
				URLTestMs:   ns.LastURLTestMs,
				SuccessRate: math.Round(sr*1000) / 10, // percentage 0..100 with 1 decimal
				Samples:     ns.Samples,
				ActiveConns: ns.ActiveConns,
				CircuitOpen: circuitOpen,
				CooldownSec: cooldownSec,
				Reason:      res.Reason,
				Pinned:      g.Pinned == nodeName,
			})
		}

		sort.SliceStable(nodeSnaps, func(i, j int) bool {
			if nodeSnaps[i].Pinned != nodeSnaps[j].Pinned {
				return nodeSnaps[i].Pinned
			}
			if nodeSnaps[i].Score != nodeSnaps[j].Score {
				return nodeSnaps[i].Score > nodeSnaps[j].Score
			}
			return nodeSnaps[i].Name < nodeSnaps[j].Name
		})

		activeBest := ""
		if len(nodeSnaps) > 0 {
			activeBest = nodeSnaps[0].Name
		}

		// Collect top 20 most recently used learned sites in this group.
		siteSnaps := make([]SiteSnapshot, 0, min(len(g.Sites), 20))
		for site, se := range g.Sites {
			if se.PreferredNode == "" {
				continue
			}
			sn := se.Nodes[se.PreferredNode]
			if sn == nil || sn.Samples == 0 {
				continue
			}
			decaySiteNodeLocked(sn, now)
			sr := sn.Alpha / math.Max(sn.Alpha+sn.Beta, 1.0)
			siteSnaps = append(siteSnaps, SiteSnapshot{
				Site:          site,
				PreferredNode: se.PreferredNode,
				TTFBMs:        math.Round(sn.EWMATTFBMs*10) / 10,
				SuccessRate:   math.Round(sr*1000) / 10,
				Samples:       sn.Samples,
				LastUsedAt:    se.LastUsedAt.UTC(),
			})
		}
		sort.Slice(siteSnaps, func(i, j int) bool {
			if !siteSnaps[i].LastUsedAt.Equal(siteSnaps[j].LastUsedAt) {
				return siteSnaps[i].LastUsedAt.After(siteSnaps[j].LastUsedAt)
			}
			return siteSnaps[i].Samples > siteSnaps[j].Samples
		})
		if len(siteSnaps) > 20 {
			siteSnaps = siteSnaps[:20]
		}

		groups = append(groups, GroupSnapshot{
			Name:        name,
			ActiveBest:  activeBest,
			Pinned:      g.Pinned,
			MemberCount: len(nodeSnaps),
			Decisions:   g.Decisions,
			Failovers:   g.Failovers,
			SiteCount:   len(g.Sites),
			Nodes:       nodeSnaps,
			Sites:       siteSnaps,
		})
	}

	var persistedCopy *time.Time
	if e.persistedAt != nil {
		t := e.persistedAt.UTC()
		persistedCopy = &t
	}

	return StatusSnapshot{
		Algorithm:      e.scorer.Name(),
		TotalDecisions: e.totalDecisions,
		TotalFailovers: e.totalFailovers,
		TrackedSites:   totalSites,
		TelemetryCount: len(e.telemetry),
		PersistedAt:    persistedCopy,
		Groups:         groups,
	}
}

// Reset clears learned posteriors, per-site memory, and circuit breakers for one group (or all groups if empty).
func (e *Engine) Reset(groupName string) error {
	e.mu.Lock()
	trimmed := strings.TrimSpace(groupName)
	now := e.nowFn()
	if trimmed == "" {
		e.totalDecisions = 0
		e.totalFailovers = 0
		e.telemetry = e.telemetry[:0]
		for _, g := range e.groups {
			resetGroupLocked(g, now)
		}
	} else if g, ok := e.groups[trimmed]; ok {
		resetGroupLocked(g, now)
	}
	e.dirty = true
	e.mu.Unlock()
	return e.SaveNow()
}

// ExportTelemetry returns a copy of desensitized telemetry observations for offline analysis or model training.
func (e *Engine) ExportTelemetry() []TelemetryRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]TelemetryRecord, len(e.telemetry))
	copy(out, e.telemetry)
	return out
}

// SaveNow atomically flushes learned state to disk when StatePath is configured.
func (e *Engine) SaveNow() error {
	e.mu.Lock()
	if e.statePath == "" {
		e.dirty = false
		e.mu.Unlock()
		return nil
	}
	now := e.nowFn().UTC()
	payload := persistedState{
		Version:        persistedSchemaVersion,
		Salt:           e.salt,
		SavedAt:        now,
		TotalDecisions: e.totalDecisions,
		TotalFailovers: e.totalFailovers,
		Groups:         e.groups,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		e.mu.Unlock()
		return err
	}
	raw = append(raw, '\n')
	path := e.statePath
	e.dirty = false
	e.persistedAt = &now
	e.mu.Unlock()

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".smart-state-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

// Close stops the background persistence loop and flushes pending state to disk.
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	close(e.stopCh)
	dirty := e.dirty
	e.mu.Unlock()
	if dirty {
		return e.SaveNow()
	}
	return nil
}

// ExtractSiteKey derives a normalized eTLD+1 or IP key for per-site memory.
func ExtractSiteKey(host, dstIP string) string {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h != "" {
		if ip := net.ParseIP(h); ip != nil {
			return ip.String()
		}
		if etld, err := publicsuffix.EffectiveTLDPlusOne(h); err == nil && etld != "" {
			return etld
		}
		return h
	}
	ipStr := strings.TrimSpace(dstIP)
	if ipStr != "" && ipStr != "<nil>" && ipStr != "invalid IP" {
		return ipStr
	}
	return ""
}

func (e *Engine) flushLoop() {
	ticker := time.NewTicker(persistFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-e.stopCh:
			return
		case <-ticker.C:
			e.mu.Lock()
			dirty := e.dirty
			e.mu.Unlock()
			if dirty {
				_ = e.SaveNow()
			}
		}
	}
}

func (e *Engine) loadFromDisk() {
	raw, err := os.ReadFile(e.statePath)
	if err != nil || len(raw) == 0 {
		return
	}
	var loaded persistedState
	if err := json.Unmarshal(raw, &loaded); err != nil || loaded.Version != persistedSchemaVersion {
		return
	}
	if loaded.Salt != "" {
		e.salt = loaded.Salt
	}
	e.totalDecisions = loaded.TotalDecisions
	e.totalFailovers = loaded.TotalFailovers
	if loaded.Groups != nil {
		for gName, g := range loaded.Groups {
			if g == nil {
				continue
			}
			if g.Nodes == nil {
				g.Nodes = make(map[string]*nodeStats)
			}
			if g.Sites == nil {
				g.Sites = make(map[string]*siteEntry)
			}
			for _, se := range g.Sites {
				if se != nil && se.Nodes == nil {
					se.Nodes = make(map[string]*siteNodeStats)
				}
			}
			e.groups[gName] = g
		}
	}
	if !loaded.SavedAt.IsZero() {
		t := loaded.SavedAt.UTC()
		e.persistedAt = &t
	}
}

func (e *Engine) ensureGroupLocked(name string) *groupState {
	g, ok := e.groups[name]
	if !ok {
		g = &groupState{
			Nodes: make(map[string]*nodeStats),
			Sites: make(map[string]*siteEntry),
		}
		e.groups[name] = g
	}
	return g
}

func (e *Engine) ensureNodeLocked(g *groupState, name string, now time.Time) *nodeStats {
	ns, ok := g.Nodes[name]
	if !ok {
		ns = &nodeStats{
			Alpha:       defaultPriorAlpha,
			Beta:        defaultPriorBeta,
			LastAlive:   true,
			LastDecayAt: now,
		}
		g.Nodes[name] = ns
	}
	return ns
}

func resetGroupLocked(g *groupState, now time.Time) {
	g.Decisions = 0
	g.Failovers = 0
	g.Pinned = ""
	g.Sites = make(map[string]*siteEntry)
	freshNodes := make(map[string]*nodeStats, len(g.Members))
	for _, m := range g.Members {
		freshNodes[m] = &nodeStats{
			Alpha:       defaultPriorAlpha,
			Beta:        defaultPriorBeta,
			LastAlive:   true,
			LastDecayAt: now,
		}
	}
	g.Nodes = freshNodes
}

func buildCandidateFeatures(cand CandidateInput, ns *nodeStats, se *siteEntry, now time.Time, circuitOpen bool) CandidateFeatures {
	feat := CandidateFeatures{
		NodeName:            cand.Name,
		Alive:               cand.Alive,
		GlobalAlpha:         ns.Alpha,
		GlobalBeta:          ns.Beta,
		GlobalSamples:       ns.Samples,
		EWMATTFBMs:          ns.EWMATTFBMs,
		EWMADialMs:          ns.EWMADialMs,
		EWMAJitterMs:        ns.EWMAJitterMs,
		EWMAThroughputKBps:  ns.EWMAThroughputKBps,
		UDPTTFBMs:           ns.UDPTTFBMs,
		UDPSamples:          ns.UDPSamples,
		URLTestDelayMs:      cand.URLTestDelayMs,
		ConsecutiveFailures: ns.ConsecutiveFailures,
		ActiveConns:         ns.ActiveConns,
		CircuitOpen:         circuitOpen,
	}
	if feat.URLTestDelayMs == 0 {
		feat.URLTestDelayMs = ns.LastURLTestMs
	}
	if circuitOpen {
		feat.CooldownRemaining = ns.CircuitUntil.Sub(now)
	}
	if se != nil {
		if sn := se.Nodes[cand.Name]; sn != nil {
			decaySiteNodeLocked(sn, now)
			feat.SiteAlpha = sn.Alpha
			feat.SiteBeta = sn.Beta
			feat.SiteSamples = sn.Samples
			feat.SiteEWMATTFBMs = sn.EWMATTFBMs
			feat.SiteConsecutiveFailures = sn.ConsecutiveFailures
		}
		feat.IsSitePreferred = se.PreferredNode == cand.Name
	}
	return feat
}

func decayNodeLocked(ns *nodeStats, now time.Time) {
	if ns.LastDecayAt.IsZero() {
		ns.LastDecayAt = now
		return
	}
	elapsed := now.Sub(ns.LastDecayAt)
	if elapsed < 10*time.Second {
		return
	}
	factor := math.Pow(0.5, elapsed.Seconds()/defaultGlobalHalfLife.Seconds())
	// Pull excess evidence back toward the gentle prior while preserving floor >= prior.
	ns.Alpha = defaultPriorAlpha + math.Max(0, ns.Alpha-defaultPriorAlpha)*factor
	ns.Beta = defaultPriorBeta + math.Max(0, ns.Beta-defaultPriorBeta)*factor
	if elapsed > defaultGlobalHalfLife && ns.ConsecutiveFailures > 0 {
		ns.ConsecutiveFailures = 0
	}
	ns.LastDecayAt = now
}

func decaySiteNodeLocked(sn *siteNodeStats, now time.Time) {
	if sn.LastDecayAt.IsZero() {
		sn.LastDecayAt = now
		return
	}
	elapsed := now.Sub(sn.LastDecayAt)
	if elapsed < 15*time.Second {
		return
	}
	factor := math.Pow(0.5, elapsed.Seconds()/defaultSiteHalfLife.Seconds())
	priorA := defaultPriorAlpha * 0.5
	priorB := defaultPriorBeta * 0.5
	sn.Alpha = priorA + math.Max(0, sn.Alpha-priorA)*factor
	sn.Beta = priorB + math.Max(0, sn.Beta-priorB)*factor
	if elapsed > defaultSiteHalfLife && sn.ConsecutiveFailures > 0 {
		sn.ConsecutiveFailures = 0
	}
	sn.LastDecayAt = now
}

func recomputeSitePreferredLocked(se *siteEntry, globalNodes map[string]*nodeStats, now time.Time) {
	bestNode := ""
	bestVal := -1.0
	for name, sn := range se.Nodes {
		if sn == nil || sn.Samples == 0 {
			continue
		}
		if ns := globalNodes[name]; ns != nil && !ns.CircuitUntil.IsZero() && now.Before(ns.CircuitUntil) {
			continue
		}
		sr := sn.Alpha / math.Max(sn.Alpha+sn.Beta, 1.0)
		ttfb := sn.EWMATTFBMs
		if ttfb <= 0 {
			ttfb = 350.0
		}
		val := (100.0 / (1.0 + math.Pow(ttfb/520.0, 1.15))) * math.Pow(sr, 2.2)
		if sn.ConsecutiveFailures > 0 {
			val -= float64(sn.ConsecutiveFailures) * 20.0
		}
		if val > bestVal {
			bestVal = val
			bestNode = name
		}
	}
	if bestVal > 20.0 {
		se.PreferredNode = bestNode
	} else if se.PreferredNode != "" {
		// Clear preferred node if it became unhealthy.
		if sn := se.Nodes[se.PreferredNode]; sn == nil || sn.ConsecutiveFailures > 0 {
			se.PreferredNode = ""
		}
	}
}

func evictOldestSiteLocked(g *groupState) {
	oldestKey := ""
	var oldestTime time.Time
	for k, v := range g.Sites {
		if oldestKey == "" || v.LastUsedAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.LastUsedAt
		}
	}
	if oldestKey != "" {
		delete(g.Sites, oldestKey)
	}
}

func updateEWMA(prev, sample, alpha float64) float64 {
	if prev <= 0 {
		return sample
	}
	return (1.0-alpha)*prev + alpha*sample
}

func (e *Engine) hashSiteLocked(site string) string {
	if site == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(e.salt + ":" + site))
	return hex.EncodeToString(sum[:])[:12]
}

func randomSalt() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "egresscope"
	}
	return hex.EncodeToString(b)
}
