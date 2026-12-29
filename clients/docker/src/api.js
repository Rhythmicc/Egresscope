const request = async (path, options = {}) => {
  const {
    timeoutMs = 12_000,
    timeoutMessage = "控制面响应超时",
    signal: externalSignal,
    ...fetchOptions
  } = options;
  const controller = new AbortController();
  let timedOut = false;
  const abortFromCaller = () => controller.abort(externalSignal?.reason);
  externalSignal?.addEventListener("abort", abortFromCaller, { once: true });
  const timeout = setTimeout(() => {
    timedOut = true;
    controller.abort();
  }, timeoutMs);
  try {
    const response = await fetch(path, {
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", ...(fetchOptions.headers || {}) },
      ...fetchOptions,
      signal: controller.signal,
    });
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      const error = new Error(body.detail || `请求失败（${response.status}）`);
      error.status = response.status;
      if (
        response.status === 401
        && !path.startsWith("/api/auth/login")
        && !path.startsWith("/api/auth/change-password")
      ) {
        window.dispatchEvent(new CustomEvent("egresscope:unauthorized"));
      }
      throw error;
    }
    return response.json();
  } catch (error) {
    if (error.name === "AbortError") {
      if (timedOut) throw new Error(timeoutMessage);
      throw new Error("请求已取消");
    }
    throw error;
  } finally {
    clearTimeout(timeout);
    externalSignal?.removeEventListener("abort", abortFromCaller);
  }
};

export const api = {
  session: () => request("/api/auth/session"),
  login: (username, password) => request("/api/auth/login", { method: "POST", body: JSON.stringify({ username, password }) }),
  logout: () => request("/api/auth/logout", { method: "POST" }),
  changePassword: (currentPassword, newPassword) => request("/api/auth/change-password", { method: "POST", body: JSON.stringify({ currentPassword, newPassword }) }),
  users: () => request("/api/users"),
  createUser: (payload) => request("/api/users", { method: "POST", body: JSON.stringify(payload) }),
  updateUser: (id, payload) => request(`/api/users/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(payload) }),
  subscriptions: () => request("/api/subscriptions"),
  g94Status: () => request("/api/g94"),
  updateG94: (payload) => request("/api/g94", { method: "PUT", body: JSON.stringify(payload) }),
  bootstrapG94: (payload) => request("/api/g94/bootstrap", {
    method: "POST",
    body: JSON.stringify(payload),
    timeoutMs: 90_000,
    timeoutMessage: "G94 客户端与节点同步超时，请稍后重试",
  }),
  syncG94: () => request("/api/g94/sync", {
    method: "POST",
    timeoutMs: 60_000,
    timeoutMessage: "G94 同步超时，请稍后重试",
  }),
  aiSettings: () => request("/api/ai/settings"),
  updateAISettings: (payload) => request("/api/ai/settings", { method: "PUT", body: JSON.stringify(payload) }),
  createSubscription: (payload) => request("/api/subscriptions", { method: "POST", body: JSON.stringify(payload) }),
  updateSubscription: (id, payload) => request(`/api/subscriptions/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(payload) }),
  deleteSubscription: (id) => request(`/api/subscriptions/${encodeURIComponent(id)}`, { method: "DELETE" }),
  refreshSubscription: (id) => request(`/api/subscriptions/${encodeURIComponent(id)}/refresh`, { method: "POST" }),
  checkSubscriptionHealth: (id) => request(`/api/subscriptions/${encodeURIComponent(id)}/health-check`, {
    method: "POST",
    timeoutMs: 45_000,
    timeoutMessage: "节点测活超时，请稍后重试",
  }),
  activateSubscription: (id) => request(`/api/subscriptions/${encodeURIComponent(id)}/activate`, { method: "POST" }),
  deactivateSubscription: (id) => request(`/api/subscriptions/${encodeURIComponent(id)}/deactivate`, { method: "POST" }),
  rotateGatewayPoolToken: () => request("/api/subscriptions/gateway-pool/rotate-token", { method: "POST" }),
  checkGatewayPoolHealth: () => request("/api/subscriptions/gateway-pool/health-check", {
    method: "POST",
    timeoutMs: 60_000,
    timeoutMessage: "混合节点池测活超时，请稍后重试",
  }),
  rotateSubscriptionToken: (id) => request(`/api/subscriptions/${encodeURIComponent(id)}/rotate-token`, { method: "POST" }),
  subscriptionFilter: (id) => request(`/api/subscriptions/${encodeURIComponent(id)}/filter`),
  previewSubscriptionFilter: (id, payload) => request(`/api/subscriptions/${encodeURIComponent(id)}/filter/preview`, { method: "POST", body: JSON.stringify(payload) }),
  updateSubscriptionFilter: (id, payload) => request(`/api/subscriptions/${encodeURIComponent(id)}/filter`, { method: "PUT", body: JSON.stringify(payload) }),
  analyzeSubscriptionFilter: (id, instruction = "") => request(`/api/subscriptions/${encodeURIComponent(id)}/analyze-filter`, {
    method: "POST",
    body: JSON.stringify({ instruction }),
    timeoutMs: 55_000,
    timeoutMessage: "AI 节点分析等待超时，请稍后重试",
  }),
  combos: () => request("/api/combos"),
  createCombo: (payload) => request("/api/combos", { method: "POST", body: JSON.stringify(payload) }),
  updateCombo: (id, payload) => request(`/api/combos/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(payload) }),
  deleteCombo: (id) => request(`/api/combos/${encodeURIComponent(id)}`, { method: "DELETE" }),
  activateCombo: (id) => request(`/api/combos/${encodeURIComponent(id)}/activate`, { method: "POST" }),
  deactivateCombo: (id) => request(`/api/combos/${encodeURIComponent(id)}/deactivate`, { method: "POST" }),
  refreshCombo: (id) => request(`/api/combos/${encodeURIComponent(id)}/refresh`, {
    method: "POST",
    timeoutMs: 60_000,
    timeoutMessage: "组合订阅成员刷新超时，请稍后重试",
  }),
  checkComboHealth: (id) => request(`/api/combos/${encodeURIComponent(id)}/health-check`, {
    method: "POST",
    timeoutMs: 45_000,
    timeoutMessage: "组合节点测活超时，请稍后重试",
  }),
  rotateComboToken: (id) => request(`/api/combos/${encodeURIComponent(id)}/rotate-token`, { method: "POST" }),
  dashboard: (range = "live") => request(`/api/dashboard?range=${encodeURIComponent(range)}`),
  strategies: () => request("/api/strategies"),
  selectStrategy: (group, name, reconnect = true) => request(`/api/strategies/${encodeURIComponent(group)}`, { method: "PUT", body: JSON.stringify({ name, reconnect }) }),
  testStrategyDelays: () => request("/api/strategies/test-delay", {
    method: "POST",
    timeoutMs: 120_000,
    timeoutMessage: "策略测速等待超时，请稍后重试",
  }),
  smart: () => request("/api/smart"),
  smartReset: (group = "") => request("/api/smart/reset", { method: "POST", body: JSON.stringify({ group }) }),
  smartTelemetryUrl: (format = "jsonl") => `/api/smart/telemetry?format=${encodeURIComponent(format)}`,
  githubSync: () => request("/api/github-sync"),
  saveGithubSync: (payload) => request("/api/github-sync", { method: "PUT", body: JSON.stringify(payload) }),
  githubSyncPush: () => request("/api/github-sync/push", { method: "POST" }),
  githubSyncPull: () => request("/api/github-sync/pull", { method: "POST" }),
  geoipMmdb: () => request("/api/geoip/mmdb"),
  geoipMmdbUpload: async (file) => {
    const response = await fetch("/api/geoip/mmdb", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/octet-stream" },
      body: file,
    });
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      const error = new Error(body.detail || `上传失败（${response.status}）`);
      error.status = response.status;
      if (response.status === 401) window.dispatchEvent(new CustomEvent("egresscope:unauthorized"));
      throw error;
    }
    return response.json();
  },
  geoipMmdbDelete: () => request("/api/geoip/mmdb", { method: "DELETE" }),
  geoipMmdbDownload: () => request("/api/geoip/mmdb/download", { method: "POST" }),
  ruleWorkspace: () => request("/api/rules/workspace"),
  resetRules: () => request("/api/rules/reset", { method: "POST" }),
  applyRules: () => request("/api/rules/apply", { method: "POST" }),
  createRuleSet: (payload) => request("/api/rules/rule-sets", { method: "POST", body: JSON.stringify(payload) }),
  updateRuleSet: (id, payload) => request(`/api/rules/rule-sets/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(payload) }),
  deleteRuleSet: (id) => request(`/api/rules/rule-sets/${encodeURIComponent(id)}`, { method: "DELETE" }),
  moveRuleSet: (id, direction) => request(`/api/rules/rule-sets/${encodeURIComponent(id)}/move`, { method: "POST", body: JSON.stringify({ direction }) }),
  reorderRuleSets: (ids) => request("/api/rules/rule-sets/reorder", { method: "POST", body: JSON.stringify({ ids }) }),
  refreshRuleSet: (id) => request(`/api/rules/rule-sets/${encodeURIComponent(id)}/refresh`, { method: "POST" }),
  createCustomRule: (payload) => request("/api/rules/custom", { method: "POST", body: JSON.stringify(payload) }),
  updateCustomRule: (id, payload) => request(`/api/rules/custom/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(payload) }),
  deleteCustomRule: (id) => request(`/api/rules/custom/${encodeURIComponent(id)}`, { method: "DELETE" }),
  moveCustomRule: (id, direction) => request(`/api/rules/custom/${encodeURIComponent(id)}/move`, { method: "POST", body: JSON.stringify({ direction }) }),
  closeConnection: (id) => request(`/api/connections/${encodeURIComponent(id)}`, { method: "DELETE" }),
  closeAllConnections: () => request("/api/connections", { method: "DELETE" }),
  connectionStatistics: (range = "24h", status = "active", limit = 500, offset = 0) => {
    const query = new URLSearchParams({ range, status, limit: String(limit), offset: String(offset) });
    return request(`/api/connection-statistics?${query}`);
  },
  deviceAliases: () => request("/api/device-aliases"),
  saveDeviceAliases: (aliases) => request("/api/device-aliases", { method: "PUT", body: JSON.stringify({ aliases }) }),
  traceRoute: (payload) => request("/api/rules/trace", { method: "POST", body: JSON.stringify(payload) }),
  gatewayHealth: () => request("/api/gateway/health"),
  checkGatewayHealth: () => request("/api/gateway/health/check", {
    method: "POST",
    timeoutMs: 15_000,
    timeoutMessage: "网关健康检测超时，请稍后重试",
  }),
  gatewayRuntime: () => request("/api/gateway/runtime"),
  gatewayProxy: (options = {}) => request("/api/gateway/proxy", options),
  gatewayProxyCredentials: (options = {}) => request("/api/gateway/proxy/credentials", options),
  agentAccess: (options = {}) => request("/api/agent/access", options),
  updateAgentAccess: (payload) => request("/api/agent/access", { method: "PUT", body: JSON.stringify(payload) }),
  rotateAgentToken: () => request("/api/agent/access/token", { method: "POST" }),
  revokeAgentToken: () => request("/api/agent/access/token", { method: "DELETE" }),
  gatewayEvents: ({ level = "all", query = "", limit = 200, offset = 0 } = {}) => {
    const search = new URLSearchParams({ level, query, limit: String(limit), offset: String(offset) });
    return request(`/api/gateway/events?${search}`);
  },
  trafficAnalysis: ({ range, device, groupBy, metric, service, attributionPeriod }) => {
    const query = new URLSearchParams({ range, groupBy, metric });
    if (device) query.set("device", device);
    if (service) query.set("service", service);
    if (attributionPeriod) query.set("attributionPeriod", attributionPeriod);
    return request(`/api/traffic-analysis?${query}`);
  },
  trafficLedger: ({ range, route = "proxy", order = "traffic", group = "device-target", visibility = "significant", device = "", query = "", target = "", limit = 100, offset = 0 }) => {
    const search = new URLSearchParams({ range, route, order, group, visibility, limit: String(limit), offset: String(offset) });
    if (device) search.set("device", device);
    if (query) search.set("query", query);
    if (target) search.set("target", target);
    return request(`/api/traffic-ledger?${search}`);
  },
  trafficHistory: () => request("/api/traffic-history"),
  trafficAnomalies: (limit = 50) => request(`/api/traffic-anomalies?limit=${encodeURIComponent(limit)}`),
  updateTrafficAnomalySettings: (payload) => request("/api/traffic-anomalies/settings", { method: "PUT", body: JSON.stringify(payload) }),
  resolveTrafficAnomaly: (id, decision) => request(`/api/traffic-anomalies/${encodeURIComponent(id)}/resolve`, { method: "POST", body: JSON.stringify({ decision }) }),
  device: (ip, range = "live") => request(`/api/devices/${encodeURIComponent(ip)}?range=${encodeURIComponent(range)}`),
};

export const subscribeLive = (onData, onError = () => {}) => {
  let stopped = false;
  let timer;
  const poll = async () => {
    try { const payload = await api.dashboard(); if (!stopped) onData(payload); } catch (error) { if (!stopped) onError(error); }
    if (!stopped) timer = setTimeout(poll, 1000);
  };
  timer = setTimeout(poll, 1000);
  return () => { stopped = true; clearTimeout(timer); };
};
