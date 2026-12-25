package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/api"
	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
	"github.com/Rhythmicc/Egresscope/clients/core/profile"
	"github.com/Rhythmicc/Egresscope/clients/core/service"
)

type noopSysproxy struct{}

func (noopSysproxy) Enable(context.Context, int) ([]string, error) { return []string{}, nil }
func (noopSysproxy) Disable(context.Context) error                 { return nil }
func (noopSysproxy) ActiveServices() []string                      { return []string{} }

type androidDaemon struct {
	mu      sync.Mutex
	running bool
	store   *config.Store
	mgr     *core.Manager
	server  *http.Server
	token   string
	port    int
}

var daemonInstance = &androidDaemon{}

type startResponse struct {
	OK    bool   `json:"ok"`
	Port  int    `json:"port,omitempty"`
	Token string `json:"token,omitempty"`
	Error string `json:"error,omitempty"`
}

type opResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func startDaemon(dataDir, coreDir string, ipcPort int) string {
	daemonInstance.mu.Lock()
	defer daemonInstance.mu.Unlock()

	if daemonInstance.running {
		return mustJSON(startResponse{
			OK:    true,
			Port:  daemonInstance.port,
			Token: daemonInstance.token,
		})
	}

	if ipcPort <= 0 || ipcPort > 65535 {
		ipcPort = 19098
	}
	if dataDir == "" {
		return mustJSON(startResponse{OK: false, Error: "dataDir is required"})
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return mustJSON(startResponse{OK: false, Error: fmt.Sprintf("mkdir dataDir: %v", err)})
	}

	store, err := config.NewStore(dataDir, -1, -1)
	if err != nil {
		return mustJSON(startResponse{OK: false, Error: fmt.Sprintf("init store: %v", err)})
	}

	// Ensure Android defaults: never auto-enable TUN or macOS systemProxy on cold start,
	// and default to gVisor userspace TUN stack for non-root Android VpnService.
	initState, _ := store.Update(func(s *config.AppState) error {
		s.Settings.SystemProxy = false
		s.Settings.TUNEnabled = false
		if s.Settings.TUNStack == "" || s.Settings.TUNStack == "mixed" {
			s.Settings.TUNStack = "gvisor"
		}
		return nil
	})

	mgr := core.NewManager(store, coreDir, -1, -1)
	mgr.SetAndroidMode(true)
	engine := NewMihomoEmbeddedEngine(mgr.AppendLog, mgr.SmartEngine(), mgr.TailscaleService())
	mgr.SetEmbeddedEngine(engine)

	token, err := randomHexToken(32)
	if err != nil {
		mgr.Close()
		return mustJSON(startResponse{OK: false, Error: fmt.Sprintf("generate ipc token: %v", err)})
	}

	addr := fmt.Sprintf("127.0.0.1:%d", ipcPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// Fall back to an ephemeral loopback port if 19098 is occupied.
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			mgr.Close()
			return mustJSON(startResponse{OK: false, Error: fmt.Sprintf("listen loopback ipc: %v", err)})
		}
		ipcPort = ln.Addr().(*net.TCPAddr).Port
		addr = fmt.Sprintf("127.0.0.1:%d", ipcPort)
	}

	deps := api.Dependencies{
		Store:      store,
		Core:       mgr,
		Sysproxy:   noopSysproxy{},
		Fetcher:    profile.NewFetcher(25 * time.Second),
		Mode:       "android",
		Privileged: false,
		IPCToken:   token,
		IPCPort:    ipcPort,
		ServiceInspector: func(context.Context, string) service.Status {
			return service.Status{
				Installed:   false,
				Loaded:      false,
				Privileged:  false,
				RunningMode: "android",
			}
		},
	}

	srv := api.NewHTTPServer(addr, deps)
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			mgr.AppendLog("daemon", "error", fmt.Sprintf("android ipc server error: %v", serveErr))
		}
	}()

	// Copy geoip.metadb from coreDir if present before starting Mihomo.
	if coreDir != "" {
		srcGeo := filepath.Join(coreDir, "geoip.metadb")
		dstGeo := filepath.Join(dataDir, "core", "geoip.metadb")
		if _, statErr := os.Stat(dstGeo); os.IsNotExist(statErr) {
			if raw, readErr := os.ReadFile(srcGeo); readErr == nil && len(raw) > 0 {
				_ = os.MkdirAll(filepath.Dir(dstGeo), 0o755)
				_ = os.WriteFile(dstGeo, raw, 0o644)
			}
		}
	}

	if initState.Settings.ProxyEnabled || initState.Settings.Tailscale.Enabled {
		startCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := mgr.Start(startCtx); err != nil {
			mgr.AppendLog("daemon", "warning", fmt.Sprintf("initial core start deferred: %v", err))
		}
	} else {
		mgr.AppendLog("daemon", "info", "standby: awaiting subscription import before starting core")
	}

	daemonInstance.store = store
	daemonInstance.mgr = mgr
	daemonInstance.server = srv
	daemonInstance.token = token
	daemonInstance.port = ipcPort
	daemonInstance.running = true

	return mustJSON(startResponse{
		OK:    true,
		Port:  ipcPort,
		Token: token,
	})
}

func stopDaemon() {
	daemonInstance.mu.Lock()
	if !daemonInstance.running {
		daemonInstance.mu.Unlock()
		return
	}
	srv := daemonInstance.server
	mgr := daemonInstance.mgr
	daemonInstance.running = false
	daemonInstance.server = nil
	daemonInstance.mgr = nil
	daemonInstance.store = nil
	daemonInstance.token = ""
	daemonInstance.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if srv != nil {
		_ = srv.Shutdown(ctx)
	}
	if mgr != nil {
		_ = mgr.Stop(ctx)
		mgr.Close()
	}
}

func attachVpnFd(masterFD int) string {
	daemonInstance.mu.Lock()
	running := daemonInstance.running
	store := daemonInstance.store
	mgr := daemonInstance.mgr
	daemonInstance.mu.Unlock()

	if !running || mgr == nil || store == nil {
		return mustJSON(opResponse{OK: false, Error: "daemon not started"})
	}
	_, _ = store.Update(func(s *config.AppState) error {
		s.Settings.TUNEnabled = true
		if !s.Settings.ProxyEnabled && !s.Settings.Tailscale.Enabled && len(s.EffectiveActiveProfileIDs()) > 0 {
			s.Settings.ProxyEnabled = true
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := mgr.SetTUNFD(ctx, masterFD); err != nil {
		return mustJSON(opResponse{OK: false, Error: err.Error()})
	}
	return mustJSON(opResponse{OK: true})
}

func detachVpnFd() string {
	daemonInstance.mu.Lock()
	running := daemonInstance.running
	store := daemonInstance.store
	mgr := daemonInstance.mgr
	daemonInstance.mu.Unlock()

	if !running || mgr == nil || store == nil {
		return mustJSON(opResponse{OK: true})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	clearErr := mgr.ClearTUNFD(ctx)
	_, _ = store.Update(func(s *config.AppState) error {
		s.Settings.TUNEnabled = false
		return nil
	})
	if clearErr != nil {
		return mustJSON(opResponse{OK: false, Error: clearErr.Error()})
	}
	return mustJSON(opResponse{OK: true})
}

func randomHexToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"ok":false,"error":"json marshal failed"}`
	}
	return string(b)
}

func main() {}
