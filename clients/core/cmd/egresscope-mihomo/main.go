package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"

	"github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
)

type sidecarState struct {
	mu           sync.RWMutex
	secret       string
	smartGroups  int
	engine       *mihomoengine.Engine
	smartEngine  *smart.Engine
	defaultPath  string
	reloadConfig func(raw []byte, path string) (string, int, error)
}

func (s *sidecarState) getSecret() string {
	s.mu.RLock()
	sec := s.secret
	s.mu.RUnlock()
	return sec
}

func (s *sidecarState) setMeta(secret string, smartGroups int) {
	s.mu.Lock()
	s.secret = strings.TrimSpace(secret)
	s.smartGroups = smartGroups
	s.mu.Unlock()
}

func (s *sidecarState) getSmartGroups() int {
	s.mu.RLock()
	n := s.smartGroups
	s.mu.RUnlock()
	return n
}

func (s *sidecarState) authorize(r *http.Request) bool {
	secret := s.getSecret()
	if secret == "" {
		return true
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return false
	}
	token := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
	return subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
}

func newSidecarHandler(state *sidecarState) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		version := "v1.19.34"
		if state.engine != nil {
			version = state.engine.Version()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"version":     version,
			"smartGroups": state.getSmartGroups(),
		})
	})

	withAuth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !state.authorize(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
				return
			}
			next(w, r)
		}
	}

	mux.HandleFunc("/smart", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		if state.engine != nil {
			state.engine.SyncSmartHealth()
		}
		snap := state.smartEngine.Snapshot()
		writeJSON(w, http.StatusOK, snap)
	}))

	mux.HandleFunc("/smart/reset", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		var req struct {
			Group string `json:"group"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req)
		}
		if err := state.smartEngine.Reset(req.Group); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if state.engine != nil {
			state.engine.SyncSmartHealth()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"snapshot": state.smartEngine.Snapshot(),
		})
	}))

	mux.HandleFunc("/smart/telemetry", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
		if format == "jsonl" || format == "ndjson" {
			data := state.smartEngine.ExportTelemetryJSONL()
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="egresscope-smart-telemetry.jsonl"`)
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"records": state.smartEngine.ExportTelemetry(),
		})
	}))

	mux.HandleFunc("/reload", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		var req struct {
			Payload string `json:"payload"`
			Path    string `json:"path"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json body"})
			return
		}

		var raw []byte
		cfgPath := strings.TrimSpace(req.Path)
		if req.Payload != "" {
			raw = []byte(req.Payload)
		} else {
			if cfgPath == "" {
				cfgPath = state.defaultPath
			}
			var err error
			raw, err = os.ReadFile(cfgPath)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("read config: %v", err)})
				return
			}
		}

		reloadFn := state.reloadConfig
		if reloadFn == nil {
			reloadFn = state.engine.ReloadBytes
		}
		secret, wrapped, err := reloadFn(raw, cfgPath)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		state.setMeta(secret, wrapped)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"smartGroups": wrapped,
		})
	}))

	mux.HandleFunc("/trace", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		var req mihomoengine.TraceRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json body"})
			return
		}
		if state.engine == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "engine not ready"})
			return
		}
		res, err := state.engine.TraceRoute(r.Context(), req, "", nil)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))

	return mux
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	var (
		homeDir     string
		cfgPath     string
		showVersion bool
		testConfig  bool
		smartListen string
		smartState  string
	)
	flag.StringVar(&homeDir, "d", "/etc/mihomo", "mihomo home directory")
	flag.StringVar(&cfgPath, "f", "", "mihomo config file path")
	flag.BoolVar(&showVersion, "v", false, "print version and exit")
	flag.BoolVar(&testConfig, "t", false, "test configuration and exit")
	flag.StringVar(&smartListen, "smart-listen", envOr("EGRESSCOPE_SMART_LISTEN", "127.0.0.1:9091"), "smart sidecar HTTP listen address (empty disables)")
	flag.StringVar(&smartState, "smart-state", envOr("EGRESSCOPE_SMART_STATE", ""), "path to persisted smart_state.json")
	flag.Parse()

	if showVersion {
		ver := strings.TrimSpace(constant.Version)
		if ver == "" || ver == "unknown version" {
			ver = "v1.19.34"
		}
		fmt.Printf("Egresscope Mihomo (mihomo %s + Smart Routing Engine)\n", ver)
		return
	}

	if homeDir == "" {
		homeDir = "/etc/mihomo"
	}
	if cfgPath == "" {
		cfgPath = filepath.Join(homeDir, "config.yaml")
	}
	if smartState == "" {
		smartState = filepath.Join(homeDir, "smart_state.json")
	}

	if testConfig {
		constant.SetHomeDir(homeDir)
		constant.SetConfig(cfgPath)
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "config read failed: %v\n", err)
			os.Exit(1)
		}
		if _, err := executor.ParseWithBytes(raw); err != nil {
			fmt.Fprintf(os.Stderr, "configuration test failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("configuration file %s test is successful\n", cfgPath)
		return
	}

	smartEng := smart.NewEngine(smart.EngineOptions{StatePath: smartState})
	eng := mihomoengine.New(mihomoengine.Options{
		AndroidMode: false,
		SmartEngine: smartEng,
		AppendLog: func(source, level, msg string) {
			log.Printf("[%s] [%s] %s", source, level, msg)
		},
	})

	secret, wrapped, err := eng.StartWithInfo(homeDir, cfgPath, homeDir)
	if err != nil {
		log.Fatalf("egresscope-mihomo startup failed: %v", err)
	}
	log.Printf("egresscope-mihomo started (version=%s, config=%s, smartGroups=%d, smartState=%s)", eng.Version(), cfgPath, wrapped, smartState)

	state := &sidecarState{
		secret:      secret,
		smartGroups: wrapped,
		engine:      eng,
		smartEngine: smartEng,
		defaultPath: cfgPath,
	}

	var srv *http.Server
	if strings.TrimSpace(smartListen) != "" {
		srv = &http.Server{
			Addr:              smartListen,
			Handler:           newSidecarHandler(state),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			log.Printf("smart sidecar listening on http://%s", smartListen)
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("smart sidecar error: %v", err)
			}
		}()
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	for sig := range sigCh {
		if sig == syscall.SIGHUP {
			raw, rerr := os.ReadFile(cfgPath)
			if rerr != nil {
				log.Printf("SIGHUP reload read failed: %v", rerr)
				continue
			}
			newSecret, newWrapped, rerr := eng.ReloadBytes(raw, cfgPath)
			if rerr != nil {
				log.Printf("SIGHUP reload failed: %v", rerr)
				continue
			}
			state.setMeta(newSecret, newWrapped)
			log.Printf("SIGHUP reload succeeded (smartGroups=%d)", newWrapped)
			continue
		}
		log.Printf("received signal %s, shutting down...", sig)
		break
	}

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	_ = smartEng.Close()
	_ = eng.Stop()
}
