package core

import "context"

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
	return m.client.TestProxyDelay(ctx, name, testURL, timeoutMs)
}

// TestGroupDelay measures latency for all nodes in a group.
func (m *Manager) TestGroupDelay(ctx context.Context, group, testURL string, timeoutMs int) (map[string]int, error) {
	return m.client.TestGroupDelay(ctx, group, testURL, timeoutMs)
}

// GetConnections returns active connections and traffic totals.
func (m *Manager) GetConnections(ctx context.Context) (ConnectionsSnapshot, error) {
	return m.client.GetConnections(ctx)
}

// GetConnectionsSummary returns a short-lived cached summary of active connections and traffic totals.
func (m *Manager) GetConnectionsSummary(ctx context.Context) (ConnectionsSummary, error) {
	return m.client.GetConnectionsSummary(ctx)
}

// CloseConnection terminates one connection or all connections when id is empty.
func (m *Manager) CloseConnection(ctx context.Context, id string) error {
	return m.client.CloseConnection(ctx, id)
}
