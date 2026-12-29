package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/agent"
	"github.com/Rhythmicc/Egresscope/clients/core/api"
	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/core"
	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
	"github.com/Rhythmicc/Egresscope/clients/core/profile"
	"github.com/Rhythmicc/Egresscope/clients/core/service"
	"github.com/Rhythmicc/Egresscope/clients/core/sysproxy"
)

func main() {
	if handled, exitCode := agent.MaybeRunSubcommand(os.Args); handled {
		os.Exit(exitCode)
	}

	defaultDataDir := defaultUserDataDir()

	var (
		mode     = flag.String("mode", "user", "daemon mode: user or service")
		dataDir  = flag.String("data-dir", defaultDataDir, "persistent data directory")
		ipcPort  = flag.Int("ipc-port", 19098, "local loopback IPC HTTP port")
		coreDir  = flag.String("core-dir", "", "source directory containing mihomo and geoip.metadb")
		ownerUID = flag.Int("owner-uid", -1, "desktop user UID for shared files in service mode")
		ownerGID = flag.Int("owner-gid", -1, "desktop user GID for shared files in service mode")
	)
	flag.Parse()

	if *mode != "user" && *mode != "service" {
		fmt.Fprintf(os.Stderr, "invalid -mode %q: expected user or service\n", *mode)
		os.Exit(2)
	}

	// Ensure smooth User Mode -> Service Mode handoff when launched as root service.
	if *mode == "service" {
		handoffPreviousDaemon(*dataDir)
	}

	// Refuse starting a second unprivileged User Mode daemon if an active daemon already owns dataDir,
	// or if privileged Service Mode (LaunchDaemon) is currently installed and loaded.
	if *mode == "user" {
		if isExistingDaemonHealthy(*dataDir) {
			fmt.Fprintln(os.Stderr, "another healthy egresscoped instance is already running for this data directory")
			os.Exit(1)
		}
		if svcSt := service.InspectStatus(context.Background(), "user"); svcSt.Installed && svcSt.Loaded {
			fmt.Fprintln(os.Stderr, "privileged Service Mode LaunchDaemon is loaded; waiting for service daemon instead of starting user-mode daemon")
			os.Exit(1)
		}
	}

	resolvedCoreDir := resolveCoreDir(*coreDir)

	store, err := config.NewStore(*dataDir, *ownerUID, *ownerGID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init store failed: %v\n", err)
		os.Exit(1)
	}

	privileged := os.Geteuid() == 0
	if !privileged && (store.GetState().Settings.TUNEnabled || store.GetState().Settings.GatewayMode) {
		// Prevent failed startup loops if user rebooted without Service Mode installed.
		_, _ = store.Update(func(st *config.AppState) error {
			st.Settings.TUNEnabled = false
			st.Settings.GatewayMode = false
			return nil
		})
	}

	coreMgr := core.NewManager(store, resolvedCoreDir, *ownerUID, *ownerGID)
	coreMgr.SetAndroidMode(false)
	coreMgr.SetPrivileged(privileged)
	if tsSvc := coreMgr.TailscaleService(); tsSvc != nil {
		tsSvc.SetLocalIPCPort(*ipcPort)
	}
	coreMgr.SetEmbeddedEngine(mihomoengine.New(mihomoengine.Options{
		AndroidMode:   false,
		SmartEngine:   coreMgr.SmartEngine(),
		ICMPForwarder: coreMgr.TailscaleService(),
		AppendLog:     coreMgr.AppendLog,
	}))
	sysProxyMgr := sysproxy.NewManager(store)
	fetcher := profile.NewFetcher(25 * time.Second)

	ipcAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(*ipcPort))
	ln, err := net.Listen("tcp", ipcAddr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen on %s failed: %v\n", ipcAddr, err)
		os.Exit(1)
	}

	ipcToken := config.GenerateRandomHex(24)
	agentToken := "ega_" + config.GenerateRandomHex(24)

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopSignals()

	shutdownTriggered := make(chan struct{})
	srv := api.NewHTTPServer(ipcAddr, api.Dependencies{
		Store:      store,
		Core:       coreMgr,
		Sysproxy:   sysProxyMgr,
		Fetcher:    fetcher,
		Mode:       *mode,
		Privileged: privileged,
		IPCToken:   ipcToken,
		AgentToken: agentToken,
		IPCPort:    *ipcPort,
		OnShutdown: func() {
			select {
			case <-shutdownTriggered:
			default:
				close(shutdownTriggered)
			}
		},
	})

	if initSt := store.GetState(); initSt.Settings.ProxyEnabled || initSt.Settings.Tailscale.Enabled {
		if err := coreMgr.Start(ctx); err != nil {
			coreMgr.AppendLog("daemon", "warning", fmt.Sprintf("initial core start failed: %v", err))
		} else {
			st := store.GetState()
			if st.Settings.ProxyEnabled && st.Settings.SystemProxy {
				var spErr error
				if !privileged && st.Settings.Tailscale.Enabled {
					_, spErr = sysProxyMgr.EnableWithBypass(ctx, st.Settings.MixedPort, sysproxy.BypassDomainsForTailscaleUserMode())
				} else {
					_, spErr = sysProxyMgr.Enable(ctx, st.Settings.MixedPort)
				}
				if spErr != nil {
					coreMgr.AppendLog("daemon", "warning", fmt.Sprintf("apply initial system proxy failed: %v", spErr))
				}
			}
		}
	} else {
		coreMgr.AppendLog("daemon", "info", "standby: neither network proxy nor Tailscale enabled")
	}

	rtInfo := config.RuntimeInfo{
		PID:        os.Getpid(),
		IPCAddr:    ipcAddr,
		IPCToken:   ipcToken,
		AgentToken: agentToken,
		Mode:       *mode,
		Privileged: privileged,
		StartedAt:  time.Now().UTC(),
	}
	if err := store.WriteRuntime(rtInfo); err != nil {
		fmt.Fprintf(os.Stderr, "write runtime.json failed: %v\n", err)
		os.Exit(1)
	}

	serveErrCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErrCh <- err
		}
		close(serveErrCh)
	}()

	select {
	case <-ctx.Done():
	case <-shutdownTriggered:
	case serveErr := <-serveErrCh:
		if serveErr != nil {
			fmt.Fprintf(os.Stderr, "http server error: %v\n", serveErr)
		}
	}

	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_ = srv.Shutdown(cleanupCtx)
	if len(sysProxyMgr.ActiveServices()) > 0 {
		_ = sysProxyMgr.Disable(cleanupCtx)
	}
	_ = coreMgr.Stop(cleanupCtx)
	coreMgr.Close()
	store.RemoveRuntime()
}

func defaultUserDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "/tmp/egresscope-data"
	}
	return filepath.Join(home, "Library", "Application Support", "Egresscope")
}

func resolveCoreDir(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	exeDir := filepath.Dir(exe)
	candidates := []string{
		filepath.Join(exeDir, "..", "Resources", "core"),
		filepath.Join(exeDir, "core"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(filepath.Join(c, "geoip.metadb")); err == nil {
			abs, _ := filepath.Abs(c)
			return abs
		}
		if _, err := os.Stat(filepath.Join(c, "mihomo")); err == nil {
			abs, _ := filepath.Abs(c)
			return abs
		}
	}
	return ""
}

func handoffPreviousDaemon(dataDir string) {
	rt, err := config.ReadRuntime(dataDir)
	if err != nil || rt.PID <= 0 || rt.PID == os.Getpid() {
		return
	}
	// If another daemon is listening on IPCToken, ask it to gracefully tear down first.
	if rt.IPCAddr != "" && rt.IPCToken != "" {
		client := &http.Client{
			Timeout: 2 * time.Second,
			Transport: &http.Transport{
				Proxy: nil,
			},
		}
		req, err := http.NewRequest(http.MethodPost, "http://"+rt.IPCAddr+"/api/v1/daemon/shutdown", nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+rt.IPCToken)
			resp, rerr := client.Do(req)
			if rerr == nil {
				_ = resp.Body.Close()
			}
		}
	}

	// Wait up to 4s for the previous PID to exit; send SIGTERM if still alive.
	proc, err := os.FindProcess(rt.PID)
	if err != nil {
		return
	}
	_ = proc.Signal(syscall.SIGTERM)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if err := proc.Signal(syscall.Signal(0)); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func isExistingDaemonHealthy(dataDir string) bool {
	rt, err := config.ReadRuntime(dataDir)
	if err != nil || rt.IPCAddr == "" || rt.PID <= 0 || rt.PID == os.Getpid() {
		return false
	}
	client := &http.Client{
		Timeout: 800 * time.Millisecond,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
	resp, err := client.Get("http://" + rt.IPCAddr + "/health")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
