package mihomoengine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outbound"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/adapter/provider"
	N "github.com/metacubex/mihomo/common/net"
	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
	"github.com/metacubex/mihomo/hub/executor"
)

func TestWrapSmartGroupsInPlaceAndThreeRegionalModes(t *testing.T) {
	subYAML := []byte(`proxies:
  - {name: "🇺🇸 US-01", type: ss, server: 198.51.100.10, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: "🇺🇸 US-02", type: ss, server: 198.51.100.11, port: 443, cipher: aes-128-gcm, password: p2}
  - {name: "🇯🇵 JP-01", type: ss, server: 198.51.100.12, port: 443, cipher: aes-128-gcm, password: p3}
`)
	rendered, err := config.RenderMihomoConfig(subYAML, config.DefaultSettings(), "secret")
	if err != nil {
		t.Fatalf("RenderMihomoConfig failed: %v", err)
	}
	// Strip GEOIP lines so this unit test stays offline-deterministic on CI runners without geoip.metadb.
	var filteredLines []string
	for _, line := range strings.Split(string(rendered), "\n") {
		if strings.Contains(line, "GEOIP,") {
			continue
		}
		filteredLines = append(filteredLines, line)
	}
	rendered = []byte(strings.Join(filteredLines, "\n"))

	cfg, err := executor.ParseWithBytes(rendered)
	if err != nil {
		t.Fatalf("executor.ParseWithBytes failed: %v", err)
	}

	smartEng := smart.NewEngine(smart.EngineOptions{RandSeed: 7})
	defer smartEng.Close()

	wrapped := WrapSmartGroups(cfg, smartEng)
	if wrapped != 2 {
		t.Fatalf("expected 2 wrapped smart groups (US & JP), got %d", wrapped)
	}

	// Verify 🇺🇸 美国智能 is wrapped in-place and emits JSON type "Smart".
	usSmartProxy := cfg.Proxies["🇺🇸 美国智能"]
	if usSmartProxy == nil {
		t.Fatal("missing 🇺🇸 美国智能 proxy")
	}
	sg, ok := usSmartProxy.Adapter().(*SmartGroup)
	if !ok {
		t.Fatalf("expected 🇺🇸 美国智能 adapter to be *SmartGroup, got %T", usSmartProxy.Adapter())
	}
	rawJSON, err := sg.MarshalJSON()
	if err != nil {
		t.Fatalf("SmartGroup.MarshalJSON failed: %v", err)
	}
	var parsedJSON map[string]any
	if err := json.Unmarshal(rawJSON, &parsedJSON); err != nil {
		t.Fatalf("unmarshal SmartGroup JSON failed: %v", err)
	}
	if parsedJSON["type"] != "Smart" || parsedJSON["smart"] != true {
		t.Fatalf("unexpected SmartGroup JSON payload: %+v", parsedJSON)
	}

	// Verify 🇺🇸 美国最佳 stays URLTest and 🇺🇸 美国均衡 stays LoadBalance.
	if cfg.Proxies["🇺🇸 美国最佳"].Type() != C.URLTest {
		t.Fatalf("expected 🇺🇸 美国最佳 to remain URLTest, got %v", cfg.Proxies["🇺🇸 美国最佳"].Type())
	}
	if _, isSmart := cfg.Proxies["🇺🇸 美国均衡"].Adapter().(*SmartGroup); isSmart {
		t.Fatalf("🇺🇸 美国均衡 must remain plain LoadBalance, not wrapped as SmartGroup")
	}
	if cfg.Proxies["🇺🇸 美国均衡"].Type() != C.LoadBalance {
		t.Fatalf("expected 🇺🇸 美国均衡 to remain LoadBalance, got %v", cfg.Proxies["🇺🇸 美国均衡"].Type())
	}

	// Verify parent Selector 🇺🇸 美国 defaults to 🇺🇸 美国智能 and points to the EXACT same *adapter.Proxy pointer.
	usParent := cfg.Proxies["🇺🇸 美国"]
	if usParent == nil {
		t.Fatal("missing 🇺🇸 美国 parent selector")
	}
	sel, ok := usParent.Adapter().(*outboundgroup.Selector)
	if !ok {
		t.Fatalf("expected 🇺🇸 美国 to be *Selector, got %T", usParent.Adapter())
	}
	if sel.Now() != "🇺🇸 美国智能" {
		t.Fatalf("expected 🇺🇸 美国 default selection to be 🇺🇸 美国智能, got %q", sel.Now())
	}
	if sel.Proxies()[0] != usSmartProxy {
		t.Fatalf("expected parent Selector to share the exact mutated *adapter.Proxy pointer")
	}
}

type mockDialAdapter struct {
	*outbound.Base
	dialFn func(ctx context.Context, metadata *C.Metadata) (C.Conn, error)
}

func (m *mockDialAdapter) DialContext(ctx context.Context, metadata *C.Metadata) (C.Conn, error) {
	return m.dialFn(ctx, metadata)
}

type fakeMihomoConn struct {
	N.ExtendedConn
	chains C.Chain
}

func (f *fakeMihomoConn) Chains() C.Chain                     { return f.chains }
func (f *fakeMihomoConn) ProviderChains() C.Chain             { return nil }
func (f *fakeMihomoConn) AppendToChains(ad C.ProxyAdapter)    { f.chains = append(f.chains, ad.Name()) }
func (f *fakeMihomoConn) RemoteDestination() string           { return "127.0.0.1:0" }

func TestSmartGroupFastFailoverAndRealTTFB(t *testing.T) {
	// Start a local echo server that replies after 15ms so real TTFB is measurable.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 64)
				n, rerr := conn.Read(buf)
				if rerr != nil || n == 0 {
					return
				}
				time.Sleep(15 * time.Millisecond)
				_, _ = conn.Write([]byte("pong"))
			}(c)
		}
	}()

	deadProxy := adapter.NewProxy(&mockDialAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "DeadNode", Type: C.Socks5}),
		dialFn: func(context.Context, *C.Metadata) (C.Conn, error) {
			return nil, errors.New("connection refused")
		},
	})
	goodProxy := adapter.NewProxy(&mockDialAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "GoodNode", Type: C.Socks5}),
		dialFn: func(ctx context.Context, _ *C.Metadata) (C.Conn, error) {
			raw, derr := (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
			if derr != nil {
				return nil, derr
			}
			return &fakeMihomoConn{ExtendedConn: N.NewExtendedConn(raw), chains: C.Chain{"GoodNode"}}, nil
		},
	})

	hc := provider.NewHealthCheck([]C.Proxy{deadProxy, goodProxy}, C.DefaultTestURL, 5000, 300, true, nil)
	pd, err := provider.NewCompatibleProvider("🇺🇸 美国智能", []C.Proxy{deadProxy, goodProxy}, hc)
	if err != nil {
		t.Fatal(err)
	}
	lb, err := outboundgroup.NewLoadBalance(
		outboundgroup.GroupCommonOption{Name: "🇺🇸 美国智能", Type: "load-balance", URL: C.DefaultTestURL},
		outboundgroup.LoadBalanceOption{Strategy: "consistent-hashing"},
		nil,
		[]P.ProxyProvider{pd},
	)
	if err != nil {
		t.Fatal(err)
	}

	smartEng := smart.NewEngine(smart.EngineOptions{RandSeed: 1})
	defer smartEng.Close()
	sg := NewSmartGroup(lb, smartEng, C.DefaultTestURL)

	// Pin DeadNode first to force deterministic Fast Failover to GoodNode on first DialContext.
	sg.ForceSet("DeadNode")
	meta := &C.Metadata{Host: "api.openai.com", DstPort: 443}
	conn, err := sg.DialContext(context.Background(), meta)
	if err != nil {
		t.Fatalf("expected Fast Failover to succeed via GoodNode, got err=%v", err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	reply := make([]byte, 16)
	n, err := conn.Read(reply)
	if err != nil || string(reply[:n]) != "pong" {
		t.Fatalf("Read failed: n=%d reply=%q err=%v", n, string(reply[:n]), err)
	}
	_ = conn.Close()

	snap := smartEng.Snapshot()
	if snap.TotalFailovers < 1 {
		t.Fatalf("expected at least 1 recorded failover, got %+v", snap)
	}
	if len(snap.Groups) != 1 || len(snap.Groups[0].Sites) != 1 {
		t.Fatalf("expected 1 learned site in snapshot, got %+v", snap)
	}
	site := snap.Groups[0].Sites[0]
	if site.Site != "openai.com" || site.PreferredNode != "GoodNode" || site.TTFBMs < 10 {
		t.Fatalf("unexpected learned site metrics: %+v", site)
	}
}

func TestWrapSmartGroupsExtractsTestURLAndSyncLiveHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	testURL := srv.URL + "/generate_204"

	subYAML := []byte(`proxies:
  - {name: "🇺🇸 US-Live", type: ss, server: 198.51.100.10, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: "🇺🇸 US-Dead", type: ss, server: 198.51.100.11, port: 443, cipher: aes-128-gcm, password: p2}
proxy-groups:
  - name: "🇺🇸 美国智能"
    type: url-test
    url: "` + testURL + `"
    interval: 300
    proxies: ["🇺🇸 US-Live", "🇺🇸 US-Dead"]
`)
	cfg, err := executor.ParseWithBytes(subYAML)
	if err != nil {
		t.Fatalf("executor.ParseWithBytes failed: %v", err)
	}

	// Replace inner adapters so URLTest hits local httptest server for US-Live and fails immediately for US-Dead.
	liveAP := cfg.Proxies["🇺🇸 US-Live"].(*adapter.Proxy)
	liveAP.ProxyAdapter = &mockDialAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "🇺🇸 US-Live", Type: C.Socks5}),
		dialFn: func(ctx context.Context, _ *C.Metadata) (C.Conn, error) {
			raw, derr := (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
			if derr != nil {
				return nil, derr
			}
			return &fakeMihomoConn{ExtendedConn: N.NewExtendedConn(raw), chains: C.Chain{"🇺🇸 US-Live"}}, nil
		},
	}
	deadAP := cfg.Proxies["🇺🇸 US-Dead"].(*adapter.Proxy)
	deadAP.ProxyAdapter = &mockDialAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "🇺🇸 US-Dead", Type: C.Socks5}),
		dialFn: func(context.Context, *C.Metadata) (C.Conn, error) {
			return nil, errors.New("connection refused")
		},
	}

	smartEng := smart.NewEngine(smart.EngineOptions{RandSeed: 7})
	defer smartEng.Close()

	groups := wrapSmartGroupsCollect(cfg, smartEng)
	if len(groups) != 1 {
		t.Fatalf("expected 1 wrapped group, got %d", len(groups))
	}
	if groups[0].testURL != testURL {
		t.Fatalf("expected extracted testURL %q, got %q", testURL, groups[0].testURL)
	}

	// Run real Mihomo URLTest on both proxies so ExtraDelayHistories is populated authentically.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	delay, err := liveAP.URLTest(ctx, testURL, nil)
	if err != nil || delay == 0 {
		t.Fatalf("expected liveAP.URLTest to succeed, got delay=%d err=%v", delay, err)
	}
	if _, derr := deadAP.URLTest(ctx, testURL, nil); derr == nil {
		t.Fatalf("expected deadAP.URLTest to fail")
	}

	groups[0].SyncLiveHealth()
	snap := smartEng.Snapshot()
	if len(snap.Groups) != 1 || len(snap.Groups[0].Nodes) != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	top := snap.Groups[0].Nodes[0]
	bottom := snap.Groups[0].Nodes[1]
	if top.Name != "🇺🇸 US-Live" || top.URLTestMs == 0 {
		t.Fatalf("expected US-Live with positive delay on top, got %+v", top)
	}
	if bottom.Name != "🇺🇸 US-Dead" || bottom.Score > 5.0 || bottom.Reason != "节点离线" {
		t.Fatalf("expected US-Dead offline at bottom, got %+v", bottom)
	}
}

func TestTelemetryConnClassifiesLongSilentCloseAsTimeoutAndURLTestSyncs(t *testing.T) {
	smartEng := smart.NewEngine(smart.EngineOptions{RandSeed: 9})
	defer smartEng.Close()
	smartEng.SyncGroup("🇺🇸 美国智能", []string{"StallNode"})

	c1, c2 := net.Pipe()
	defer c2.Close()
	probeCalled := false
	tc := &telemetryConn{
		Conn:      &fakeMihomoConn{ExtendedConn: N.NewExtendedConn(c1), chains: C.Chain{"StallNode"}},
		engine:    smartEng,
		group:     "🇺🇸 美国智能",
		node:      "StallNode",
		site:      "example.com",
		dialedAt:  time.Now().Add(-2500 * time.Millisecond),
		dialMs:    1,
		onTimeout: func(string) { probeCalled = true },
	}
	tc.firstWriteDone.Store(true)
	tc.mu.Lock()
	tc.firstWriteAt = time.Now().Add(-2200 * time.Millisecond)
	tc.mu.Unlock()
	_ = tc.Close()

	recs := smartEng.ExportTelemetry()
	if len(recs) != 1 || recs[0].Outcome != smart.OutcomeTimeout {
		t.Fatalf("expected OutcomeTimeout on post-write silent stall close, got %+v", recs)
	}
	if !probeCalled {
		t.Fatalf("expected onTimeout stall probe callback to fire")
	}

	// Verify SmartGroup.URLTest delegates and syncs live health into Smart Engine.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	utYAML := []byte(`proxies:
  - {name: "GoodNode", type: ss, server: 198.51.100.10, port: 443, cipher: aes-128-gcm, password: p1}
proxy-groups:
  - name: "🇯🇵 日本智能"
    type: url-test
    url: "` + srv.URL + `"
    interval: 300
    proxies: ["GoodNode"]
`)
	cfg, err := executor.ParseWithBytes(utYAML)
	if err != nil {
		t.Fatal(err)
	}
	goodAP := cfg.Proxies["GoodNode"].(*adapter.Proxy)
	goodAP.ProxyAdapter = &mockDialAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "GoodNode", Type: C.Socks5}),
		dialFn: func(ctx context.Context, _ *C.Metadata) (C.Conn, error) {
			raw, derr := (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
			if derr != nil {
				return nil, derr
			}
			return &fakeMihomoConn{ExtendedConn: N.NewExtendedConn(raw), chains: C.Chain{"GoodNode"}}, nil
		},
	}
	groups := wrapSmartGroupsCollect(cfg, smartEng)
	if len(groups) != 1 {
		t.Fatalf("expected 1 wrapped group, got %d", len(groups))
	}
	sg := groups[0]
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	mp, err := sg.URLTest(ctx, srv.URL, nil)
	if err != nil || mp["GoodNode"] == 0 {
		t.Fatalf("SmartGroup.URLTest failed: mp=%+v err=%v", mp, err)
	}
	snap := smartEng.Snapshot()
	var jpNode *smart.NodeSnapshot
	for i := range snap.Groups {
		if snap.Groups[i].Name == "🇯🇵 日本智能" && len(snap.Groups[i].Nodes) > 0 {
			jpNode = &snap.Groups[i].Nodes[0]
		}
	}
	if jpNode == nil || jpNode.URLTestMs == 0 {
		t.Fatalf("expected SmartGroup.URLTest to sync URLTestMs into smart.Engine, got %+v", snap)
	}
}

func TestNormalizeAnyTLSProxyMapClampsLegacyDefaults(t *testing.T) {
	legacy := map[string]any{
		"name":                        "AnyTLS-Legacy",
		"type":                        "anytls",
		"server":                      "198.51.100.1",
		"port":                        443,
		"password":                    "demo",
		"idle-session-check-interval": 30,
		"idle-session-timeout":        30,
		"min-idle-session":            2,
	}
	normalizeAnyTLSProxyMap(legacy)
	if legacy["idle-session-check-interval"] != 6 || legacy["idle-session-timeout"] != 8 || legacy["min-idle-session"] != 0 {
		t.Fatalf("expected legacy anytls clamped to 6/8/0, got %+v", legacy)
	}

	noReuse := map[string]any{
		"name":                 "AnyTLS-NoReuse",
		"type":                 "anytls",
		"disable-reuse":        true,
		"idle-session-timeout": 30,
	}
	normalizeAnyTLSProxyMap(noReuse)
	if noReuse["idle-session-timeout"] != 30 {
		t.Fatalf("expected disable-reuse anytls untouched, got %+v", noReuse)
	}

	ss := map[string]any{"name": "SS", "type": "ss"}
	normalizeAnyTLSProxyMap(ss)
	if _, ok := ss["idle-session-timeout"]; ok {
		t.Fatalf("expected non-anytls untouched, got %+v", ss)
	}
}
