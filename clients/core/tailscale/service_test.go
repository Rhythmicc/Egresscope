package tailscale

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/metacubex/tailscale/client/local"
	"golang.org/x/net/dns/dnsmessage"
)

func TestSocksBridgeTCPAndClient(t *testing.T) {
	// Start an echo TCP server on loopback.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	bridge, err := newSocksBridge(func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	proxyAddr := fmt.Sprintf("127.0.0.1:%d", bridge.Port())
	conn, err := dialViaSOCKS5(context.Background(), proxyAddr, echoLn.Addr().String())
	if err != nil {
		t.Fatalf("dialViaSOCKS5 failed: %v", err)
	}
	defer conn.Close()

	want := []byte("hello-tailscale-bridge")
	if _, err := conn.Write(want); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestSocksBridgeUDPAssociate(t *testing.T) {
	echoUDP, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer echoUDP.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := echoUDP.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = echoUDP.WriteToUDP(buf[:n], addr)
		}
	}()

	bridge, err := newSocksBridge(func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	ctrl, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", bridge.Port()), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()

	// Greeting + UDP ASSOCIATE
	_, _ = ctrl.Write([]byte{0x05, 0x01, 0x00})
	g := make([]byte, 2)
	_, _ = io.ReadFull(ctrl, g)
	_, _ = ctrl.Write([]byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	rep := make([]byte, 10)
	if _, err := io.ReadFull(ctrl, rep); err != nil {
		t.Fatal(err)
	}
	if rep[1] != 0x00 {
		t.Fatalf("UDP ASSOCIATE rejected: %x", rep)
	}
	relayPort := int(binary.BigEndian.Uint16(rep[8:10]))

	clientUDP, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: relayPort})
	if err != nil {
		t.Fatal(err)
	}
	defer clientUDP.Close()

	pkt, err := buildSocksUDPDatagram(echoUDP.LocalAddr().String(), []byte("ping-udp"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = clientUDP.Write(pkt)
	_ = clientUDP.SetReadDeadline(time.Now().Add(3 * time.Second))
	rbuf := make([]byte, 2048)
	n, err := clientUDP.Read(rbuf)
	if err != nil {
		t.Fatalf("read udp reply failed: %v", err)
	}
	_, payload, err := parseSocksUDPDatagram(rbuf[:n])
	if err != nil || string(payload) != "ping-udp" {
		t.Fatalf("unexpected udp reply: payload=%q err=%v", string(payload), err)
	}
}

func buildTestDNSQuery(t *testing.T, id uint16, name string, qtype dnsmessage.Type) []byte {
	t.Helper()
	n, err := dnsmessage.NewName(name)
	if err != nil {
		t.Fatalf("new dns name %q: %v", name, err)
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:               id,
		RecursionDesired: true,
	})
	if err := b.StartQuestions(); err != nil {
		t.Fatal(err)
	}
	if err := b.Question(dnsmessage.Question{
		Name:  n,
		Type:  qtype,
		Class: dnsmessage.ClassINET,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sendUDPQuery(t *testing.T, port int, raw []byte) []byte {
	t.Helper()
	c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(raw); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2048)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatalf("read dns reply failed: %v", err)
	}
	return buf[:n]
}

func TestDNSForwarderAndPeerSort(t *testing.T) {
	// 1. QueryDNS returns valid wire bytes with hardcoded ID=1 -> forwarder stamps client ID.
	fwd, err := newDNSForwarder(
		func(ctx context.Context, name, qtype string) ([]byte, error) {
			if name == "node1.lan.example.test." && qtype == "A" {
				n := dnsmessage.MustNewName(name)
				return buildAddrDNSResponse(
					dnsmessage.Header{ID: 1, RecursionDesired: true},
					dnsmessage.Question{Name: n, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
					[]netip.Addr{netip.MustParseAddr("100.64.0.8")},
				)
			}
			return nil, errors.New("not found in queryFn")
		},
		func(name string) ([]netip.Addr, bool) {
			if name == "cluster.lan.example.test." {
				return []netip.Addr{netip.MustParseAddr("100.64.0.10")}, true
			}
			return nil, false
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.Close()

	// Case A: QueryDNS hit preserves client transaction ID.
	qA := buildTestDNSQuery(t, 0x4242, "node1.lan.example.test.", dnsmessage.TypeA)
	respA := sendUDPQuery(t, fwd.Port(), qA)
	var p dnsmessage.Parser
	hdr, err := p.Start(respA)
	if err != nil {
		t.Fatalf("parse respA: %v", err)
	}
	if hdr.ID != 0x4242 || hdr.RCode != dnsmessage.RCodeSuccess {
		t.Fatalf("unexpected respA header: id=0x%x rcode=%v", hdr.ID, hdr.RCode)
	}
	if err := p.SkipAllQuestions(); err != nil {
		t.Fatal(err)
	}
	ans, err := p.Answer()
	if err != nil {
		t.Fatalf("expected answer in respA: %v", err)
	}
	if aRec, ok := ans.Body.(*dnsmessage.AResource); !ok || aRec.A != [4]byte{100, 64, 0, 8} {
		t.Fatalf("unexpected A answer: %#v", ans.Body)
	}

	// Case B: QueryDNS fails -> peerLookup fallback answers A and empty NOERROR for AAAA.
	qClusterA := buildTestDNSQuery(t, 0x5151, "cluster.lan.example.test.", dnsmessage.TypeA)
	respClusterA := sendUDPQuery(t, fwd.Port(), qClusterA)
	var p2 dnsmessage.Parser
	hdr2, err := p2.Start(respClusterA)
	if err != nil || hdr2.ID != 0x5151 || hdr2.RCode != dnsmessage.RCodeSuccess {
		t.Fatalf("unexpected cluster A header: hdr=%+v err=%v", hdr2, err)
	}
	_ = p2.SkipAllQuestions()
	ans2, err := p2.Answer()
	if err != nil {
		t.Fatalf("expected cluster A answer: %v", err)
	}
	if aRec, ok := ans2.Body.(*dnsmessage.AResource); !ok || aRec.A != [4]byte{100, 64, 0, 10} {
		t.Fatalf("unexpected cluster A record: %#v", ans2.Body)
	}

	qClusterAAAA := buildTestDNSQuery(t, 0x6262, "cluster.lan.example.test.", dnsmessage.TypeAAAA)
	respClusterAAAA := sendUDPQuery(t, fwd.Port(), qClusterAAAA)
	var p3 dnsmessage.Parser
	hdr3, err := p3.Start(respClusterAAAA)
	if err != nil || hdr3.ID != 0x6262 || hdr3.RCode != dnsmessage.RCodeSuccess {
		t.Fatalf("expected empty NOERROR for IPv4-only peer AAAA: hdr=%+v err=%v", hdr3, err)
	}

	// Case C: Unsupported HTTPS (Type 65) query immediately returns empty NOERROR.
	qHTTPS := buildTestDNSQuery(t, 0x7373, "cluster.lan.example.test.", dnsmessage.Type(65))
	respHTTPS := sendUDPQuery(t, fwd.Port(), qHTTPS)
	var p4 dnsmessage.Parser
	hdr4, err := p4.Start(respHTTPS)
	if err != nil || hdr4.ID != 0x7373 || hdr4.RCode != dnsmessage.RCodeSuccess {
		t.Fatalf("expected immediate NOERROR for HTTPS query: hdr=%+v err=%v", hdr4, err)
	}

	// Case D: Service.lookupPeerAddrs matches DNSName and Name+MagicDNSSuffix case-insensitively.
	svc := &Service{
		magicDNSSuffix: "lan.example.test",
		status: RuntimeStatus{
			Self: &MeshPeer{
				Name:    "MyPhone",
				DNSName: "myphone.lan.example.test",
				Addrs:   []string{"100.64.0.17"},
			},
			Peers: []MeshPeer{
				{
					Name:    "cluster",
					DNSName: "cluster.lan.example.test",
					Addrs:   []string{"100.64.0.2", "fd7a:115c:a1e0::2"},
				},
			},
		},
	}
	if addrs, ok := svc.lookupPeerAddrs("CLUSTER.LAN.EXAMPLE.TEST."); !ok || len(addrs) != 2 || addrs[0].String() != "100.64.0.2" {
		t.Fatalf("unexpected lookupPeerAddrs for cluster: ok=%v addrs=%v", ok, addrs)
	}
	if addrs, ok := svc.lookupPeerAddrs("MyPhone.lan.example.test"); !ok || len(addrs) != 1 || addrs[0].String() != "100.64.0.17" {
		t.Fatalf("unexpected lookupPeerAddrs for self: ok=%v addrs=%v", ok, addrs)
	}

	peers := []MeshPeer{
		{ID: "3", Name: "zebra", Online: true},
		{ID: "1", Name: "alpha", Online: false},
		{ID: "2", Name: "Beta", Online: true},
	}
	sortPeers(peers)
	if peers[0].Name != "Beta" || peers[1].Name != "zebra" || peers[2].Name != "alpha" {
		t.Fatalf("unexpected peer sort order: %+v", peers)
	}
}

func TestShouldHandleICMPAndPingSelf(t *testing.T) {
	svc := &Service{
		peerRoutes:    []string{"10.20.0.0/16"},
		extraPrefixes: parseRoutePrefixes([]string{"172.20.5.0/24", "192.168.50.10", "example.internal"}),
		status: RuntimeStatus{
			Self: &MeshPeer{
				Name:  "self",
				Addrs: []string{"100.64.0.19"},
			},
		},
	}
	// Disabled (lc == nil) must never intercept ICMP.
	if svc.ShouldHandleICMP(netip.MustParseAddr("100.64.0.1")) {
		t.Fatal("expected ShouldHandleICMP=false when lc is nil")
	}

	svc.lc = &local.Client{}
	wantTrue := []string{
		"100.64.0.1",
		"100.127.255.254",
		"fd7a:115c:a1e0::1",
		"10.20.1.5",
		"172.20.5.42",
		"192.168.50.10",
	}
	for _, raw := range wantTrue {
		if !svc.ShouldHandleICMP(netip.MustParseAddr(raw)) {
			t.Fatalf("expected ShouldHandleICMP(%s)=true", raw)
		}
	}
	wantFalse := []string{
		"8.8.8.8",
		"1.1.1.1",
		"127.0.0.1",
		"::1",
		"192.168.50.11",
	}
	for _, raw := range wantFalse {
		if svc.ShouldHandleICMP(netip.MustParseAddr(raw)) {
			t.Fatalf("expected ShouldHandleICMP(%s)=false", raw)
		}
	}

	// Self-IP PingICMP succeeds immediately without hitting network.
	if d, err := svc.PingICMP(context.Background(), netip.MustParseAddr("100.64.0.19")); err != nil || d != 0 {
		t.Fatalf("expected self PingICMP=(0, nil), got (%v, %v)", d, err)
	}

	// Restart signature changes when bindBypass flips on darwin TUN transitions.
	cfg := config.TailscaleConfig{ControlURL: "https://vpn.example.test"}
	sigOff := buildRestartSig(cfg, "host", "DIRECT", 0, false)
	sigOn := buildRestartSig(cfg, "host", "DIRECT", 0, true)
	if sigOff == sigOn {
		t.Fatalf("expected restart sig to change when bindBypass changes: %s", sigOff)
	}
}

func writeFakeFileStore(t *testing.T, path string, entries map[string][]byte) []byte {
	t.Helper()
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestEnsureCleanControlPlaneState(t *testing.T) {
	newSvc := func() (*Service, string, string, string) {
		dir := t.TempDir()
		svc := &Service{
			stateDir: dir,
			logFn:    func(string, string, string) {},
		}
		return svc, filepath.Join(dir, "tailscaled.state"), filepath.Join(dir, "tailscaled.state.bak"), filepath.Join(dir, ".control_url")
	}

	// 1. Legacy unauthenticated _machinekey-only stub + no marker -> switching to Headscale wipes stub.
	svc, stateFile, backupFile, markerFile := newSvc()
	writeFakeFileStore(t, stateFile, map[string][]byte{
		"_machinekey": []byte("privkey:stub"),
	})
	if err := os.WriteFile(backupFile, []byte("backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.ensureCleanControlPlaneState("https://Headscale.Example.com/")
	if _, err := os.Stat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("expected unauthenticated stub wiped on legacy -> headscale switch, err=%v", err)
	}
	if _, err := os.Stat(backupFile); !os.IsNotExist(err) {
		t.Fatalf("expected tailscaled.state.bak wiped, err=%v", err)
	}
	if marker, err := os.ReadFile(markerFile); err != nil || string(marker) != "https://headscale.example.com\n" {
		t.Fatalf("unexpected marker: %q (err=%v)", string(marker), err)
	}

	// 2. Legacy logged-in official Tailscale profile + no marker -> switching to Headscale wipes official state.
	svc, stateFile, _, _ = newSvc()
	writeFakeFileStore(t, stateFile, map[string][]byte{
		"_current-profile": []byte("profile-1"),
		"profile-1":        []byte(`{"ControlURL":"https://controlplane.tailscale.com"}`),
	})
	svc.ensureCleanControlPlaneState("https://headscale.example.com")
	if _, err := os.Stat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("expected legacy official state wiped on switch to headscale, err=%v", err)
	}

	// 3. Legacy authenticated Headscale profile + NO marker -> upgrading with same Headscale URL preserves state!
	svc, stateFile, _, markerFile = newSvc()
	origHeadscale := writeFakeFileStore(t, stateFile, map[string][]byte{
		"_machinekey":      []byte("privkey:real"),
		"_current-profile": []byte("profile-bf94"),
		"profile-bf94":     []byte(`{"ControlURL":"https://headscale.example.com"}`),
	})
	svc.ensureCleanControlPlaneState("https://Headscale.Example.com/")
	if raw, err := os.ReadFile(stateFile); err != nil || !bytes.Equal(raw, origHeadscale) {
		t.Fatalf("expected authenticated legacy Headscale state preserved, got err=%v len=%d", err, len(raw))
	}
	if marker, err := os.ReadFile(markerFile); err != nil || string(marker) != "https://headscale.example.com\n" {
		t.Fatalf("expected .control_url written on legacy preserve, got %q (err=%v)", string(marker), err)
	}

	// 4. Unparseable non-JSON legacy state + no marker -> fail-safe preserves state.
	svc, stateFile, _, _ = newSvc()
	if err := os.WriteFile(stateFile, []byte("not-json-legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.ensureCleanControlPlaneState("https://headscale.example.com")
	if raw, err := os.ReadFile(stateFile); err != nil || string(raw) != "not-json-legacy" {
		t.Fatalf("expected unparseable legacy state preserved fail-safe, got %q (err=%v)", string(raw), err)
	}

	// 5. Marker-tracked transitions: same normalized URL preserves; Headscale -> official ("" or default URL) wipes.
	svc, stateFile, _, _ = newSvc()
	svc.ensureCleanControlPlaneState("https://Headscale.Example.com/")
	if err := os.WriteFile(stateFile, []byte("headscale-profile"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.ensureCleanControlPlaneState("https://headscale.example.com")
	if raw, err := os.ReadFile(stateFile); err != nil || string(raw) != "headscale-profile" {
		t.Fatalf("expected state preserved when URL unchanged, got %q (err=%v)", string(raw), err)
	}
	svc.ensureCleanControlPlaneState("https://controlplane.tailscale.com/")
	if _, err := os.Stat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("expected state wiped when switching headscale -> official, err=%v", err)
	}
}
