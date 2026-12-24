package mihomoengine

import (
	"context"
	"encoding/binary"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/log"
	tun "github.com/metacubex/sing-tun"
	"github.com/metacubex/sing/common/buf"
)

// ICMPForwarder handles real L3 ICMP Echo pings for Tailscale destinations inside the embedded TUN.
type ICMPForwarder interface {
	ShouldHandleICMP(addr netip.Addr) bool
	PingICMP(ctx context.Context, addr netip.Addr) (time.Duration, error)
}

const (
	icmpProtocolV4 = 1
	icmpProtocolV6 = 58

	icmpV4EchoReply   = 0
	icmpV4EchoRequest = 8

	icmpV6EchoRequest = 128
	icmpV6EchoReply   = 129

	tsICMPPingTimeout = 4 * time.Second
	tsICMPMaxInFlight = 32
)

type icmpEchoRequest struct {
	isV6    bool
	src     netip.Addr
	dst     netip.Addr
	ident   uint16
	seq     uint16
	payload []byte
}

func parseICMPEchoRequest(pkt []byte) (icmpEchoRequest, bool) {
	if len(pkt) < 1 {
		return icmpEchoRequest{}, false
	}
	ver := pkt[0] >> 4
	switch ver {
	case 4:
		if len(pkt) < 20 {
			return icmpEchoRequest{}, false
		}
		ihl := int(pkt[0]&0x0f) * 4
		if ihl < 20 || len(pkt) < ihl {
			return icmpEchoRequest{}, false
		}
		totalLen := int(binary.BigEndian.Uint16(pkt[2:4]))
		if totalLen < ihl+8 || totalLen > len(pkt) {
			return icmpEchoRequest{}, false
		}
		if pkt[9] != icmpProtocolV4 {
			return icmpEchoRequest{}, false
		}
		icmp := pkt[ihl:totalLen]
		if icmp[0] != icmpV4EchoRequest || icmp[1] != 0 {
			return icmpEchoRequest{}, false
		}
		src := netip.AddrFrom4([4]byte(pkt[12:16]))
		dst := netip.AddrFrom4([4]byte(pkt[16:20]))
		payload := make([]byte, len(icmp)-8)
		copy(payload, icmp[8:])
		return icmpEchoRequest{
			isV6:    false,
			src:     src,
			dst:     dst,
			ident:   binary.BigEndian.Uint16(icmp[4:6]),
			seq:     binary.BigEndian.Uint16(icmp[6:8]),
			payload: payload,
		}, true

	case 6:
		if len(pkt) < 48 {
			return icmpEchoRequest{}, false
		}
		payloadLen := int(binary.BigEndian.Uint16(pkt[4:6]))
		if payloadLen < 8 || 40+payloadLen > len(pkt) {
			return icmpEchoRequest{}, false
		}
		if pkt[6] != icmpProtocolV6 {
			return icmpEchoRequest{}, false
		}
		icmp := pkt[40 : 40+payloadLen]
		if icmp[0] != icmpV6EchoRequest || icmp[1] != 0 {
			return icmpEchoRequest{}, false
		}
		src := netip.AddrFrom16([16]byte(pkt[8:24]))
		dst := netip.AddrFrom16([16]byte(pkt[24:40]))
		payload := make([]byte, len(icmp)-8)
		copy(payload, icmp[8:])
		return icmpEchoRequest{
			isV6:    true,
			src:     src,
			dst:     dst,
			ident:   binary.BigEndian.Uint16(icmp[4:6]),
			seq:     binary.BigEndian.Uint16(icmp[6:8]),
			payload: payload,
		}, true

	default:
		return icmpEchoRequest{}, false
	}
}

func buildICMPEchoReply(req icmpEchoRequest) []byte {
	icmpLen := 8 + len(req.payload)
	if !req.isV6 {
		totalLen := 20 + icmpLen
		pkt := make([]byte, totalLen)
		// IPv4 header
		pkt[0] = 0x45 // version 4, IHL 5
		pkt[1] = 0x00
		binary.BigEndian.PutUint16(pkt[2:4], uint16(totalLen))
		binary.BigEndian.PutUint16(pkt[4:6], req.seq)
		binary.BigEndian.PutUint16(pkt[6:8], 0)
		pkt[8] = 64 // TTL
		pkt[9] = icmpProtocolV4
		// Swap src/dst: reply comes from req.dst -> req.src
		src4 := req.dst.As4()
		dst4 := req.src.As4()
		copy(pkt[12:16], src4[:])
		copy(pkt[16:20], dst4[:])
		binary.BigEndian.PutUint16(pkt[10:12], internetChecksum(pkt[:20]))

		// ICMPv4 Echo Reply
		icmp := pkt[20:]
		icmp[0] = icmpV4EchoReply
		icmp[1] = 0
		binary.BigEndian.PutUint16(icmp[4:6], req.ident)
		binary.BigEndian.PutUint16(icmp[6:8], req.seq)
		copy(icmp[8:], req.payload)
		binary.BigEndian.PutUint16(icmp[2:4], internetChecksum(icmp))
		return pkt
	}

	// IPv6 + ICMPv6 Echo Reply
	totalLen := 40 + icmpLen
	pkt := make([]byte, totalLen)
	pkt[0] = 0x60 // version 6
	binary.BigEndian.PutUint16(pkt[4:6], uint16(icmpLen))
	pkt[6] = icmpProtocolV6
	pkt[7] = 64 // Hop Limit
	src16 := req.dst.As16()
	dst16 := req.src.As16()
	copy(pkt[8:24], src16[:])
	copy(pkt[24:40], dst16[:])

	icmp := pkt[40:]
	icmp[0] = icmpV6EchoReply
	icmp[1] = 0
	binary.BigEndian.PutUint16(icmp[4:6], req.ident)
	binary.BigEndian.PutUint16(icmp[6:8], req.seq)
	copy(icmp[8:], req.payload)
	binary.BigEndian.PutUint16(icmp[2:4], icmpv6Checksum(src16, dst16, icmp))
	return pkt
}

func internetChecksum(data []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func icmpv6Checksum(src, dst [16]byte, icmp []byte) uint16 {
	var sum uint32
	for i := 0; i < 16; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(src[i : i+2]))
		sum += uint32(binary.BigEndian.Uint16(dst[i : i+2]))
	}
	length := uint32(len(icmp))
	sum += length >> 16
	sum += length & 0xffff
	sum += uint32(icmpProtocolV6)

	for i := 0; i+1 < len(icmp); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(icmp[i : i+2]))
	}
	if len(icmp)%2 == 1 {
		sum += uint32(icmp[len(icmp)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

var _ tun.DirectRouteDestination = (*tsnetICMPDestination)(nil)

type tsnetICMPDestination struct {
	ctx          context.Context
	cancel       context.CancelFunc
	fwd          ICMPForwarder
	destination  netip.Addr
	routeContext tun.DirectRouteContext
	timeout      time.Duration

	lastActive atomic.Int64
	closed     atomic.Bool
	writeMu    sync.Mutex
	sem        chan struct{}
}

func newTSNetICMPDestination(
	parent context.Context,
	fwd ICMPForwarder,
	destination netip.Addr,
	routeContext tun.DirectRouteContext,
	timeout time.Duration,
) *tsnetICMPDestination {
	if parent == nil {
		parent = context.Background()
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithCancel(parent)
	d := &tsnetICMPDestination{
		ctx:          ctx,
		cancel:       cancel,
		fwd:          fwd,
		destination:  destination,
		routeContext: routeContext,
		timeout:      timeout,
		sem:          make(chan struct{}, tsICMPMaxInFlight),
	}
	d.lastActive.Store(time.Now().UnixNano())
	return d
}

func (d *tsnetICMPDestination) WritePacket(packet *buf.Buffer) error {
	if d.closed.Load() {
		return nil
	}
	d.lastActive.Store(time.Now().UnixNano())
	if packet == nil || packet.Len() == 0 {
		return nil
	}

	req, ok := parseICMPEchoRequest(packet.Bytes())
	if !ok {
		return nil
	}

	select {
	case d.sem <- struct{}{}:
	default:
		// Drop excess burst rather than spawning unbounded goroutines.
		return nil
	}

	go func(req icmpEchoRequest) {
		defer func() { <-d.sem }()
		pingCtx, cancel := context.WithTimeout(d.ctx, tsICMPPingTimeout)
		defer cancel()

		_, err := d.fwd.PingICMP(pingCtx, req.dst)
		if err != nil {
			log.Debugln("[ICMP] Tailscale ping %s failed: %v", req.dst, err)
			return
		}
		if d.closed.Load() {
			return
		}
		d.lastActive.Store(time.Now().UnixNano())
		reply := buildICMPEchoReply(req)
		d.writeMu.Lock()
		defer d.writeMu.Unlock()
		if d.closed.Load() {
			return
		}
		if err := d.routeContext.WritePacket(reply); err != nil {
			log.Debugln("[ICMP] write Tailscale echo reply for %s failed: %v", req.dst, err)
		}
	}(req)
	return nil
}

func (d *tsnetICMPDestination) Close() error {
	if d.closed.Swap(true) {
		return nil
	}
	d.cancel()
	return nil
}

func (d *tsnetICMPDestination) IsClosed() bool {
	if d.closed.Load() {
		return true
	}
	last := time.Unix(0, d.lastActive.Load())
	if time.Since(last) > d.timeout {
		_ = d.Close()
		return true
	}
	return false
}
