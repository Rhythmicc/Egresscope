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
	"strings"
	"syscall"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/gatewaypanel"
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
