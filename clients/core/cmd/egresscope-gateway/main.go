package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/gatewaypanel"
	"github.com/Rhythmicc/Egresscope/clients/core/hwdisplay"
)

func runHealthcheck(listenAddr string) int {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil || port == "" {
		port = "2086"
	}
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			Proxy: nil, // Never route loopback healthcheck through host HTTP_PROXY.
		},
	}
	resp, err := client.Get("http://127.0.0.1:" + port + "/health/ready")
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "healthcheck returned HTTP %d\n", resp.StatusCode)
		return 1
	}
	return 0
}

func detectPrimaryLANIP() string {
	// Prefer a non-loopback IPv4 private LAN address (RFC1918) for the gateway IP display.
	ifaces, err := net.Interfaces()
	if err != nil {
		return "0.0.0.0"
	}
	var fallbackIP string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		if strings.HasPrefix(name, "mihomo") || strings.HasPrefix(name, "utun") || strings.HasPrefix(name, "tailscale") || strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "veth") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			if v4.IsPrivate() {
				return v4.String()
			}
			if fallbackIP == "" {
				fallbackIP = v4.String()
			}
		}
	}
	if fallbackIP != "" {
		return fallbackIP
	}
	return "0.0.0.0"
}

func main() {
	settings := gatewaypanel.LoadSettingsFromEnv()

	var (
		healthcheck bool
		showVersion bool
		listenAddr  string
		compatCmd   string
	)
	flag.BoolVar(&healthcheck, "healthcheck", false, "probe local /health/ready and exit 0 if ready")
	flag.BoolVar(&showVersion, "v", false, "print version and exit")
	flag.StringVar(&listenAddr, "listen", settings.ListenAddr, "HTTP listen address")
	// Compatibility flag so legacy `python -c "..."` Docker healthcheck shims pass cleanly.
	flag.StringVar(&compatCmd, "c", "", "compatibility healthcheck shim argument (ignored)")
	flag.Parse()

	if showVersion {
		fmt.Printf("egresscope-gateway %s (pure-Go unified control plane + embedded Mihomo)\n", settings.PanelVersion)
		return
	}
	if listenAddr != "" {
		settings.ListenAddr = listenAddr
	}
	if healthcheck || strings.TrimSpace(compatCmd) != "" {
		os.Exit(runHealthcheck(settings.ListenAddr))
	}

	panelServer, err := gatewaypanel.NewServer(settings)
	if err != nil {
		log.Fatalf("egresscope-gateway init failed: %v", err)
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	defer rootCancel()

	if err := panelServer.Start(rootCtx); err != nil {
		_ = panelServer.Close()
		log.Fatalf("egresscope-gateway start failed: %v", err)
	}

	if settings.LCDEnable {
		startTime := time.Now()
		w, h := hwdisplay.ParseSize(settings.LCDSize)
		var rxHist []uint64
		lcdRunner := hwdisplay.NewRunner(hwdisplay.Config{
			Enable:     true,
			DevicePath: settings.LCDDevice,
			Width:      w,
			Height:     h,
			PWMPath:    settings.LCDPWMPath,
			Brightness: settings.LCDBrightness,
			KeyEvent:   settings.LCDKeyEvent,
			Interval:   time.Second,
		}, func(page int) hwdisplay.Snapshot {
			gwIP := detectPrimaryLANIP()
			_, port, err := net.SplitHostPort(settings.ListenAddr)
			if err != nil || port == "" {
				port = "2086"
			}
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			var rxBps, txBps uint64
			var clients int
			if panelServer.Collector != nil {
				conns := panelServer.Collector.LatestConnections()
				seen := map[string]struct{}{}
				for _, c := range conns {
					if ip := strings.TrimSpace(c.Metadata.SourceIP); ip != "" {
						seen[ip] = struct{}{}
					}
				}
				clients = len(seen)
			}
			rxHist = append(rxHist, rxBps)
			if len(rxHist) > 48 {
				rxHist = rxHist[len(rxHist)-48:]
			}
			return hwdisplay.Snapshot{
				GatewayIP:     gwIP,
				DNSAddr:       gwIP,
				PanelURL:      fmt.Sprintf("http://%s:%s", gwIP, port),
				Mode:          "RULE",
				Healthy:       true,
				EgressLabel:   "SMART AUTO",
				RxBps:         rxBps,
				TxBps:         txBps,
				RxHistory:     rxHist,
				ActiveClients: clients,
				MemMiB:        float64(mem.Sys) / (1024 * 1024),
				Uptime:        time.Since(startTime),
				Version:       "v" + settings.PanelVersion,
				Page:          page,
			}
		})
		_ = lcdRunner.Start(rootCtx)
	}

	httpServer := &http.Server{
		Addr:              settings.ListenAddr,
		Handler:           panelServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("egresscope-gateway %s listening on http://%s (embedMihomo=%v)", settings.PanelVersion, settings.ListenAddr, settings.EmbedMihomo)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	for {
		select {
		case err := <-errCh:
			log.Printf("http server error: %v", err)
			rootCancel()
			_ = panelServer.Close()
			os.Exit(1)
		case sig := <-sigCh:
			if sig == syscall.SIGHUP {
				log.Printf("received SIGHUP, reloading embedded mihomo config...")
				if err := panelServer.ReloadEmbeddedFromDisk(rootCtx); err != nil {
					log.Printf("SIGHUP reload failed: %v", err)
				} else {
					log.Printf("SIGHUP reload succeeded")
				}
				continue
			}
			log.Printf("received signal %s, shutting down...", sig)
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = httpServer.Shutdown(shutdownCtx)
			shutdownCancel()
			rootCancel()
			_ = panelServer.Close()
			return
		}
	}
}
