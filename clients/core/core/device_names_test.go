package core

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestUnescapeDNSLabelAndMDNSExtraction(t *testing.T) {
	if got := unescapeDNSLabel(`\229\174\162\230\136\191`); got != "客房" {
		t.Fatalf("expected 客房, got %q", got)
	}
	if got := unescapeDNSLabel(`\232\191\158\230\181\169\228\184\158\231\154\132Mac\032mini`); got != "连浩丞的Mac mini" {
		t.Fatalf("expected 连浩丞的Mac mini, got %q", got)
	}
	if got := unescapeDNSLabel(`18ef3ace57f7\@Rhythm~的电视`); got != "18ef3ace57f7@Rhythm~的电视" {
		t.Fatalf("expected unescaped @, got %q", got)
	}

	name, rank := extractMDNSServiceName("_raop._tcp.local.", `18ef3ace57f7\@Rhythm~的电视._raop._tcp.local.`)
	if name != "Rhythm~的电视" || rank != 9 {
		t.Fatalf("unexpected _raop extraction: name=%q rank=%d", name, rank)
	}

	name, rank = extractMDNSServiceName("_companion-link._tcp.local.", `\229\174\162\229\142\133._companion-link._tcp.local.`)
	if name != "客厅" || rank != 10 {
		t.Fatalf("unexpected _companion-link extraction: name=%q rank=%d", name, rank)
	}

	if sensor, _ := extractMDNSServiceName("_hap._tcp.local.", `HomePodSensor\032501371\032F029._hap._tcp.local.`); sensor != "" {
		t.Fatalf("expected HomePodSensor filtered out, got %q", sensor)
	}
}

func TestHumanizeDHCPAndModelAndPriority(t *testing.T) {
	friendly, host, model := humanizeDHCPHostname("lumi-acpartner-mcn02_miapD1B6.")
	if friendly != "Aqara 空调伴侣 (D1B6)" || host != "lumi-acpartner-mcn02_miapD1B6" || model != "Aqara" {
		t.Fatalf("unexpected lumi-acpartner humanization: friendly=%q host=%q model=%q", friendly, host, model)
	}

	friendly, host, _ = humanizeDHCPHostname("bogon.")
	if friendly != "" || host != "" {
		t.Fatalf("expected bogon rejected, got friendly=%q host=%q", friendly, host)
	}

	friendly, host, _ = humanizeDHCPHostname("iPad.")
	if friendly != "iPad" || host != "iPad" {
		t.Fatalf("unexpected iPad humanization: friendly=%q host=%q", friendly, host)
	}

	if m := humanizeHardwareModel("AudioAccessory5,1"); m != "HomePod mini" {
		t.Fatalf("expected HomePod mini, got %q", m)
	}
	if m := humanizeHardwareModel("AppleTV14,1"); m != "Apple TV" {
		t.Fatalf("expected Apple TV, got %q", m)
	}

	// Bonjour UTF-8 friendly name wins over DHCP & mDNS .local host.
	if got := chooseBestDeviceName("Rhythm~的电视", "小米电视", "MITV", "MITV", ""); got != "Rhythm~的电视" {
		t.Fatalf("expected Bonjour service name to win, got %q", got)
	}
	// Clean DHCP name wins over auto-romaji mDNS .local host.
	if got := chooseBestDeviceName("", "iPad", "iPad", "uhiroshiyoutekiiPad-2", ""); got != "iPad" {
		t.Fatalf("expected clean DHCP name to win, got %q", got)
	}
	// mDNS .local host wins when DHCP is bogon (empty after cleaning).
	if got := chooseBestDeviceName("", "", "", "kyaku-4", ""); got != "kyaku-4" {
		t.Fatalf("expected mDNS host fallback, got %q", got)
	}
}

func TestMergeMDNSPacketAndLoopbackRouterRDNS(t *testing.T) {
	// 1. Verify full mDNS packet merging (PTR + SRV + TXT + A).
	_, subnet, _ := net.ParseCIDR("192.168.31.0/24")
	lan := lanNetworkContext{LocalIP: "192.168.31.236", Subnet: subnet}
	targets := map[string]bool{"192.168.31.163": true}

	msg := new(dns.Msg)
	msg.Answer = []dns.RR{
		&dns.PTR{
			Hdr: dns.RR_Header{Name: "_companion-link._tcp.local.", Rrtype: dns.TypePTR, Class: dns.ClassINET},
			Ptr: `\229\174\162\230\136\191._companion-link._tcp.local.`,
		},
	}
	msg.Extra = []dns.RR{
		&dns.SRV{
			Hdr:    dns.RR_Header{Name: `\229\174\162\230\136\191._companion-link._tcp.local.`, Rrtype: dns.TypeSRV, Class: dns.ClassINET},
			Target: "kakubou.local.",
		},
		&dns.TXT{
			Hdr: dns.RR_Header{Name: `\229\174\162\230\136\191._companion-link._tcp.local.`, Rrtype: dns.TypeTXT, Class: dns.ClassINET},
			Txt: []string{"rpMd=AudioAccessory5,1"},
		},
		&dns.A{
			Hdr: dns.RR_Header{Name: "kakubou.local.", Rrtype: dns.TypeA, Class: dns.ClassINET},
			A:   net.ParseIP("192.168.31.163"),
		},
	}

	results := make(map[string]*mdnsDeviceInfo)
	mergeMDNSPacket(results, msg, "192.168.31.163", lan, targets)
	info := results["192.168.31.163"]
	if info == nil || info.serviceName != "客房" || info.hostname != "kakubou" || info.modelHint != "HomePod mini" {
		t.Fatalf("unexpected merged mDNS device info: %+v", info)
	}

	// 2. Verify resolver cold-start wait + caching behavior with a mocked probeFn.
	now := time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC)
	probeCalls := 0
	resolver := newDeviceNameResolver()
	resolver.nowFn = func() time.Time { return now }
	resolver.lanCtxFn = func(_ context.Context) lanNetworkContext { return lan }
	resolver.probeFn = func(_ context.Context, _ lanNetworkContext, ips []string) map[string]resolvedDeviceIdentity {
		probeCalls++
		return map[string]resolvedDeviceIdentity{
			"192.168.31.163": {FriendlyName: "客房", Hostname: "kakubou", ModelHint: "HomePod mini"},
		}
	}

	first := resolver.LookupBatch(context.Background(), []arpNeighbor{{IP: "192.168.31.163", MAC: "58:d3:49:57:67:23"}}, false)
	if first["192.168.31.163"].FriendlyName != "客房" || probeCalls != 1 {
		t.Fatalf("expected cold-start hit with 1 probe call, got %+v calls=%d", first, probeCalls)
	}
	// Second immediate lookup must hit RAM cache without re-probing.
	second := resolver.LookupBatch(context.Background(), []arpNeighbor{{IP: "192.168.31.163", MAC: "58:d3:49:57:67:23"}}, false)
	if second["192.168.31.163"].FriendlyName != "客房" || probeCalls != 1 {
		t.Fatalf("expected cached hit with 1 probe call, got %+v calls=%d", second, probeCalls)
	}
	// Force refresh must trigger a fresh probe.
	_ = resolver.LookupBatch(context.Background(), []arpNeighbor{{IP: "192.168.31.163", MAC: "58:d3:49:57:67:23"}}, true)
	if probeCalls != 2 {
		t.Fatalf("expected force refresh to re-probe, got calls=%d", probeCalls)
	}
}
