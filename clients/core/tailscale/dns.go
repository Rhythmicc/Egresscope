package tailscale

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"
)

const magicDNSUpstream = "100.100.100.100:53"

// dnsForwarder listens on 127.0.0.1:0 (UDP) and forwards MagicDNS queries into tsnet's Quad100 resolver.
type dnsForwarder struct {
	conn   *net.UDPConn
	port   int
	dialFn dialFunc

	mu     sync.Mutex
	closed bool
	ctx    context.Context
	cancel context.CancelFunc
}

func newDNSForwarder(dialFn dialFunc) (*dnsForwarder, error) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, fmt.Errorf("listen magicdns forwarder: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &dnsForwarder{
		conn:   conn,
		port:   conn.LocalAddr().(*net.UDPAddr).Port,
		dialFn: dialFn,
		ctx:    ctx,
		cancel: cancel,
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
	ctx, cancel := context.WithTimeout(f.ctx, 4*time.Second)
	defer cancel()

	remote, err := f.dialFn(ctx, "udp", magicDNSUpstream)
	if err != nil {
		return
	}
	defer remote.Close()

	_ = remote.SetDeadline(time.Now().Add(4 * time.Second))
	if _, err := remote.Write(query); err != nil {
		return
	}
	resp := make([]byte, 4096)
	n, err := remote.Read(resp)
	if err != nil || n == 0 {
		return
	}
	_, _ = f.conn.WriteToUDP(resp[:n], clientAddr)
}
