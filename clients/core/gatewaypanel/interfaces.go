package gatewaypanel

import "context"

// GatewayNodeSource abstracts active subscription/combo node resolution for RuleWorkspace & HealthMonitor.
type GatewayNodeSource interface {
	// ResolveActiveNodes returns the active proxy nodes for Mihomo rendering (hybrid pool or active combo).
	ResolveActiveNodes() ([]map[string]any, error)
	// OverlayNodes overlays active subscription nodes into a parsed Mihomo config map.
	OverlayNodes(doc map[string]any, nodes []map[string]any) map[string]any
	// ActiveSubscriptionNodeMap returns (sourceName, sourceKind, map[subID][]mihomoLeafNodeNames).
	ActiveSubscriptionNodeMap() (sourceName string, sourceKind string, bySub map[string][]string)
	// ActiveSubscriptionIDs returns the set of subscription IDs active in the gateway.
	ActiveSubscriptionIDs() map[string]bool
	// SubscriptionRegion extracts normalized region/country label from a proxy node name.
	SubscriptionRegion(nodeName string) string
}

// RuleWorkspaceHooks abstracts rule workspace operations needed by Subscriptions, Combos, Collector, and TrafficAnomaly.
type RuleWorkspaceHooks interface {
	// Apply renders and hot-reloads Mihomo config, persisting mihomo-managed.yaml.
	Apply(ctx context.Context) (map[string]any, error)
	// EnsureAppliedSnapshot saves a pre-mutation snapshot for AI Agent rollback.
	EnsureAppliedSnapshot()
	// RollbackToAppliedSnapshot restores the pre-mutation snapshot and re-applies.
	RollbackToAppliedSnapshot(ctx context.Context) bool
	// ClassifyRule returns (ruleSource, ruleSourceID, ruleLabel) for a Mihomo connection rule.
	ClassifyRule(ruleType, rulePayload string) (source, sourceID, label string)
	// AddAnomalyCustomRule adds a custom rule at "before" placement and applies workspace.
	AddAnomalyCustomRule(ctx context.Context, content, note string) (string, error)
	// DeliveryRuleSets returns the rule-set list for Clash/Surge subscription delivery.
	DeliveryRuleSets() []map[string]any
	// IsManagedRuleSetName reports whether a rule payload matches a known managed rule-set.
	ManagedRuleSetNames() map[string]string
}

// GeoIPLookup abstracts offline MMDB / name-based city & country resolution.
type GeoIPLookup interface {
	CityOf(name string) string
	NormalizeCountry(name string) string
	LookupIP(ip string) (country string, city string)
}

// HealthProber abstracts gateway & subscription health probing.
type HealthProber interface {
	ProbeGateway(ctx context.Context, force bool) map[string]any
	GatewayProxyHealthy(ctx context.Context) bool
	ProbeSubscription(ctx context.Context, subID string, nodeNames []string, force bool) map[string]any
	ProbeActiveSubscriptions(ctx context.Context) map[string]map[string]any
	CachedSubscriptionHealth(subID string) map[string]any
}

// AIProviderLookup exposes saved AI provider credentials for SubscriptionAI & TrafficAnomaly.
type AIProviderLookup interface {
	GetConfigWithKey() (provider, model, apiKey string)
}

// ActiveConnectionsLookup exposes live collector state for StrategySelect reconnect & HealthMonitor.
type ActiveConnectionsLookup interface {
	Online() bool
	LatestConnections() []LiveConnection
	DeviceAliases() map[string]string
}

// TrafficAnomalyHandler triggers asynchronous anomaly evaluation when a high-traffic connection is observed.
type TrafficAnomalyHandler interface {
	EvaluateConnection(ctx context.Context, conn LiveConnection, device string, route string, ruleName string, policyName string, nodeName string, totalBytes int64)
}
