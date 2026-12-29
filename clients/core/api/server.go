package api

import (
	"net"
	"net/http"
	"strings"
	"time"
)

// loopbackGuardMiddleware blocks cross-origin browser requests and DNS-rebinding Host headers
// against the local loopback IPC server.
func loopbackGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("Origin")) != "" {
			writeError(w, http.StatusForbidden, "forbidden_origin", "cross-origin browser requests are not allowed")
			return
		}
		if host := strings.TrimSpace(r.Host); host != "" {
			hostname := host
			if h, _, err := net.SplitHostPort(host); err == nil {
				hostname = h
			}
			hostname = strings.ToLower(strings.Trim(hostname, "[]"))
			if hostname != "127.0.0.1" && hostname != "localhost" && hostname != "::1" {
				writeError(w, http.StatusForbidden, "forbidden_host", "invalid loopback Host header")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// NewRouter constructs the HTTP handler tree for egresscoped.
func NewRouter(deps Dependencies) http.Handler {
	h := &handler{deps: deps}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", h.handleHealth)

	authed := http.NewServeMux()
	authed.HandleFunc("GET /api/v1/status", h.handleStatus)
	authed.HandleFunc("POST /api/v1/core/start", h.handleCoreStart)
	authed.HandleFunc("POST /api/v1/core/stop", h.handleCoreStop)
	authed.HandleFunc("POST /api/v1/core/restart", h.handleCoreRestart)
	authed.HandleFunc("POST /api/v1/daemon/shutdown", h.handleDaemonShutdown)

	authed.HandleFunc("GET /api/v1/profiles", h.handleListProfiles)
	authed.HandleFunc("POST /api/v1/profiles", h.handleAddProfile)
	authed.HandleFunc("PUT /api/v1/profiles/active", h.handleSetActiveProfiles)
	authed.HandleFunc("PUT /api/v1/profiles/{id}", h.handleEditProfile)
	authed.HandleFunc("POST /api/v1/profiles/{id}/update", h.handleUpdateProfile)
	authed.HandleFunc("POST /api/v1/profiles/{id}/activate", h.handleActivateProfile)
	authed.HandleFunc("POST /api/v1/profiles/{id}/toggle", h.handleToggleProfile)
	authed.HandleFunc("DELETE /api/v1/profiles/{id}", h.handleDeleteProfile)

	authed.HandleFunc("GET /api/v1/settings", h.handleGetSettings)
	authed.HandleFunc("PUT /api/v1/settings", h.handlePutSettings)

	authed.HandleFunc("GET /api/v1/geoip", h.handleGetGeoIP)
	authed.HandleFunc("POST /api/v1/geoip/update", h.handleUpdateGeoIP)
	authed.HandleFunc("POST /api/v1/geoip/import", h.handleImportGeoIP)

	authed.HandleFunc("GET /api/v1/tailscale", h.handleGetTailscale)
	authed.HandleFunc("PUT /api/v1/tailscale", h.handlePutTailscale)
	authed.HandleFunc("POST /api/v1/tailscale/connect", h.handleConnectTailscale)
	authed.HandleFunc("POST /api/v1/tailscale/login", h.handleLoginTailscale)
	authed.HandleFunc("POST /api/v1/tailscale/exit-node", h.handleSetTailscaleExitNode)
	authed.HandleFunc("POST /api/v1/tailscale/ping", h.handlePingTailscale)
	authed.HandleFunc("POST /api/v1/tailscale/logout", h.handleLogoutTailscale)

	authed.HandleFunc("GET /api/v1/rules", h.handleGetRules)
	authed.HandleFunc("POST /api/v1/rules/custom", h.handleAddCustomRule)
	authed.HandleFunc("PUT /api/v1/rules/custom/{id}", h.handleUpdateCustomRule)
	authed.HandleFunc("DELETE /api/v1/rules/custom/{id}", h.handleDeleteCustomRule)
	authed.HandleFunc("POST /api/v1/rules/custom/{id}/move", h.handleMoveCustomRule)
	authed.HandleFunc("POST /api/v1/rules/sets", h.handleAddRuleSet)
	authed.HandleFunc("PUT /api/v1/rules/sets/{id}", h.handleUpdateRuleSet)
	authed.HandleFunc("DELETE /api/v1/rules/sets/{id}", h.handleDeleteRuleSet)
	authed.HandleFunc("POST /api/v1/rules/sets/{id}/move", h.handleMoveRuleSet)
	authed.HandleFunc("POST /api/v1/rules/sets/refresh", h.handleRefreshRuleSets)
	authed.HandleFunc("POST /api/v1/rules/sets/reset", h.handleResetRuleSets)

	authed.HandleFunc("GET /api/v1/diagnostics/egress", h.handleGetEgress)
	authed.HandleFunc("POST /api/v1/diagnostics/egress/refresh", h.handleRefreshEgress)
	authed.HandleFunc("GET /api/v1/diagnostics/services", h.handleGetServices)
	authed.HandleFunc("POST /api/v1/diagnostics/services/check", h.handleCheckServices)
	authed.HandleFunc("POST /api/v1/diagnostics/trace", h.handleTraceRoute)

	authed.HandleFunc("POST /api/v1/runtime/network-change", h.handleRuntimeNetworkChange)
	authed.HandleFunc("POST /api/v1/runtime/suspend", h.handleRuntimeSuspend)
	authed.HandleFunc("POST /api/v1/runtime/trim-memory", h.handleRuntimeTrimMemory)

	authed.HandleFunc("GET /api/v1/proxies", h.handleGetProxies)
	authed.HandleFunc("PUT /api/v1/proxies/{group}", h.handleSelectProxy)
	authed.HandleFunc("GET /api/v1/proxies/{name}/delay", h.handleProxyDelay)
	authed.HandleFunc("GET /api/v1/group/{name}/delay", h.handleGroupDelay)

	authed.HandleFunc("GET /api/v1/smart", h.handleGetSmart)
	authed.HandleFunc("POST /api/v1/smart/reset", h.handleResetSmart)
	authed.HandleFunc("GET /api/v1/smart/telemetry", h.handleGetSmartTelemetry)

	authed.HandleFunc("GET /api/v1/connections", h.handleConnections)
	authed.HandleFunc("DELETE /api/v1/connections", h.handleCloseAllConnections)
	authed.HandleFunc("DELETE /api/v1/connections/{id}", h.handleCloseConnection)

	authed.HandleFunc("GET /api/v1/gateway/devices", h.handleListGatewayDevices)
	authed.HandleFunc("POST /api/v1/gateway/devices", h.handleUpsertGatewayDevice)
	authed.HandleFunc("PUT /api/v1/gateway/devices/{id}", h.handleUpdateGatewayDevice)
	authed.HandleFunc("DELETE /api/v1/gateway/devices/{id}", h.handleDeleteGatewayDevice)
	authed.HandleFunc("POST /api/v1/gateway/devices/{id}/disconnect", h.handleDisconnectGatewayDevice)

	authed.HandleFunc("GET /api/v1/logs", h.handleLogs)
	authed.HandleFunc("GET /api/v1/service/status", h.handleServiceStatus)
	authed.HandleFunc("POST /api/v1/service/scripts", h.handleServiceScripts)
	authed.HandleFunc("POST /api/v1/service/self-upgrade", h.handleServiceSelfUpgrade)

	authed.HandleFunc("GET /api/v1/agent/policy", h.handleGetAgentPolicy)
	authed.HandleFunc("POST /api/v1/agent/lease", h.handleCreateAgentLease)
	authed.HandleFunc("POST /api/v1/agent/lease/confirm", h.handleConfirmAgentLease)
	authed.HandleFunc("POST /api/v1/agent/lease/rollback", h.handleRollbackAgentLease)

	mux.Handle("/api/v1/", h.authMiddleware(h.agentGuardMiddleware(authed)))
	return mux
}

// NewHTTPServer creates a configured http.Server bound to addr with loopback Host/Origin protection.
func NewHTTPServer(addr string, deps Dependencies) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           loopbackGuardMiddleware(NewRouter(deps)),
		ReadHeaderTimeout: 10 * time.Second,
	}
}
