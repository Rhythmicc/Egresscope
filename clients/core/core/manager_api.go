package core

import (
	"context"
	"runtime"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

// LatestTraffic returns the latest sampled upload/download rates.
func (m *Manager) LatestTraffic() TrafficSample {
	return m.client.LatestTraffic()
}

// TrafficHistory returns the 60-second rolling traffic history buffer.
func (m *Manager) TrafficHistory() []TrafficSample {
	return m.client.TrafficHistory()
}

// GetProxies queries Mihomo for proxy groups and nodes.
func (m *Manager) GetProxies(ctx context.Context) (map[string]ProxyNode, error) {
	return m.client.GetProxies(ctx)
}

// SelectProxy switches the active outbound in a Mihomo selector group.
func (m *Manager) SelectProxy(ctx context.Context, group, target string) error {
	if err := m.client.SelectProxy(ctx, group, target); err != nil {
		return err
	}
	m.InvalidateDiagnosticsCache()
	return nil
}

// TestProxyDelay measures node latency via Mihomo's controller API.
func (m *Manager) TestProxyDelay(ctx context.Context, name, testURL string, timeoutMs int) (int, error) {
	delay, err := m.client.TestProxyDelay(ctx, name, testURL, timeoutMs)
	m.syncEmbeddedSmartHealth()
	return delay, err
}

// TestGroupDelay measures latency for all nodes in a group.
func (m *Manager) TestGroupDelay(ctx context.Context, group, testURL string, timeoutMs int) (map[string]int, error) {
	if group == config.MainPolicy {
		m.mu.Lock()
		emb := m.embedded
		m.mu.Unlock()
		if warmer, ok := emb.(interface{ WarmupSmartGroups(context.Context, bool) }); ok {
			wCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
			warmer.WarmupSmartGroups(wCtx, true)
			cancel()
		}
	}
	delays, err := m.client.TestGroupDelay(ctx, group, testURL, timeoutMs)
	m.syncEmbeddedSmartHealth()
	return delays, err
}

func (m *Manager) syncEmbeddedSmartHealth() {
	m.mu.Lock()
	emb := m.embedded
	m.mu.Unlock()
	if syncer, ok := emb.(interface{ SyncSmartHealth() }); ok {
		syncer.SyncSmartHealth()
	}
}

func (m *Manager) embeddedMemoryFallback() int64 {
	m.mu.Lock()
	hasEmbedded := m.embedded != nil
	m.mu.Unlock()
	if !hasEmbedded {
		return 0
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.HeapInuse + ms.StackInuse)
}

// GetConnections returns active connections and traffic totals.
func (m *Manager) GetConnections(ctx context.Context) (ConnectionsSnapshot, error) {
	snap, err := m.client.GetConnections(ctx)
	if err == nil && snap.Memory == 0 {
		snap.Memory = m.embeddedMemoryFallback()
	}
	return snap, err
}

// GetConnectionsSummary returns a short-lived cached summary of active connections and traffic totals.
func (m *Manager) GetConnectionsSummary(ctx context.Context) (ConnectionsSummary, error) {
	sum, err := m.client.GetConnectionsSummary(ctx)
	if err == nil && sum.Memory == 0 {
		sum.Memory = m.embeddedMemoryFallback()
	}
	return sum, err
}

// CloseConnection terminates one connection or all connections when id is empty.
func (m *Manager) CloseConnection(ctx context.Context, id string) error {
	return m.client.CloseConnection(ctx, id)
}
