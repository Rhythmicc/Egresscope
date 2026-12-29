package core

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/miekg/dns"
	"golang.org/x/net/ipv4"
)

const (
	deviceNamePositiveTTL = 3 * time.Minute
	deviceNameNegativeTTL = 45 * time.Second
	deviceNameProbeBudget = 450 * time.Millisecond
	mdnsCollectWindow     = 330 * time.Millisecond
	routerRDNSTimeout     = 280 * time.Millisecond
	netbiosProbeTimeout   = 140 * time.Millisecond
)

type forceDeviceRefreshCtxKey struct{}

// WithForceDeviceRefresh marks a context so ListGatewayDevices bypasses ARP & name caches
// and runs a fresh LAN discovery sweep (used by GET /api/v1/gateway/devices?refresh=1).
func WithForceDeviceRefresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, forceDeviceRefreshCtxKey{}, true)
}

func isForceDeviceRefresh(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(forceDeviceRefreshCtxKey{}).(bool)
	return v
}

type resolvedDeviceIdentity struct {
	FriendlyName string
	Hostname     string
	ModelHint    string
	ResolvedAt   time.Time
}

type deviceNameResolver struct {
	mu           sync.Mutex
	byIP         map[string]resolvedDeviceIdentity
	byMAC        map[string]resolvedDeviceIdentity
	inFlight     bool
	inFlightDone chan struct{}
	nowFn        func() time.Time
	lanCtxFn     func(ctx context.Context) lanNetworkContext
	probeFn      func(ctx context.Context, lan lanNetworkContext, ips []string) map[string]resolvedDeviceIdentity
}

func newDeviceNameResolver() *deviceNameResolver {
	r := &deviceNameResolver{
		byIP:     make(map[string]resolvedDeviceIdentity),
		byMAC:    make(map[string]resolvedDeviceIdentity),
		nowFn:    time.Now,
		lanCtxFn: detectLANNetworkContext,
	}
	r.probeFn = probeLANDeviceNames
	return r
}

func (r *deviceNameResolver) LookupBatch(ctx context.Context, targets []arpNeighbor, force bool) map[string]resolvedDeviceIdentity {
	if len(targets) == 0 {
		return nil
	}

	now := r.nowFn()
	var needProbe []string
	allCold := true

	r.mu.Lock()
	for _, t := range targets {
		ip := strings.TrimSpace(t.IP)
		if ip == "" {
			continue
		}
		cached, ok := r.byIP[ip]
		if ok {
			allCold = false
			ttl := deviceNameNegativeTTL
			if cached.FriendlyName != "" || cached.Hostname != "" {
				ttl = deviceNamePositiveTTL
			}
			if force || now.Sub(cached.ResolvedAt) >= ttl {
				needProbe = append(needProbe, ip)
			}
		} else {
			needProbe = append(needProbe, ip)
		}
	}

	var waitCh chan struct{}
	if len(needProbe) > 0 {
		if !r.inFlight {
			r.inFlight = true
			ch := make(chan struct{})
			r.inFlightDone = ch
			waitCh = ch

			// Snapshot every target IP so a single multicast sweep populates the whole subnet.
			allIPs := make([]string, 0, len(targets))
			ipToMAC := make(map[string]string, len(targets))
			seen := make(map[string]bool, len(targets))
			for _, t := range targets {
				ip := strings.TrimSpace(t.IP)
				if ip == "" || seen[ip] {
					continue
				}
				seen[ip] = true
				allIPs = append(allIPs, ip)
				if t.MAC != "" {
					ipToMAC[ip] = t.MAC
				}
			}

			go r.runProbe(allIPs, ipToMAC, ch)
		} else {
			waitCh = r.inFlightDone
		}
	}
	r.mu.Unlock()

	// Block briefly ONLY on cold start or explicit user refresh so first paint already shows names.
	if waitCh != nil && (force || allCold) {
		timer := time.NewTimer(deviceNameProbeBudget + 100*time.Millisecond)
		defer timer.Stop()
		select {
		case <-waitCh:
		case <-timer.C:
		case <-ctx.Done():
		}
	}

	out := make(map[string]resolvedDeviceIdentity, len(targets))
	r.mu.Lock()
	for _, t := range targets {
		ip := strings.TrimSpace(t.IP)
		if ip == "" {
			continue
		}
		if id, ok := r.byIP[ip]; ok && (id.FriendlyName != "" || id.Hostname != "" || id.ModelHint != "") {
			out[ip] = id
			continue
		}
		if t.MAC != "" {
			if id, ok := r.byMAC[t.MAC]; ok && (id.FriendlyName != "" || id.Hostname != "" || id.ModelHint != "") {
				out[ip] = id
			}
		}
	}
	r.mu.Unlock()
	return out
}

func (r *deviceNameResolver) runProbe(ips []string, ipToMAC map[string]string, done chan struct{}) {
	defer func() {
		r.mu.Lock()
		r.inFlight = false
		r.inFlightDone = nil
		r.mu.Unlock()
		close(done)
	}()

	probeCtx, cancel := context.WithTimeout(context.Background(), deviceNameProbeBudget+150*time.Millisecond)
	defer cancel()

	lan := r.lanCtxFn(probeCtx)
	results := r.probeFn(probeCtx, lan, ips)
	now := r.nowFn()

	r.mu.Lock()
	for _, ip := range ips {
		res, ok := results[ip]
		if !ok {
			if prev, hadPrev := r.byIP[ip]; hadPrev && (prev.FriendlyName != "" || prev.Hostname != "") {
				// Preserve previously discovered name for one extra cycle if a device was temporarily asleep.
				prev.ResolvedAt = now.Add(-(deviceNamePositiveTTL - deviceNameNegativeTTL))
				r.byIP[ip] = prev
				continue
			}
			r.byIP[ip] = resolvedDeviceIdentity{ResolvedAt: now}
			continue
		}
		res.ResolvedAt = now
		r.byIP[ip] = res
		if mac := ipToMAC[ip]; mac != "" && (res.FriendlyName != "" || res.Hostname != "") {
			r.byMAC[mac] = res
		}
	}
	r.mu.Unlock()
}

type mdnsDeviceInfo struct {
	serviceName string
	serviceRank int
	hostname    string
	modelHint   string
}

var mdnsDiscoveryServices = []struct {
	name string
	rank int
}{
	{"_companion-link._tcp.local.", 10},
	{"_airplay._tcp.local.", 10},
	{"_googlecast._tcp.local.", 10},
	{"_raop._tcp.local.", 9},
	{"_smb._tcp.local.", 8},
	{"_workstation._tcp.local.", 8},
	{"_device-info._tcp.local.", 6},
	{"_hap._tcp.local.", 5},
}

func probeLANDeviceNames(ctx context.Context, lan lanNetworkContext, ips []string) map[string]resolvedDeviceIdentity {
	if len(ips) == 0 {
		return nil
	}
	targetSet := make(map[string]bool, len(ips))
	for _, ip := range ips {
		targetSet[ip] = true
	}

	var (
		wg       sync.WaitGroup
		mdnsRes  map[string]*mdnsDeviceInfo
		rdnsRes  map[string]string
		nbnsRes  map[string]string
	)

	// 1. Multicast DNS (Bonjour) unicast-response sweep scoped to primary LAN interface.
	wg.Add(1)
	go func() {
		defer wg.Done()
		mdnsRes = queryMDNSUnicastSweep(ctx, lan, ips, targetSet)
	}()

	// 2. Direct reverse-DNS PTR queries against the upstream LAN router (DHCP lease hostnames).
	wg.Add(1)
	go func() {
		defer wg.Done()
		if lan.RouterIP != "" && lan.RouterIP != lan.LocalIP {
			rdnsRes = queryRouterReverseDNS(ctx, lan.RouterIP, lan.LocalIP, ips)
		}
	}()

	wg.Wait()

	// 3. Fallback NetBIOS NBSTAT probe ONLY for IPs that yielded no mDNS and no usable DHCP name.
	var unnamed []string
	for _, ip := range ips {
		m := mdnsRes[ip]
		hasMDNS := m != nil && (m.serviceName != "" || m.hostname != "")
		dhcpFriendly, dhcpHost, _ := humanizeDHCPHostname(rdnsRes[ip])
		if !hasMDNS && dhcpFriendly == "" && dhcpHost == "" {
			unnamed = append(unnamed, ip)
		}
	}
	if len(unnamed) > 0 && ctx.Err() == nil {
		nbnsRes = queryNetBIOSBatch(ctx, lan.LocalIP, unnamed)
	}

	out := make(map[string]resolvedDeviceIdentity, len(ips))
	for _, ip := range ips {
		m := mdnsRes[ip]
		var mdnsService, mdnsHost, mdnsModel string
		if m != nil {
			mdnsService = m.serviceName
			mdnsHost = m.hostname
			mdnsModel = m.modelHint
		}
		dhcpFriendly, dhcpHost, dhcpModel := humanizeDHCPHostname(rdnsRes[ip])
		nbns := strings.TrimSpace(nbnsRes[ip])

		bestName := chooseBestDeviceName(mdnsService, dhcpFriendly, dhcpHost, mdnsHost, nbns)
		hostname := dhcpHost
		if hostname == "" {
			hostname = mdnsHost
		}
		if hostname == "" {
			hostname = nbns
		}
		modelHint := mdnsModel
		if modelHint == "" {
			modelHint = dhcpModel
		}
		if bestName != "" || hostname != "" || modelHint != "" {
			out[ip] = resolvedDeviceIdentity{
				FriendlyName: bestName,
				Hostname:     hostname,
				ModelHint:    modelHint,
			}
		}
	}
	return out
}

func queryMDNSUnicastSweep(ctx context.Context, lan lanNetworkContext, ips []string, targetSet map[string]bool) map[string]*mdnsDeviceInfo {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil
	}
	defer conn.Close()

	if lan.Iface != nil {
		pconn := ipv4.NewPacketConn(conn)
		_ = pconn.SetMulticastInterface(lan.Iface)
		_ = pconn.SetMulticastTTL(1)
	}

	mcastDst := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	var msgID uint16 = 0x1000
	sendPTR := func(qname string) {
		msgID++
		m := new(dns.Msg)
		m.Id = msgID
		m.Question = []dns.Question{{
			Name:   dns.Fqdn(qname),
			Qtype:  dns.TypePTR,
			Qclass: dns.ClassINET,
		}}
		if wire, err := m.Pack(); err == nil {
			_, _ = conn.WriteToUDP(wire, mcastDst)
		}
	}

	for _, svc := range mdnsDiscoveryServices {
		sendPTR(svc.name)
	}
	// Also query reverse PTR for up to 32 LAN IPs so quiet Apple/Linux devices reply with .local hostnames.
	maxPTR := len(ips)
	if maxPTR > 32 {
		maxPTR = 32
	}
	for _, ip := range ips[:maxPTR] {
		if arpa, err := dns.ReverseAddr(ip); err == nil {
			sendPTR(arpa)
		}
	}

	deadline := time.Now().Add(mdnsCollectWindow)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetReadDeadline(deadline)

	results := make(map[string]*mdnsDeviceInfo)
	buf := make([]byte, 4096)
	for {
		n, remoteAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		if remoteAddr == nil || remoteAddr.IP == nil {
			continue
		}
		srcIP := remoteAddr.IP.To4()
		if srcIP == nil {
			continue
		}
		srcIPStr := srcIP.String()
		if lan.LocalIP != "" && srcIPStr == lan.LocalIP {
			continue
		}
		var msg dns.Msg
		if err := msg.Unpack(buf[:n]); err != nil {
			continue
		}
		mergeMDNSPacket(results, &msg, srcIPStr, lan, targetSet)
	}
	return results
}

func mergeMDNSPacket(results map[string]*mdnsDeviceInfo, msg *dns.Msg, srcIP string, lan lanNetworkContext, targetSet map[string]bool) {
	allRRs := make([]dns.RR, 0, len(msg.Answer)+len(msg.Extra)+len(msg.Ns))
	allRRs = append(allRRs, msg.Answer...)
	allRRs = append(allRRs, msg.Extra...)
	allRRs = append(allRRs, msg.Ns...)
	if len(allRRs) == 0 {
		return
	}

	hostToIP := make(map[string]string)
	for _, rr := range allRRs {
		if a, ok := rr.(*dns.A); ok && a.A != nil {
			ip4 := a.A.To4()
			if ip4 == nil {
				continue
			}
			ipStr := ip4.String()
			if lan.LocalIP != "" && ipStr == lan.LocalIP {
				continue
			}
			if lan.Subnet != nil && !lan.Subnet.Contains(ip4) {
				continue
			}
			hostToIP[strings.ToLower(strings.TrimSuffix(a.Hdr.Name, "."))] = ipStr
		}
	}

	ensure := func(ip string) *mdnsDeviceInfo {
		if ip == "" || (lan.LocalIP != "" && ip == lan.LocalIP) {
			return nil
		}
		if len(targetSet) > 0 && !targetSet[ip] {
			return nil
		}
		info := results[ip]
		if info == nil {
			info = &mdnsDeviceInfo{}
			results[ip] = info
		}
		return info
	}

	// Pass 1: correlate SRV records (instance -> target host -> IP) and reverse PTR records.
	instanceToIP := make(map[string]string)
	for _, rr := range allRRs {
		switch rec := rr.(type) {
		case *dns.SRV:
			targetKey := strings.ToLower(strings.TrimSuffix(rec.Target, "."))
			ip := hostToIP[targetKey]
			if ip == "" {
				ip = srcIP
			}
			instanceKey := strings.ToLower(strings.TrimSuffix(rec.Hdr.Name, "."))
			instanceToIP[instanceKey] = ip
			if info := ensure(ip); info != nil {
				if cleanHost := cleanLocalHostname(rec.Target); cleanHost != "" && info.hostname == "" {
					info.hostname = cleanHost
				}
			}
		case *dns.PTR:
			hdrLower := strings.ToLower(strings.TrimSuffix(rec.Hdr.Name, "."))
			if strings.HasSuffix(hdrLower, ".in-addr.arpa") {
				ip := parseReverseArpaIP(hdrLower)
				if ip == "" {
					ip = srcIP
				}
				if info := ensure(ip); info != nil {
					if cleanHost := cleanLocalHostname(rec.Ptr); cleanHost != "" {
						info.hostname = cleanHost
					}
				}
			}
		}
	}

	// Pass 2: extract friendly UTF-8 service names from PTR & hardware models from TXT.
	for _, rr := range allRRs {
		switch rec := rr.(type) {
		case *dns.PTR:
			hdrLower := strings.ToLower(strings.TrimSuffix(rec.Hdr.Name, "."))
			if strings.HasSuffix(hdrLower, ".in-addr.arpa") {
				continue
			}
			ptrKey := strings.ToLower(strings.TrimSuffix(rec.Ptr, "."))
			ip := instanceToIP[ptrKey]
			if ip == "" {
				ip = srcIP
			}
			info := ensure(ip)
			if info == nil {
				continue
			}
			svcName, rank := extractMDNSServiceName(rec.Hdr.Name, rec.Ptr)
			if svcName != "" && rank > info.serviceRank {
				info.serviceName = svcName
				info.serviceRank = rank
			}
		case *dns.TXT:
			recKey := strings.ToLower(strings.TrimSuffix(rec.Hdr.Name, "."))
			ip := instanceToIP[recKey]
			if ip == "" {
				ip = srcIP
			}
			info := ensure(ip)
			if info == nil {
				continue
			}
			isCompanion := strings.Contains(recKey, "_companion-link._tcp")
			isGoogleCast := strings.Contains(recKey, "_googlecast._tcp")
			isDeviceInfo := strings.Contains(recKey, "_device-info._tcp")
			isAirPlay := strings.Contains(recKey, "_airplay._tcp")

			for _, kv := range rec.Txt {
				k, v, hasEq := strings.Cut(kv, "=")
				if !hasEq {
					continue
				}
				kLower := strings.ToLower(strings.TrimSpace(k))
				v = strings.TrimSpace(v)
				if v == "" {
					continue
				}
				if isGoogleCast && kLower == "fn" {
					if info.serviceRank < 11 {
						info.serviceName = v
						info.serviceRank = 11
					}
				}
				// Prefer authoritative hardware identifiers (_companion-link rpMd / _device-info model / _googlecast md)
				// over generic AirPlay receiver emulators (e.g. MiTV spoofing am=AppleTV3,2 in _raop).
				switch {
				case isCompanion && kLower == "rpmd":
					if m := humanizeHardwareModel(v); m != "" {
						info.modelHint = m
					}
				case (isDeviceInfo || isAirPlay) && kLower == "model":
					if info.modelHint == "" {
						if m := humanizeHardwareModel(v); m != "" {
							info.modelHint = m
						}
					}
				case isGoogleCast && kLower == "md":
					if info.modelHint == "" {
						info.modelHint = v
					}
				}
			}
		}
	}
}

func queryRouterReverseDNS(ctx context.Context, routerIP, localIP string, ips []string) map[string]string {
	serverAddr := net.JoinHostPort(routerIP, "53")
	var localAddr *net.UDPAddr
	if ip := net.ParseIP(localIP); ip != nil {
		localAddr = &net.UDPAddr{IP: ip, Port: 0}
	}

	var (
		mu  sync.Mutex
		out = make(map[string]string, len(ips))
		sem = make(chan struct{}, 8)
		wg  sync.WaitGroup
	)
	for _, ip := range ips {
		arpa, err := dns.ReverseAddr(ip)
		if err != nil {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(targetIP, qname string) {
			defer wg.Done()
			defer func() { <-sem }()

			qCtx, cancel := context.WithTimeout(ctx, routerRDNSTimeout)
			defer cancel()

			client := &dns.Client{
				Net:     "udp",
				Timeout: routerRDNSTimeout,
				Dialer: &net.Dialer{
					Timeout:   routerRDNSTimeout,
					LocalAddr: localAddr,
				},
			}
			msg := new(dns.Msg)
			msg.SetQuestion(qname, dns.TypePTR)
			msg.RecursionDesired = true

			resp, _, err := client.ExchangeContext(qCtx, msg, serverAddr)
			if err != nil || resp == nil {
				return
			}
			for _, ans := range resp.Answer {
				if ptr, ok := ans.(*dns.PTR); ok {
					name := unescapeDNSLabel(strings.TrimSuffix(ptr.Ptr, "."))
					name = strings.TrimSpace(name)
					if name != "" {
						mu.Lock()
						out[targetIP] = name
						mu.Unlock()
						return
					}
				}
			}
		}(ip, arpa)
	}
	wg.Wait()
	return out
}

func queryNetBIOSBatch(ctx context.Context, localIP string, ips []string) map[string]string {
	var localAddr *net.UDPAddr
	if ip := net.ParseIP(localIP); ip != nil {
		localAddr = &net.UDPAddr{IP: ip, Port: 0}
	}
	var (
		mu  sync.Mutex
		out = make(map[string]string)
		sem = make(chan struct{}, 6)
		wg  sync.WaitGroup
	)
	for _, ip := range ips {
		wg.Add(1)
		sem <- struct{}{}
		go func(targetIP string) {
			defer wg.Done()
			defer func() { <-sem }()
			if name := queryNetBIOSNodeStatus(ctx, localAddr, targetIP); name != "" {
				mu.Lock()
				out[targetIP] = name
				mu.Unlock()
			}
		}(ip)
	}
	wg.Wait()
	return out
}

// queryNetBIOSNodeStatus sends a standard 50-byte UDP NBSTAT query for "*" to targetIP:137.
func queryNetBIOSNodeStatus(ctx context.Context, localAddr *net.UDPAddr, targetIP string) string {
	dstIP := net.ParseIP(targetIP)
	if dstIP == nil || dstIP.To4() == nil {
		return ""
	}
	conn, err := net.DialUDP("udp4", localAddr, &net.UDPAddr{IP: dstIP.To4(), Port: 137})
	if err != nil {
		return ""
	}
	defer conn.Close()

	deadline := time.Now().Add(netbiosProbeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	pkt := []byte{
		0xab, 0xcd, // Transaction ID
		0x00, 0x00, // Flags
		0x00, 0x01, // Questions: 1
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // Answer/Auth/Add
		0x20, // Name length 32
		'C', 'K',
		'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A',
		'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A',
		0x00,       // End of name
		0x00, 0x21, // Type NBSTAT
		0x00, 0x01, // Class IN
	}
	if _, err := conn.Write(pkt); err != nil {
		return ""
	}
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if err != nil || n < 57 {
		return ""
	}
	return parseNetBIOSNodeStatusReply(buf[:n])
}

func parseNetBIOSNodeStatusReply(pkt []byte) string {
	// Skip 12-byte header + encoded question/answer name.
	if len(pkt) < 57 {
		return ""
	}
	if binary.BigEndian.Uint16(pkt[6:8]) == 0 {
		return ""
	}
	idx := 12
	for idx < len(pkt) && pkt[idx] != 0 {
		if pkt[idx]&0xc0 == 0xc0 {
			idx += 2
			break
		}
		idx += int(pkt[idx]) + 1
	}
	if idx < len(pkt) && pkt[idx] == 0 {
		idx++
	}
	// Type(2) + Class(2) + TTL(4) + RDLen(2) + NumNames(1)
	if idx+11 > len(pkt) {
		return ""
	}
	numNames := int(pkt[idx+10])
	pos := idx + 11
	for i := 0; i < numNames && pos+18 <= len(pkt); i++ {
		rawName := pkt[pos : pos+15]
		suffix := pkt[pos+15]
		flags := binary.BigEndian.Uint16(pkt[pos+16 : pos+18])
		pos += 18
		isGroup := (flags & 0x8000) != 0
		if suffix == 0x00 && !isGroup {
			candidate := strings.TrimSpace(string(rawName))
			if candidate != "" && !isBogusDeviceName(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// unescapeDNSLabel converts miekg/dns decimal byte escapes (\DDD) and escaped ASCII (\X)
// back into raw UTF-8 strings (e.g. `\229\174\162\230\136\191` -> `客房`).
func unescapeDNSLabel(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			if i+3 < len(s) && isASCIIByteDigit(s[i+1]) && isASCIIByteDigit(s[i+2]) && isASCIIByteDigit(s[i+3]) {
				v, err := strconv.Atoi(s[i+1 : i+4])
				if err == nil && v >= 0 && v <= 255 {
					out = append(out, byte(v))
					i += 3
					continue
				}
			}
			i++
			out = append(out, s[i])
			continue
		}
		out = append(out, s[i])
	}
	return string(out)
}

func isASCIIByteDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

var (
	raopMACPrefixRE    = regexp.MustCompile(`^[0-9a-fA-F]{8,16}@(.+)$`)
	workstationMACRE   = regexp.MustCompile(`\s*\[[0-9a-fA-F:]{11,17}\]\s*$`)
	miapSuffixRE       = regexp.MustCompile(`(?i)[_-](?:miap|miio)([0-9a-f]{4,6})$`)
	romajiAppleLocalRE = regexp.MustCompile(`^[a-z]{8,}(?:ipad|iphone|macbook|imac)(?:-\d+)?$`)
)

func extractMDNSServiceName(serviceType, ptrValue string) (string, int) {
	svcLower := strings.ToLower(dns.Fqdn(serviceType))
	rank := 0
	for _, s := range mdnsDiscoveryServices {
		if s.name == svcLower {
			rank = s.rank
			break
		}
	}
	if rank == 0 {
		return "", 0
	}

	ptrFqdn := dns.Fqdn(ptrValue)
	idx := strings.Index(strings.ToLower(ptrFqdn), "."+svcLower)
	if idx <= 0 {
		return "", 0
	}
	rawInstance := unescapeDNSLabel(ptrFqdn[:idx])
	rawInstance = strings.TrimSpace(rawInstance)
	if rawInstance == "" {
		return "", 0
	}

	switch svcLower {
	case "_raop._tcp.local.":
		if m := raopMACPrefixRE.FindStringSubmatch(rawInstance); len(m) == 2 {
			rawInstance = strings.TrimSpace(m[1])
		}
	case "_workstation._tcp.local.":
		rawInstance = strings.TrimSpace(workstationMACRE.ReplaceAllString(rawInstance, ""))
	case "_hap._tcp.local.":
		// Avoid polluting HomePod names with generic HomePodSensor accessory advertisements.
		if strings.HasPrefix(strings.ToLower(rawInstance), "homepodsensor") {
			return "", 0
		}
	}

	if isBogusDeviceName(rawInstance) {
		return "", 0
	}
	return rawInstance, rank
}

func cleanLocalHostname(raw string) string {
	s := unescapeDNSLabel(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	lower := strings.ToLower(s)
	for _, suffix := range []string{".local", ".lan", ".home", ".internal", ".home.arpa"} {
		if strings.HasSuffix(lower, suffix) {
			s = s[:len(s)-len(suffix)]
			break
		}
	}
	s = strings.TrimSpace(s)
	if isBogusDeviceName(s) {
		return ""
	}
	return s
}

func parseReverseArpaIP(arpa string) string {
	trimmed := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(arpa)), ".in-addr.arpa")
	parts := strings.Split(trimmed, ".")
	if len(parts) != 4 {
		return ""
	}
	ipStr := fmt.Sprintf("%s.%s.%s.%s", parts[3], parts[2], parts[1], parts[0])
	if ip := net.ParseIP(ipStr); ip != nil && ip.To4() != nil {
		return ip.To4().String()
	}
	return ""
}

func humanizeDHCPHostname(raw string) (friendly string, cleanHost string, modelHint string) {
	cleanHost = cleanLocalHostname(raw)
	if cleanHost == "" {
		return "", "", ""
	}
	lower := strings.ToLower(cleanHost)
	tailTag := ""
	if m := miapSuffixRE.FindStringSubmatch(cleanHost); len(m) == 2 {
		tailTag = strings.ToUpper(m[1])
	}
	withTag := func(base string) string {
		if tailTag != "" {
			return fmt.Sprintf("%s (%s)", base, tailTag)
		}
		return base
	}

	switch {
	case strings.HasPrefix(lower, "lumi-acpartner"):
		return withTag("Aqara 空调伴侣"), cleanHost, "Aqara"
	case strings.HasPrefix(lower, "miaisoundbox"):
		return "小爱音箱", cleanHost, "Xiaomi"
	case lower == "mitv" || strings.HasPrefix(lower, "mitv-"):
		return "小米电视", cleanHost, "Xiaomi"
	case strings.HasPrefix(lower, "chuangmi-plug") || strings.HasPrefix(lower, "lumi-plug") || strings.HasPrefix(lower, "cuco-plug"):
		return withTag("智能插座"), cleanHost, "Xiaomi"
	case strings.HasPrefix(lower, "yeelink-light"):
		return withTag("Yeelight 灯具"), cleanHost, "Yeelight"
	case strings.HasPrefix(lower, "zhimi-airpurifier"):
		return withTag("米家空气净化器"), cleanHost, "Xiaomi"
	case strings.HasPrefix(lower, "rockrobo") || strings.HasPrefix(lower, "roborock"):
		return "石头扫地机", cleanHost, "Roborock"
	case strings.HasPrefix(lower, "dreame"):
		return "追觅扫地机", cleanHost, "Dreame"
	case strings.HasPrefix(lower, "xiaomi-repeater"):
		return "小米中继器", cleanHost, "Xiaomi"
	case lower == "espressif" || strings.HasPrefix(lower, "esp_") || strings.HasPrefix(lower, "esp-"):
		return "Espressif 智能设备", cleanHost, "Espressif"
	default:
		return cleanHost, cleanHost, ""
	}
}

func humanizeHardwareModel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "audioaccessory5,"):
		return "HomePod mini"
	case strings.HasPrefix(lower, "audioaccessory"):
		return "HomePod"
	case strings.HasPrefix(lower, "appletv"):
		return "Apple TV"
	case strings.HasPrefix(lower, "macbookair"):
		return "MacBook Air"
	case strings.HasPrefix(lower, "macbookpro"):
		return "MacBook Pro"
	case strings.HasPrefix(lower, "macmini"):
		return "Mac mini"
	case strings.HasPrefix(lower, "imac"):
		return "iMac"
	case strings.HasPrefix(lower, "macstudio"):
		return "Mac Studio"
	case strings.HasPrefix(lower, "mac14,") || strings.HasPrefix(lower, "mac15,") || strings.HasPrefix(lower, "mac16,"):
		return "Mac"
	case strings.HasPrefix(lower, "ipad"):
		return "iPad"
	case strings.HasPrefix(lower, "iphone"):
		return "iPhone"
	default:
		return ""
	}
}

func chooseBestDeviceName(mdnsService, dhcpFriendly, dhcpHost, mdnsHost, nbnsName string) string {
	if s := strings.TrimSpace(mdnsService); s != "" && !isBogusDeviceName(s) {
		return s
	}
	if s := strings.TrimSpace(dhcpFriendly); s != "" && !isBogusDeviceName(s) {
		return s
	}
	if s := strings.TrimSpace(dhcpHost); s != "" && !isBogusDeviceName(s) {
		return s
	}
	if s := strings.TrimSpace(mdnsHost); s != "" && !isBogusDeviceName(s) {
		// If mDNS .local host is an auto-romaji slug like uhiroshiyoutekiiPad-2 and we have no cleaner name,
		// still return it rather than falling back to bare IP.
		if romajiAppleLocalRE.MatchString(strings.ToLower(s)) {
			lower := strings.ToLower(s)
			switch {
			case strings.Contains(lower, "ipad"):
				return "iPad"
			case strings.Contains(lower, "iphone"):
				return "iPhone"
			case strings.Contains(lower, "macbook"):
				return "MacBook"
			}
		}
		return s
	}
	if s := strings.TrimSpace(nbnsName); s != "" && !isBogusDeviceName(s) {
		return s
	}
	return ""
}

func isBogusDeviceName(name string) bool {
	s := strings.TrimSpace(name)
	if s == "" || s == "*" || s == "?" {
		return true
	}
	lower := strings.ToLower(s)
	switch lower {
	case "bogon", "localhost", "unknown", "noname", "none", "null", "default", "broadcasthost":
		return true
	}
	if net.ParseIP(s) != nil {
		return true
	}
	hasAlphaNum := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlphaNum = true
			break
		}
	}
	return !hasAlphaNum
}
