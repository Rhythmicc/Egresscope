package smart

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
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
	circuitTripThreshold     = 2
	earlyErrorTripThreshold  = 3
	globalFailureSoftenAfter = 2 * time.Minute
	globalFailureClearAfter  = 5 * time.Minute
	siteFailureClearAfter    = 10 * time.Minute
	earlyErrorBurstWindow    = 500 * time.Millisecond
	baselineFreshWindow      = 30 * time.Minute
	cityAnchorTTL            = 30 * time.Minute
	cityMinHoldWindow        = 10 * time.Minute
	citySwitchMargin         = 12.0
	baseCircuitCooldown      = 15 * time.Second
	maxCircuitCooldown     = 120 * time.Second
	maxSelectCandidates    = 3
	persistFlushInterval   = 60 * time.Second
	ewmaAlphaFast          = 0.28
	ewmaAlphaSlow          = 0.20
	maxEvalTTFBWindow      = 512
	persistedSchemaVersion = 3
	defaultNetworkKey      = "default"
	maxNetworkBuckets      = 12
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

// ShadowDecision captures what the baseline strategies (URLTest "最佳" and ConsistentHash "均衡")
// would have picked for the exact same request, without diverting any traffic off Smart.
type ShadowDecision struct {
	SmartNode   string
	URLTestNode string
	HashNode    string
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
	URLTestNode     string
	HashNode        string
	ThroughputOnly  bool
	Timestamp       time.Time
}

// TelemetryRecord is a desensitized event stored in a bounded ring buffer for offline evaluation/training.
type TelemetryRecord struct {
	Timestamp    time.Time `json:"timestamp"`
	Group        string    `json:"group"`
	Node         string    `json:"node"`
	SiteHash     string    `json:"siteHash"`
	Proto        string    `json:"proto"`
	DialMs       float64   `json:"dialMs"`
	TTFBMs       float64   `json:"ttfbMs"`
	Bytes        int64     `json:"bytes"`
	Outcome      Outcome   `json:"outcome"`
	Failover     int       `json:"failover"`
	URLTestNode  string    `json:"urlTestNode,omitempty"`
	HashNode     string    `json:"hashNode,omitempty"`
	EstURLTestMs float64   `json:"estUrlTestMs,omitempty"`
	EstHashMs    float64   `json:"estHashMs,omitempty"`
}

// EvalSnapshot summarizes counterfactual shadow-baseline comparison metrics (100% traffic on Smart).
type EvalSnapshot struct {
	Samples                  int64   `json:"samples"`
	SmartSuccessRate         float64 `json:"smartSuccessRate"`
	SmartAvgTTFBMs           float64 `json:"smartAvgTtfbMs"`
	SmartP50TTFBMs           float64 `json:"smartP50TtfbMs"`
	SmartP95TTFBMs           float64 `json:"smartP95TtfbMs"`
	FailoversRescued         int64   `json:"failoversRescued"`
	URLTestEvalSamples       int64   `json:"urlTestEvalSamples"`
	URLTestDisagreeRate      float64 `json:"urlTestDisagreeRate"`
	URLTestEstSuccessRate    float64 `json:"urlTestEstSuccessRate"`
	URLTestEstAvgTTFBMs      float64 `json:"urlTestEstAvgTtfbMs"`
	SavedVsURLTestMs         float64 `json:"savedVsUrlTestMs"`
	FailuresAvoidedVsURLTest float64 `json:"failuresAvoidedVsUrlTest"`
	HashEvalSamples          int64   `json:"hashEvalSamples"`
	HashDisagreeRate         float64 `json:"hashDisagreeRate"`
	HashEstSuccessRate       float64 `json:"hashEstSuccessRate"`
	HashEstAvgTTFBMs         float64 `json:"hashEstAvgTtfbMs"`
	SavedVsHashMs            float64 `json:"savedVsHashMs"`
	FailuresAvoidedVsHash    float64 `json:"failuresAvoidedVsHash"`
	BaselineCoverage         float64 `json:"baselineCoverage"`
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
	City        string  `json:"city,omitempty"`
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
	Name            string         `json:"name"`
	ActiveBest      string         `json:"activeBest"`
	ActiveCity      string         `json:"activeCity,omitempty"`
	ActiveCitySince *time.Time     `json:"activeCitySince,omitempty"`
	Pinned          string         `json:"pinned,omitempty"`
	MemberCount int            `json:"memberCount"`
	Decisions   int64          `json:"decisions"`
	Failovers   int64          `json:"failovers"`
	SiteCount   int            `json:"siteCount"`
	Evaluation  EvalSnapshot   `json:"evaluation"`
	Nodes       []NodeSnapshot `json:"nodes"`
	Sites       []SiteSnapshot `json:"sites"`
}

// StatusSnapshot is the top-level JSON payload returned by GET /api/v1/smart.
type StatusSnapshot struct {
	Algorithm      string          `json:"algorithm"`
	NetworkKey     string          `json:"networkKey,omitempty"`
	TotalDecisions int64           `json:"totalDecisions"`
	TotalFailovers int64           `json:"totalFailovers"`
	TrackedSites   int             `json:"trackedSites"`
	TelemetryCount int             `json:"telemetryCount"`
	PersistedAt    *time.Time      `json:"persistedAt,omitempty"`
	Evaluation     EvalSnapshot    `json:"evaluation"`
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
	AliveKnown          bool      `json:"aliveKnown,omitempty"`
	ConsecutiveFailures int       `json:"consecutiveFailures"`
	LastFailureAt       time.Time `json:"lastFailureAt,omitempty"`
	LastEarlyErrorAt    time.Time `json:"-"`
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
	LastFailureAt       time.Time `json:"lastFailureAt,omitempty"`
	LastDecayAt         time.Time `json:"lastDecayAt"`
	LastUsedAt          time.Time `json:"lastUsedAt"`
}

type siteEntry struct {
	PreferredNode string                    `json:"preferredNode"`
	Nodes         map[string]*siteNodeStats `json:"nodes"`
	LastUsedAt    time.Time                 `json:"lastUsedAt"`
}

type evalState struct {
	Samples                  int64     `json:"samples"`
	SmartSuccesses           int64     `json:"smartSuccesses"`
	SmartTTFBSum             float64   `json:"smartTtfbSum"`
	SmartTTFBCount           int64     `json:"smartTtfbCount"`
	SmartTTFBWindow          []float64 `json:"-"`
	FailoversRescued         int64     `json:"failoversRescued"`
	URLTestSamples           int64     `json:"urlTestSamples"`
	URLTestEvalSamples       int64     `json:"urlTestEvalSamples"`
	URLTestDisagreements     int64     `json:"urlTestDisagreements"`
	URLTestEstSuccessSum     float64   `json:"urlTestEstSuccessSum"`
	URLTestEstTTFBSum        float64   `json:"urlTestEstTtfbSum"`
	URLTestEstTTFBCount      int64     `json:"urlTestEstTtfbCount"`
	URLTestSavedTTFBSum      float64   `json:"urlTestSavedTtfbSum"`
	URLTestSavedTTFBCount    int64     `json:"urlTestSavedTtfbCount"`
	URLTestFailuresAvoided   float64   `json:"urlTestFailuresAvoided"`
	HashSamples              int64     `json:"hashSamples"`
	HashEvalSamples          int64     `json:"hashEvalSamples"`
	HashDisagreements        int64     `json:"hashDisagreements"`
	HashEstSuccessSum        float64   `json:"hashEstSuccessSum"`
	HashEstTTFBSum           float64   `json:"hashEstTtfbSum"`
	HashEstTTFBCount         int64     `json:"hashEstTtfbCount"`
	HashSavedTTFBSum         float64   `json:"hashSavedTtfbSum"`
	HashSavedTTFBCount       int64     `json:"hashSavedTtfbCount"`
	HashFailuresAvoided      float64   `json:"hashFailuresAvoided"`
	BaselineChecks           int64     `json:"baselineChecks"`
	BaselineObservedChecks   int64     `json:"baselineObservedChecks"`
}

type groupState struct {
	Members              []string              `json:"members"`
	Pinned               string                `json:"pinned,omitempty"`
	ActiveCity           string                `json:"activeCity,omitempty"`
	ActiveCitySince      time.Time             `json:"activeCitySince,omitempty"`
	ActiveCityLastUsedAt time.Time             `json:"activeCityLastUsedAt,omitempty"`
	Decisions            int64                 `json:"decisions"`
	Failovers int64                 `json:"failovers"`
	Nodes     map[string]*nodeStats `json:"nodes"`
	Sites     map[string]*siteEntry `json:"sites"`
	Eval      *evalState            `json:"eval,omitempty"`
}

type networkBucket struct {
	Groups     map[string]*groupState `json:"groups"`
	LastUsedAt time.Time              `json:"lastUsedAt"`
}

type persistedState struct {
	Version        int                       `json:"version"`
	Salt           string                    `json:"salt"`
	NetworkKey     string                    `json:"networkKey,omitempty"`
	SavedAt        time.Time                 `json:"savedAt"`
	TotalDecisions int64                     `json:"totalDecisions"`
	TotalFailovers int64                     `json:"totalFailovers"`
	Groups         map[string]*groupState    `json:"groups"`
	Networks       map[string]*networkBucket `json:"networks,omitempty"`
}

// Engine manages online smart routing state, scoring, failover tracking, telemetry, and persistence.
type Engine struct {
	mu             sync.Mutex
	statePath      string
	scorer         Scorer
	nowFn          func() time.Time
	rng            *mrand.Rand
	salt           string
	networkKey     string
	networks       map[string]*networkBucket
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
	defaultGroups := make(map[string]*groupState)
	e := &Engine{
		statePath:  strings.TrimSpace(opts.StatePath),
		scorer:     sc,
		nowFn:      nowFn,
		rng:        mrand.New(mrand.NewSource(seed)),
		salt:       randomSalt(),
		networkKey: defaultNetworkKey,
		networks: map[string]*networkBucket{
			defaultNetworkKey: {Groups: defaultGroups, LastUsedAt: nowFn().UTC()},
		},
		groups:    defaultGroups,
		telemetry: make([]TelemetryRecord, 0, 256),
		stopCh:    make(chan struct{}),
	}
	if e.statePath != "" {
		e.loadFromDisk()
		go e.flushLoop()
	}
	return e
}

// NetworkKey returns the currently active physical network bucket key.
func (e *Engine) NetworkKey() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.networkKey == "" {
		return defaultNetworkKey
	}
	return e.networkKey
}

// SetNetworkKey switches smart routing posteriors to the bucket for the given physical network.
// When unchanged, transient circuit cooldowns are cleared so reconnecting the same network probes cleanly.
// Returns true when the active bucket changed.
func (e *Engine) SetNetworkKey(rawKey string) bool {
	key := strings.TrimSpace(rawKey)
	if key == "" {
		key = defaultNetworkKey
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.nowFn().UTC()
	if e.networkKey == "" {
		e.networkKey = defaultNetworkKey
	}
	if e.networks == nil {
		e.networks = make(map[string]*networkBucket)
	}
	if e.networkKey == key {
		clearTransientCircuitsLocked(e.groups)
		if b := e.networks[key]; b != nil {
			b.LastUsedAt = now
		}
		return false
	}

	prevGroups := e.groups
	e.networks[e.networkKey] = &networkBucket{
		Groups:     prevGroups,
		LastUsedAt: now,
	}

	target := e.networks[key]
	if target == nil || target.Groups == nil {
		target = &networkBucket{
			Groups:     make(map[string]*groupState),
			LastUsedAt: now,
		}
		e.networks[key] = target
	} else {
		target.LastUsedAt = now
	}

	e.networkKey = key
	e.groups = target.Groups
	syncGroupMembersIntoBucketLocked(e.groups, prevGroups, now)
	clearTransientCircuitsLocked(e.groups)
	evictOldestNetworkBucketLocked(e.networks, key)
	e.dirty = true
	return true
}

func clearTransientCircuitsLocked(groups map[string]*groupState) {
	for _, g := range groups {
		if g == nil {
			continue
		}
		for _, ns := range g.Nodes {
			if ns == nil {
				continue
			}
			ns.ActiveConns = 0
			ns.HalfOpenInFlight = false
			ns.CircuitUntil = time.Time{}
			ns.TripCount = 0
		}
	}
}

func syncGroupMembersIntoBucketLocked(dst, src map[string]*groupState, now time.Time) {
	for gName, sg := range src {
		if sg == nil {
			continue
		}
		dg := dst[gName]
		if dg == nil {
			dg = &groupState{
				Nodes: make(map[string]*nodeStats),
				Sites: make(map[string]*siteEntry),
			}
			dst[gName] = dg
		}
		if dg.Nodes == nil {
			dg.Nodes = make(map[string]*nodeStats)
		}
		if dg.Sites == nil {
			dg.Sites = make(map[string]*siteEntry)
		}
		if len(sg.Members) > 0 {
			dg.Members = append([]string(nil), sg.Members...)
			memberSet := make(map[string]bool, len(sg.Members))
			for _, m := range sg.Members {
				memberSet[m] = true
				if dg.Nodes[m] == nil {
					dg.Nodes[m] = &nodeStats{
						Alpha:       defaultPriorAlpha,
						Beta:        defaultPriorBeta,
						LastAlive:   true,
						LastDecayAt: now,
					}
				}
			}
			for n := range dg.Nodes {
				if !memberSet[n] {
					delete(dg.Nodes, n)
				}
			}
			if dg.Pinned != "" && !memberSet[dg.Pinned] {
				dg.Pinned = ""
			}
		}
		if sg.Pinned != "" && dg.Pinned == "" {
			dg.Pinned = sg.Pinned
		}
	}
}

func evictOldestNetworkBucketLocked(networks map[string]*networkBucket, activeKey string) {
	for len(networks) > maxNetworkBuckets {
		oldestKey := ""
		var oldestTime time.Time
		for k, b := range networks {
			if k == activeKey {
				continue
			}
			var t time.Time
			if b != nil {
				t = b.LastUsedAt
			}
			if oldestKey == "" || t.Before(oldestTime) {
				oldestKey = k
				oldestTime = t
			}
		}
		if oldestKey == "" {
			return
		}
		delete(networks, oldestKey)
	}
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

// SyncCandidates refreshes live health-check status (alive/dead and URLTest delay) for a group's members.
func (e *Engine) SyncCandidates(groupName string, candidates []CandidateInput) {
	if groupName == "" || len(candidates) == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.nowFn()
	g := e.ensureGroupLocked(groupName)
	for _, cand := range candidates {
		name := strings.TrimSpace(cand.Name)
		if name == "" {
			continue
		}
		ns := e.ensureNodeLocked(g, name, now)
		ns.AliveKnown = true
		ns.LastAlive = cand.Alive
		if cand.Alive && cand.URLTestDelayMs > 0 && cand.URLTestDelayMs < 0xffff {
			ns.LastURLTestMs = cand.URLTestDelayMs
		} else if !cand.Alive {
			ns.LastURLTestMs = 0
		}
	}
}

// SetPinned records or clears a manual node pin for a smart group.
func (e *Engine) SetPinned(groupName, node string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g := e.ensureGroupLocked(groupName)
	trimmed := strings.TrimSpace(node)
	g.Pinned = trimmed
	if trimmed != "" {
		if c := ExtractNodeCity(trimmed); c != "" {
			now := e.nowFn()
			g.ActiveCity = c
			g.ActiveCitySince = now
			g.ActiveCityLastUsedAt = now
		}
	}
	e.dirty = true
}

// SelectOrdered ranks candidate nodes for a request and returns up to 3 choices (primary + backups for Fast Failover).
func (e *Engine) SelectOrdered(groupName string, candidates []CandidateInput, req RequestContext, pinned string) []Selection {
	sels, _ := e.SelectWithShadow(groupName, candidates, req, pinned)
	return sels
}

// SelectWithShadow ranks candidate nodes for Smart routing while simultaneously computing
// counterfactual shadow baseline picks (URLTest "最佳" and ConsistentHash "均衡") without diverting traffic.
func (e *Engine) SelectWithShadow(groupName string, candidates []CandidateInput, req RequestContext, pinned string) ([]Selection, ShadowDecision) {
	if len(candidates) == 0 {
		return nil, ShadowDecision{}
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

	activeCity := e.resolveActiveCityLocked(g, candidates, now, pinned, true)

	healthy := make([]Selection, 0, len(candidates))
	tripped := make([]Selection, 0, len(candidates))
	var pinnedSel *Selection

	for _, cand := range candidates {
		ns := e.ensureNodeLocked(g, cand.Name, now)
		decayNodeLocked(ns, now)
		ns.AliveKnown = true
		ns.LastAlive = cand.Alive
		if cand.Alive && cand.URLTestDelayMs > 0 && cand.URLTestDelayMs < 0xffff {
			ns.LastURLTestMs = cand.URLTestDelayMs
		} else if !cand.Alive {
			ns.LastURLTestMs = 0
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
		if activeCity != "" {
			feat.City = ExtractNodeCity(cand.Name)
			feat.ActiveCity = activeCity
			feat.IsActiveCity = feat.City == activeCity
		}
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
		if circuitOpen || (!cand.Alive && !halfOpen) {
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

	hashKey := req.Site
	if hashKey == "" {
		hashKey = req.Proto
	}
	shadow := ShadowDecision{
		URLTestNode: pickURLTestBaseline(candidates),
		HashNode:    pickHashBaseline(candidates, hashKey),
	}
	if len(ordered) > 0 {
		shadow.SmartNode = ordered[0].Node
	}

	g.Decisions++
	e.totalDecisions++
	return ordered, shadow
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
	activeCity := e.resolveActiveCityLocked(g, candidates, now, pinned, false)
	bestName := candidates[0].Name
	bestRank := -1e9
	for _, cand := range candidates {
		ns := e.ensureNodeLocked(g, cand.Name, now)
		decayNodeLocked(ns, now)
		circuitOpen := !ns.CircuitUntil.IsZero() && now.Before(ns.CircuitUntil)
		feat := buildCandidateFeatures(cand, ns, nil, now, circuitOpen)
		if activeCity != "" {
			feat.City = ExtractNodeCity(cand.Name)
			feat.ActiveCity = activeCity
			feat.IsActiveCity = feat.City == activeCity
		}
		res := e.scorer.Score(RequestContext{Proto: "tcp", Now: now}, feat, nil)
		if res.RankScore > bestRank {
			bestRank = res.RankScore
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

	// Secondary post-close throughput-only updates refine sustained bandwidth without double-counting decisions.
	if obs.ThroughputOnly {
		if obs.Outcome == OutcomeSuccess && obs.BytesRead >= 32*1024 && obs.DurationMs >= 50 {
			kbps := (float64(obs.BytesRead) / 1024.0) / (obs.DurationMs / 1000.0)
			if kbps > 0 && kbps < 1024*1024 {
				ns.EWMAThroughputKBps = updateEWMA(ns.EWMAThroughputKBps, kbps, ewmaAlphaSlow)
				ns.LastUpdatedAt = now
				e.dirty = true
			}
		}
		return
	}

	// Compute counterfactual shadow-baseline evaluation BEFORE mutating node posteriors with obs.
	estURLTestMs, estHashMs := recordShadowEvalLocked(g, obs, now)

	ns.Samples++
	ns.LastUpdatedAt = now
	ns.HalfOpenInFlight = false

	isSuccess := obs.Outcome == OutcomeSuccess
	if isSuccess {
		ns.Alpha += 1.0
		ns.ConsecutiveFailures = 0
		ns.TripCount = 0
		ns.CircuitUntil = time.Time{}
		ns.AliveKnown = true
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
		// Differentiate hard failures (dial_fail/timeout) from softer early resets/UDP errors,
		// and debounce simultaneous early_error bursts on the same node (e.g. Happy Eyeballs/RSTs).
		penalty := 1.5
		tripThreshold := circuitTripThreshold
		isBurstEarlyError := false
		switch obs.Outcome {
		case OutcomeEarlyError:
			penalty = 0.6
			tripThreshold = earlyErrorTripThreshold
			if !ns.LastEarlyErrorAt.IsZero() && now.Sub(ns.LastEarlyErrorAt) < earlyErrorBurstWindow {
				isBurstEarlyError = true
				penalty = 0.15
			}
			ns.LastEarlyErrorAt = now
		case OutcomeUDPError:
			penalty = 0.8
		}
		ns.Beta += penalty
		if !isBurstEarlyError {
			ns.ConsecutiveFailures++
			ns.LastFailureAt = now
		}
		if obs.Outcome == OutcomeDialFail {
			ns.AliveKnown = true
			ns.LastAlive = false
		}
		if ns.ConsecutiveFailures >= tripThreshold {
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
			sitePenalty := 1.5
			if obs.Outcome == OutcomeEarlyError {
				sitePenalty = 1.0
			}
			sn.Beta += sitePenalty
			sn.ConsecutiveFailures++
			sn.LastFailureAt = now
		}
		recomputeSitePreferredLocked(se, g.Nodes, now)
	}

	// Append desensitized telemetry record to ring buffer.
	rec := TelemetryRecord{
		Timestamp:    now.UTC(),
		Group:        obs.Group,
		Node:         obs.Node,
		SiteHash:     e.hashSiteLocked(obs.Site),
		Proto:        obs.Proto,
		DialMs:       math.Round(obs.DialMs*10) / 10,
		TTFBMs:       math.Round(obs.TTFBMs*10) / 10,
		Bytes:        obs.BytesRead + obs.BytesWritten,
		Outcome:      obs.Outcome,
		Failover:     obs.FailoverAttempt,
		URLTestNode:  obs.URLTestNode,
		HashNode:     obs.HashNode,
		EstURLTestMs: math.Round(estURLTestMs*10) / 10,
		EstHashMs:    math.Round(estHashMs*10) / 10,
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
	globalEval := &evalState{}
	groups := make([]GroupSnapshot, 0, len(groupNames))
	for _, name := range groupNames {
		g := e.groups[name]
		totalSites += len(g.Sites)
		mergeEvalState(globalEval, g.Eval)

		memberList := g.Members
		if len(memberList) == 0 {
			memberList = make([]string, 0, len(g.Nodes))
			for n := range g.Nodes {
				memberList = append(memberList, n)
			}
			sort.Strings(memberList)
		}

		memberCands := make([]CandidateInput, 0, len(memberList))
		for _, nodeName := range memberList {
			ns := e.ensureNodeLocked(g, nodeName, now)
			decayNodeLocked(ns, now)
			alive := true
			if ns.AliveKnown {
				alive = ns.LastAlive
			}
			urlTestMs := ns.LastURLTestMs
			if !alive {
				urlTestMs = 0
			}
			memberCands = append(memberCands, CandidateInput{
				Name:           nodeName,
				Alive:          alive,
				URLTestDelayMs: urlTestMs,
			})
		}
		activeCity := e.resolveActiveCityLocked(g, memberCands, now, g.Pinned, false)

		nodeSnaps := make([]NodeSnapshot, 0, len(memberList))
		bestRankName := ""
		bestRankVal := -1e9
		for _, cand := range memberCands {
			nodeName := cand.Name
			ns := e.ensureNodeLocked(g, nodeName, now)
			circuitOpen := !ns.CircuitUntil.IsZero() && now.Before(ns.CircuitUntil)
			cooldownSec := 0
			if circuitOpen {
				cooldownSec = int(math.Ceil(ns.CircuitUntil.Sub(now).Seconds()))
			}
			city := ExtractNodeCity(nodeName)
			feat := buildCandidateFeatures(cand, ns, nil, now, circuitOpen)
			if activeCity != "" {
				feat.City = city
				feat.ActiveCity = activeCity
				feat.IsActiveCity = city == activeCity
			}
			res := e.scorer.Score(RequestContext{Proto: "tcp", Now: now}, feat, nil)
			sr := ns.Alpha / math.Max(ns.Alpha+ns.Beta, 1.0)
			if g.Pinned == nodeName {
				res.Reason = "手动固定"
			}
			if g.Pinned == nodeName {
				bestRankName = nodeName
				bestRankVal = 1e9
			} else if res.RankScore > bestRankVal {
				bestRankVal = res.RankScore
				bestRankName = nodeName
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
				City:        city,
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

		activeBest := bestRankName
		if activeBest == "" && len(nodeSnaps) > 0 {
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

		var activeCitySince *time.Time
		if activeCity != "" && !g.ActiveCitySince.IsZero() && g.ActiveCity == activeCity {
			t := g.ActiveCitySince.UTC()
			activeCitySince = &t
		}

		groups = append(groups, GroupSnapshot{
			Name:            name,
			ActiveBest:      activeBest,
			ActiveCity:      activeCity,
			ActiveCitySince: activeCitySince,
			Pinned:          g.Pinned,
			MemberCount:     len(nodeSnaps),
			Decisions:       g.Decisions,
			Failovers:       g.Failovers,
			SiteCount:       len(g.Sites),
			Evaluation:      buildEvalSnapshot(g.Eval),
			Nodes:           nodeSnaps,
			Sites:           siteSnaps,
		})
	}

	var persistedCopy *time.Time
	if e.persistedAt != nil {
		t := e.persistedAt.UTC()
		persistedCopy = &t
	}

	return StatusSnapshot{
		Algorithm:      e.scorer.Name(),
		NetworkKey:     e.networkKey,
		TotalDecisions: e.totalDecisions,
		TotalFailovers: e.totalFailovers,
		TrackedSites:   totalSites,
		TelemetryCount: len(e.telemetry),
		PersistedAt:    persistedCopy,
		Evaluation:     buildEvalSnapshot(globalEval),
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

// ExportTelemetryJSONL serializes all buffered desensitized telemetry records as newline-delimited JSON (JSONL).
func (e *Engine) ExportTelemetryJSONL() []byte {
	records := e.ExportTelemetry()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, rec := range records {
		_ = enc.Encode(rec)
	}
	return buf.Bytes()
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
	if e.networkKey == "" {
		e.networkKey = defaultNetworkKey
	}
	if e.networks == nil {
		e.networks = make(map[string]*networkBucket)
	}
	e.networks[e.networkKey] = &networkBucket{
		Groups:     e.groups,
		LastUsedAt: now,
	}
	payload := persistedState{
		Version:        persistedSchemaVersion,
		Salt:           e.salt,
		NetworkKey:     e.networkKey,
		SavedAt:        now,
		TotalDecisions: e.totalDecisions,
		TotalFailovers: e.totalFailovers,
		Groups:         e.groups,
		Networks:       e.networks,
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

func sanitizeGroupsMap(src map[string]*groupState) map[string]*groupState {
	out := make(map[string]*groupState, len(src))
	for gName, g := range src {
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
		out[gName] = g
	}
	return out
}

func (e *Engine) loadFromDisk() {
	raw, err := os.ReadFile(e.statePath)
	if err != nil || len(raw) == 0 {
		return
	}
	var loaded persistedState
	if err := json.Unmarshal(raw, &loaded); err != nil || (loaded.Version != 1 && loaded.Version != 2 && loaded.Version != persistedSchemaVersion) {
		return
	}
	if loaded.Salt != "" {
		e.salt = loaded.Salt
	}
	e.totalDecisions = loaded.TotalDecisions
	e.totalFailovers = loaded.TotalFailovers
	now := e.nowFn().UTC()
	if loaded.Version == persistedSchemaVersion && len(loaded.Networks) > 0 {
		e.networks = make(map[string]*networkBucket, len(loaded.Networks))
		for k, b := range loaded.Networks {
			if b == nil {
				continue
			}
			ts := b.LastUsedAt
			if ts.IsZero() {
				ts = now
			}
			e.networks[k] = &networkBucket{
				Groups:     sanitizeGroupsMap(b.Groups),
				LastUsedAt: ts,
			}
		}
		key := strings.TrimSpace(loaded.NetworkKey)
		if key == "" {
			key = defaultNetworkKey
		}
		if e.networks[key] == nil {
			e.networks[key] = &networkBucket{
				Groups:     sanitizeGroupsMap(loaded.Groups),
				LastUsedAt: now,
			}
		}
		e.networkKey = key
		e.groups = e.networks[key].Groups
	} else {
		// Migrate v1/v2 flat Groups into the default network bucket.
		sanitized := sanitizeGroupsMap(loaded.Groups)
		e.networkKey = defaultNetworkKey
		e.groups = sanitized
		e.networks = map[string]*networkBucket{
			defaultNetworkKey: {Groups: sanitized, LastUsedAt: now},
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
	g.ActiveCity = ""
	g.ActiveCitySince = time.Time{}
	g.ActiveCityLastUsedAt = time.Time{}
	g.Eval = nil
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

func (e *Engine) resolveActiveCityLocked(g *groupState, candidates []CandidateInput, now time.Time, pinned string, mutate bool) string {
	type cityAgg struct {
		bestQuality          float64
		bestVerifiedQuality  float64
		healthyCount         int
		verifiedHealthyCount int
		aliveCount           int
	}
	stats := make(map[string]*cityAgg)
	for _, cand := range candidates {
		city := ExtractNodeCity(cand.Name)
		if city == "" {
			continue
		}
		ns := e.ensureNodeLocked(g, cand.Name, now)
		decayNodeLocked(ns, now)
		circuitOpen := !ns.CircuitUntil.IsZero() && now.Before(ns.CircuitUntil)
		feat := buildCandidateFeatures(cand, ns, nil, now, circuitOpen)
		res := e.scorer.Score(RequestContext{Proto: "tcp", Now: now}, feat, nil)
		agg := stats[city]
		if agg == nil {
			agg = &cityAgg{bestQuality: -1, bestVerifiedQuality: -1}
			stats[city] = agg
		}
		if cand.Alive {
			agg.aliveCount++
		}
		if cand.Alive && !circuitOpen && ns.ConsecutiveFailures < 2 {
			agg.healthyCount++
		}
		hasVerifiedHealth := cand.URLTestDelayMs > 0 || ns.LastURLTestMs > 0 || ns.Alpha > defaultPriorAlpha+0.5
		if cand.Alive && !circuitOpen && ns.ConsecutiveFailures == 0 && hasVerifiedHealth {
			agg.verifiedHealthyCount++
			if res.Quality > agg.bestVerifiedQuality {
				agg.bestVerifiedQuality = res.Quality
			}
		}
		if res.Quality > agg.bestQuality {
			agg.bestQuality = res.Quality
		}
	}
	// City anchoring only activates for groups spanning 2+ distinct cities.
	if len(stats) < 2 {
		return ""
	}
	if pinned != "" {
		if pc := ExtractNodeCity(pinned); pc != "" {
			if mutate && g.ActiveCity != pc {
				g.ActiveCity = pc
				g.ActiveCitySince = now
				e.dirty = true
			}
			if mutate {
				g.ActiveCityLastUsedAt = now
			}
			return pc
		}
	}

	bestVerifiedCity := ""
	bestVerifiedQ := -1.0
	for city, agg := range stats {
		if agg.verifiedHealthyCount > 0 && (agg.bestVerifiedQuality > bestVerifiedQ || (agg.bestVerifiedQuality == bestVerifiedQ && city < bestVerifiedCity)) {
			bestVerifiedQ = agg.bestVerifiedQuality
			bestVerifiedCity = city
		}
	}

	// Do not anchor onto an unverified cold-start city; wait until health checks or real traffic confirm a healthy city.
	if bestVerifiedCity == "" {
		if g.ActiveCity != "" && (stats[g.ActiveCity] == nil || stats[g.ActiveCity].healthyCount == 0) {
			if mutate {
				g.ActiveCity = ""
				g.ActiveCitySince = time.Time{}
				g.ActiveCityLastUsedAt = time.Time{}
				e.dirty = true
			}
			return ""
		}
		if g.ActiveCity != "" && !g.ActiveCityLastUsedAt.IsZero() && now.Sub(g.ActiveCityLastUsedAt) > cityAnchorTTL {
			if mutate {
				g.ActiveCity = ""
				g.ActiveCitySince = time.Time{}
				g.ActiveCityLastUsedAt = time.Time{}
				e.dirty = true
			}
			return ""
		}
		return g.ActiveCity
	}

	active := g.ActiveCity
	expired := active == "" ||
		stats[active] == nil ||
		stats[active].healthyCount == 0 ||
		(!g.ActiveCityLastUsedAt.IsZero() && now.Sub(g.ActiveCityLastUsedAt) > cityAnchorTTL)

	switch {
	case expired:
		active = bestVerifiedCity
		if mutate {
			g.ActiveCity = active
			g.ActiveCitySince = now
			e.dirty = true
		}
	case bestVerifiedCity != active &&
		!g.ActiveCitySince.IsZero() &&
		now.Sub(g.ActiveCitySince) >= cityMinHoldWindow &&
		stats[bestVerifiedCity].bestVerifiedQuality >= stats[active].bestQuality+citySwitchMargin:
		active = bestVerifiedCity
		if mutate {
			g.ActiveCity = active
			g.ActiveCitySince = now
			e.dirty = true
		}
	}
	if mutate && active != "" {
		g.ActiveCityLastUsedAt = now
	}
	return active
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
	if cand.Alive && feat.URLTestDelayMs == 0 {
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
	// Decay/clear ConsecutiveFailures by elapsed time since the actual failure, NOT LastDecayAt,
	// because continuous traffic refreshes LastDecayAt every 10s.
	if ns.ConsecutiveFailures > 0 {
		ref := ns.LastFailureAt
		if ref.IsZero() {
			ref = ns.LastUpdatedAt
		}
		if ref.IsZero() {
			ref = ns.LastDecayAt
		}
		if !ref.IsZero() {
			sinceFail := now.Sub(ref)
			if sinceFail >= globalFailureClearAfter {
				ns.ConsecutiveFailures = 0
				ns.TripCount = 0
			} else if sinceFail >= globalFailureSoftenAfter && ns.ConsecutiveFailures > 1 {
				ns.ConsecutiveFailures = 1
			}
		}
	}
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
	ns.LastDecayAt = now
}

func decaySiteNodeLocked(sn *siteNodeStats, now time.Time) {
	if sn.ConsecutiveFailures > 0 {
		ref := sn.LastFailureAt
		if ref.IsZero() {
			ref = sn.LastUsedAt
		}
		if ref.IsZero() {
			ref = sn.LastDecayAt
		}
		if !ref.IsZero() && now.Sub(ref) >= siteFailureClearAfter {
			sn.ConsecutiveFailures = 0
		}
	}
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

func pickURLTestBaseline(candidates []CandidateInput) string {
	if len(candidates) == 0 {
		return ""
	}
	bestAlive := ""
	bestAliveDelay := uint16(0xffff)
	firstAlive := ""
	bestAny := ""
	bestAnyDelay := uint16(0xffff)

	for _, c := range candidates {
		delayValid := c.URLTestDelayMs > 0 && c.URLTestDelayMs < 0xffff
		if c.Alive {
			if firstAlive == "" {
				firstAlive = c.Name
			}
			if delayValid && c.URLTestDelayMs < bestAliveDelay {
				bestAliveDelay = c.URLTestDelayMs
				bestAlive = c.Name
			}
		}
		if delayValid && c.URLTestDelayMs < bestAnyDelay {
			bestAnyDelay = c.URLTestDelayMs
			bestAny = c.Name
		}
	}
	switch {
	case bestAlive != "":
		return bestAlive
	case firstAlive != "":
		return firstAlive
	case bestAny != "":
		return bestAny
	default:
		return candidates[0].Name
	}
}

func pickHashBaseline(candidates []CandidateInput, key string) string {
	if len(candidates) == 0 {
		return ""
	}
	pool := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if c.Alive {
			pool = append(pool, c.Name)
		}
	}
	if len(pool) == 0 {
		for _, c := range candidates {
			pool = append(pool, c.Name)
		}
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	idx := int(h.Sum64() % uint64(len(pool)))
	return pool[idx]
}

func estimateBaselineLocked(g *groupState, baseNode, site string, now time.Time) (estSuccess float64, estTTFB float64, observed bool) {
	ns := g.Nodes[baseNode]
	if ns == nil {
		return defaultPriorAlpha / (defaultPriorAlpha + defaultPriorBeta), 420.0, false
	}
	decayNodeLocked(ns, now)
	gAlpha := math.Max(1.0, ns.Alpha)
	gBeta := math.Max(0.5, ns.Beta)
	estSuccess = gAlpha / (gAlpha + gBeta)

	var globalLatency float64
	urlDelay := 0.0
	if ns.LastURLTestMs > 0 && ns.LastURLTestMs < 0xffff {
		urlDelay = float64(ns.LastURLTestMs)
	}
	switch {
	case ns.EWMATTFBMs > 0 && urlDelay > 0:
		pw := 1.0 / (1.0 + float64(ns.Samples)/3.0)
		globalLatency = pw*urlDelay + (1.0-pw)*ns.EWMATTFBMs
	case ns.EWMATTFBMs > 0:
		globalLatency = ns.EWMATTFBMs
	case urlDelay > 0:
		globalLatency = urlDelay * 1.15
	default:
		globalLatency = 420.0
	}
	estTTFB = globalLatency
	observed = ns.Samples > 0 &&
		!ns.LastUpdatedAt.IsZero() &&
		now.Sub(ns.LastUpdatedAt) <= baselineFreshWindow &&
		(ns.Alpha+ns.Beta) >= (defaultPriorAlpha+defaultPriorBeta+0.5)

	if site != "" {
		if se := g.Sites[site]; se != nil {
			if sn := se.Nodes[baseNode]; sn != nil && sn.Samples > 0 {
				decaySiteNodeLocked(sn, now)
				if !sn.LastUsedAt.IsZero() && now.Sub(sn.LastUsedAt) <= baselineFreshWindow {
					sAlpha := math.Max(1.0, sn.Alpha)
					sBeta := math.Max(0.5, sn.Beta)
					sw := float64(sn.Samples) / (float64(sn.Samples) + 3.0)
					estSuccess = (1.0-sw)*estSuccess + sw*(sAlpha/(sAlpha+sBeta))
					if sn.EWMATTFBMs > 0 {
						lw := float64(sn.Samples) / (float64(sn.Samples) + 2.5)
						estTTFB = (1.0-lw)*estTTFB + lw*sn.EWMATTFBMs
					}
					observed = true
				}
			}
		}
	}

	if !ns.CircuitUntil.IsZero() && now.Before(ns.CircuitUntil) {
		estSuccess *= 0.35
	}
	return clamp(estSuccess, 0.05, 0.999), estTTFB, observed
}

func recordShadowEvalLocked(g *groupState, obs Observation, now time.Time) (estURLTestMs float64, estHashMs float64) {
	if g.Eval == nil {
		g.Eval = &evalState{}
	}
	ev := g.Eval
	ev.Samples++
	actualSuccess := 0.0
	if obs.Outcome == OutcomeSuccess {
		actualSuccess = 1.0
		ev.SmartSuccesses++
		if obs.FailoverAttempt > 0 {
			ev.FailoversRescued++
		}
		if obs.TTFBMs > 0 {
			ev.SmartTTFBSum += obs.TTFBMs
			ev.SmartTTFBCount++
			if len(ev.SmartTTFBWindow) >= maxEvalTTFBWindow {
				copy(ev.SmartTTFBWindow, ev.SmartTTFBWindow[1:])
				ev.SmartTTFBWindow[len(ev.SmartTTFBWindow)-1] = obs.TTFBMs
			} else {
				ev.SmartTTFBWindow = append(ev.SmartTTFBWindow, obs.TTFBMs)
			}
		}
	}

	if obs.URLTestNode != "" {
		ev.URLTestSamples++
		if obs.URLTestNode == obs.Node {
			ev.URLTestEvalSamples++
			ev.URLTestEstSuccessSum += actualSuccess
			if obs.Outcome == OutcomeSuccess && obs.TTFBMs > 0 {
				ev.URLTestEstTTFBSum += obs.TTFBMs
				ev.URLTestEstTTFBCount++
				ev.URLTestSavedTTFBCount++
				estURLTestMs = obs.TTFBMs
			}
		} else {
			ev.URLTestDisagreements++
			ev.BaselineChecks++
			estSucc, estLat, observed := estimateBaselineLocked(g, obs.URLTestNode, obs.Site, now)
			if observed {
				ev.BaselineObservedChecks++
				ev.URLTestEvalSamples++
				ev.URLTestEstSuccessSum += estSucc
				ev.URLTestFailuresAvoided += actualSuccess - estSucc
				if estLat > 0 {
					ev.URLTestEstTTFBSum += estLat
					ev.URLTestEstTTFBCount++
					estURLTestMs = estLat
					if obs.Outcome == OutcomeSuccess && obs.TTFBMs > 0 {
						ev.URLTestSavedTTFBSum += estLat - obs.TTFBMs
						ev.URLTestSavedTTFBCount++
					}
				}
			}
		}
	}

	if obs.HashNode != "" {
		ev.HashSamples++
		if obs.HashNode == obs.Node {
			ev.HashEvalSamples++
			ev.HashEstSuccessSum += actualSuccess
			if obs.Outcome == OutcomeSuccess && obs.TTFBMs > 0 {
				ev.HashEstTTFBSum += obs.TTFBMs
				ev.HashEstTTFBCount++
				ev.HashSavedTTFBCount++
				estHashMs = obs.TTFBMs
			}
		} else {
			ev.HashDisagreements++
			ev.BaselineChecks++
			estSucc, estLat, observed := estimateBaselineLocked(g, obs.HashNode, obs.Site, now)
			if observed {
				ev.BaselineObservedChecks++
				ev.HashEvalSamples++
				ev.HashEstSuccessSum += estSucc
				ev.HashFailuresAvoided += actualSuccess - estSucc
				if estLat > 0 {
					ev.HashEstTTFBSum += estLat
					ev.HashEstTTFBCount++
					estHashMs = estLat
					if obs.Outcome == OutcomeSuccess && obs.TTFBMs > 0 {
						ev.HashSavedTTFBSum += estLat - obs.TTFBMs
						ev.HashSavedTTFBCount++
					}
				}
			}
		}
	}

	return estURLTestMs, estHashMs
}

func mergeEvalState(dst, src *evalState) {
	if dst == nil || src == nil {
		return
	}
	dst.Samples += src.Samples
	dst.SmartSuccesses += src.SmartSuccesses
	dst.SmartTTFBSum += src.SmartTTFBSum
	dst.SmartTTFBCount += src.SmartTTFBCount
	dst.SmartTTFBWindow = append(dst.SmartTTFBWindow, src.SmartTTFBWindow...)
	dst.FailoversRescued += src.FailoversRescued
	dst.URLTestSamples += src.URLTestSamples
	dst.URLTestEvalSamples += src.URLTestEvalSamples
	dst.URLTestDisagreements += src.URLTestDisagreements
	dst.URLTestEstSuccessSum += src.URLTestEstSuccessSum
	dst.URLTestEstTTFBSum += src.URLTestEstTTFBSum
	dst.URLTestEstTTFBCount += src.URLTestEstTTFBCount
	dst.URLTestSavedTTFBSum += src.URLTestSavedTTFBSum
	dst.URLTestSavedTTFBCount += src.URLTestSavedTTFBCount
	dst.URLTestFailuresAvoided += src.URLTestFailuresAvoided
	dst.HashSamples += src.HashSamples
	dst.HashEvalSamples += src.HashEvalSamples
	dst.HashDisagreements += src.HashDisagreements
	dst.HashEstSuccessSum += src.HashEstSuccessSum
	dst.HashEstTTFBSum += src.HashEstTTFBSum
	dst.HashEstTTFBCount += src.HashEstTTFBCount
	dst.HashSavedTTFBSum += src.HashSavedTTFBSum
	dst.HashSavedTTFBCount += src.HashSavedTTFBCount
	dst.HashFailuresAvoided += src.HashFailuresAvoided
	dst.BaselineChecks += src.BaselineChecks
	dst.BaselineObservedChecks += src.BaselineObservedChecks
}

func buildEvalSnapshot(ev *evalState) EvalSnapshot {
	if ev == nil || ev.Samples == 0 {
		return EvalSnapshot{}
	}
	round1 := func(v float64) float64 { return math.Round(v*10) / 10 }
	snap := EvalSnapshot{
		Samples:                  ev.Samples,
		SmartSuccessRate:         round1(float64(ev.SmartSuccesses) * 100.0 / float64(ev.Samples)),
		FailoversRescued:         ev.FailoversRescued,
		FailuresAvoidedVsURLTest: round1(ev.URLTestFailuresAvoided),
		FailuresAvoidedVsHash:    round1(ev.HashFailuresAvoided),
	}
	if ev.SmartTTFBCount > 0 {
		snap.SmartAvgTTFBMs = round1(ev.SmartTTFBSum / float64(ev.SmartTTFBCount))
	}
	if len(ev.SmartTTFBWindow) > 0 {
		sorted := make([]float64, len(ev.SmartTTFBWindow))
		copy(sorted, ev.SmartTTFBWindow)
		sort.Float64s(sorted)
		snap.SmartP50TTFBMs = round1(percentileSorted(sorted, 0.50))
		snap.SmartP95TTFBMs = round1(percentileSorted(sorted, 0.95))
	}
	if ev.URLTestSamples > 0 {
		snap.URLTestDisagreeRate = round1(float64(ev.URLTestDisagreements) * 100.0 / float64(ev.URLTestSamples))
	}
	snap.URLTestEvalSamples = ev.URLTestEvalSamples
	if ev.URLTestEvalSamples > 0 {
		snap.URLTestEstSuccessRate = round1(ev.URLTestEstSuccessSum * 100.0 / float64(ev.URLTestEvalSamples))
	}
	if ev.URLTestEstTTFBCount > 0 {
		snap.URLTestEstAvgTTFBMs = round1(ev.URLTestEstTTFBSum / float64(ev.URLTestEstTTFBCount))
	}
	if ev.URLTestSavedTTFBCount > 0 {
		snap.SavedVsURLTestMs = round1(ev.URLTestSavedTTFBSum / float64(ev.URLTestSavedTTFBCount))
	}
	if ev.HashSamples > 0 {
		snap.HashDisagreeRate = round1(float64(ev.HashDisagreements) * 100.0 / float64(ev.HashSamples))
	}
	snap.HashEvalSamples = ev.HashEvalSamples
	if ev.HashEvalSamples > 0 {
		snap.HashEstSuccessRate = round1(ev.HashEstSuccessSum * 100.0 / float64(ev.HashEvalSamples))
	}
	if ev.HashEstTTFBCount > 0 {
		snap.HashEstAvgTTFBMs = round1(ev.HashEstTTFBSum / float64(ev.HashEstTTFBCount))
	}
	if ev.HashSavedTTFBCount > 0 {
		snap.SavedVsHashMs = round1(ev.HashSavedTTFBSum / float64(ev.HashSavedTTFBCount))
	}
	if ev.BaselineChecks > 0 {
		snap.BaselineCoverage = round1(float64(ev.BaselineObservedChecks) * 100.0 / float64(ev.BaselineChecks))
	} else {
		snap.BaselineCoverage = 100.0
	}
	return snap
}

func percentileSorted(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	idx := p * float64(len(sorted)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return sorted[lo]
	}
	frac := idx - float64(lo)
	return sorted[lo]*(1.0-frac) + sorted[hi]*frac
}
