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
	"runtime/debug"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/api"
	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
	"github.com/Rhythmicc/Egresscope/clients/core/profile"
	"github.com/Rhythmicc/Egresscope/clients/core/service"
)

const (
	// iOS NEPacketTunnelProvider enforces a strict ~50 MiB Jetsam RAM cap.
	iosExtensionMemoryLimitBytes = 36 << 20
	iosExtensionGCPercent        = 20
)

type noopSysproxy struct{}

func (noopSysproxy) Enable(context.Context, int) ([]string, error) { return []string{}, nil }
func (noopSysproxy) Disable(context.Context) error                 { return nil }
func (noopSysproxy) ActiveServices() []string                      { return []string{} }

type iosDaemon struct {
	mu          sync.Mutex
	running     bool
	isExtension bool
	dataDir     string
	store       *config.Store
	mgr         *core.Manager
	server      *http.Server
	token       string
	port        int
	startedAt   time.Time
}

var daemonInstance = &iosDaemon{}

type startResponse struct {
	OK    bool   `json:"ok"`
	Port  int    `json:"port,omitempty"`
	Token string `json:"token,omitempty"`
	Mode  string `json:"mode,omitempty"`
	Error string `json:"error,omitempty"`
}

type opResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type runtimeFileInfo struct {
	PID        int       `json:"pid"`
	IPCAddr    string    `json:"ipcAddr"`
	IPCToken   string    `json:"ipcToken"`
	Mode       string    `json:"mode"`
	Privileged bool      `json:"privileged"`
	StartedAt  time.Time `json:"startedAt"`
}

func startDaemon(dataDir, coreDir string, ipcPort int, isExtension bool) string {
	daemonInstance.mu.Lock()
	defer daemonInstance.mu.Unlock()

	if daemonInstance.running {
		mode := "ios-app"
		if daemonInstance.isExtension {
			mode = "ios-extension"
		}
		return mustJSON(startResponse{
			OK:    true,
			Port:  daemonInstance.port,
			Token: daemonInstance.token,
			Mode:  mode,
		})
	}

	if isExtension {
		debug.SetMemoryLimit(iosExtensionMemoryLimitBytes)
		debug.SetGCPercent(iosExtensionGCPercent)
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

	// Ensure mobile defaults: never enable macOS systemProxy, default to gVisor userspace TUN stack.
	initState, _ := store.Update(func(s *config.AppState) error {
		s.Settings.SystemProxy = false
		if !isExtension {
			s.Settings.TUNEnabled = false
		}
		if s.Settings.TUNStack == "" || s.Settings.TUNStack == "mixed" {
			s.Settings.TUNStack = "gvisor"
		}
		return nil
	})

	mgr := core.NewManager(store, coreDir, -1, -1)
	mgr.SetAndroidMode(true)
	engine := mihomoengine.New(mihomoengine.Options{
		AndroidMode:   true,
		SmartEngine:   mgr.SmartEngine(),
		ICMPForwarder: mgr.TailscaleService(),
		AppendLog:     mgr.AppendLog,
	})
	mgr.SetEmbeddedEngine(engine)

	token, err := randomHexToken(32)
	if err != nil {
		mgr.Close()
		return mustJSON(startResponse{OK: false, Error: fmt.Sprintf("generate ipc token: %v", err)})
	}

	addr := fmt.Sprintf("127.0.0.1:%d", ipcPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			mgr.Close()
			return mustJSON(startResponse{OK: false, Error: fmt.Sprintf("listen loopback ipc: %v", err)})
		}
		ipcPort = ln.Addr().(*net.TCPAddr).Port
		addr = fmt.Sprintf("127.0.0.1:%d", ipcPort)
	}

	mode := "ios-app"
	if isExtension {
		mode = "ios-extension"
	}

	deps := api.Dependencies{
		Store:      store,
		Core:       mgr,
		Sysproxy:   noopSysproxy{},
		Fetcher:    profile.NewFetcher(25 * time.Second),
		Mode:       mode,
		Privileged: false,
		IPCToken:   token,
		IPCPort:    ipcPort,
		ServiceInspector: func(context.Context, string) service.Status {
			return service.Status{
				Installed:   isExtension,
				Loaded:      isExtension,
				Privileged:  false,
				RunningMode: mode,
			}
		},
	}

	srv := api.NewHTTPServer(addr, deps)
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			mgr.AppendLog("daemon", "error", fmt.Sprintf("ios ipc server error: %v", serveErr))
		}
	}()

	// Copy geoip.metadb from coreDir into dataDir/core if present.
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

	startedAt := time.Now().UTC()

	// Only boot Mihomo & Tailscale automatically inside the PacketTunnel Network Extension.
	// In Main App standby mode, keep core dormant so users can import subscriptions and edit rules
	// without allocating proxy/TUN resources.
	if isExtension {
		if initState.Settings.ProxyEnabled || initState.Settings.Tailscale.Enabled {
			startCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := mgr.Start(startCtx); err != nil {
				mgr.AppendLog("daemon", "warning", fmt.Sprintf("initial core start deferred: %v", err))
			}
		} else {
			mgr.AppendLog("daemon", "info", "extension standby: awaiting subscription import")
		}
		_ = writeRuntimeFile(dataDir, runtimeFileInfo{
			PID:        os.Getpid(),
			IPCAddr:    addr,
			IPCToken:   token,
			Mode:       mode,
			Privileged: false,
			StartedAt:  startedAt,
		})
	} else {
		mgr.AppendLog("daemon", "info", "ios standby ready (VPN disconnected)")
	}

	daemonInstance.isExtension = isExtension
	daemonInstance.dataDir = dataDir
	daemonInstance.store = store
	daemonInstance.mgr = mgr
	daemonInstance.server = srv
	daemonInstance.token = token
	daemonInstance.port = ipcPort
	daemonInstance.startedAt = startedAt
	daemonInstance.running = true

	return mustJSON(startResponse{
		OK:    true,
		Port:  ipcPort,
		Token: token,
		Mode:  mode,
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
	isExt := daemonInstance.isExtension
	dataDir := daemonInstance.dataDir
	daemonInstance.running = false
	daemonInstance.isExtension = false
	daemonInstance.dataDir = ""
	daemonInstance.server = nil
	daemonInstance.mgr = nil
	daemonInstance.store = nil
	daemonInstance.token = ""
	daemonInstance.mu.Unlock()

	if isExt && dataDir != "" {
		_ = os.Remove(filepath.Join(dataDir, "runtime.json"))
	}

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
	if !mgr.Status().Running {
		if err := mgr.Start(ctx); err != nil {
			mgr.AppendLog("daemon", "warning", fmt.Sprintf("core start before TUN attach: %v", err))
		}
	}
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
	_, _ = store.Update(func(s *config.AppState) error {
		s.Settings.TUNEnabled = false
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := mgr.ClearTUNFD(ctx); err != nil {
		return mustJSON(opResponse{OK: false, Error: err.Error()})
	}
	return mustJSON(opResponse{OK: true})
}

func writeRuntimeFile(dataDir string, info runtimeFileInfo) error {
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dataDir, ".runtime-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, filepath.Join(dataDir, "runtime.json"))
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
