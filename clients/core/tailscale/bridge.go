package tailscale

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// socksBridge exposes a loopback-only RFC 1928 SOCKS5 server (no-auth, TCP CONNECT + UDP ASSOCIATE)
// so Mihomo can route Tailscale traffic into the in-process tsnet.Server without restarts or CGO.
type socksBridge struct {
	ln     net.Listener
	port   int
	dialFn dialFunc

	mu     sync.Mutex
	closed bool
	ctx    context.Context
	cancel context.CancelFunc
}

func newSocksBridge(dialFn dialFunc) (*socksBridge, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen socks5 bridge: %w", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("unexpected non-TCP listener address")
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &socksBridge{
		ln:     ln,
		port:   tcpAddr.Port,
		dialFn: dialFn,
		ctx:    ctx,
		cancel: cancel,
	}
	go b.acceptLoop()
	return b, nil
}

func (b *socksBridge) Port() int {
	return b.port
}

func (b *socksBridge) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()
	b.cancel()
	return b.ln.Close()
}

func (b *socksBridge) acceptLoop() {
	for {
		conn, err := b.ln.Accept()
		if err != nil {
			select {
			case <-b.ctx.Done():
				return
			default:
				continue
			}
		}
		go b.handleConn(conn)
	}
}

func (b *socksBridge) handleConn(client net.Conn) {
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(15 * time.Second))

	// Greeting: VER, NMETHODS, METHODS...
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(client, hdr); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(client, methods); err != nil {
		return
	}
	// Accept no-auth (0x00)
	if _, err := client.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	// Request: VER, CMD, RSV, ATYP, DST.ADDR, DST.PORT
	req := make([]byte, 4)
	if _, err := io.ReadFull(client, req); err != nil || req[0] != 0x05 {
		return
	}
	cmd := req[1]
	target, err := readSocksAddr(client, req[3])
	if err != nil {
		writeSocksReply(client, 0x08, nil)
		return
	}

	switch cmd {
	case 0x01: // CONNECT
		b.handleConnect(client, target)
	case 0x03: // UDP ASSOCIATE
		b.handleUDPAssociate(client)
	default:
		writeSocksReply(client, 0x07, nil)
	}
}

func (b *socksBridge) handleConnect(client net.Conn, target string) {
	dialCtx, cancel := context.WithTimeout(b.ctx, 20*time.Second)
	remote, err := b.dialFn(dialCtx, "tcp", target)
	cancel()
	if err != nil {
		writeSocksReply(client, 0x05, nil)
		return
	}
	defer remote.Close()

	if err := writeSocksReply(client, 0x00, remote.LocalAddr()); err != nil {
		return
	}
	_ = client.SetDeadline(time.Time{})

	errCh := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(remote, client)
		if tc, ok := remote.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
		errCh <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, remote)
		if tc, ok := client.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
		errCh <- struct{}{}
	}()
	<-errCh
}

func (b *socksBridge) handleUDPAssociate(client net.Conn) {
	udpConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		writeSocksReply(client, 0x01, nil)
		return
	}
	defer udpConn.Close()

	if err := writeSocksReply(client, 0x00, udpConn.LocalAddr()); err != nil {
		return
	}
	_ = client.SetDeadline(time.Time{})

	assocCtx, cancel := context.WithCancel(b.ctx)
	defer cancel()

	// Watch TCP control connection: closing it ends the UDP association per RFC 1928.
	go func() {
		_, _ = io.Copy(io.Discard, client)
		cancel()
		_ = udpConn.Close()
	}()

	var (
		mu       sync.Mutex
		remotes  = make(map[string]net.Conn)
		clientIP *net.UDPAddr
	)
	defer func() {
		mu.Lock()
		for _, rc := range remotes {
			_ = rc.Close()
		}
		mu.Unlock()
	}()

	buf := make([]byte, 65535)
	for {
		n, srcAddr, err := udpConn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		target, payload, err := parseSocksUDPDatagram(buf[:n])
		if err != nil {
			continue
		}
		mu.Lock()
		if clientIP == nil {
			cp := *srcAddr
			clientIP = &cp
		}
		destClient := clientIP
		rc, exists := remotes[target]
		mu.Unlock()

		if !exists {
			dialCtx, dCancel := context.WithTimeout(assocCtx, 10*time.Second)
			conn, dErr := b.dialFn(dialCtx, "udp", target)
			dCancel()
			if dErr != nil {
				continue
			}
			mu.Lock()
			if existing, ok := remotes[target]; ok {
				mu.Unlock()
				_ = conn.Close()
				rc = existing
			} else {
				remotes[target] = conn
				mu.Unlock()
				rc = conn
				go func(dst string, c net.Conn, cAddr *net.UDPAddr) {
					rbuf := make([]byte, 65535)
					for {
						_ = c.SetReadDeadline(time.Now().Add(60 * time.Second))
						rn, rErr := c.Read(rbuf)
						if rErr != nil {
							mu.Lock()
							delete(remotes, dst)
							mu.Unlock()
							_ = c.Close()
							return
						}
						pkt, pErr := buildSocksUDPDatagram(dst, rbuf[:rn])
						if pErr == nil {
							_, _ = udpConn.WriteToUDP(pkt, cAddr)
						}
					}
				}(target, rc, destClient)
			}
		}
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, _ = rc.Write(payload)
	}
}

func readSocksAddr(r io.Reader, atyp byte) (string, error) {
	var host string
	switch atyp {
	case 0x01: // IPv4
		addr := make([]byte, 4)
		if _, err := io.ReadFull(r, addr); err != nil {
			return "", err
		}
		host = net.IP(addr).String()
	case 0x03: // Domain
		lb := make([]byte, 1)
		if _, err := io.ReadFull(r, lb); err != nil {
			return "", err
		}
		domain := make([]byte, int(lb[0]))
		if _, err := io.ReadFull(r, domain); err != nil {
			return "", err
		}
		host = string(domain)
	case 0x04: // IPv6
		addr := make([]byte, 16)
		if _, err := io.ReadFull(r, addr); err != nil {
			return "", err
		}
		host = net.IP(addr).String()
	default:
		return "", fmt.Errorf("unsupported atyp 0x%02x", atyp)
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(r, pb); err != nil {
		return "", err
	}
	port := binary.BigEndian.Uint16(pb)
	return net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}

func encodeSocksAddr(addr string) ([]byte, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return nil, fmt.Errorf("invalid port %q", portStr)
	}
	var out []byte
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			out = append(out, 0x01)
			out = append(out, ip4...)
		} else {
			out = append(out, 0x04)
			out = append(out, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return nil, fmt.Errorf("hostname too long: %d", len(host))
		}
		out = append(out, 0x03, byte(len(host)))
		out = append(out, []byte(host)...)
	}
	out = append(out, byte(port>>8), byte(port))
	return out, nil
}

func writeSocksReply(w io.Writer, rep byte, bindAddr net.Addr) error {
	ip := net.IPv4(127, 0, 0, 1)
	port := 0
	if bindAddr != nil {
		if ta, ok := bindAddr.(*net.TCPAddr); ok {
			if ip4 := ta.IP.To4(); ip4 != nil {
				ip = ip4
			}
			port = ta.Port
		} else if ua, ok := bindAddr.(*net.UDPAddr); ok {
			if ip4 := ua.IP.To4(); ip4 != nil {
				ip = ip4
			}
			port = ua.Port
		}
	}
	reply := []byte{0x05, rep, 0x00, 0x01, ip[0], ip[1], ip[2], ip[3], byte(port >> 8), byte(port)}
	_, err := w.Write(reply)
	return err
}

func parseSocksUDPDatagram(pkt []byte) (string, []byte, error) {
	if len(pkt) < 7 || pkt[2] != 0x00 { // FRAG != 0 not supported
		return "", nil, errors.New("invalid socks5 udp packet")
	}
	atyp := pkt[3]
	idx := 4
	var host string
	switch atyp {
	case 0x01:
		if len(pkt) < idx+4+2 {
			return "", nil, errors.New("short ipv4 udp header")
		}
		host = net.IP(pkt[idx : idx+4]).String()
		idx += 4
	case 0x03:
		if len(pkt) < idx+1 {
			return "", nil, errors.New("short domain len")
		}
		dlen := int(pkt[idx])
		idx++
		if len(pkt) < idx+dlen+2 {
			return "", nil, errors.New("short domain udp header")
		}
		host = string(pkt[idx : idx+dlen])
		idx += dlen
	case 0x04:
		if len(pkt) < idx+16+2 {
			return "", nil, errors.New("short ipv6 udp header")
		}
		host = net.IP(pkt[idx : idx+16]).String()
		idx += 16
	default:
		return "", nil, errors.New("unsupported udp atyp")
	}
	port := binary.BigEndian.Uint16(pkt[idx : idx+2])
	idx += 2
	return net.JoinHostPort(host, strconv.Itoa(int(port))), pkt[idx:], nil
}

func buildSocksUDPDatagram(src string, payload []byte) ([]byte, error) {
	addrBytes, err := encodeSocksAddr(src)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, 3+len(addrBytes)+len(payload))
	out = append(out, 0x00, 0x00, 0x00)
	out = append(out, addrBytes...)
	out = append(out, payload...)
	return out, nil
}

// dialViaSOCKS5 opens a TCP connection to targetAddr through a no-auth SOCKS5 proxy at proxyAddr,
// respecting ctx cancellation and deadline.
func dialViaSOCKS5(ctx context.Context, proxyAddr, targetAddr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	fail := func(err error) (net.Conn, error) {
		_ = conn.Close()
		return nil, err
	}

	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return fail(err)
	}
	greet := make([]byte, 2)
	if _, err := io.ReadFull(conn, greet); err != nil {
		return fail(err)
	}
	if greet[0] != 0x05 || greet[1] != 0x00 {
		return fail(fmt.Errorf("socks5 auth rejected: %x", greet))
	}

	addrBytes, err := encodeSocksAddr(targetAddr)
	if err != nil {
		return fail(err)
	}
	req := append([]byte{0x05, 0x01, 0x00}, addrBytes...)
	if _, err := conn.Write(req); err != nil {
		return fail(err)
	}

	rep := make([]byte, 4)
	if _, err := io.ReadFull(conn, rep); err != nil {
		return fail(err)
	}
	if rep[0] != 0x05 || rep[1] != 0x00 {
		return fail(fmt.Errorf("socks5 connect failed with reply 0x%02x", rep[1]))
	}
	if _, err := readSocksAddr(conn, rep[3]); err != nil {
		return fail(err)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}
