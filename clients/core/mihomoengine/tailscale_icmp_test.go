package mihomoengine

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/metacubex/sing/common/buf"
)

type stubICMPForwarder struct {
	allow map[netip.Addr]bool
	err   error
	delay time.Duration
}

func (s *stubICMPForwarder) ShouldHandleICMP(addr netip.Addr) bool {
	return s.allow[addr.Unmap()]
}

func (s *stubICMPForwarder) PingICMP(ctx context.Context, addr netip.Addr) (time.Duration, error) {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if s.err != nil {
		return 0, s.err
	}
	return 18 * time.Millisecond, nil
}

type captureRouteContext struct {
	mu      sync.Mutex
	packets [][]byte
	ch      chan []byte
}

func newCaptureRouteContext() *captureRouteContext {
	return &captureRouteContext{ch: make(chan []byte, 4)}
}

func (c *captureRouteContext) WritePacket(pkt []byte) error {
	cp := make([]byte, len(pkt))
	copy(cp, pkt)
	c.mu.Lock()
	c.packets = append(c.packets, cp)
	c.mu.Unlock()
	select {
	case c.ch <- cp:
	default:
	}
	return nil
}

func buildTestIPv4EchoRequest(src, dst netip.Addr, ident, seq uint16, payload []byte) []byte {
	icmpLen := 8 + len(payload)
	pkt := make([]byte, 20+icmpLen)
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 64
	pkt[9] = icmpProtocolV4
	s4, d4 := src.As4(), dst.As4()
	copy(pkt[12:16], s4[:])
	copy(pkt[16:20], d4[:])
	binary.BigEndian.PutUint16(pkt[10:12], internetChecksum(pkt[:20]))

	icmp := pkt[20:]
	icmp[0] = icmpV4EchoRequest
	icmp[1] = 0
	binary.BigEndian.PutUint16(icmp[4:6], ident)
	binary.BigEndian.PutUint16(icmp[6:8], seq)
	copy(icmp[8:], payload)
	binary.BigEndian.PutUint16(icmp[2:4], internetChecksum(icmp))
	return pkt
}

func buildTestIPv6EchoRequest(src, dst netip.Addr, ident, seq uint16, payload []byte) []byte {
	icmpLen := 8 + len(payload)
	pkt := make([]byte, 40+icmpLen)
	pkt[0] = 0x60
	binary.BigEndian.PutUint16(pkt[4:6], uint16(icmpLen))
	pkt[6] = icmpProtocolV6
	pkt[7] = 64
	s16, d16 := src.As16(), dst.As16()
	copy(pkt[8:24], s16[:])
	copy(pkt[24:40], d16[:])

	icmp := pkt[40:]
	icmp[0] = icmpV6EchoRequest
	icmp[1] = 0
	binary.BigEndian.PutUint16(icmp[4:6], ident)
	binary.BigEndian.PutUint16(icmp[6:8], seq)
	copy(icmp[8:], payload)
	binary.BigEndian.PutUint16(icmp[2:4], icmpv6Checksum(s16, d16, icmp))
	return pkt
}

func TestTSNetICMPDestinationIPv4Reply(t *testing.T) {
	src := netip.MustParseAddr("198.18.0.1")
	dst := netip.MustParseAddr("100.64.0.1")
	payload := []byte("egresscope-tailscale-ping-v4!")

	fwd := &stubICMPForwarder{allow: map[netip.Addr]bool{dst: true}}
	rc := newCaptureRouteContext()
	dest := newTSNetICMPDestination(context.Background(), fwd, dst, rc, 5*time.Second)
	defer dest.Close()

	reqBytes := buildTestIPv4EchoRequest(src, dst, 0x1234, 7, payload)
	b := buf.As(reqBytes)
	if err := dest.WritePacket(b); err != nil {
		t.Fatalf("WritePacket failed: %v", err)
	}

	select {
	case reply := <-rc.ch:
		if len(reply) != len(reqBytes) {
			t.Fatalf("reply len=%d want=%d", len(reply), len(reqBytes))
		}
		if reply[0] != 0x45 || reply[9] != icmpProtocolV4 {
			t.Fatalf("unexpected IPv4 header: ver/ihl=0x%x proto=%d", reply[0], reply[9])
		}
		if got := internetChecksum(reply[:20]); got != 0 {
			t.Fatalf("invalid IPv4 header checksum residual: 0x%x", got)
		}
		gotSrc := netip.AddrFrom4([4]byte(reply[12:16]))
		gotDst := netip.AddrFrom4([4]byte(reply[16:20]))
		if gotSrc != dst || gotDst != src {
			t.Fatalf("expected swapped src=%s dst=%s, got src=%s dst=%s", dst, src, gotSrc, gotDst)
		}
		icmp := reply[20:]
		if icmp[0] != icmpV4EchoReply || icmp[1] != 0 {
			t.Fatalf("unexpected ICMPv4 type=%d code=%d", icmp[0], icmp[1])
		}
		if got := internetChecksum(icmp); got != 0 {
			t.Fatalf("invalid ICMPv4 checksum residual: 0x%x", got)
		}
		if gotIdent := binary.BigEndian.Uint16(icmp[4:6]); gotIdent != 0x1234 {
			t.Fatalf("ident=%x want=1234", gotIdent)
		}
		if gotSeq := binary.BigEndian.Uint16(icmp[6:8]); gotSeq != 7 {
			t.Fatalf("seq=%d want=7", gotSeq)
		}
		if string(icmp[8:]) != string(payload) {
			t.Fatalf("payload=%q want=%q", string(icmp[8:]), string(payload))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for IPv4 ICMP echo reply")
	}
}

func TestTSNetICMPDestinationIPv6Reply(t *testing.T) {
	src := netip.MustParseAddr("fdfe:dcba:9876::1")
	dst := netip.MustParseAddr("fd7a:115c:a1e0::1")
	payload := []byte("egresscope-tailscale-ping-v6")

	fwd := &stubICMPForwarder{allow: map[netip.Addr]bool{dst: true}}
	rc := newCaptureRouteContext()
	dest := newTSNetICMPDestination(context.Background(), fwd, dst, rc, 5*time.Second)
	defer dest.Close()

	reqBytes := buildTestIPv6EchoRequest(src, dst, 0xabcd, 3, payload)
	if err := dest.WritePacket(buf.As(reqBytes)); err != nil {
		t.Fatalf("WritePacket failed: %v", err)
	}

	select {
	case reply := <-rc.ch:
		if len(reply) != len(reqBytes) {
			t.Fatalf("reply len=%d want=%d", len(reply), len(reqBytes))
		}
		gotSrc := netip.AddrFrom16([16]byte(reply[8:24]))
		gotDst := netip.AddrFrom16([16]byte(reply[24:40]))
		if gotSrc != dst || gotDst != src {
			t.Fatalf("expected swapped IPv6 src=%s dst=%s, got src=%s dst=%s", dst, src, gotSrc, gotDst)
		}
		icmp := reply[40:]
		if icmp[0] != icmpV6EchoReply || icmp[1] != 0 {
			t.Fatalf("unexpected ICMPv6 type=%d code=%d", icmp[0], icmp[1])
		}
		if got := icmpv6Checksum(gotSrc.As16(), gotDst.As16(), icmp); got != 0 {
			t.Fatalf("invalid ICMPv6 checksum residual: 0x%x", got)
		}
		if binary.BigEndian.Uint16(icmp[4:6]) != 0xabcd || binary.BigEndian.Uint16(icmp[6:8]) != 3 {
			t.Fatalf("unexpected ICMPv6 ident/seq")
		}
		if string(icmp[8:]) != string(payload) {
			t.Fatalf("payload mismatch")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for IPv6 ICMP echo reply")
	}
}

func TestTSNetICMPDestinationOfflineNoFakeReplyAndNonEchoIgnored(t *testing.T) {
	src := netip.MustParseAddr("198.18.0.1")
	dst := netip.MustParseAddr("100.64.0.13")

	fwd := &stubICMPForwarder{
		allow: map[netip.Addr]bool{dst: true},
		err:   errors.New("peer offline"),
	}
	rc := newCaptureRouteContext()
	dest := newTSNetICMPDestination(context.Background(), fwd, dst, rc, 5*time.Second)
	defer dest.Close()

	// Offline peer must produce ZERO reply packets (no fake ping).
	if err := dest.WritePacket(buf.As(buildTestIPv4EchoRequest(src, dst, 1, 1, []byte("abc")))); err != nil {
		t.Fatalf("WritePacket failed: %v", err)
	}
	// Non-echo ICMP (Type 3 Dest Unreachable) must be ignored cleanly.
	nonEcho := buildTestIPv4EchoRequest(src, dst, 1, 2, []byte("abc"))
	nonEcho[20] = 3
	if err := dest.WritePacket(buf.As(nonEcho)); err != nil {
		t.Fatalf("WritePacket non-echo failed: %v", err)
	}

	select {
	case reply := <-rc.ch:
		t.Fatalf("unexpected fake reply for offline peer: %x", reply)
	case <-time.After(150 * time.Millisecond):
	}
}
