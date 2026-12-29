package smart

import (
	"bytes"
	"encoding/json"
	"fmt"
	mrand "math/rand"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRealTTFBOutperformsSyntheticURLTestPing(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 42,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"NodeA", "NodeB"})

	// NodeA has a lower synthetic ping (50ms) but awful real TTFB (950ms).
	// NodeB has a higher synthetic ping (120ms) but snappy real TTFB (130ms).
	for i := 0; i < 10; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeA", Site: "example.com", Proto: "tcp",
			DialMs: 55, TTFBMs: 950, Outcome: OutcomeSuccess, Timestamp: now,
		})
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeB", Site: "example.com", Proto: "tcp",
			DialMs: 110, TTFBMs: 130, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}

	cands := []CandidateInput{
		{Name: "NodeA", Alive: true, URLTestDelayMs: 50},
		{Name: "NodeB", Alive: true, URLTestDelayMs: 120},
	}
	sel := eng.SelectOrdered(group, cands, RequestContext{Site: "other.com", Proto: "tcp", Now: now}, "")
	if len(sel) != 2 || sel[0].Node != "NodeB" {
		t.Fatalf("expected NodeB (real TTFB 130ms) to beat NodeA (ping 50ms, TTFB 950ms), got %+v", sel)
	}
}

func TestPerSiteFailureIsolation(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 7,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"NodeA", "NodeB"})

	// Both nodes are globally healthy; NodeA is slightly faster overall.
	for i := 0; i < 8; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeA", Site: "github.com", Proto: "tcp",
			DialMs: 60, TTFBMs: 110, Outcome: OutcomeSuccess, Timestamp: now,
		})
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeB", Site: "github.com", Proto: "tcp",
			DialMs: 90, TTFBMs: 180, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}

	// Now openai.com fails repeatedly on NodeA (e.g. IP blocked/reset), while succeeding on NodeB.
	for i := 0; i < 2; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeA", Site: "openai.com", Proto: "tcp",
			DialMs: 65, Outcome: OutcomeEarlyError, Timestamp: now,
		})
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeB", Site: "openai.com", Proto: "tcp",
			DialMs: 95, TTFBMs: 170, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}
	// Restore NodeA global consecutive failure counter via github.com success so only openai.com sees NodeA's site failures.
	eng.RecordOutcome(Observation{
		Group: group, Node: "NodeA", Site: "github.com", Proto: "tcp",
		DialMs: 60, TTFBMs: 105, Outcome: OutcomeSuccess, Timestamp: now,
	})

	cands := []CandidateInput{
		{Name: "NodeA", Alive: true, URLTestDelayMs: 60},
		{Name: "NodeB", Alive: true, URLTestDelayMs: 90},
	}

	selOpenAI := eng.SelectOrdered(group, cands, RequestContext{Site: "openai.com", Proto: "tcp", Now: now}, "")
	if len(selOpenAI) == 0 || selOpenAI[0].Node != "NodeB" {
		t.Fatalf("expected openai.com to avoid NodeA and pick NodeB, got %+v", selOpenAI)
	}

	selGitHub := eng.SelectOrdered(group, cands, RequestContext{Site: "github.com", Proto: "tcp", Now: now}, "")
	if len(selGitHub) == 0 || selGitHub[0].Node != "NodeA" {
		t.Fatalf("expected github.com to keep using faster NodeA, got %+v", selGitHub)
	}
}

func TestPerSiteStickyBonusPreventsFlapping(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 11,
	})
	defer eng.Close()

	group := "🇯🇵 日本智能"
	eng.SyncGroup(group, []string{"JP1", "JP2"})

	// JP1 is established preferred for bank.jp with 135ms TTFB.
	for i := 0; i < 12; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "JP1", Site: "bank.jp", Proto: "tcp",
			DialMs: 60, TTFBMs: 135, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}
	// JP2 is globally slightly faster (122ms) on other sites, well within sticky tolerance.
	for i := 0; i < 12; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "JP2", Site: "news.jp", Proto: "tcp",
			DialMs: 55, TTFBMs: 122, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}

	cands := []CandidateInput{
		{Name: "JP1", Alive: true, URLTestDelayMs: 65},
		{Name: "JP2", Alive: true, URLTestDelayMs: 60},
	}
	hitsJP1 := 0
	for i := 0; i < 20; i++ {
		sel := eng.SelectOrdered(group, cands, RequestContext{Site: "bank.jp", Proto: "tcp", Now: now}, "")
		if sel[0].Node == "JP1" {
			hitsJP1++
		}
	}
	if hitsJP1 < 16 {
		t.Fatalf("expected sticky bonus to keep bank.jp on JP1 (>=16/20), got %d/20", hitsJP1)
	}
}

func TestCircuitBreakerAndTimeDecayRecovery(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 99,
	})
	defer eng.Close()

	group := "🇭🇰 香港智能"
	eng.SyncGroup(group, []string{"HK1", "HK2"})

	for i := 0; i < 3; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "HK1", Site: "google.com", Proto: "tcp",
			Outcome: OutcomeDialFail, Timestamp: now,
		})
	}
	eng.RecordOutcome(Observation{
		Group: group, Node: "HK2", Site: "google.com", Proto: "tcp",
		DialMs: 40, TTFBMs: 90, Outcome: OutcomeSuccess, Timestamp: now,
	})

	snap := eng.Snapshot()
	var hk1Snap *NodeSnapshot
	for i := range snap.Groups[0].Nodes {
		if snap.Groups[0].Nodes[i].Name == "HK1" {
			hk1Snap = &snap.Groups[0].Nodes[i]
		}
	}
	if hk1Snap == nil || !hk1Snap.CircuitOpen || hk1Snap.CooldownSec <= 0 {
		t.Fatalf("expected HK1 circuit breaker open after 3 failures, got %+v", hk1Snap)
	}

	cands := []CandidateInput{
		{Name: "HK1", Alive: false, URLTestDelayMs: 0},
		{Name: "HK2", Alive: true, URLTestDelayMs: 40},
	}
	sel := eng.SelectOrdered(group, cands, RequestContext{Site: "google.com", Proto: "tcp", Now: now}, "")
	if sel[0].Node != "HK2" {
		t.Fatalf("expected HK2 selected while HK1 circuit is open, got %+v", sel)
	}

	// Advance time past cooldown + 3x half-life: old failures decay and HK1 recovers on probe success.
	now = now.Add(45 * time.Minute)
	eng.RecordOutcome(Observation{
		Group: group, Node: "HK1", Site: "google.com", Proto: "tcp",
		DialMs: 25, TTFBMs: 65, Outcome: OutcomeSuccess, Timestamp: now,
	})
	snapAfter := eng.Snapshot()
	for _, n := range snapAfter.Groups[0].Nodes {
		if n.Name == "HK1" {
			if n.CircuitOpen || n.SuccessRate < 60 {
				t.Fatalf("expected HK1 recovered after decay + success, got %+v", n)
			}
		}
	}
}

func TestPersistenceResetAndPluggableScorer(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "smart_state.json")
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	eng := NewEngine(EngineOptions{
		StatePath: statePath,
		NowFn:     func() time.Time { return now },
		RandSeed:  1,
	})
	eng.SyncGroup("🇸🇬 新加坡智能", []string{"SG1", "SG2"})
	eng.RecordOutcome(Observation{
		Group: "🇸🇬 新加坡智能", Node: "SG1", Site: "youtube.com", Proto: "tcp",
		DialMs: 50, TTFBMs: 110, BytesRead: 128 * 1024, DurationMs: 200,
		Outcome: OutcomeSuccess, Timestamp: now,
	})
	eng.RecordFailover("🇸🇬 新加坡智能")
	if err := eng.Close(); err != nil {
		t.Fatalf("Close/SaveNow failed: %v", err)
	}

	// Reload from disk and verify persisted metrics.
	reloaded := NewEngine(EngineOptions{
		StatePath: statePath,
		NowFn:     func() time.Time { return now },
		RandSeed:  1,
	})
	defer reloaded.Close()

	snap := reloaded.Snapshot()
	if snap.TotalFailovers != 1 || snap.TrackedSites != 1 || len(snap.Groups) != 1 || len(snap.Groups[0].Sites) != 1 {
		t.Fatalf("persisted snapshot mismatch: %+v", snap)
	}
	if snap.Groups[0].Sites[0].Site != "youtube.com" || snap.Groups[0].Sites[0].PreferredNode != "SG1" {
		t.Fatalf("unexpected persisted site memory: %+v", snap.Groups[0].Sites[0])
	}

	// Verify desensitized telemetry ring never exposes plaintext domain.
	recs := eng.ExportTelemetry()
	if len(recs) != 1 || recs[0].SiteHash == "" || recs[0].SiteHash == "youtube.com" {
		t.Fatalf("expected hashed site in telemetry record, got %+v", recs)
	}

	// Test Reset clears learned stats & sites.
	if err := reloaded.Reset(""); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	afterReset := reloaded.Snapshot()
	if afterReset.TotalFailovers != 0 || afterReset.TrackedSites != 0 || len(afterReset.Groups[0].Sites) != 0 {
		t.Fatalf("expected clean state after Reset, got %+v", afterReset)
	}

	// Test pluggable custom Scorer.
	reloaded.SetScorer(fixedScorer{prefer: "SG2"})
	sel := reloaded.SelectOrdered("🇸🇬 新加坡智能", []CandidateInput{
		{Name: "SG1", Alive: true},
		{Name: "SG2", Alive: true},
	}, RequestContext{Site: "youtube.com", Now: now}, "")
	if sel[0].Node != "SG2" || reloaded.Snapshot().Algorithm != "fixed-test-scorer" {
		t.Fatalf("custom pluggable scorer did not take effect: sel=%+v alg=%s", sel, reloaded.Snapshot().Algorithm)
	}
}

type fixedScorer struct{ prefer string }

func (f fixedScorer) Name() string { return "fixed-test-scorer" }
func (f fixedScorer) Score(_ RequestContext, cand CandidateFeatures, _ *mrand.Rand) ScoreResult {
	if cand.NodeName == f.prefer {
		return ScoreResult{Quality: 99, RankScore: 99, Reason: "自定义模型"}
	}
	return ScoreResult{Quality: 10, RankScore: 10, Reason: "低分"}
}

func TestConcurrentRaceSafety(t *testing.T) {
	eng := NewEngine(EngineOptions{RandSeed: 123})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	cands := []CandidateInput{
		{Name: "US-1", Alive: true, URLTestDelayMs: 140},
		{Name: "US-2", Alive: true, URLTestDelayMs: 160},
		{Name: "US-3", Alive: true, URLTestDelayMs: 190},
	}
	eng.SyncGroup(group, []string{"US-1", "US-2", "US-3"})

	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				site := fmt.Sprintf("site-%d.example.com", (id*10+i)%25)
				sel := eng.SelectOrdered(group, cands, RequestContext{Site: site, Proto: "tcp"}, "")
				if len(sel) == 0 {
					continue
				}
				eng.BeginAttempt(group, sel[0].Node)
				eng.RecordOutcome(Observation{
					Group: group, Node: sel[0].Node, Site: site, Proto: "tcp",
					DialMs: 80, TTFBMs: 140 + float64(i%40), Outcome: OutcomeSuccess,
				})
				eng.EndAttempt(group, sel[0].Node)
				if i%50 == 0 {
					_ = eng.Snapshot()
				}
			}
		}(w)
	}
	wg.Wait()
}

func BenchmarkSelectOrdered(b *testing.B) {
	eng := NewEngine(EngineOptions{RandSeed: 2026})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	cands := make([]CandidateInput, 12)
	names := make([]string, 12)
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("🇺🇸 US-%02d", i+1)
		names[i] = name
		cands[i] = CandidateInput{Name: name, Alive: true, URLTestDelayMs: uint16(120 + i*15)}
	}
	eng.SyncGroup(group, names)
	for i := 0; i < 12; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: names[i], Site: "openai.com", Proto: "tcp",
			DialMs: 70, TTFBMs: float64(130 + i*20), Outcome: OutcomeSuccess,
		})
	}
	req := RequestContext{Site: "openai.com", Proto: "tcp", Now: time.Now()}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = eng.SelectOrdered(group, cands, req, "")
	}
}

func TestShadowEvaluationCounterfactualAndJSONL(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 42,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"NodePingFast", "NodeRealFast"})

	// Seed real observations: NodePingFast has low synthetic ping (40ms) but awful real TTFB (900ms) and 50% failure;
	// NodeRealFast has 110ms ping but snappy 120ms real TTFB and 100% success.
	for i := 0; i < 6; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodePingFast", Site: "openai.com", Proto: "tcp",
			DialMs: 45, TTFBMs: 900, Outcome: OutcomeSuccess, Timestamp: now,
		})
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodePingFast", Site: "openai.com", Proto: "tcp",
			DialMs: 45, Outcome: OutcomeTimeout, Timestamp: now,
		})
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeRealFast", Site: "openai.com", Proto: "tcp",
			DialMs: 95, TTFBMs: 120, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}
	// Reset evaluation counters cleanly via Reset? No, keep node stats and measure new shadow decisions directly:
	cands := []CandidateInput{
		{Name: "NodePingFast", Alive: true, URLTestDelayMs: 40},
		{Name: "NodeRealFast", Alive: true, URLTestDelayMs: 110},
	}

	var shadow ShadowDecision
	for i := 0; i < 10; i++ {
		var sels []Selection
		sels, shadow = eng.SelectWithShadow(group, cands, RequestContext{Site: "openai.com", Proto: "tcp", Now: now}, "")
		if len(sels) == 0 || sels[0].Node != "NodeRealFast" {
			t.Fatalf("expected Smart to pick NodeRealFast, got %+v", sels)
		}
		if shadow.URLTestNode != "NodePingFast" {
			t.Fatalf("expected shadow URLTest baseline to pick NodePingFast (40ms ping), got %q", shadow.URLTestNode)
		}
		if shadow.HashNode == "" {
			t.Fatalf("expected non-empty shadow HashNode")
		}
		eng.RecordOutcome(Observation{
			Group: group, Node: sels[0].Node, Site: "openai.com", Proto: "tcp",
			DialMs: 90, TTFBMs: 115, Outcome: OutcomeSuccess,
			FailoverAttempt: 0, URLTestNode: shadow.URLTestNode, HashNode: shadow.HashNode,
			Timestamp: now,
		})
		// Secondary throughput-only post-close update must NOT double-count samples!
		eng.RecordOutcome(Observation{
			Group: group, Node: sels[0].Node, Site: "openai.com", Proto: "tcp",
			BytesRead: 256 * 1024, DurationMs: 500, Outcome: OutcomeSuccess,
			ThroughputOnly: true, Timestamp: now,
		})
	}

	snap := eng.Snapshot()
	ev := snap.Evaluation
	// 18 seed outcomes + 10 evaluated outcomes = 28 (the 10 ThroughputOnly updates must NOT be counted!)
	if ev.Samples != 28 {
		t.Fatalf("expected 28 total eval samples (excluding ThroughputOnly), got %d", ev.Samples)
	}
	if ev.URLTestDisagreeRate < 99.0 {
		t.Fatalf("expected ~100%% disagreement with URLTest on the 10 shadow requests, got %.1f%%", ev.URLTestDisagreeRate)
	}
	if ev.SavedVsURLTestMs < 500.0 {
		t.Fatalf("expected Smart to save >500ms vs URLTest counterfactual, got %.1fms", ev.SavedVsURLTestMs)
	}
	if ev.FailuresAvoidedVsURLTest <= 0 {
		t.Fatalf("expected positive failures avoided vs URLTest, got %.2f", ev.FailuresAvoidedVsURLTest)
	}
	if ev.SmartP50TTFBMs <= 0 || ev.SmartP95TTFBMs < ev.SmartP50TTFBMs {
		t.Fatalf("expected valid P50/P95 TTFB, got p50=%.1f p95=%.1f", ev.SmartP50TTFBMs, ev.SmartP95TTFBMs)
	}
	if ev.BaselineCoverage < 99.0 {
		t.Fatalf("expected ~100%% baseline observation coverage, got %.1f%%", ev.BaselineCoverage)
	}

	// Verify desensitized JSONL export parses line-by-line and includes shadow baseline fields.
	jsonl := eng.ExportTelemetryJSONL()
	lines := bytes.Split(bytes.TrimSpace(jsonl), []byte("\n"))
	if len(lines) != 28 {
		t.Fatalf("expected 28 JSONL lines (excluding ThroughputOnly), got %d", len(lines))
	}
	var last TelemetryRecord
	if err := json.Unmarshal(lines[len(lines)-1], &last); err != nil {
		t.Fatalf("unmarshal last JSONL line failed: %v", err)
	}
	if last.URLTestNode != "NodePingFast" || last.HashNode == "" || last.EstURLTestMs < 500 {
		t.Fatalf("unexpected shadow fields in JSONL record: %+v", last)
	}
	if last.SiteHash == "" || last.SiteHash == "openai.com" {
		t.Fatalf("expected hashed site in JSONL record, got %q", last.SiteHash)
	}
}

func TestOfflineNodesRankBelowLiveNodesInSelectAndSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 19,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"DeadA", "DeadB", "LiveSlow"})
	cands := []CandidateInput{
		{Name: "DeadA", Alive: false, URLTestDelayMs: 0},
		{Name: "DeadB", Alive: false, URLTestDelayMs: 0},
		{Name: "LiveSlow", Alive: true, URLTestDelayMs: 450},
	}

	eng.SyncCandidates(group, cands)
	snap := eng.Snapshot()
	if len(snap.Groups) != 1 || len(snap.Groups[0].Nodes) != 3 {
		t.Fatalf("unexpected snapshot shape: %+v", snap)
	}
	nodes := snap.Groups[0].Nodes
	if nodes[0].Name != "LiveSlow" {
		t.Fatalf("expected LiveSlow to rank #1 above dead nodes, got %+v", nodes)
	}
	for _, n := range nodes[1:] {
		if n.Score > 5.0 || n.Reason != "节点离线" {
			t.Fatalf("expected dead node score <= 5.0 and reason 节点离线, got %+v", n)
		}
	}

	sels, _ := eng.SelectWithShadow(group, cands, RequestContext{Site: "example.com", Proto: "tcp", Now: now}, "")
	if len(sels) == 0 || sels[0].Node != "LiveSlow" {
		t.Fatalf("expected SelectWithShadow to pick LiveSlow ahead of dead nodes, got %+v", sels)
	}
}

func TestUnobservedShadowBaselineDoesNotInflateSavings(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 5,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"NodeA", "NodeB"})
	eng.RecordOutcome(Observation{
		Group:       group,
		Node:        "NodeA",
		Site:        "example.com",
		Proto:       "tcp",
		DialMs:      90,
		TTFBMs:      280,
		Outcome:     OutcomeSuccess,
		URLTestNode: "NodeB", // NodeB has zero real observations
		HashNode:    "NodeB",
		Timestamp:   now,
	})

	ev := eng.Snapshot().Evaluation
	if ev.URLTestDisagreeRate != 100.0 {
		t.Fatalf("expected 100%% disagree rate, got %.1f%%", ev.URLTestDisagreeRate)
	}
	if ev.BaselineCoverage != 0.0 {
		t.Fatalf("expected 0%% baseline coverage, got %.1f%%", ev.BaselineCoverage)
	}
	if ev.URLTestEvalSamples != 0 || ev.HashEvalSamples != 0 {
		t.Fatalf("expected 0 observed eval samples, got urlTest=%d hash=%d", ev.URLTestEvalSamples, ev.HashEvalSamples)
	}
	if ev.SavedVsURLTestMs != 0 || ev.FailuresAvoidedVsURLTest != 0 || ev.SavedVsHashMs != 0 || ev.FailuresAvoidedVsHash != 0 {
		t.Fatalf("unobserved baseline must not fabricate savings/failures avoided: %+v", ev)
	}
	recs := eng.ExportTelemetry()
	if len(recs) != 1 || recs[0].EstURLTestMs != 0 || recs[0].EstHashMs != 0 {
		t.Fatalf("expected 0 est latencies for unobserved baseline in JSONL, got %+v", recs)
	}
}

func TestHealthyUntestedNodesGetExplored(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 2026,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	cands := []CandidateInput{
		{Name: "Live1", Alive: true, URLTestDelayMs: 310},
		{Name: "Live2", Alive: true, URLTestDelayMs: 330},
		{Name: "Live3", Alive: true, URLTestDelayMs: 360},
		{Name: "Live4", Alive: true, URLTestDelayMs: 390},
		{Name: "Dead1", Alive: false, URLTestDelayMs: 0},
		{Name: "Dead2", Alive: false, URLTestDelayMs: 0},
	}
	names := make([]string, len(cands))
	for i, c := range cands {
		names[i] = c.Name
	}
	eng.SyncGroup(group, names)

	visited := make(map[string]int)
	for i := 0; i < 24; i++ {
		site := fmt.Sprintf("site-%d.example.com", i)
		sels, shadow := eng.SelectWithShadow(group, cands, RequestContext{Site: site, Proto: "tcp", Now: now}, "")
		if len(sels) == 0 {
			t.Fatalf("empty selection at step %d", i)
		}
		pick := sels[0].Node
		if pick == "Dead1" || pick == "Dead2" {
			t.Fatalf("Smart picked offline node %q at step %d", pick, i)
		}
		visited[pick]++
		eng.RecordOutcome(Observation{
			Group:       group,
			Node:        pick,
			Site:        site,
			Proto:       "tcp",
			DialMs:      120,
			TTFBMs:      320,
			Outcome:     OutcomeSuccess,
			URLTestNode: shadow.URLTestNode,
			HashNode:    shadow.HashNode,
			Timestamp:   now,
		})
	}
	if len(visited) < 3 {
		t.Fatalf("expected Smart to explore at least 3 distinct live nodes across 24 requests, got %+v", visited)
	}
}

func TestConsecutiveFailuresDecayUnderContinuousTraffic(t *testing.T) {
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 31,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"NodeA", "NodeOffline"})
	cands := []CandidateInput{
		{Name: "NodeA", Alive: true, URLTestDelayMs: 180},
		{Name: "NodeOffline", Alive: false, URLTestDelayMs: 0},
	}
	eng.SyncCandidates(group, cands)

	// Seed healthy baseline, then trigger 3 hard failures on NodeA.
	for i := 0; i < 6; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeA", Site: "example.com", Proto: "tcp",
			DialMs: 60, TTFBMs: 190, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}
	for i := 0; i < 3; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "NodeA", Site: "example.com", Proto: "tcp",
			Outcome: OutcomeTimeout, Timestamp: now,
		})
	}

	// Simulate continuous traffic polling Snapshot/SelectOrdered every 30s for 6 minutes.
	// This used to refresh LastDecayAt every call and permanently lock ConsecutiveFailures > 0.
	var midScore float64
	for step := 1; step <= 12; step++ {
		now = now.Add(30 * time.Second)
		_ = eng.SelectOrdered(group, cands, RequestContext{Site: "other.com", Proto: "tcp", Now: now}, "")
		snap := eng.Snapshot()
		if step == 6 { // 3 minutes: softened to ConsecutiveFailures == 1
			for _, n := range snap.Groups[0].Nodes {
				if n.Name == "NodeA" {
					midScore = n.Score
				}
			}
		}
	}

	finalSnap := eng.Snapshot()
	var nodeA NodeSnapshot
	for _, n := range finalSnap.Groups[0].Nodes {
		if n.Name == "NodeA" {
			nodeA = n
		}
	}
	if midScore <= 8.0 {
		t.Fatalf("expected NodeA softened above floor at 3m, got midScore=%.1f", midScore)
	}
	if nodeA.Score <= 20.0 || nodeA.Reason == "近期失败降权" || nodeA.CircuitOpen {
		t.Fatalf("expected NodeA consecutive failures cleared by 6m under continuous polling, got %+v", nodeA)
	}
}

func TestEarlyErrorBurstDebounceAndOnlineFloor(t *testing.T) {
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 43,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"LiveBurst", "DeadNode"})
	cands := []CandidateInput{
		{Name: "LiveBurst", Alive: true, URLTestDelayMs: 220},
		{Name: "DeadNode", Alive: false, URLTestDelayMs: 0},
	}
	eng.SyncCandidates(group, cands)

	// Emit 4 early_errors within 50ms (concurrent aborted sockets / Happy Eyeballs RSTs).
	for i := 0; i < 4; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "LiveBurst", Site: fmt.Sprintf("s%d.example.com", i), Proto: "tcp",
			DialMs: 0, Outcome: OutcomeEarlyError, Timestamp: now.Add(time.Duration(i*15) * time.Millisecond),
		})
	}

	snap := eng.Snapshot()
	nodes := snap.Groups[0].Nodes
	if nodes[0].Name != "LiveBurst" {
		t.Fatalf("expected online LiveBurst to stay above offline DeadNode, got %+v", nodes)
	}
	if nodes[0].CircuitOpen {
		t.Fatalf("expected early_error burst NOT to trip circuit breaker, got %+v", nodes[0])
	}
	if nodes[0].Score < 8.0 || nodes[1].Score > 5.0 {
		t.Fatalf("expected online floor >= 8.0 and offline <= 5.0, got live=%+v dead=%+v", nodes[0], nodes[1])
	}
}

func TestStaleBaselineNodeNotCountedAsObserved(t *testing.T) {
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 57,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"NodeA", "NodeB"})

	// Seed NodeB with 1 sample so it has history, then let 45m pass (beyond baselineFreshWindow).
	eng.RecordOutcome(Observation{
		Group: group, Node: "NodeB", Site: "example.com", Proto: "tcp",
		DialMs: 90, TTFBMs: 320, Outcome: OutcomeSuccess, Timestamp: now,
	})
	now = now.Add(45 * time.Minute)

	eng.RecordOutcome(Observation{
		Group: group, Node: "NodeA", Site: "example.com", Proto: "tcp",
		DialMs: 70, TTFBMs: 210, Outcome: OutcomeSuccess,
		URLTestNode: "NodeB", HashNode: "NodeB", Timestamp: now,
	})

	ev := eng.Snapshot().Evaluation
	// Note: NodeB's own seed record had no shadow baseline; only NodeA's record checked NodeB.
	if ev.URLTestEvalSamples != 0 || ev.HashEvalSamples != 0 {
		t.Fatalf("expected stale NodeB excluded from observed baseline evals, got %+v", ev)
	}
	if ev.FailuresAvoidedVsURLTest != 0 || ev.SavedVsURLTestMs != 0 {
		t.Fatalf("expected 0 savings/failures avoided against stale NodeB, got %+v", ev)
	}
	if ev.BaselineCoverage != 0 {
		t.Fatalf("expected 0%% baseline coverage for stale NodeB, got %.1f%%", ev.BaselineCoverage)
	}
}

func TestSameCityAffinityAnchorsAndFailsOverWithinCity(t *testing.T) {
	now := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 101,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	cands := []CandidateInput{
		{Name: "🇺🇸 美国西雅图 01", Alive: true, URLTestDelayMs: 220},
		{Name: "🇺🇸 美国西雅图 02", Alive: true, URLTestDelayMs: 235},
		{Name: "🇺🇸 美国西雅图 03", Alive: true, URLTestDelayMs: 245},
		{Name: "🇺🇸 美国洛杉矶 01", Alive: true, URLTestDelayMs: 210},
		{Name: "🇺🇸 美国洛杉矶 02", Alive: true, URLTestDelayMs: 225},
		{Name: "🇺🇸 美国洛杉矶 03", Alive: true, URLTestDelayMs: 240},
	}
	names := make([]string, len(cands))
	for i, c := range cands {
		names[i] = c.Name
	}
	eng.SyncGroup(group, names)

	// Seed Seattle 01 slightly faster so Seattle becomes the initial anchor city.
	for i := 0; i < 6; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "🇺🇸 美国西雅图 01", Site: "seed.example.com", Proto: "tcp",
			DialMs: 70, TTFBMs: 180, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}
	// Seed LA 01 slightly faster than Seattle 02/03 but within the 12-point hysteresis margin.
	for i := 0; i < 6; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "🇺🇸 美国洛杉矶 01", Site: "seed2.example.com", Proto: "tcp",
			DialMs: 65, TTFBMs: 170, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}

	// First selection anchors to Seattle (wait: make sure Seattle wins initially via a fresh fast sample).
	eng.SetPinned(group, "🇺🇸 美国西雅图 01")
	eng.SetPinned(group, "") // clear pin while keeping Seattle as active anchor city!

	for i := 0; i < 15; i++ {
		site := fmt.Sprintf("site-%d.example.com", i)
		sels := eng.SelectOrdered(group, cands, RequestContext{Site: site, Proto: "tcp", Now: now}, "")
		if len(sels) < 2 {
			t.Fatalf("expected >= 2 ranked selections, got %+v", sels)
		}
		for idx, sel := range sels {
			if city := ExtractNodeCity(sel.Node); city != "西雅图" {
				t.Fatalf("step %d rank %d escaped active city 西雅图: got %s (%s)", i, idx, sel.Node, city)
			}
		}
	}

	snap := eng.Snapshot()
	if snap.Groups[0].ActiveCity != "西雅图" {
		t.Fatalf("expected ActiveCity 西雅图 in snapshot, got %q", snap.Groups[0].ActiveCity)
	}
}

func TestActiveCityMigratesWhenCityDegradesOrHoldWindowExpires(t *testing.T) {
	now := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 202,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	cands := []CandidateInput{
		{Name: "🇺🇸 美国西雅图 01", Alive: true, URLTestDelayMs: 200},
		{Name: "🇺🇸 美国洛杉矶 01", Alive: true, URLTestDelayMs: 195},
	}
	eng.SyncGroup(group, []string{"🇺🇸 美国西雅图 01", "🇺🇸 美国洛杉矶 01"})
	eng.SetPinned(group, "🇺🇸 美国西雅图 01")
	eng.SetPinned(group, "")

	// Degrade Seattle sharply and make LA much faster (>= 12 pts gap).
	for i := 0; i < 6; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "🇺🇸 美国西雅图 01", Site: "a.example.com", Proto: "tcp",
			DialMs: 200, TTFBMs: 1200, Outcome: OutcomeSuccess, Timestamp: now,
		})
		eng.RecordOutcome(Observation{
			Group: group, Node: "🇺🇸 美国洛杉矶 01", Site: "a.example.com", Proto: "tcp",
			DialMs: 50, TTFBMs: 140, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}

	// Before the 10m hold window expires, Seattle stays anchored as long as it is healthy.
	_ = eng.SelectOrdered(group, cands, RequestContext{Site: "b.example.com", Proto: "tcp", Now: now.Add(2 * time.Minute)}, "")
	if got := eng.Snapshot().Groups[0].ActiveCity; got != "西雅图" {
		t.Fatalf("expected Seattle held during minHoldWindow, got %q", got)
	}

	// After 11m hold window, superior LA (>= 12 pts gap) takes over ActiveCity.
	now = now.Add(11 * time.Minute)
	_ = eng.SelectOrdered(group, cands, RequestContext{Site: "c.example.com", Proto: "tcp", Now: now}, "")
	if got := eng.Snapshot().Groups[0].ActiveCity; got != "洛杉矶" {
		t.Fatalf("expected migration to 洛杉矶 after hold window, got %q", got)
	}

	// Immediate failover when the entire active city (LA) goes offline.
	candsLAOff := []CandidateInput{
		{Name: "🇺🇸 美国西雅图 01", Alive: true, URLTestDelayMs: 200},
		{Name: "🇺🇸 美国洛杉矶 01", Alive: false, URLTestDelayMs: 0},
	}
	now = now.Add(30 * time.Second)
	sels := eng.SelectOrdered(group, candsLAOff, RequestContext{Site: "d.example.com", Proto: "tcp", Now: now}, "")
	if len(sels) == 0 || ExtractNodeCity(sels[0].Node) != "西雅图" {
		t.Fatalf("expected immediate migration back to 西雅图 when 洛杉矶 goes offline, got %+v", sels)
	}
}

func TestActiveCityExpiresAfterIdleTTL(t *testing.T) {
	now := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 303,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	cands := []CandidateInput{
		{Name: "🇺🇸 美国西雅图 01", Alive: true, URLTestDelayMs: 320},
		{Name: "🇺🇸 美国洛杉矶 01", Alive: true, URLTestDelayMs: 140},
	}
	eng.SyncGroup(group, []string{"🇺🇸 美国西雅图 01", "🇺🇸 美国洛杉矶 01"})
	eng.SetPinned(group, "🇺🇸 美国西雅图 01")
	eng.SetPinned(group, "")

	// Advance past cityAnchorTTL (30m) without traffic -> next decision re-anchors to faster 洛杉矶.
	now = now.Add(35 * time.Minute)
	sels := eng.SelectOrdered(group, cands, RequestContext{Site: "idle.example.com", Proto: "tcp", Now: now}, "")
	if len(sels) == 0 || ExtractNodeCity(sels[0].Node) != "洛杉矶" {
		t.Fatalf("expected re-anchor to 洛杉矶 after idle TTL, got %+v", sels)
	}
	if got := eng.Snapshot().Groups[0].ActiveCity; got != "洛杉矶" {
		t.Fatalf("expected snapshot ActiveCity 洛杉矶, got %q", got)
	}
}

func TestTwoHardTimeoutsTripCircuitImmediatelyWithoutDebounce(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 77,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	eng.SyncGroup(group, []string{"Stalled", "Healthy"})
	eng.RecordOutcome(Observation{
		Group: group, Node: "Stalled", Site: "google.com", Proto: "tcp",
		Outcome: OutcomeTimeout, Timestamp: now,
	})
	eng.RecordOutcome(Observation{
		Group: group, Node: "Stalled", Site: "github.com", Proto: "tcp",
		Outcome: OutcomeTimeout, Timestamp: now.Add(50 * time.Millisecond),
	})

	snap := eng.Snapshot()
	for _, n := range snap.Groups[0].Nodes {
		if n.Name == "Stalled" {
			if !n.CircuitOpen || n.CooldownSec <= 0 {
				t.Fatalf("expected 2 concurrent OutcomeTimeouts to trip circuit immediately, got %+v", n)
			}
			return
		}
	}
	t.Fatal("missing Stalled node in snapshot")
}

func TestColdStartDoesNotLockUnverifiedCity(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	eng := NewEngine(EngineOptions{
		NowFn:    func() time.Time { return now },
		RandSeed: 88,
	})
	defer eng.Close()

	group := "🇺🇸 美国智能"
	cands := []CandidateInput{
		{Name: "🇺🇸 美国西雅图 01", Alive: true, URLTestDelayMs: 0},
		{Name: "🇺🇸 美国洛杉矶 01", Alive: true, URLTestDelayMs: 0},
	}
	eng.SyncGroup(group, []string{"🇺🇸 美国西雅图 01", "🇺🇸 美国洛杉矶 01"})
	_ = eng.SelectOrdered(group, cands, RequestContext{Site: "example.com", Proto: "tcp", Now: now}, "")
	if got := eng.Snapshot().Groups[0].ActiveCity; got != "" {
		t.Fatalf("expected empty ActiveCity on unverified cold-start, got %q", got)
	}

	// Once health check verifies 洛杉矶 is alive with real delay, anchor onto 洛杉矶.
	candsVerified := []CandidateInput{
		{Name: "🇺🇸 美国西雅图 01", Alive: true, URLTestDelayMs: 0},
		{Name: "🇺🇸 美国洛杉矶 01", Alive: true, URLTestDelayMs: 165},
	}
	_ = eng.SelectOrdered(group, candsVerified, RequestContext{Site: "example.com", Proto: "tcp", Now: now}, "")
	if got := eng.Snapshot().Groups[0].ActiveCity; got != "洛杉矶" {
		t.Fatalf("expected ActiveCity 洛杉矶 once verified, got %q", got)
	}
}

func TestNetworkKeyBucketsIsolatePosteriorsAndPersist(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "smart_state.json")
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	eng := NewEngine(EngineOptions{
		StatePath: statePath,
		NowFn:     func() time.Time { return now },
		RandSeed:  55,
	})
	group := "🇯🇵 日本智能"
	cands := []CandidateInput{
		{Name: "JP-A", Alive: true, URLTestDelayMs: 100},
		{Name: "JP-B", Alive: true, URLTestDelayMs: 100},
	}

	eng.SetNetworkKey("wifi:home")
	eng.SyncGroup(group, []string{"JP-A", "JP-B"})
	for i := 0; i < 6; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "JP-A", Site: "a.example.com", Proto: "tcp",
			DialMs: 40, TTFBMs: 90, Outcome: OutcomeSuccess, Timestamp: now,
		})
		eng.RecordOutcome(Observation{
			Group: group, Node: "JP-B", Site: "a.example.com", Proto: "tcp",
			DialMs: 90, TTFBMs: 650, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}

	if changed := eng.SetNetworkKey("cell:5g"); !changed {
		t.Fatal("expected SetNetworkKey(cell:5g) to switch bucket")
	}
	// Group member topology should be preserved across network buckets.
	snapCell := eng.Snapshot()
	if snapCell.NetworkKey != "cell:5g" || len(snapCell.Groups) != 1 || snapCell.Groups[0].MemberCount != 2 {
		t.Fatalf("unexpected cell bucket snapshot: %+v", snapCell)
	}
	for i := 0; i < 6; i++ {
		eng.RecordOutcome(Observation{
			Group: group, Node: "JP-B", Site: "a.example.com", Proto: "tcp",
			DialMs: 45, TTFBMs: 95, Outcome: OutcomeSuccess, Timestamp: now,
		})
		eng.RecordOutcome(Observation{
			Group: group, Node: "JP-A", Site: "a.example.com", Proto: "tcp",
			DialMs: 90, TTFBMs: 700, Outcome: OutcomeSuccess, Timestamp: now,
		})
	}
	if best := eng.BestNode(group, cands, ""); best != "JP-B" {
		t.Fatalf("expected JP-B best on cell:5g, got %q", best)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reloaded := NewEngine(EngineOptions{
		StatePath: statePath,
		NowFn:     func() time.Time { return now },
		RandSeed:  55,
	})
	defer reloaded.Close()
	if reloaded.NetworkKey() != "cell:5g" {
		t.Fatalf("expected persisted networkKey cell:5g, got %q", reloaded.NetworkKey())
	}
	if best := reloaded.BestNode(group, cands, ""); best != "JP-B" {
		t.Fatalf("expected JP-B still best on reloaded cell:5g, got %q", best)
	}
	reloaded.SetNetworkKey("wifi:home")
	if best := reloaded.BestNode(group, cands, ""); best != "JP-A" {
		t.Fatalf("expected JP-A still best on reloaded wifi:home, got %q", best)
	}
}
