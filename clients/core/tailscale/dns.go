package tailscale

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

type dnsQueryFunc func(ctx context.Context, name, qtype string) ([]byte, error)
type peerLookupFunc func(name string) ([]netip.Addr, bool)

// dnsForwarder listens on 127.0.0.1:0 (UDP) and answers MagicDNS queries via tsnet's
// LocalClient.QueryDNS API (with an in-memory Tailnet peer table fallback).
type dnsForwarder struct {
	conn       *net.UDPConn
	port       int
	queryFn    dnsQueryFunc
	peerLookup peerLookupFunc

	mu     sync.Mutex
	closed bool
	ctx    context.Context
	cancel context.CancelFunc
}

func newDNSForwarder(queryFn dnsQueryFunc, peerLookup peerLookupFunc) (*dnsForwarder, error) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, fmt.Errorf("listen magicdns forwarder: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &dnsForwarder{
		conn:       conn,
		port:       conn.LocalAddr().(*net.UDPAddr).Port,
		queryFn:    queryFn,
		peerLookup: peerLookup,
		ctx:        ctx,
		cancel:     cancel,
	}
	go f.serveLoop()
	return f, nil
}

func (f *dnsForwarder) Port() int {
	return f.port
}

func (f *dnsForwarder) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	f.mu.Unlock()
	f.cancel()
	return f.conn.Close()
}

func (f *dnsForwarder) serveLoop() {
	buf := make([]byte, 4096)
	for {
		n, clientAddr, err := f.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-f.ctx.Done():
				return
			default:
				continue
			}
		}
		query := make([]byte, n)
		copy(query, buf[:n])
		go f.handleQuery(query, clientAddr)
	}
}

func (f *dnsForwarder) handleQuery(query []byte, clientAddr *net.UDPAddr) {
	var p dnsmessage.Parser
	hdr, err := p.Start(query)
	if err != nil {
		return
	}
	q, err := p.Question()
	if err != nil {
		return
	}

	qTypeStr, supported := dnsTypeToString(q.Type)
	if !supported {
		// Return an immediate empty NOERROR for unsupported record types (e.g. HTTPS/SVCB)
		// so Android netd and Mihomo do not stall waiting on a UDP timeout.
		if reply, bErr := buildEmptyDNSResponse(hdr, q, dnsmessage.RCodeSuccess); bErr == nil {
			_, _ = f.conn.WriteToUDP(reply, clientAddr)
		}
		return
	}

	qName := strings.TrimSpace(q.Name.String())
	var rawResp []byte
	var queryErr error
	if f.queryFn != nil {
		ctx, cancel := context.WithTimeout(f.ctx, 4*time.Second)
		rawResp, queryErr = f.queryFn(ctx, qName, qTypeStr)
		cancel()
	}

	if queryErr == nil && len(rawResp) >= 12 {
		var rp dnsmessage.Parser
		if rHdr, pErr := rp.Start(rawResp); pErr == nil &&
			rHdr.RCode != dnsmessage.RCodeNameError &&
			rHdr.RCode != dnsmessage.RCodeServerFailure {
			out := stampDNSID(rawResp, hdr.ID)
			_, _ = f.conn.WriteToUDP(out, clientAddr)
			return
		}
	}

	// Fallback to the live Tailnet peer table if QueryDNS failed or returned NXDOMAIN/SERVFAIL.
	if f.peerLookup != nil && (q.Type == dnsmessage.TypeA || q.Type == dnsmessage.TypeAAAA) {
		if addrs, found := f.peerLookup(qName); found {
			if reply, bErr := buildAddrDNSResponse(hdr, q, addrs); bErr == nil {
				_, _ = f.conn.WriteToUDP(reply, clientAddr)
				return
			}
		}
	}

	// Preserve authentic DNS error responses (e.g. NXDOMAIN) instead of dropping the packet.
	if len(rawResp) >= 12 {
		out := stampDNSID(rawResp, hdr.ID)
		_, _ = f.conn.WriteToUDP(out, clientAddr)
		return
	}
	if reply, bErr := buildEmptyDNSResponse(hdr, q, dnsmessage.RCodeServerFailure); bErr == nil {
		_, _ = f.conn.WriteToUDP(reply, clientAddr)
	}
}

func stampDNSID(raw []byte, id uint16) []byte {
	out := make([]byte, len(raw))
	copy(out, raw)
	out[0] = byte(id >> 8)
	out[1] = byte(id)
	return out
}

func dnsTypeToString(t dnsmessage.Type) (string, bool) {
	switch t {
	case dnsmessage.TypeA:
		return "A", true
	case dnsmessage.TypeAAAA:
		return "AAAA", true
	case dnsmessage.TypeCNAME:
		return "CNAME", true
	case dnsmessage.TypeTXT:
		return "TXT", true
	case dnsmessage.TypeSRV:
		return "SRV", true
	case dnsmessage.TypePTR:
		return "PTR", true
	case dnsmessage.TypeMX:
		return "MX", true
	case dnsmessage.TypeNS:
		return "NS", true
	case dnsmessage.TypeSOA:
		return "SOA", true
	case dnsmessage.TypeALL:
		return "ANY", true
	default:
		return "", false
	}
}

func buildEmptyDNSResponse(reqHdr dnsmessage.Header, q dnsmessage.Question, rcode dnsmessage.RCode) ([]byte, error) {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 reqHdr.ID,
		Response:           true,
		OpCode:             reqHdr.OpCode,
		RecursionDesired:   reqHdr.RecursionDesired,
		RecursionAvailable: true,
		RCode:              rcode,
	})
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	if err := b.Question(q); err != nil {
		return nil, err
	}
	return b.Finish()
}

func buildAddrDNSResponse(reqHdr dnsmessage.Header, q dnsmessage.Question, addrs []netip.Addr) ([]byte, error) {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 reqHdr.ID,
		Response:           true,
		Authoritative:      true,
		OpCode:             reqHdr.OpCode,
		RecursionDesired:   reqHdr.RecursionDesired,
		RecursionAvailable: true,
		RCode:              dnsmessage.RCodeSuccess,
	})
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	if err := b.Question(q); err != nil {
		return nil, err
	}
	if err := b.StartAnswers(); err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		unmapped := addr.Unmap()
		if q.Type == dnsmessage.TypeA && unmapped.Is4() {
			if err := b.AResource(
				dnsmessage.ResourceHeader{
					Name:  q.Name,
					Type:  dnsmessage.TypeA,
					Class: dnsmessage.ClassINET,
					TTL:   60,
				},
				dnsmessage.AResource{A: unmapped.As4()},
			); err != nil {
				return nil, err
			}
		} else if q.Type == dnsmessage.TypeAAAA && unmapped.Is6() {
			if err := b.AAAAResource(
				dnsmessage.ResourceHeader{
					Name:  q.Name,
					Type:  dnsmessage.TypeAAAA,
					Class: dnsmessage.ClassINET,
					TTL:   60,
				},
				dnsmessage.AAAAResource{AAAA: unmapped.As16()},
			); err != nil {
				return nil, err
			}
		}
	}
	return b.Finish()
}
