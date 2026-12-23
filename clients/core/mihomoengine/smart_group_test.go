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
