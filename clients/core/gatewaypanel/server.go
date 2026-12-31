package gatewaypanel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"
)

type ctxKey string

const agentUserCtxKey ctxKey = "egresscope_agent_user"

// Server wires all pure-Go Egresscope gateway control-plane services, HTTP routes,
// AI Agent guardrails, background loops, and optional embedded Mihomo + Smart Engine.
type Server struct {
	Settings              Settings
	DB                    *DB
	Auth                  *AuthStore
	LoginLimiter          *LoginRateLimiter
	PasswordChangeLimiter *LoginRateLimiter
	AgentAccess           *AgentAccessStore
	Bridge                *CoreBridge
	EmbeddedEngine        *mihomoengine.Engine
	SmartEngine           *smart.Engine

	AIStore        *AISettingsStore
	Subscriptions  *SubscriptionStore
	Combos         *ComboStore
	SubHandlers    *SubscriptionHandlers
	GeoIP          *GeoIPResolver
	RuleWorkspace  *RuleWorkspace
	GitHubSync     *GitHubSyncStore
	Strategies     *StrategyService
	Collector      *TrafficCollector
	HealthMonitor  *HealthMonitor
	AnomalyService *TrafficAnomalyService

	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
	started  bool
	closed   bool
	mu       sync.Mutex
}

// NewServer opens the database, initializes auth & stores, and wires all cross-module interfaces.
func NewServer(settings Settings) (*Server, error) {
	if !settings.EmbedMihomo && settings.ControllerSecret == "" && !settings.AllowInsecureController {
		return nil, errors.New("MIHOMO_CONTROLLER_SECRET is required; set MIHOMO_ALLOW_INSECURE_CONTROLLER=true only for isolated development")
	}

	db, err := OpenDB(settings.DataDir, settings.DBPath())
	if err != nil {
		return nil, err
	}

	authStore := NewAuthStore(settings, db)
	if err := authStore.Initialize(); err != nil {
		_ = db.Close()
		return nil, err
	}

	var bridge *CoreBridge
	var eng *mihomoengine.Engine
	var smartEng *smart.Engine
	if settings.EmbedMihomo {
		smartDir := filepath.Dir(settings.SmartStatePath)
		if smartDir != "" && smartDir != "." {
			_ = os.MkdirAll(smartDir, 0o755)
		}
		smartEng = smart.NewEngine(smart.EngineOptions{StatePath: settings.SmartStatePath})
		eng = mihomoengine.New(mihomoengine.Options{
			AndroidMode: false,
			SmartEngine: smartEng,
			AppendLog: func(source, level, msg string) {
				if level == "error" || level == "warning" {
					log.Printf("[%s] [%s] %s", source, level, msg)
				}
			},
		})
		bridge = NewEmbeddedCoreBridge(eng, smartEng)
	} else {
		bridge = NewExternalCoreBridge(settings.ControllerURL, settings.ControllerSecret, settings.SmartURL)
	}

	agentAccess := NewAgentAccessStore(db)
	aiStore := NewAISettingsStore(db)
	subs := NewSubscriptionStore(settings, db, aiStore)
	combos := NewComboStore(settings, db, subs)
	subHandlers := NewSubscriptionHandlers(settings, db, aiStore, subs, combos)
	geoIP := NewGeoIPResolver(settings, db)
	ruleWS := NewRuleWorkspace(settings, db, bridge, subs, nil)
	ghSync := NewGitHubSyncStore(db)
	stratSvc := NewStrategyService(settings, db, bridge, nil)
	collector := NewTrafficCollector(settings, db, bridge)
	healthMon := NewHealthMonitor(bridge, db, settings, subs, collector)
	anomalySvc := NewTrafficAnomalyService(settings, db, bridge, aiStore, ruleWS, collector)

	// Wire cyclic interface hooks cleanly.
	subHandlers.SetRules(ruleWS)
	subHandlers.SetHealth(healthMon)
	ruleWS.SetHealthProber(healthMon)
	stratSvc.SetHealthProber(healthMon)
	collector.SetHealth(healthMon)
	collector.SetRuleHooks(ruleWS)
	collector.SetNodeSource(subs)
	collector.SetGeoIP(geoIP)
	collector.SetAnomalyHandler(anomalySvc)

	if err := collector.Initialize(); err != nil {
		_ = geoIP.Close()
		_ = db.Close()
		return nil, fmt.Errorf("collector initialize: %w", err)
	}

	return &Server{
		Settings:              settings,
		DB:                    db,
		Auth:                  authStore,
		LoginLimiter:          NewLoginRateLimiter(8, 300),
		PasswordChangeLimiter: NewLoginRateLimiter(5, 300),
		AgentAccess:           agentAccess,
		Bridge:                bridge,
		EmbeddedEngine:        eng,
		SmartEngine:           smartEng,
		AIStore:               aiStore,
		Subscriptions:         subs,
		Combos:                combos,
		SubHandlers:           subHandlers,
		GeoIP:                 geoIP,
		RuleWorkspace:         ruleWS,
		GitHubSync:            ghSync,
		Strategies:            stratSvc,
		Collector:             collector,
		HealthMonitor:         healthMon,
		AnomalyService:        anomalySvc,
	}, nil
}

// Start boots embedded Mihomo (when enabled) and launches all background workers.
func (s *Server) Start(parentCtx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.bgCancel = cancel
	s.started = true
	s.mu.Unlock()

	if s.Settings.EmbedMihomo {
		// Prepare durable managed YAML before starting embedded Mihomo so the core boots
		// directly with active subscriptions and rules without requiring an extra reload.
		if err := s.RuleWorkspace.PrepareManagedConfig(ctx); err != nil {
			log.Printf("gatewaypanel: prepare managed config note: %v", err)
		}
		wrapped, err := s.Bridge.BootEmbedded(s.Settings)
		if err != nil {
			cancel()
			return fmt.Errorf("boot embedded mihomo: %w", err)
		}
		log.Printf(
			"egresscope-gateway embedded mihomo started (version=%s, home=%s, smartGroups=%d, smartState=%s)",
			s.EmbeddedEngine.Version(),
			s.Settings.MihomoHomeDir,
			wrapped,
			s.Settings.SmartStatePath,
		)
		// Perform an immediate initial sample so /health/ready reports online right away.
		_ = s.Collector.Sample(ctx)
	} else {
		s.launchBG(func() {
			_ = s.RuleWorkspace.PrepareManagedConfig(ctx)
		})
	}

	s.DB.RecordGatewayEvent(
		s.Settings.EventRetentionDays,
		"info",
		"system",
		"Egresscope 已启动",
		"运行统计与事件采集已开始。",
		map[string]any{"version": s.Settings.PanelVersion, "embedded": s.Settings.EmbedMihomo},
		nil,
	)

	s.launchBG(func() {
		if err := s.DB.BackfillDailyRollups(s.Settings.Location(), s.Settings.RetentionDays); err != nil {
			log.Printf("gatewaypanel: background daily rollup backfill error: %v", err)
		}
	})
	s.launchBG(func() { s.Collector.Run(ctx) })
	if s.Settings.EmbedMihomo {
		s.launchBG(func() { s.Collector.RunMihomoEventLoop(ctx) })
	}
	s.launchBG(func() { s.SubHandlers.RunBackgroundRefresh(ctx) })
	s.launchBG(func() { s.GeoIP.EnsureDefaultMMDB(ctx) })
	s.launchBG(func() { s.HealthMonitor.RunGatewayHealthLoop(ctx) })
	s.launchBG(func() { s.HealthMonitor.RunSubscriptionHealthLoop(ctx) })

	return nil
}

func (s *Server) launchBG(fn func()) {
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		fn()
	}()
}

// ReloadEmbeddedFromDisk reloads the embedded Mihomo config (e.g. on SIGHUP).
func (s *Server) ReloadEmbeddedFromDisk(ctx context.Context) error {
	if !s.Settings.EmbedMihomo || s.EmbeddedEngine == nil {
		return nil
	}
	cfgPath := s.Settings.ConfigPath
	if st, err := os.Stat(s.Settings.ManagedConfigPath); err == nil && st.Size() > 0 {
		cfgPath = s.Settings.ManagedConfigPath
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	return s.Bridge.ReloadConfig(ctx, string(raw), cfgPath)
}

// Close gracefully stops background loops, embedded Mihomo, GeoIP reader, and SQLite.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cancel := s.bgCancel
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		s.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
	}

	if s.DB != nil {
		s.DB.RecordGatewayEvent(
			s.Settings.EventRetentionDays,
			"info",
			"system",
			"Egresscope 已停止",
			"事件采集已安全结束。",
			nil,
			nil,
		)
	}
	if s.GeoIP != nil {
		_ = s.GeoIP.Close()
	}
	if s.SmartEngine != nil {
		_ = s.SmartEngine.Close()
	}
	if s.EmbeddedEngine != nil {
		_ = s.EmbeddedEngine.Stop()
	}
	if s.DB != nil {
		return s.DB.Close()
	}
	return nil
}

// Handler returns the complete HTTP handler with middleware, API routes, delivery routes, and SPA fallback.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// --- Public Health Endpoints ---
	mux.HandleFunc("GET /health/live", s.Collector.HandleHealthLive)
	mux.HandleFunc("GET /health", s.Collector.HandleHealthReady)
	mux.HandleFunc("GET /health/ready", s.Collector.HandleHealthReady)

	// --- Authentication & Users ---
	mux.HandleFunc("GET /api/auth/session", s.handleSession)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("POST /api/auth/change-password", s.withUser(s.handleChangePassword))
	mux.HandleFunc("GET /api/users", s.withAdmin(s.handleListUsers))
	mux.HandleFunc("POST /api/users", s.withAdmin(s.handleCreateUser))
	mux.HandleFunc("PATCH /api/users/{id}", s.withAdmin(s.handleUpdateUser))

	// --- AI Agent Access & Policy ---
	mux.HandleFunc("GET /api/agent/policy", s.withUser(s.handleAgentPolicy))
	mux.HandleFunc("GET /api/agent/access", s.withAdmin(s.handleGetAgentAccess))
	mux.HandleFunc("PUT /api/agent/access", s.withAdmin(s.handleUpdateAgentAccess))
	mux.HandleFunc("POST /api/agent/access/token", s.withAdmin(s.handleRotateAgentToken))
	mux.HandleFunc("DELETE /api/agent/access/token", s.withAdmin(s.handleRevokeAgentToken))

	// --- AI Settings ---
	mux.HandleFunc("GET /api/ai/settings", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.SubHandlers.HandleGetAISettings(w, r, admin)
	}))
	mux.HandleFunc("PUT /api/ai/settings", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.SubHandlers.HandleUpdateAISettings(w, r, admin)
	}))

	// --- Subscriptions & Hybrid Pool ---
	mux.HandleFunc("GET /api/subscriptions", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleListSubscriptions(w, r, user)
	}))
	mux.HandleFunc("POST /api/subscriptions", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleCreateSubscription(w, r, user)
	}))
	mux.HandleFunc("POST /api/subscriptions/gateway-pool/rotate-token", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.SubHandlers.HandleRotateGatewayPoolToken(w, r, admin)
	}))
	mux.HandleFunc("POST /api/subscriptions/gateway-pool/health-check", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.SubHandlers.HandleCheckGatewayPoolHealth(w, r, admin)
	}))
	mux.HandleFunc("PATCH /api/subscriptions/{id}", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleUpdateSubscription(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("DELETE /api/subscriptions/{id}", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleDeleteSubscription(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/subscriptions/{id}/refresh", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleRefreshSubscription(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/subscriptions/{id}/health-check", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleCheckSubscriptionHealth(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/subscriptions/{id}/activate", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.SubHandlers.HandleActivateSubscription(w, r, admin, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/subscriptions/{id}/deactivate", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.SubHandlers.HandleDeactivateSubscription(w, r, admin, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/subscriptions/{id}/rotate-token", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleRotateSubscriptionToken(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("GET /api/subscriptions/{id}/filter", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleGetSubscriptionFilter(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/subscriptions/{id}/filter/preview", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandlePreviewSubscriptionFilter(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("PUT /api/subscriptions/{id}/filter", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleUpdateSubscriptionFilter(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/subscriptions/{id}/analyze-filter", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleAnalyzeSubscriptionFilter(w, r, user, r.PathValue("id"))
	}))

	// --- Combos ---
	mux.HandleFunc("GET /api/combos", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleListCombos(w, r, user)
	}))
	mux.HandleFunc("POST /api/combos", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleCreateCombo(w, r, user)
	}))
	mux.HandleFunc("PATCH /api/combos/{id}", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleUpdateCombo(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("DELETE /api/combos/{id}", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleDeleteCombo(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/combos/{id}/activate", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.SubHandlers.HandleActivateCombo(w, r, admin, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/combos/{id}/deactivate", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.SubHandlers.HandleDeactivateCombo(w, r, admin, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/combos/{id}/refresh", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleRefreshCombo(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/combos/{id}/health-check", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleCheckComboHealth(w, r, user, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/combos/{id}/rotate-token", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.SubHandlers.HandleRotateComboToken(w, r, user, r.PathValue("id"))
	}))

	// --- Public Tokenized Delivery Endpoints ---
	mux.HandleFunc("GET /sub/gateway/{token}/clash.yaml", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleGatewayPoolClashDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/gateway/{token}/mihomo.yaml", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleGatewayPoolClashDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/gateway/{token}/surge.conf", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleGatewayPoolSurgeDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/pool/{token}/clash.yaml", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleGatewayPoolClashDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/pool/{token}/mihomo.yaml", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleGatewayPoolClashDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/pool/{token}/surge.conf", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleGatewayPoolSurgeDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/combo/{token}/clash.yaml", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleComboClashDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/combo/{token}/mihomo.yaml", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleComboClashDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/combo/{token}/surge.conf", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleComboSurgeDelivery(w, r, r.PathValue("token"))
	})
	mux.HandleFunc("GET /sub/ruleset/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.SubHandlers.HandleSurgeRuleSetDelivery(w, r, r.PathValue("id"))
	})
	mux.HandleFunc("GET /sub/{token}/{file}", func(w http.ResponseWriter, r *http.Request) {
		token := r.PathValue("token")
		switch r.PathValue("file") {
		case "clash.yaml", "mihomo.yaml":
			s.SubHandlers.HandleSubscriptionClashDelivery(w, r, token)
		case "surge.conf":
			s.SubHandlers.HandleSubscriptionSurgeDelivery(w, r, token)
		default:
			writeError(w, http.StatusNotFound, "订阅不存在、尚未刷新或已停用")
		}
	})

	// --- Dashboard, Connections, Traffic Ledger, Analytics, Devices, Gateway & Audit ---
	mux.HandleFunc("GET /api/dashboard", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleDashboard(w, r, *user)
	}))
	mux.HandleFunc("GET /api/connections", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleConnections(w, r, *user)
	}))
	mux.HandleFunc("DELETE /api/connections", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Collector.HandleCloseAllConnections(w, r, *admin)
	}))
	mux.HandleFunc("DELETE /api/connections/{id}", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Collector.HandleCloseConnection(w, r, *admin, r.PathValue("id"))
	}))
	mux.HandleFunc("GET /api/connection-statistics", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleConnectionStatistics(w, r, *user)
	}))
	mux.HandleFunc("GET /api/traffic-ledger", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleTrafficLedger(w, r, *user)
	}))
	mux.HandleFunc("GET /api/traffic-analysis", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleTrafficAnalysis(w, r, *user)
	}))
	mux.HandleFunc("GET /api/traffic-history", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleTrafficHistory(w, r, *user)
	}))
	mux.HandleFunc("GET /api/traffic-anomalies", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.AnomalyService.HandleGetTrafficAnomalies(w, r, *user)
	}))
	mux.HandleFunc("PUT /api/traffic-anomalies/settings", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.AnomalyService.HandleUpdateTrafficAnomalySettings(w, r, *admin)
	}))
	mux.HandleFunc("POST /api/traffic-anomalies/{id}/resolve", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.AnomalyService.HandleResolveTrafficAnomaly(w, r, *admin, r.PathValue("id"))
	}))
	mux.HandleFunc("GET /api/devices/{ip}", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleDeviceDetail(w, r, *user, r.PathValue("ip"))
	}))
	mux.HandleFunc("GET /api/devices/{ip}/sessions", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleDeviceSessions(w, r, *user, r.PathValue("ip"))
	}))
	mux.HandleFunc("GET /api/device-aliases", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Collector.HandleGetDeviceAliases(w, r, *admin)
	}))
	mux.HandleFunc("PUT /api/device-aliases", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Collector.HandleUpdateDeviceAliases(w, r, *admin)
	}))
	mux.HandleFunc("GET /api/audit", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleAudit(w, r, *user)
	}))
	mux.HandleFunc("GET /api/gateway/health", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleGatewayHealth(w, r, *user)
	}))
	mux.HandleFunc("POST /api/gateway/health/check", s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		s.Collector.HandleGatewayHealthCheck(w, r, *user)
	}))
	mux.HandleFunc("GET /api/gateway/runtime", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Collector.HandleGatewayRuntime(w, r, *admin)
	}))
	mux.HandleFunc("GET /api/gateway/proxy", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Collector.HandleGatewayProxy(w, r, *admin)
	}))
	mux.HandleFunc("GET /api/gateway/proxy/credentials", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Collector.HandleGatewayProxyCredentials(w, r, *admin)
	}))
	mux.HandleFunc("GET /api/gateway/events", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Collector.HandleGatewayEvents(w, r, *admin)
	}))

	// --- Strategies, Smart Routing & Route Trace ---
	mux.HandleFunc("GET /api/strategies", s.withUser(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.Strategies.HandleGetStrategies(w, r)
	}))
	mux.HandleFunc("POST /api/strategies/test-delay", s.withUser(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.Strategies.HandleTestStrategyDelays(w, r)
	}))
	mux.HandleFunc("PUT /api/strategies/{group}", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.Strategies.HandleSelectStrategy(w, r, r.PathValue("group"), admin)
	}))
	mux.HandleFunc("GET /api/smart", s.withUser(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.Strategies.HandleGetSmart(w, r)
	}))
	mux.HandleFunc("POST /api/smart/reset", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.Strategies.HandleResetSmart(w, r)
	}))
	mux.HandleFunc("GET /api/smart/telemetry", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.Strategies.HandleSmartTelemetry(w, r)
	}))
	mux.HandleFunc("POST /api/rules/trace", s.withUser(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.Strategies.HandleTraceRoute(w, r)
	}))
	mux.HandleFunc("POST /api/v1/diagnostics/trace", s.withUser(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.Strategies.HandleTraceRoute(w, r)
	}))

	// --- GitHub Sync ---
	mux.HandleFunc("GET /api/github-sync", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.GitHubSync.HandleGet(w, r)
	}))
	mux.HandleFunc("PUT /api/github-sync", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.GitHubSync.HandleUpdate(w, r)
	}))
	mux.HandleFunc("POST /api/github-sync/push", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.GitHubSync.HandlePush(w, r, s.RuleWorkspace)
	}))
	mux.HandleFunc("POST /api/github-sync/pull", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.GitHubSync.HandlePull(w, r, s.RuleWorkspace)
	}))

	// --- GeoIP MMDB ---
	mux.HandleFunc("GET /api/geoip/mmdb", s.withUser(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.GeoIP.HandleGetStatus(w, r)
	}))
	mux.HandleFunc("POST /api/geoip/mmdb/download", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.GeoIP.HandleDownload(w, r)
	}))
	mux.HandleFunc("POST /api/geoip/mmdb", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.GeoIP.HandleUpload(w, r)
	}))
	mux.HandleFunc("DELETE /api/geoip/mmdb", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.GeoIP.HandleDelete(w, r)
	}))

	// --- Rule Workspace ---
	mux.HandleFunc("GET /api/rules/workspace", s.withUser(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleGetWorkspace(w, r)
	}))
	mux.HandleFunc("POST /api/rules/reset", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleResetWorkspace(w, r)
	}))
	mux.HandleFunc("POST /api/rules/apply", s.withAdmin(func(w http.ResponseWriter, r *http.Request, admin *User) {
		s.RuleWorkspace.HandleApplyRules(w, r, admin)
	}))
	mux.HandleFunc("POST /api/rules/rule-sets", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleCreateRuleSet(w, r)
	}))
	mux.HandleFunc("POST /api/rules/rule-sets/reorder", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleReorderRuleSets(w, r)
	}))
	mux.HandleFunc("PATCH /api/rules/rule-sets/{id}", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleUpdateRuleSet(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("DELETE /api/rules/rule-sets/{id}", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleDeleteRuleSet(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/rules/rule-sets/{id}/move", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleMoveRuleSet(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/rules/rule-sets/{id}/refresh", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleRefreshRuleSet(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/rules/custom", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleCreateCustomRule(w, r)
	}))
	mux.HandleFunc("PATCH /api/rules/custom/{id}", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleUpdateCustomRule(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("DELETE /api/rules/custom/{id}", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleDeleteCustomRule(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/rules/custom/{id}/move", s.withAdmin(func(w http.ResponseWriter, r *http.Request, _ *User) {
		s.RuleWorkspace.HandleMoveCustomRule(w, r, r.PathValue("id"))
	}))

	// --- Catch-all API 404 & SPA Static Fallback ---
	mux.HandleFunc("/", s.handleSPAFallback)

	// Middleware chain (outermost first): Server-Timing + slow log -> AI Agent guardrails -> mux.
	var handler http.Handler = mux
	handler = s.agentGuardrailMiddleware(handler)
	handler = s.observeSlowRequestsMiddleware(handler)
	return handler
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *Server) observeSlowRequestsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		elapsedMs := float64(time.Since(started).Microseconds()) / 1000.0
		// Note: headers are already sent on WriteHeader; set Server-Timing only when useful in logs.
		if elapsedMs >= 1000.0 {
			safePath := r.URL.Path
			if strings.HasPrefix(safePath, "/sub/") {
				safePath = "/sub/<redacted>"
			}
			log.Printf("slow request method=%s path=%s status=%d duration_ms=%.1f", r.Method, safePath, rec.status, elapsedMs)
		}
	})
}

func (s *Server) agentGuardrailMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(authHeader, "Bearer ") {
			rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
			agentUser, authErr := s.AgentAccess.VerifyBearer(rawToken)
			if authErr != nil {
				writeAgentError(w, authErr)
				return
			}
			var bodyBytes []byte
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && r.Body != nil {
				var err error
				bodyBytes, err = io.ReadAll(io.LimitReader(r.Body, 16<<20))
				if err != nil {
					writeError(w, http.StatusBadRequest, "读取请求体失败")
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			}
			if guardErr := AuthorizeDockerAgentRequest(r.Method, r.URL.Path, bodyBytes, agentUser.AllowHighRisk); guardErr != nil {
				writeAgentError(w, guardErr)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/rules/") &&
				r.URL.Path != "/api/rules/apply" &&
				(r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodPut || r.Method == http.MethodDelete) {
				s.RuleWorkspace.EnsureAppliedSnapshot()
			}
			r = r.WithContext(context.WithValue(r.Context(), agentUserCtxKey, agentUser))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) resolveCurrentUser(r *http.Request) (*User, *AgentAuthError) {
	if cached, ok := r.Context().Value(agentUserCtxKey).(*User); ok && cached != nil {
		return cached, nil
	}
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(authHeader, "Bearer ") {
		rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		return s.AgentAccess.VerifyBearer(rawToken)
	}
	user := s.Auth.Verify(readSessionCookie(r))
	if user == nil {
		return nil, nil
	}
	return user, nil
}

func (s *Server) withUser(fn func(w http.ResponseWriter, r *http.Request, user *User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, agentErr := s.resolveCurrentUser(r)
		if agentErr != nil {
			writeAgentError(w, agentErr)
			return
		}
		if user == nil {
			writeError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		fn(w, r, user)
	}
}

func (s *Server) withAdmin(fn func(w http.ResponseWriter, r *http.Request, admin *User)) http.HandlerFunc {
	return s.withUser(func(w http.ResponseWriter, r *http.Request, user *User) {
		if user.Role != "admin" {
			writeError(w, http.StatusForbidden, "只有管理员可以执行此操作")
			return
		}
		fn(w, r, user)
	})
}

// --- Auth, Users & AI Agent Handlers ---

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	user := s.Auth.Verify(readSessionCookie(r))
	var out any
	if user != nil {
		out = user
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"required": true,
		"user":     out,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, 64*1024, &body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if len(body.Username) < 1 || len(body.Username) > 80 || len(body.Password) < 1 || len(body.Password) > 512 {
		writeError(w, http.StatusUnprocessableEntity, "用户名或密码格式无效")
		return
	}
	rateKey := clientIP(r) + ":" + strings.ToLower(strings.TrimSpace(body.Username))
	if retryAfter := s.LoginLimiter.Check(rateKey); retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeError(w, http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		return
	}
	user := s.Auth.Authenticate(body.Username, body.Password)
	if user == nil {
		s.LoginLimiter.Failure(rateKey)
		time.Sleep(250 * time.Millisecond)
		writeError(w, http.StatusUnauthorized, "用户名或密码不正确")
		return
	}
	s.LoginLimiter.Success(rateKey)
	tok, err := s.Auth.Token(*user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "会话签发失败")
		return
	}
	setSessionCookie(w, tok, s.Settings.SecureCookie)
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) handleLogout(w http.ResponseWriter, _ *http.Request) {
	clearSessionCookies(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, user *User) {
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := decodeJSON(r, 64*1024, &body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if len(body.CurrentPassword) < 1 || len(body.CurrentPassword) > 512 {
		writeError(w, http.StatusUnprocessableEntity, "当前密码不能为空")
		return
	}
	if len(body.NewPassword) < 12 || len(body.NewPassword) > 512 {
		writeError(w, http.StatusUnprocessableEntity, "新密码至少需要 12 个字符")
		return
	}
	rateKey := fmt.Sprintf("password:%d", user.ID)
	if retryAfter := s.PasswordChangeLimiter.Check(rateKey); retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeError(w, http.StatusTooManyRequests, "密码验证失败次数过多，请稍后再试")
		return
	}
	updated, err := s.Auth.ChangePassword(user.ID, body.CurrentPassword, body.NewPassword)
	if err != nil {
		if err.Error() == "当前密码不正确" {
			s.PasswordChangeLimiter.Failure(rateKey)
			time.Sleep(250 * time.Millisecond)
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.PasswordChangeLimiter.Success(rateKey)
	tok, err := s.Auth.Token(updated)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "会话签发失败")
		return
	}
	clearSessionCookies(w)
	setSessionCookie(w, tok, s.Settings.SecureCookie)
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}

func (s *Server) handleListUsers(w http.ResponseWriter, _ *http.Request, _ *User) {
	users, err := s.Auth.ListUsers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取用户列表失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request, _ *User) {
	var body struct {
		Username       string   `json:"username"`
		Password       string   `json:"password"`
		Role           string   `json:"role"`
		AllowedDevices []string `json:"allowedDevices"`
	}
	if err := decodeJSON(r, 64*1024, &body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if body.Role == "" {
		body.Role = "viewer"
	}
	if len(body.AllowedDevices) > 256 {
		writeError(w, http.StatusUnprocessableEntity, "允许设备列表过长")
		return
	}
	created, err := s.Auth.CreateUser(body.Username, body.Password, body.Role, body.AllowedDevices)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": created})
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request, admin *User) {
	idStr := r.PathValue("id")
	userID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "无效的用户 ID")
		return
	}
	var body struct {
		Password       *string   `json:"password"`
		Role           *string   `json:"role"`
		AllowedDevices *[]string `json:"allowedDevices"`
	}
	if err := decodeJSON(r, 64*1024, &body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if userID == admin.ID && body.Role != nil && *body.Role == "viewer" {
		writeError(w, http.StatusConflict, "不能降低当前登录管理员自己的权限")
		return
	}
	if body.AllowedDevices != nil && len(*body.AllowedDevices) > 256 {
		writeError(w, http.StatusUnprocessableEntity, "允许设备列表过长")
		return
	}
	updated, err := s.Auth.UpdateUser(userID, body.Role, body.AllowedDevices, body.Password)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}

func (s *Server) handleAgentPolicy(w http.ResponseWriter, _ *http.Request, user *User) {
	writeJSON(w, http.StatusOK, map[string]any{
		"isAgent": user.IsAgent,
		"policy":  s.AgentAccess.GetPublic(),
	})
}

func (s *Server) handleGetAgentAccess(w http.ResponseWriter, _ *http.Request, admin *User) {
	if admin.IsAgent {
		writeError(w, http.StatusForbidden, "AI Agent 无权访问令牌管理")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"agent": s.AgentAccess.GetPublic()})
}

func (s *Server) handleUpdateAgentAccess(w http.ResponseWriter, r *http.Request, admin *User) {
	if admin.IsAgent {
		writeError(w, http.StatusForbidden, "AI Agent 无权修改自身安全策略")
		return
	}
	var body struct {
		Enabled       *bool `json:"enabled"`
		AllowHighRisk *bool `json:"allowHighRisk"`
		AutoRollback  *bool `json:"autoRollback"`
	}
	if err := decodeJSON(r, 16*1024, &body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	updated, err := s.AgentAccess.UpdatePolicy(body.Enabled, body.AllowHighRisk, body.AutoRollback)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "更新 AI Agent 安全策略失败")
		return
	}
	resID := "policy"
	s.DB.RecordAudit(&admin.ID, "update", "agent_access", &resID, "ok", map[string]any{
		"enabled":       updated["enabled"],
		"allowHighRisk": updated["allowHighRisk"],
		"autoRollback":  updated["autoRollback"],
	})
	writeJSON(w, http.StatusOK, map[string]any{"agent": updated})
}

func (s *Server) handleRotateAgentToken(w http.ResponseWriter, _ *http.Request, admin *User) {
	if admin.IsAgent {
		writeError(w, http.StatusForbidden, "AI Agent 无权签发或轮换令牌")
		return
	}
	rawToken, public, err := s.AgentAccess.RotateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "签发 AI Agent 令牌失败")
		return
	}
	resID := "token"
	s.DB.RecordAudit(&admin.ID, "rotate_token", "agent_access", &resID, "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"token": rawToken, "agent": public})
}

func (s *Server) handleRevokeAgentToken(w http.ResponseWriter, _ *http.Request, admin *User) {
	if admin.IsAgent {
		writeError(w, http.StatusForbidden, "AI Agent 无权吊销令牌")
		return
	}
	public, err := s.AgentAccess.RevokeToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "吊销 AI Agent 令牌失败")
		return
	}
	resID := "token"
	s.DB.RecordAudit(&admin.ID, "revoke_token", "agent_access", &resID, "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"agent": public})
}

// --- SPA Static Fallback & API 404 Guard ---

func (s *Server) handleSPAFallback(w http.ResponseWriter, r *http.Request) {
	cleanPath := strings.TrimPrefix(r.URL.Path, "/")
	if cleanPath == "api" || strings.HasPrefix(cleanPath, "api/") {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}
	if cleanPath == "sub" || strings.HasPrefix(cleanPath, "sub/") {
		writeError(w, http.StatusNotFound, "订阅链接不存在或已轮换")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		return
	}

	staticRoot, err := filepath.Abs(s.Settings.StaticDir)
	if err != nil {
		writeError(w, http.StatusNotFound, "前端静态资源未配置")
		return
	}
	if _, err := os.Stat(staticRoot); err != nil {
		writeError(w, http.StatusNotFound, "页面不存在")
		return
	}

	if cleanPath != "" {
		candidate := filepath.Clean(filepath.Join(staticRoot, filepath.FromSlash(cleanPath)))
		if rel, err := filepath.Rel(staticRoot, candidate); err == nil && !strings.HasPrefix(rel, "..") {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				if strings.HasPrefix(cleanPath, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				http.ServeFile(w, r, candidate)
				return
			}
		}
	}

	indexPath := filepath.Join(staticRoot, "index.html")
	if _, err := os.Stat(indexPath); err != nil {
		writeError(w, http.StatusNotFound, "前端入口文件不存在")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, indexPath)
}
