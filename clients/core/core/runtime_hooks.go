package core

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"time"
)

// OnNetworkChanged switches the Smart Routing Engine to the given physical network bucket,
// flushes stale sockets/DNS caches, reloads pooled anytls clients on Android, and re-warms SmartGroups.
func (m *Manager) OnNetworkChanged(ctx context.Context, networkKey string) error {
	switched := false
	if m.smart != nil {
		switched = m.smart.SetNetworkKey(networkKey)
	}
	m.InvalidateDiagnosticsCache()

	if !m.Status().Running {
		m.AppendLog("daemon", "info", fmt.Sprintf("network changed (key=%s, switched=%v, core=stopped)", networkKey, switched))
		return nil
	}

	m.mu.Lock()
	emb := m.embedded
	androidMode := m.androidMode
	m.mu.Unlock()

	if flusher, ok := emb.(interface{ FlushNetworkState() }); ok {
		flusher.FlushNetworkState()
	} else {
		_ = m.client.CloseConnection(ctx, "")
	}

	if androidMode {
		// Hot-reloading replaces pooled anytls client objects bound to dead mobile/Wi-Fi paths.
		if err := m.ReloadRenderedConfig(ctx, m.store.GetState()); err != nil {
			m.AppendLog("daemon", "warning", fmt.Sprintf("network-change reload failed: %v", err))
		}
	}

	go m.reconcileTailscale(m.store.GetState())
	if warmer, ok := emb.(interface{ WarmupSmartGroups(context.Context, bool) }); ok {
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			warmer.WarmupSmartGroups(bgCtx, false)
		}()
	}

	m.AppendLog("daemon", "info", fmt.Sprintf("network changed (key=%s, switched=%v): flushed stale sessions", networkKey, switched))
	return nil
}

// SetSuspended toggles the embedded engine's tunnel suspend state for OS Doze / sleep transitions.
func (m *Manager) SetSuspended(suspended bool) {
	m.mu.Lock()
	emb := m.embedded
	m.mu.Unlock()
	if suspender, ok := emb.(interface{ SetSuspended(bool) }); ok {
		suspender.SetSuspended(suspended)
	}
	if !suspended {
		m.InvalidateDiagnosticsCache()
		go m.reconcileTailscale(m.store.GetState())
	}
	m.AppendLog("daemon", "info", fmt.Sprintf("tunnel suspended=%v", suspended))
}

// TrimMemory releases unused Go heap pages back to the OS under memory pressure.
func (m *Manager) TrimMemory() {
	runtime.GC()
	debug.FreeOSMemory()
}
