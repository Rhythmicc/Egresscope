package core

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

const (
	arpCacheTTL           = 5 * time.Second
	deviceOnlineGrace     = 120 * time.Second
	maxDeviceTopHosts     = 3
	maxDeviceActiveChains = 3
)

// GatewayDeviceRuntime merges persisted device identity/policy with live ARP and Mihomo traffic metrics.
type GatewayDeviceRuntime struct {
	ID                string    `json:"id"`
	MAC               string    `json:"mac,omitempty"`
	IP                string    `json:"ip"`
	Name              string    `json:"name"`
	Alias             string    `json:"alias,omitempty"`
	Hostname          string    `json:"hostname,omitempty"`
	Vendor            string    `json:"vendor,omitempty"`
	Icon              string    `json:"icon"`
	Policy            string    `json:"policy"`
	EffectivePolicy   string    `json:"effectivePolicy"`
	Note              string    `json:"note,omitempty"`
	Saved             bool      `json:"saved"`
	Online            bool      `json:"online"`
	ActiveConnections int       `json:"activeConnections"`
	UploadBytes       int64     `json:"uploadBytes"`
	DownloadBytes     int64     `json:"downloadBytes"`
	UploadRate        int64     `json:"uploadRate"`
	DownloadRate      int64     `json:"downloadRate"`
	TopHosts          []string  `json:"topHosts"`
	ActiveChains      []string  `json:"activeChains"`
	FirstSeen         time.Time `json:"firstSeen"`
	LastSeen          time.Time `json:"lastSeen"`
}

// GatewayDevicesSnapshot is the live payload served by GET /api/v1/gateway/devices.
type GatewayDevicesSnapshot struct {
	GatewayMode       bool                   `json:"gatewayMode"`
	GatewayActive     bool                   `json:"gatewayActive"`
	AllowLAN          bool                   `json:"allowLan"`
	LANIP             string                 `json:"lanIp"`
	MixedPort         int                    `json:"mixedPort"`
	AppMode           string                 `json:"appMode"`
	GlobalTarget      string                 `json:"globalTarget,omitempty"`
	AvailablePolicies []string               `json:"availablePolicies"`
	Devices           []GatewayDeviceRuntime `json:"devices"`
	OnlineCount       int                    `json:"onlineCount"`
	TotalCount        int                    `json:"totalCount"`
}

type connByteSample struct {
	ip   string
	up   int64
	down int64
}

type deviceAccum struct {
	closedUp   int64
	closedDown int64
	lastTotalU int64
	lastTotalD int64
	lastRateAt time.Time
	upRate     int64
	downRate   int64
	firstSeen  time.Time
	lastSeen   time.Time
	recentHost []string
}

type deviceTracker struct {
	mu           sync.Mutex
	arpFetchedAt time.Time
	arpCached    []arpNeighbor
	prevConns    map[string]connByteSample
	accumByIP    map[string]*deviceAccum
	discoverARP  func(ctx context.Context) []arpNeighbor
	resolveNames func(ctx context.Context, targets []arpNeighbor, force bool) map[string]resolvedDeviceIdentity
	selfIPsFn    func() map[string]bool
	nowFn        func() time.Time
}

func newDeviceTracker() *deviceTracker {
	resolver := newDeviceNameResolver()
	return &deviceTracker{
		prevConns:    make(map[string]connByteSample),
		accumByIP:    make(map[string]*deviceAccum),
		discoverARP:  discoverLANARPNeighbors,
		resolveNames: resolver.LookupBatch,
		selfIPsFn:    collectLocalSelfIPs,
		nowFn:        time.Now,
	}
}

var (
	fakeIPBenchNet = func() *net.IPNet {
		_, n, _ := net.ParseCIDR("198.18.0.0/15")
		return n
	}()
	scopedTSNet = func() *net.IPNet {
		_, n, _ := net.ParseCIDR("198.19.254.0/24")
		return n
	}()
)

func collectLocalSelfIPs() map[string]bool {
	out := map[string]bool{
		"127.0.0.1": true,
		"::1":       true,
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil {
			out[ipNet.IP.String()] = true
		}
	}
	return out
}

func isSelfOrNonClientIP(ipStr string, selfIPs map[string]bool) bool {
	trimmed := strings.TrimSpace(ipStr)
	if trimmed == "" || selfIPs[trimmed] {
		return true
	}
	ip := net.ParseIP(trimmed)
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if selfIPs[ip4.String()] || fakeIPBenchNet.Contains(ip4) || scopedTSNet.Contains(ip4) || cgnatNet.Contains(ip4) {
			return true
		}
	}
	return false
}

func (dt *deviceTracker) cachedARP(ctx context.Context) []arpNeighbor {
	dt.mu.Lock()
	now := dt.nowFn()
	if !dt.arpFetchedAt.IsZero() && now.Sub(dt.arpFetchedAt) < arpCacheTTL {
		cp := make([]arpNeighbor, len(dt.arpCached))
		copy(cp, dt.arpCached)
		dt.mu.Unlock()
		return cp
	}
	discover := dt.discoverARP
	dt.mu.Unlock()

	if discover == nil {
		return nil
	}
	neighbors := discover(ctx)

	dt.mu.Lock()
	dt.arpCached = neighbors
	dt.arpFetchedAt = dt.nowFn()
	dt.mu.Unlock()
	return neighbors
}

func (dt *deviceTracker) invalidateARPCache() {
	dt.mu.Lock()
	dt.arpFetchedAt = time.Time{}
	dt.mu.Unlock()
}

// ComputeEffectivePolicy describes the live routing effect for a device synchronized with App work mode.
func ComputeEffectivePolicy(appMode, globalTarget, devicePolicy string) string {
	switch strings.ToLower(strings.TrimSpace(appMode)) {
	case "global":
		if tgt := strings.TrimSpace(globalTarget); tgt != "" {
			return fmt.Sprintf("全局模式 (%s)", tgt)
		}
		return "全局模式 (GLOBAL)"
	case "direct":
		return "直连模式 (DIRECT)"
	default:
		pol := strings.TrimSpace(devicePolicy)
		if pol == "" {
			return "跟随规则"
		}
		return pol
	}
}

func buildGatewayAvailablePolicies(st config.AppState, proxies map[string]ProxyNode) []string {
	var out []string
	seen := map[string]bool{
		"":                    true,
		"GLOBAL":              true,
		config.TailscalePolicy: true,
		config.TailscaleProxyName: true,
		config.RejectPolicy:   true,
		config.CleanPolicy:    true,
	}
	add := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}

	add("DIRECT")
	add(config.MainPolicy)

	if len(proxies) > 0 {
		// Preferred Selector groups ordered consistently with the App's strategy view.
		groupNames := make([]string, 0, len(proxies))
		for name, node := range proxies {
			if node.Type == "Selector" && len(node.All) > 0 && !seen[name] {
				groupNames = append(groupNames, name)
			}
		}
		sort.Strings(groupNames)
		// Put common regional groups first, then service groups.
		for _, name := range groupNames {
			if isPreferredRegionPolicy(name) {
				add(name)
			}
		}
		for _, name := range groupNames {
			add(name)
		}
	} else {
		// Fallback before core starts: derive from active profiles / canonical template.
		for _, pol := range config.AvailablePoliciesFromNodes(nil, st.Settings) {
			add(pol)
		}
	}

	add("REJECT")
	return out
}

func isPreferredRegionPolicy(name string) bool {
	prefixes := []string{"🇺🇸", "🇯🇵", "🇭🇰", "🇸🇬", "🇬🇧", "🇨🇳", "🇩🇪", "🇰🇷", "🇫🇷", "🇨🇦", "🇦🇺", "🇳🇱"}
	for _, p := range prefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// ListGatewayDevices returns the merged live LAN device table synchronized with App work mode,
// and automatically migrates saved MAC-bound device IPs if DHCP reassigned an address.
func (m *Manager) ListGatewayDevices(ctx context.Context) GatewayDevicesSnapshot {
	st := m.store.GetState()
	coreSt := m.Status()

	var conns []Connection
	var proxies map[string]ProxyNode
	globalTarget := ""

	if coreSt.Running {
		cCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		if snap, err := m.GetConnections(cCtx); err == nil {
			conns = snap.Connections
		}
		if pMap, err := m.GetProxies(cCtx); err == nil {
			proxies = pMap
			if g, ok := pMap["GLOBAL"]; ok {
				globalTarget = strings.TrimSpace(g.Now)
			}
		}
		cancel()
	}

	snap, migratedIP := m.devices.buildSnapshot(ctx, st, coreSt, conns, proxies, globalTarget)
	if migratedIP && m.store != nil {
		// Persist MAC->IP auto-follow updates and hot-reload Mihomo if any migrated device carries a policy.
		needReload := false
		updatedState, err := m.store.Update(func(s *config.AppState) error {
			byMAC := make(map[string]string, len(snap.Devices))
			for _, d := range snap.Devices {
				if d.MAC != "" && d.IP != "" {
					byMAC[d.MAC] = d.IP
				}
			}
			for i := range s.Devices {
				if s.Devices[i].MAC == "" {
					continue
				}
				if nextIP, ok := byMAC[s.Devices[i].MAC]; ok && nextIP != s.Devices[i].IP {
					s.Devices[i].IP = nextIP
					s.Devices[i].LastSeen = time.Now().UTC()
					if strings.TrimSpace(s.Devices[i].Policy) != "" {
						needReload = true
					}
				}
			}
			return nil
		})
		if err == nil && needReload && coreSt.Running && updatedState.Settings.Mode == "rule" {
			go func(nextSt config.AppState) {
				rCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if rErr := m.ReloadRenderedConfig(rCtx, nextSt); rErr != nil {
					m.AppendLog("gateway", "warning", fmt.Sprintf("auto-follow device IP reload failed: %v", rErr))
				} else {
					m.AppendLog("gateway", "info", "auto-followed LAN device IP change via MAC and reloaded rules")
				}
			}(updatedState)
		}
	}
	return snap
}

// DisconnectGatewayDevice closes all active Mihomo connections originating from ip.
func (m *Manager) DisconnectGatewayDevice(ctx context.Context, ip string) (int, error) {
	targetIP := strings.TrimSpace(ip)
	if parsed := net.ParseIP(targetIP); parsed != nil {
		targetIP = parsed.String()
	}
	if targetIP == "" {
		return 0, fmt.Errorf("missing target device IP")
	}
	if !m.Status().Running {
		return 0, nil
	}
	snap, err := m.GetConnections(ctx)
	if err != nil {
		return 0, err
	}
	closed := 0
	for _, conn := range snap.Connections {
		src := strings.TrimSpace(conn.Metadata.SourceIP)
		if parsed := net.ParseIP(src); parsed != nil {
			src = parsed.String()
		}
		if src == targetIP && conn.ID != "" {
			if cErr := m.CloseConnection(ctx, conn.ID); cErr == nil {
				closed++
			}
		}
	}
	return closed, nil
}

func (dt *deviceTracker) buildSnapshot(
	ctx context.Context,
	st config.AppState,
	coreSt RuntimeStatus,
	conns []Connection,
	proxies map[string]ProxyNode,
	globalTarget string,
) (GatewayDevicesSnapshot, bool) {
	now := dt.nowFn().UTC()
	selfIPs := dt.selfIPsFn()
	forceRefresh := isForceDeviceRefresh(ctx)
	if forceRefresh {
		dt.invalidateARPCache()
	}
	neighbors := dt.cachedARP(ctx)

	arpByIP := make(map[string]arpNeighbor, len(neighbors))
	arpByMAC := make(map[string]arpNeighbor, len(neighbors))
	probeTargets := make([]arpNeighbor, 0, len(neighbors))
	seenProbeIP := make(map[string]bool, len(neighbors))
	for _, n := range neighbors {
		if isSelfOrNonClientIP(n.IP, selfIPs) {
			continue
		}
		arpByIP[n.IP] = n
		if n.MAC != "" {
			arpByMAC[n.MAC] = n
		}
		if !seenProbeIP[n.IP] {
			seenProbeIP[n.IP] = true
			probeTargets = append(probeTargets, n)
		}
	}

	var resolvedNames map[string]resolvedDeviceIdentity
	if dt.resolveNames != nil && len(probeTargets) > 0 {
		resolvedNames = dt.resolveNames(ctx, probeTargets, forceRefresh)
	}

	// Group live Mihomo connections by non-self client sourceIP.
	type liveConnAgg struct {
		count     int
		activeUp  int64
		activeDn  int64
		hostBytes map[string]int64
		chainsSet map[string]bool
	}
	liveByIP := make(map[string]*liveConnAgg)
	currentConns := make(map[string]connByteSample, len(conns))

	for _, c := range conns {
		src := strings.TrimSpace(c.Metadata.SourceIP)
		if parsed := net.ParseIP(src); parsed != nil {
			src = parsed.String()
		}
		if isSelfOrNonClientIP(src, selfIPs) {
			continue
		}
		currentConns[c.ID] = connByteSample{ip: src, up: c.Upload, down: c.Download}
		agg := liveByIP[src]
		if agg == nil {
			agg = &liveConnAgg{
				hostBytes: make(map[string]int64),
				chainsSet: make(map[string]bool),
			}
			liveByIP[src] = agg
		}
		agg.count++
		agg.activeUp += c.Upload
		agg.activeDn += c.Download
		host := strings.TrimSpace(c.Metadata.Host)
		if host == "" {
			host = strings.TrimSpace(c.Metadata.DestinationIP)
		}
		if host != "" {
			agg.hostBytes[host] += c.Upload + c.Download + 1
		}
		if len(c.Chains) > 0 {
			// Mihomo returns chains leaf->entry; index 0 is the final exit node/DIRECT.
			exit := strings.TrimSpace(c.Chains[0])
			if exit != "" {
				agg.chainsSet[exit] = true
			}
		}
	}

	// Update closed-connection accumulators & instantaneous rates under lock.
	dt.mu.Lock()
	for id, prev := range dt.prevConns {
		if _, stillOpen := currentConns[id]; !stillOpen {
			acc := dt.ensureAccumLocked(prev.ip, now)
			acc.closedUp += prev.up
			acc.closedDown += prev.down
			acc.lastSeen = now
		}
	}
	dt.prevConns = currentConns

	// Refresh per-IP totals and byte rates.
	for ip, agg := range liveByIP {
		acc := dt.ensureAccumLocked(ip, now)
		totalUp := acc.closedUp + agg.activeUp
		totalDn := acc.closedDown + agg.activeDn
		if !acc.lastRateAt.IsZero() {
			dtSec := now.Sub(acc.lastRateAt).Seconds()
			if dtSec >= 0.25 {
				dUp := totalUp - acc.lastTotalU
				dDn := totalDn - acc.lastTotalD
				if dUp < 0 {
					dUp = 0
				}
				if dDn < 0 {
					dDn = 0
				}
				acc.upRate = int64(float64(dUp) / dtSec)
				acc.downRate = int64(float64(dDn) / dtSec)
				acc.lastTotalU = totalUp
				acc.lastTotalD = totalDn
				acc.lastRateAt = now
			}
		} else {
			acc.lastTotalU = totalUp
			acc.lastTotalD = totalDn
			acc.lastRateAt = now
		}
		acc.lastSeen = now
		acc.recentHost = topKeysByWeight(agg.hostBytes, maxDeviceTopHosts)
	}
	// Decay rates for IPs with zero active connections right now.
	for ip, acc := range dt.accumByIP {
		if _, active := liveByIP[ip]; !active {
			acc.upRate = 0
			acc.downRate = 0
			acc.lastRateAt = now
			acc.lastTotalU = acc.closedUp
			acc.lastTotalD = acc.closedDown
		}
	}
	// Snapshot accumulator copies so we release dt.mu quickly.
	accumCopy := make(map[string]deviceAccum, len(dt.accumByIP))
	for ip, acc := range dt.accumByIP {
		cp := *acc
		cp.recentHost = append([]string(nil), acc.recentHost...)
		accumCopy[ip] = cp
	}
	dt.mu.Unlock()

	// Merge persisted devices + live traffic IPs + ARP neighbors.
	merged := make(map[string]*GatewayDeviceRuntime)
	ipToKey := make(map[string]string)
	macToKey := make(map[string]string)
	migratedIP := false

	for _, saved := range st.Devices {
		ip := strings.TrimSpace(saved.IP)
		mac := config.NormalizeMAC(saved.MAC)
		if mac != "" {
			if n, ok := arpByMAC[mac]; ok && n.IP != "" && n.IP != ip {
				ip = n.IP
				migratedIP = true
			}
		} else if ip != "" {
			if n, ok := arpByIP[ip]; ok && n.MAC != "" {
				mac = n.MAC
			}
		}
		id := strings.TrimSpace(saved.ID)
		if id == "" {
			id = config.CanonicalDeviceID(mac, ip)
		}
		if id == "" {
			continue
		}
		vendor := sanitizeDeviceVendor(saved.Vendor)
		if vendor == "" && mac != "" {
			vendor = config.LookupOUIVendor(mac)
		}
		resolved := resolvedNames[ip]
		hostname := strings.TrimSpace(saved.Hostname)
		if resolved.Hostname != "" {
			hostname = resolved.Hostname
		}
		if resolved.ModelHint != "" {
			vendor = preferDeviceModelLabel(vendor, resolved.ModelHint)
		}
		icon := strings.TrimSpace(saved.Icon)
		if icon == "" || icon == "generic" {
			icon = config.InferDeviceIcon(vendor, hostname, firstNonEmpty(saved.Name, resolved.FriendlyName))
		}
		displayName := strings.TrimSpace(saved.Name)
		if displayName == "" {
			displayName = fallbackDeviceDisplayName(firstNonEmpty(resolved.FriendlyName, hostname), vendor, ip)
		}

		item := &GatewayDeviceRuntime{
			ID:              id,
			MAC:             mac,
			IP:              ip,
			Name:            displayName,
			Alias:           strings.TrimSpace(saved.Name),
			Hostname:        hostname,
			Vendor:          vendor,
			Icon:            icon,
			Policy:          strings.TrimSpace(saved.Policy),
			EffectivePolicy: ComputeEffectivePolicy(st.Settings.Mode, globalTarget, saved.Policy),
			Note:            strings.TrimSpace(saved.Note),
			Saved:           true,
			TopHosts:        []string{},
			ActiveChains:    []string{},
			FirstSeen:       saved.FirstSeen,
			LastSeen:        saved.LastSeen,
		}
		merged[id] = item
		if ip != "" {
			ipToKey[ip] = id
		}
		if mac != "" {
			macToKey[mac] = id
		}
	}

	ensureRuntimeByIP := func(ip, mac string) *GatewayDeviceRuntime {
		normMAC := config.NormalizeMAC(mac)
		if normMAC != "" {
			if key, ok := macToKey[normMAC]; ok {
				return merged[key]
			}
		}
		if key, ok := ipToKey[ip]; ok {
			d := merged[key]
			if d.MAC == "" && normMAC != "" {
				d.MAC = normMAC
				macToKey[normMAC] = key
				if d.Vendor == "" {
					d.Vendor = config.LookupOUIVendor(normMAC)
				}
				if !d.Saved && d.Icon == "generic" {
					d.Icon = config.InferDeviceIcon(d.Vendor, d.Hostname, d.Alias)
				}
				if d.Alias == "" {
					d.Name = fallbackDeviceDisplayName(d.Hostname, d.Vendor, d.IP)
				}
			}
			return d
		}
		id := config.CanonicalDeviceID(normMAC, ip)
		resolved := resolvedNames[ip]
		vendor := config.LookupOUIVendor(normMAC)
		if resolved.ModelHint != "" {
			vendor = preferDeviceModelLabel(vendor, resolved.ModelHint)
		}
		hostname := resolved.Hostname
		bestName := fallbackDeviceDisplayName(firstNonEmpty(resolved.FriendlyName, hostname), vendor, ip)
		d := &GatewayDeviceRuntime{
			ID:              id,
			MAC:             normMAC,
			IP:              ip,
			Name:            bestName,
			Hostname:        hostname,
			Vendor:          vendor,
			Icon:            config.InferDeviceIcon(vendor, hostname, bestName),
			Policy:          "",
			EffectivePolicy: ComputeEffectivePolicy(st.Settings.Mode, globalTarget, ""),
			Saved:           false,
			TopHosts:        []string{},
			ActiveChains:    []string{},
			FirstSeen:       now,
			LastSeen:        now,
		}
		merged[id] = d
		ipToKey[ip] = id
		if normMAC != "" {
			macToKey[normMAC] = id
		}
		return d
	}

	// Attach ARP-discovered LAN neighbors.
	for ip, n := range arpByIP {
		d := ensureRuntimeByIP(ip, n.MAC)
		d.Online = true
		if d.LastSeen.Before(now) {
			d.LastSeen = now
		}
		if d.FirstSeen.IsZero() {
			d.FirstSeen = now
		}
	}

	// Attach live traffic and rolling session stats.
	for ip, agg := range liveByIP {
		var mac string
		if n, ok := arpByIP[ip]; ok {
			mac = n.MAC
		}
		d := ensureRuntimeByIP(ip, mac)
		d.Online = true
		d.ActiveConnections = agg.count
		d.LastSeen = now
		if d.FirstSeen.IsZero() {
			d.FirstSeen = now
		}
		if acc, ok := accumCopy[ip]; ok {
			d.UploadBytes = acc.closedUp + agg.activeUp
			d.DownloadBytes = acc.closedDown + agg.activeDn
			d.UploadRate = acc.upRate
			d.DownloadRate = acc.downRate
			if !acc.firstSeen.IsZero() && (d.FirstSeen.IsZero() || acc.firstSeen.Before(d.FirstSeen)) {
				d.FirstSeen = acc.firstSeen
			}
		} else {
			d.UploadBytes = agg.activeUp
			d.DownloadBytes = agg.activeDn
		}
		d.TopHosts = topKeysByWeight(agg.hostBytes, maxDeviceTopHosts)
		d.ActiveChains = sortedSetKeys(agg.chainsSet, maxDeviceActiveChains)
	}

	// Attach historical totals for devices that had traffic earlier in this daemon run.
	for ip, acc := range accumCopy {
		if _, active := liveByIP[ip]; active {
			continue
		}
		if key, ok := ipToKey[ip]; ok {
			d := merged[key]
			d.UploadBytes = acc.closedUp
			d.DownloadBytes = acc.closedDown
			if len(d.TopHosts) == 0 && len(acc.recentHost) > 0 {
				d.TopHosts = acc.recentHost
			}
			if acc.lastSeen.After(d.LastSeen) {
				d.LastSeen = acc.lastSeen
			}
			if now.Sub(acc.lastSeen) <= deviceOnlineGrace {
				d.Online = true
			}
		} else if now.Sub(acc.lastSeen) <= deviceOnlineGrace {
			d := ensureRuntimeByIP(ip, "")
			d.Online = true
			d.UploadBytes = acc.closedUp
			d.DownloadBytes = acc.closedDown
			d.TopHosts = acc.recentHost
			d.FirstSeen = acc.firstSeen
			d.LastSeen = acc.lastSeen
		}
	}

	list := make([]GatewayDeviceRuntime, 0, len(merged))
	onlineCount := 0
	for _, d := range merged {
		if d.Online {
			onlineCount++
		}
		list = append(list, *d)
	}

	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.ActiveConnections != b.ActiveConnections {
			return a.ActiveConnections > b.ActiveConnections
		}
		if a.Online != b.Online {
			return a.Online
		}
		if a.Saved != b.Saved {
			return a.Saved
		}
		return compareIPStrings(a.IP, b.IP) < 0
	})

	return GatewayDevicesSnapshot{
		GatewayMode:       st.Settings.GatewayMode,
		GatewayActive:     coreSt.GatewayActive,
		AllowLAN:          st.Settings.AllowLAN || st.Settings.GatewayMode,
		LANIP:             DetectLANIP(),
		MixedPort:         st.Settings.MixedPort,
		AppMode:           st.Settings.Mode,
		GlobalTarget:      globalTarget,
		AvailablePolicies: buildGatewayAvailablePolicies(st, proxies),
		Devices:           list,
		OnlineCount:       onlineCount,
		TotalCount:        len(list),
	}, migratedIP
}

func (dt *deviceTracker) ensureAccumLocked(ip string, now time.Time) *deviceAccum {
	acc := dt.accumByIP[ip]
	if acc == nil {
		acc = &deviceAccum{
			firstSeen: now,
			lastSeen:  now,
		}
		dt.accumByIP[ip] = acc
	}
	return acc
}

func sanitizeDeviceVendor(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "隐私 MAC" {
		return ""
	}
	return trimmed
}

func preferDeviceModelLabel(vendor, modelHint string) string {
	m := strings.TrimSpace(modelHint)
	if m == "" {
		return vendor
	}
	v := strings.TrimSpace(vendor)
	// Apple AirPlay emulators (e.g., Xiaomi TVs) advertise AppleTV model codes; keep brand truth when non-Apple.
	mLower := strings.ToLower(m)
	isAppleModel := strings.HasPrefix(mLower, "apple") || strings.HasPrefix(mLower, "homepod") ||
		strings.HasPrefix(mLower, "mac") || strings.HasPrefix(mLower, "ipad") || strings.HasPrefix(mLower, "iphone")
	if isAppleModel && v != "" && !strings.EqualFold(v, "Apple") && !strings.HasPrefix(mLower, "homepod") {
		return v
	}
	return m
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func fallbackDeviceDisplayName(hostname, vendor, ip string) string {
	if h := strings.TrimSpace(hostname); h != "" {
		return h
	}
	if v := sanitizeDeviceVendor(vendor); v != "" {
		if ip4 := net.ParseIP(ip).To4(); ip4 != nil {
			return fmt.Sprintf("%s (.%d)", v, ip4[3])
		}
		return v
	}
	return ip
}

func topKeysByWeight(weights map[string]int64, limit int) []string {
	if len(weights) == 0 || limit <= 0 {
		return []string{}
	}
	type kv struct {
		k string
		v int64
	}
	pairs := make([]kv, 0, len(weights))
	for k, v := range weights {
		pairs = append(pairs, kv{k: k, v: v})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].v != pairs[j].v {
			return pairs[i].v > pairs[j].v
		}
		return pairs[i].k < pairs[j].k
	})
	if len(pairs) > limit {
		pairs = pairs[:limit]
	}
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.k
	}
	return out
}

func sortedSetKeys(set map[string]bool, limit int) []string {
	if len(set) == 0 || limit <= 0 {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func compareIPStrings(a, b string) int {
	ipa := net.ParseIP(a)
	ipb := net.ParseIP(b)
	if ipa != nil && ipb != nil {
		return bytes.Compare(ipa.To16(), ipb.To16())
	}
	return strings.Compare(a, b)
}
