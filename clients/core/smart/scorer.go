package smart

import (
	"math"
	"math/rand"
	"time"
)

// RequestContext describes the routing context for a single connection decision.
type RequestContext struct {
	Site  string
	Proto string // "tcp" or "udp"
	Now   time.Time
}

// CandidateFeatures contains normalized online statistics for one candidate proxy node.
type CandidateFeatures struct {
	NodeName string
	Alive    bool

	// Global node statistics (time-decayed)
	GlobalAlpha         float64
	GlobalBeta          float64
	GlobalSamples       int64
	EWMATTFBMs          float64
	EWMADialMs          float64
	EWMAJitterMs        float64
	EWMAThroughputKBps  float64
	UDPTTFBMs           float64
	UDPSamples          int64
	URLTestDelayMs      uint16
	ConsecutiveFailures int
	ActiveConns         int
	CircuitOpen         bool
	CooldownRemaining   time.Duration

	// City anchoring context (for multi-city country groups)
	City         string
	ActiveCity   string
	IsActiveCity bool

	// Per-site statistics for RequestContext.Site (time-decayed)
	SiteAlpha               float64
	SiteBeta                float64
	SiteSamples             int64
	SiteEWMATTFBMs          float64
	SiteConsecutiveFailures int
	IsSitePreferred         bool
}

// ScoreResult holds both the deterministic quality score (0..100 for UI display)
// and the ranking score (which includes exploration and site stickiness).
type ScoreResult struct {
	Quality   float64
	RankScore float64
	Reason    string
}

// Scorer is a pluggable node-scoring model interface.
// Custom offline-trained models (e.g., LightGBM / GBDT / linear models) can implement Scorer
// and be hot-swapped via Engine.SetScorer without touching transport or failover logic.
type Scorer interface {
	Name() string
	Score(req RequestContext, cand CandidateFeatures, rng *rand.Rand) ScoreResult
}

// ContextualBanditScorer combines discounted Beta-Bernoulli Thompson Sampling,
// real-traffic TTFB/jitter/load scoring, same-city exit anchoring, and per-site stickiness.
type ContextualBanditScorer struct {
	ExplorationScale  float64 // max exploration bonus in score points (default 6.0)
	StickyBonus       float64 // quality-point bonus for healthy site-preferred node (default 5.5)
	LoadPenaltyMs     float64 // equivalent latency penalty per active connection (default 8.0ms)
	CityAffinityBonus float64 // rank-score bonus for healthy nodes in the active anchor city (default 9.0)
	CrossCityPenalty  float64 // rank-score penalty for nodes outside the active anchor city (default 3.0)
}

// NewContextualBanditScorer returns the default online Contextual Bandit scorer.
func NewContextualBanditScorer() *ContextualBanditScorer {
	return &ContextualBanditScorer{
		ExplorationScale:  6.0,
		StickyBonus:       5.5,
		LoadPenaltyMs:     8.0,
		CityAffinityBonus: 9.0,
		CrossCityPenalty:  3.0,
	}
}

func (s *ContextualBanditScorer) Name() string {
	return "contextual-bandit-v1"
}

func (s *ContextualBanditScorer) Score(req RequestContext, cand CandidateFeatures, rng *rand.Rand) ScoreResult {
	exploreScale := s.ExplorationScale
	if exploreScale <= 0 {
		exploreScale = 6.0
	}
	stickyBonus := s.StickyBonus
	if stickyBonus <= 0 {
		stickyBonus = 5.5
	}
	loadPenaltyMs := s.LoadPenaltyMs
	if loadPenaltyMs <= 0 {
		loadPenaltyMs = 8.0
	}
	cityBonus := s.CityAffinityBonus
	if cityBonus <= 0 {
		cityBonus = 9.0
	}
	crossCityPenalty := s.CrossCityPenalty
	if crossCityPenalty <= 0 {
		crossCityPenalty = 3.0
	}

	// 1. Success probability posterior: blend global & per-site discounted Beta posteriors.
	gAlpha := math.Max(1.0, cand.GlobalAlpha)
	gBeta := math.Max(0.5, cand.GlobalBeta)
	globalMean := gAlpha / (gAlpha + gBeta)

	siteObs := float64(cand.SiteSamples)
	effAlpha := gAlpha
	effBeta := gBeta
	siteMean := globalMean
	siteWeight := 0.0
	if req.Site != "" && siteObs > 0 {
		sAlpha := math.Max(1.0, cand.SiteAlpha)
		sBeta := math.Max(0.5, cand.SiteBeta)
		siteMean = sAlpha / (sAlpha + sBeta)
		siteWeight = siteObs / (siteObs + 3.0)
		effAlpha = (1.0-siteWeight)*gAlpha + siteWeight*sAlpha
		effBeta = (1.0-siteWeight)*gBeta + siteWeight*sBeta
	}
	expectedSuccess := effAlpha / (effAlpha + effBeta)

	// 2. Effective latency (ms): real TTFB dominates URLTest ping once real samples arrive.
	urlDelay := 0.0
	if cand.URLTestDelayMs > 0 && cand.URLTestDelayMs < 0xffff {
		urlDelay = float64(cand.URLTestDelayMs)
	}

	realTTFB := cand.EWMATTFBMs
	realSamples := float64(cand.GlobalSamples)
	if req.Proto == "udp" && cand.UDPSamples > 0 && cand.UDPTTFBMs > 0 {
		realTTFB = cand.UDPTTFBMs
		realSamples = float64(cand.UDPSamples)
	}

	var globalLatency float64
	switch {
	case realTTFB > 0 && urlDelay > 0:
		priorWeight := 1.0 / (1.0 + realSamples/3.0)
		globalLatency = priorWeight*urlDelay + (1.0-priorWeight)*realTTFB
	case realTTFB > 0:
		globalLatency = realTTFB
	case urlDelay > 0:
		globalLatency = urlDelay * 1.15 // synthetic ping tends to understate real TTFB slightly
	default:
		globalLatency = 420.0 // neutral prior for never-probed nodes
	}

	effLatency := globalLatency
	if req.Site != "" && cand.SiteEWMATTFBMs > 0 && siteObs > 0 {
		latSiteW := siteObs / (siteObs + 2.5)
		effLatency = (1.0-latSiteW)*globalLatency + latSiteW*cand.SiteEWMATTFBMs
	}

	// Factor in jitter, dial overhead, and active concurrency load.
	effLatency += 0.30*cand.EWMAJitterMs + 0.15*cand.EWMADialMs + float64(cand.ActiveConns)*loadPenaltyMs

	// Smooth latency score in [0, 100]: 50ms -> ~94, 150ms -> ~82, 350ms -> ~64, 800ms -> ~40, 2000ms -> ~16.
	latencyScore := 100.0 / (1.0 + math.Pow(math.Max(effLatency, 1.0)/520.0, 1.15))

	// Throughput bonus (modest, capped at +4 points for > 4 MB/s sustained nodes).
	tpBonus := 0.0
	if cand.EWMAThroughputKBps > 128 {
		tpBonus = math.Min(4.0, math.Log2(cand.EWMAThroughputKBps/128.0)*0.8)
	}

	// Reliability multiplier: sharply penalizes packet loss / stalls / site-specific blocks.
	reliabilityMult := math.Pow(clamp(expectedSuccess, 0.05, 1.0), 2.2)

	quality := (latencyScore + tpBonus) * reliabilityMult

	// Immediate consecutive-failure penalties (global + site-specific).
	if cand.ConsecutiveFailures > 0 {
		quality -= math.Min(32.0, float64(cand.ConsecutiveFailures)*10.0)
	}
	if cand.SiteConsecutiveFailures > 0 {
		quality -= math.Min(50.0, float64(cand.SiteConsecutiveFailures)*18.0)
	}
	if cand.Alive && !cand.CircuitOpen {
		// Online, non-tripped nodes always stay above explicitly offline nodes (<= 5.0).
		quality = math.Max(quality, 8.0)
	}
	if !cand.Alive {
		quality *= 0.12
		quality = math.Min(quality, 5.0)
	}
	if cand.CircuitOpen {
		quality *= 0.25
		quality = math.Min(quality, 15.0)
	}

	quality = clamp(quality, 0.0, 100.0)
	rankScore := quality

	// 3. Same-city exit anchoring: keep traffic within the active anchor city unless degraded/offline.
	appliedCity := false
	if cand.ActiveCity != "" && cand.Alive && !cand.CircuitOpen {
		if cand.IsActiveCity {
			rankScore += cityBonus
			appliedCity = true
		} else {
			rankScore -= crossCityPenalty
		}
	}

	// 4. Per-site stickiness: avoid flapping IPs when the site's current preferred node is healthy.
	appliedSticky := false
	if req.Site != "" && cand.IsSitePreferred && cand.Alive && !cand.CircuitOpen &&
		cand.ConsecutiveFailures == 0 && cand.SiteConsecutiveFailures == 0 &&
		siteMean >= 0.85 {
		rankScore += stickyBonus
		appliedSticky = true
	}

	// 5. Contextual Discounted Thompson Sampling + uncertainty exploration bonus.
	appliedExplore := false
	if rng != nil && cand.Alive && !cand.CircuitOpen {
		sampled := sampleBeta(rng, effAlpha, effBeta)
		delta := sampled - expectedSuccess
		// Posterior standard deviation proxy shrinks as effective observations grow.
		effN := effAlpha + effBeta
		uncertainty := math.Sqrt(1.0 / math.Max(effN, 1.0))
		exploreDelta := clamp(delta*22.0+uncertainty*exploreScale*0.65, -exploreScale*0.5, exploreScale)
		rankScore += exploreDelta
		if exploreDelta > 2.2 && cand.GlobalSamples < 8 {
			appliedExplore = true
		}

		// Optimistic cold-start lift so competitive online nodes earn 2-3 real probes
		// instead of starving behind already-sampled nodes under the conservative Beta prior.
		// Suppress cross-city cold-start probing while a healthy anchor city is active.
		if cand.GlobalSamples < 3 && cand.ConsecutiveFailures == 0 && cand.SiteConsecutiveFailures == 0 &&
			(cand.ActiveCity == "" || cand.IsActiveCity) {
			coldScale := 14.0
			switch {
			case urlDelay == 0:
				coldScale = 7.0
			case urlDelay > 800:
				coldScale = 4.0
			}
			coldBoost := (3.0 - float64(cand.GlobalSamples)) / 3.0 * coldScale
			rankScore += coldBoost
			if coldBoost >= 4.0 {
				appliedExplore = true
			}
		}
	}

	// 6. Human-readable Chinese decision reason for UI observability.
	reason := "综合优选"
	switch {
	case cand.CircuitOpen:
		reason = "熔断冷却"
	case !cand.Alive:
		reason = "节点离线"
	case cand.SiteConsecutiveFailures > 0:
		reason = "该站异常降权"
	case cand.ConsecutiveFailures > 0:
		reason = "近期失败降权"
	case appliedSticky:
		reason = "站点优选"
	case appliedCity:
		reason = "同城优选"
	case appliedExplore:
		reason = "探索采样"
	case cand.GlobalSamples == 0 && urlDelay == 0:
		reason = "待探测"
	case cand.ActiveConns >= 12:
		reason = "高并发负载"
	case effLatency <= 180 && expectedSuccess >= 0.92:
		reason = "低延迟稳定"
	case expectedSuccess < 0.75:
		reason = "丢包/波动偏高"
	}

	return ScoreResult{
		Quality:   math.Round(quality*10) / 10,
		RankScore: rankScore,
		Reason:    reason,
	}
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// sampleBeta draws a sample from Beta(alpha, beta) using Marsaglia-Tsang Gamma sampling.
func sampleBeta(rng *rand.Rand, alpha, beta float64) float64 {
	x := sampleGamma(rng, alpha)
	y := sampleGamma(rng, beta)
	if x+y <= 0 {
		return alpha / (alpha + beta)
	}
	return x / (x + y)
}

func sampleGamma(rng *rand.Rand, shape float64) float64 {
	if shape <= 0 {
		return 0
	}
	if shape < 1.0 {
		u := rng.Float64()
		if u <= 1e-12 {
			u = 1e-12
		}
		return sampleGamma(rng, shape+1.0) * math.Pow(u, 1.0/shape)
	}
	d := shape - 1.0/3.0
	c := 1.0 / math.Sqrt(9.0*d)
	for i := 0; i < 64; i++ {
		x := rng.NormFloat64()
		v := 1.0 + c*x
		if v <= 0 {
			continue
		}
		v = v * v * v
		u := rng.Float64()
		if u < 1.0-0.0331*(x*x)*(x*x) {
			return d * v
		}
		if math.Log(math.Max(u, 1e-12)) < 0.5*x*x+d*(1.0-v+math.Log(v)) {
			return d * v
		}
	}
	return shape
}
