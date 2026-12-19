package tailscale

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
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

func TestDNSForwarderAndPeerSort(t *testing.T) {
	mockDNS, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer mockDNS.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, addr, err := mockDNS.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = mockDNS.WriteToUDP(append([]byte("RESP:"), buf[:n]...), addr)
		}
	}()

	fwd, err := newDNSForwarder(func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, mockDNS.LocalAddr().String())
	})
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.Close()

	c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: fwd.Port()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("q1"))
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "RESP:q1" {
		t.Fatalf("unexpected dns reply: %q err=%v", string(buf[:n]), err)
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
