package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// TraceParams specifies parameters for dry-run DNS and rule tracing via egressctl.
type TraceParams struct {
	Target   string `json:"target"`
	Network  string `json:"network,omitempty"`
	Port     int    `json:"port,omitempty"`
	SourceIP string `json:"sourceIp,omitempty"`
	Process  string `json:"process,omitempty"`
}

// TraceTarget runs dry-run DNS & rule tracing on the local daemon or Docker Gateway.
func (c *Client) TraceTarget(ctx context.Context, params TraceParams) (map[string]any, error) {
	path := "/api/v1/diagnostics/trace"
	if c.kind == TargetDocker {
		path = "/api/rules/trace"
	}
	var res map[string]any
	if err := c.doJSON(ctx, http.MethodPost, path, params, &res, nil); err != nil {
		return nil, err
	}
	return res, nil
}

// GetOverview returns a compact, token-efficient operational overview for macOS or Docker Gateway.
func (c *Client) GetOverview(ctx context.Context) (map[string]any, error) {
	if c.kind == TargetDocker {
		return c.getDockerOverview(ctx)
	}
	var raw map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/status", nil, &raw, nil); err != nil {
		return nil, err
	}
	var smartSnap map[string]any
	_ = c.doJSON(ctx, http.MethodGet, "/api/v1/smart", nil, &smartSnap, nil)
	var policySnap map[string]any
	_ = c.doJSON(ctx, http.MethodGet, "/api/v1/agent/policy", nil, &policySnap, nil)

	out := map[string]any{
		"target":             string(c.kind),
		"endpoint":           c.baseURL,
		"running":            raw["running"],
		"proxyRunning":       raw["proxyRunning"],
		"daemonMode":         raw["mode"],
		"privileged":         raw["privileged"],
		"coreVersion":        raw["coreVersion"],
		"activeConnections":  raw["activeConnections"],
		"uploadTotal":        raw["uploadTotal"],
		"downloadTotal":      raw["downloadTotal"],
		"traffic":            raw["traffic"],
		"tunInterfaceActive": raw["tunInterfaceActive"],
		"tunDevice":          raw["tunDevice"],
		"tunScope":           raw["tunScope"],
		"gatewayActive":      raw["gatewayActive"],
		"sysproxyServices":   raw["sysproxyServices"],
		"lanIp":              raw["lanIp"],
		"rulesSummary":       raw["rulesSummary"],
		"egress":             raw["egress"],
		"services":           raw["services"],
	}
	if settings, ok := raw["settings"].(map[string]any); ok {
		out["settings"] = map[string]any{
			"proxyEnabled": settings["proxyEnabled"],
			"mode":         settings["mode"],
			"mixedPort":    settings["mixedPort"],
			"allowLan":     settings["allowLan"],
			"systemProxy":  settings["systemProxy"],
			"tunEnabled":   settings["tunEnabled"],
			"tunStack":     settings["tunStack"],
			"gatewayMode":  settings["gatewayMode"],
			"logLevel":     settings["logLevel"],
		}
	}
	if activeProfs, ok := raw["activeProfiles"].([]any); ok {
		compactProfs := make([]map[string]any, 0, len(activeProfs))
		for _, item := range activeProfs {
			if m, ok := item.(map[string]any); ok {
				compactProfs = append(compactProfs, map[string]any{
					"id":        m["id"],
					"name":      m["name"],
					"nodeCount": m["nodeCount"],
					"kind":      m["kind"],
				})
			}
		}
		out["activeProfiles"] = compactProfs
	}
	if ts, ok := raw["tailscale"].(map[string]any); ok {
		out["tailscale"] = map[string]any{
			"enabled":           ts["enabled"],
			"state":             ts["state"],
			"hostname":          ts["hostname"],
			"tailscaleIp":       ts["tailscaleIp"],
			"tailnetName":       ts["tailnetName"],
			"onlineCount":       ts["onlineCount"],
			"effectiveUpstream": ts["effectiveUpstream"],
			"exitNode":          ts["exitNode"],
		}
	}
	if smartSnap != nil {
		out["smart"] = map[string]any{
			"algorithm":      smartSnap["algorithm"],
			"totalDecisions": smartSnap["totalDecisions"],
			"totalFailovers": smartSnap["totalFailovers"],
			"trackedSites":   smartSnap["trackedSites"],
		}
	}
	if policySnap != nil {
		out["agentPolicy"] = policySnap["agent"]
	}
	return out, nil
}

func (c *Client) getDockerOverview(ctx context.Context) (map[string]any, error) {
	var health map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/api/gateway/health", nil, &health, nil); err != nil {
		return nil, err
	}
	var subs map[string]any
	_ = c.doJSON(ctx, http.MethodGet, "/api/subscriptions", nil, &subs, nil)
	var rules map[string]any
	_ = c.doJSON(ctx, http.MethodGet, "/api/rules/workspace", nil, &rules, nil)
	var smartSnap map[string]any
	_ = c.doJSON(ctx, http.MethodGet, "/api/smart", nil, &smartSnap, nil)
	var pol map[string]any
	_ = c.doJSON(ctx, http.MethodGet, "/api/agent/policy", nil, &pol, nil)

	out := map[string]any{
		"target":   string(c.kind),
		"endpoint": c.baseURL,
		"health":   health["health"],
	}
	if subs != nil {
		out["subscriptionsSummary"] = subs["summary"]
		out["gatewayPool"] = subs["gatewayPool"]
	}
	if rules != nil {
		custom, _ := rules["customRules"].([]any)
		sets, _ := rules["ruleSets"].([]any)
		out["rulesSummary"] = map[string]any{
			"revision":        rules["revision"],
			"appliedRevision": rules["appliedRevision"],
			"customCount":     len(custom),
			"ruleSetCount":    len(sets),
		}
	}
	if smartSnap != nil {
		out["smart"] = map[string]any{
			"available":      smartSnap["available"],
			"algorithm":      smartSnap["algorithm"],
			"totalDecisions": smartSnap["totalDecisions"],
			"totalFailovers": smartSnap["totalFailovers"],
			"trackedSites":   smartSnap["trackedSites"],
		}
	}
	if pol != nil {
		out["agentPolicy"] = pol["policy"]
	}
	return out, nil
}

// DiagnoseParams specifies parameters for one-shot connection/routing/smart troubleshooting.
type DiagnoseParams struct {
	Target string `json:"target"`
	Probe  bool   `json:"probe"`
}

// DiagnoseTarget correlates live connections, matched rules, Smart Bandit telemetry, logs, and optional probes.
func (c *Client) DiagnoseTarget(ctx context.Context, params DiagnoseParams) (map[string]any, error) {
	needle := strings.ToLower(strings.TrimSpace(params.Target))
	report := map[string]any{
		"target":      string(c.kind),
		"query":       params.Target,
		"probed":      params.Probe,
	}

	// 1. Live Connections matching needle
	connPath := "/api/v1/connections"
	if c.kind == TargetDocker {
		connPath = "/api/connections"
	}
	var connPayload map[string]any
	if err := c.doJSON(ctx, http.MethodGet, connPath, nil, &connPayload, nil); err == nil {
		rawConns, _ := connPayload["connections"].([]any)
		matched := make([]any, 0)
		chainsSeen := map[string]int{}
		rulesSeen := map[string]int{}
		for _, item := range rawConns {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if needle != "" && !jsonContainsFold(m, needle) {
				continue
			}
			if len(matched) < 25 {
				matched = append(matched, compactConnectionView(m))
			}
			if chains, ok := m["chains"].([]any); ok && len(chains) > 0 {
				var parts []string
				for _, ch := range chains {
					parts = append(parts, fmt.Sprint(ch))
				}
				chainsSeen[strings.Join(parts, " -> ")]++
			}
			ruleKey := fmt.Sprint(m["rule"])
			if rp, ok := m["rulePayload"].(string); ok && rp != "" {
				ruleKey += "(" + rp + ")"
			}
			if ruleKey != "" && ruleKey != "<nil>" {
				rulesSeen[ruleKey]++
			}
		}
		report["connections"] = map[string]any{
			"totalActive":  len(rawConns),
			"matchedCount": len(matched),
			"chainsUsed":   chainsSeen,
			"rulesHit":     rulesSeen,
			"samples":      matched,
		}
	}

	// 2. Matching Rules & Available Policies
	if rulesRes, err := c.ManageRules(ctx, RulesParams{Action: "list"}); err == nil {
		matchedCustom := make([]any, 0)
		if customList, ok := rulesRes["customRules"].([]any); ok {
			for _, item := range customList {
				if needle == "" || jsonContainsFold(item, needle) {
					matchedCustom = append(matchedCustom, item)
				}
			}
		}
		matchedSets := make([]any, 0)
		if setList, ok := rulesRes["ruleSets"].([]any); ok {
			for _, item := range setList {
				if needle == "" || jsonContainsFold(item, needle) {
					matchedSets = append(matchedSets, item)
				}
			}
		}
		report["routingRules"] = map[string]any{
			"matchedCustomRules": matchedCustom,
			"matchedRuleSets":    matchedSets,
			"availablePolicies":  rulesRes["availablePolicies"],
		}
	}

	// 3. Smart Bandit Insights
	smartPath := "/api/v1/smart"
	if c.kind == TargetDocker {
		smartPath = "/api/smart"
	}
	var smartSnap map[string]any
	if err := c.doJSON(ctx, http.MethodGet, smartPath, nil, &smartSnap, nil); err == nil {
		smartSummary := map[string]any{
			"algorithm":      smartSnap["algorithm"],
			"totalDecisions": smartSnap["totalDecisions"],
			"totalFailovers": smartSnap["totalFailovers"],
			"trackedSites":   smartSnap["trackedSites"],
		}
		if groups, ok := smartSnap["groups"].([]any); ok {
			compactGroups := make([]map[string]any, 0)
			matchedSites := make([]map[string]any, 0)
			for _, g := range groups {
				gm, ok := g.(map[string]any)
				if !ok {
					continue
				}
				decisions, _ := gm["decisions"].(float64)
				gName := fmt.Sprint(gm["name"])
				if decisions > 0 || (needle != "" && strings.Contains(strings.ToLower(gName), needle)) {
					compactGroups = append(compactGroups, map[string]any{
						"name":       gm["name"],
						"activeBest": gm["activeBest"],
						"activeCity": gm["activeCity"],
						"decisions":  gm["decisions"],
						"failovers":  gm["failovers"],
					})
				}
				if sites, ok := gm["sites"].([]any); ok && needle != "" {
					for _, s := range sites {
						if sm, ok := s.(map[string]any); ok && jsonContainsFold(sm, needle) {
							matchedSites = append(matchedSites, map[string]any{
								"group":         gm["name"],
								"site":          sm["site"],
								"preferredNode": sm["preferredNode"],
								"ttfbMs":        sm["ttfbMs"],
								"successRate":   sm["successRate"],
								"samples":       sm["samples"],
							})
						}
					}
				}
			}
			smartSummary["activeGroups"] = compactGroups
			if len(matchedSites) > 0 {
				smartSummary["matchedSites"] = matchedSites
			}
		}
		if c.kind == TargetMacOS && needle != "" {
			var telem map[string]any
			if c.doJSON(ctx, http.MethodGet, "/api/v1/smart/telemetry", nil, &telem, nil) == nil {
				if recs, ok := telem["records"].([]any); ok {
					matchedRecs := make([]any, 0)
					for i := len(recs) - 1; i >= 0 && len(matchedRecs) < 15; i-- {
						if jsonContainsFold(recs[i], needle) {
							matchedRecs = append(matchedRecs, recs[i])
						}
					}
					smartSummary["matchedTelemetry"] = matchedRecs
				}
			}
		}
		report["smartRouting"] = smartSummary
	}

	// 4. Recent Warning/Error or Target-Matching Logs/Events
	if c.kind == TargetMacOS {
		var logsPayload map[string]any
		if c.doJSON(ctx, http.MethodGet, "/api/v1/logs", nil, &logsPayload, nil) == nil {
			if entries, ok := logsPayload["logs"].([]any); ok {
				relevant := make([]any, 0)
				for i := len(entries) - 1; i >= 0 && len(relevant) < 15; i-- {
					em, _ := entries[i].(map[string]any)
					lvl := strings.ToLower(fmt.Sprint(em["level"]))
					if (needle != "" && jsonContainsFold(em, needle)) || lvl == "error" || lvl == "warning" {
						relevant = append(relevant, entries[i])
					}
				}
				report["recentLogs"] = relevant
			}
		}
	} else {
		var evPayload map[string]any
		if c.doJSON(ctx, http.MethodGet, "/api/gateway/events?limit=25", nil, &evPayload, nil) == nil {
			if events, ok := evPayload["events"].([]any); ok {
				relevant := make([]any, 0)
				for _, ev := range events {
					em, _ := ev.(map[string]any)
					lvl := strings.ToLower(fmt.Sprint(em["level"]))
					if (needle != "" && jsonContainsFold(em, needle)) || lvl == "error" || lvl == "warning" {
						relevant = append(relevant, ev)
						if len(relevant) >= 15 {
							break
						}
					}
				}
				report["recentEvents"] = relevant
			}
		}
	}

	// 5. Optional Live Probes (including Tailscale peer ping when target matches a Tailnet IP/peer)
	if params.Probe {
		if c.kind == TargetMacOS {
			var egress map[string]any
			if c.doJSON(ctx, http.MethodPost, "/api/v1/diagnostics/egress/refresh", map[string]any{}, &egress, nil) == nil {
				report["liveEgress"] = egress
			}
			var svcs map[string]any
			if c.doJSON(ctx, http.MethodPost, "/api/v1/diagnostics/services/check", map[string]any{}, &svcs, nil) == nil {
				report["liveServices"] = svcs
			}
			if peerAddr := c.resolveTailscalePeerTarget(ctx, params.Target); peerAddr != "" {
				var pingRes map[string]any
				if err := c.doJSON(ctx, http.MethodPost, "/api/v1/tailscale/ping", map[string]any{"addr": peerAddr}, &pingRes, nil); err == nil {
					report["tailscalePing"] = pingRes
				} else {
					report["tailscalePingError"] = err.Error()
				}
			}
		} else {
			var gwHealth map[string]any
			if c.doJSON(ctx, http.MethodPost, "/api/gateway/health/check", map[string]any{}, &gwHealth, nil) == nil {
				report["liveGatewayHealth"] = gwHealth["health"]
			}
		}
	}

	return report, nil
}

func (c *Client) resolveTailscalePeerTarget(ctx context.Context, rawTarget string) string {
	trimmed := strings.TrimSpace(rawTarget)
	if trimmed == "" {
		return ""
	}
	if ip := net.ParseIP(trimmed); ip != nil {
		if cgnat := (&net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}); cgnat.Contains(ip) {
			return trimmed
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "fd7a:115c:a1e0:") {
			return trimmed
		}
	}
	var ts map[string]any
	if c.doJSON(ctx, http.MethodGet, "/api/v1/tailscale", nil, &ts, nil) != nil {
		return ""
	}
	rt, _ := ts["runtime"].(map[string]any)
	peers, _ := rt["peers"].([]any)
	needle := strings.ToLower(trimmed)
	for _, p := range peers {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		name := strings.ToLower(fmt.Sprint(pm["name"]))
		dns := strings.ToLower(fmt.Sprint(pm["dnsName"]))
		if name == needle || strings.HasPrefix(dns, needle+".") || dns == needle {
			if addrs, ok := pm["addrs"].([]any); ok && len(addrs) > 0 {
				return fmt.Sprint(addrs[0])
			}
			return trimmed
		}
	}
	return ""
}

// EgressParams specifies actions on proxy groups, outbound modes, latency tests, Smart Bandit, and connections.
type EgressParams struct {
	Action       string `json:"action"` // list | select | mode | test_delay | reset_smart | close_connections
	Group        string `json:"group,omitempty"`
	Target       string `json:"target,omitempty"`
	Mode         string `json:"mode,omitempty"` // rule | global | direct | start | stop | restart
	TestURL      string `json:"testUrl,omitempty"`
	TimeoutMs    int    `json:"timeoutMs,omitempty"`
	Filter       string `json:"filter,omitempty"`
	ConnectionID string `json:"connectionId,omitempty"`
	VerifyURL    string `json:"verifyUrl,omitempty"`
}

// ManageEgress handles listing/selecting proxy strategy groups, delay tests, mode switches, and connection resets.
func (c *Client) ManageEgress(ctx context.Context, p EgressParams) (map[string]any, error) {
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "list"
	}
	reqOpts := &RequestOptions{VerifyURL: p.VerifyURL}

	switch action {
	case "list":
		if c.kind == TargetDocker {
			var strat map[string]any
			if err := c.doJSON(ctx, http.MethodGet, "/api/strategies", nil, &strat, nil); err != nil {
				return nil, err
			}
			var smartSnap map[string]any
			_ = c.doJSON(ctx, http.MethodGet, "/api/smart", nil, &smartSnap, nil)
			return map[string]any{
				"target":     string(c.kind),
				"strategies": strat,
				"smart":      smartSnap,
			}, nil
		}
		var raw map[string]any
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/proxies", nil, &raw, nil); err != nil {
			return nil, err
		}
		proxiesMap, _ := raw["proxies"].(map[string]any)
		groups := compactMacOSProxyGroups(proxiesMap)
		var smartSnap map[string]any
		_ = c.doJSON(ctx, http.MethodGet, "/api/v1/smart", nil, &smartSnap, nil)
		return map[string]any{
			"target": string(c.kind),
			"groups": groups,
			"smart":  smartSnap,
		}, nil

	case "select":
		grp := strings.TrimSpace(p.Group)
		tgt := strings.TrimSpace(p.Target)
		if grp == "" || tgt == "" {
			return nil, errors.New("select 操作需要同时指定 group 与 target")
		}
		if c.kind == TargetDocker {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodPut, "/api/strategies/"+url.PathEscape(grp), map[string]any{
				"name":      tgt,
				"reconnect": true,
			}, &res, reqOpts)
			return res, err
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPut, "/api/v1/proxies/"+url.PathEscape(grp), map[string]any{
			"name": tgt,
		}, &res, reqOpts)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "group": grp, "selected": tgt}, nil

	case "mode":
		if c.kind == TargetDocker {
			return nil, errors.New("Docker 网关固定为透明规则网关模式，不支持切换客户端出站模式")
		}
		val := strings.ToLower(strings.TrimSpace(p.Mode))
		switch val {
		case "start", "stop", "restart":
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodPost, "/api/v1/core/"+val, map[string]any{}, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "lifecycle": val, "proxyRunning": res["proxyRunning"]}, nil
		case "rule", "global", "direct":
			var current map[string]any
			if err := c.doJSON(ctx, http.MethodGet, "/api/v1/settings", nil, &current, nil); err != nil {
				return nil, err
			}
			current["mode"] = val
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodPut, "/api/v1/settings", current, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "mode": val, "proxyRunning": res["proxyRunning"]}, nil
		case "gateway_on", "gateway-on", "gateway_off", "gateway-off":
			enable := strings.HasSuffix(val, "on")
			var current map[string]any
			if err := c.doJSON(ctx, http.MethodGet, "/api/v1/settings", nil, &current, nil); err != nil {
				return nil, err
			}
			current["gatewayMode"] = enable
			if enable {
				current["tunEnabled"] = true
				current["proxyEnabled"] = true
			}
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodPut, "/api/v1/settings", current, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "gatewayMode": enable, "gatewayActive": res["gatewayActive"], "proxyRunning": res["proxyRunning"]}, nil
		default:
			return nil, fmt.Errorf("无效的 mode 参数 %q（可选：rule | global | direct | start | restart | stop | gateway-on | gateway-off）", p.Mode)
		}

	case "test_delay":
		if c.kind == TargetDocker {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodPost, "/api/strategies/test-delay", map[string]any{}, &res, nil)
			return res, err
		}
		q := url.Values{}
		if strings.TrimSpace(p.TestURL) != "" {
			q.Set("url", strings.TrimSpace(p.TestURL))
		}
		if p.TimeoutMs > 0 {
			q.Set("timeout", strconv.Itoa(p.TimeoutMs))
		}
		qs := ""
		if len(q) > 0 {
			qs = "?" + q.Encode()
		}
		if strings.TrimSpace(p.Group) != "" {
			grpName := strings.TrimSpace(p.Group)
			var delays map[string]any
			if err := c.doJSON(ctx, http.MethodGet, "/api/v1/group/"+url.PathEscape(grpName)+"/delay"+qs, nil, &delays, nil); err != nil {
				return nil, err
			}
			res := map[string]any{
				"group":      p.Group,
				"aliveCount": len(delays),
				"delays":     delays,
			}
			var rawProxies map[string]any
			if c.doJSON(ctx, http.MethodGet, "/api/v1/proxies", nil, &rawProxies, nil) == nil {
				if pm, ok := rawProxies["proxies"].(map[string]any); ok {
					if gNode, ok := pm[grpName].(map[string]any); ok {
						if all, ok := gNode["all"].([]any); ok {
							total := len(all)
							timedOut := total - len(delays)
							if timedOut < 0 {
								timedOut = 0
							}
							res["totalCandidates"] = total
							res["timedOutCount"] = timedOut
						}
					}
				}
			}
			return res, nil
		}
		if strings.TrimSpace(p.Target) != "" {
			var delay map[string]any
			if err := c.doJSON(ctx, http.MethodGet, "/api/v1/proxies/"+url.PathEscape(strings.TrimSpace(p.Target))+"/delay"+qs, nil, &delay, nil); err != nil {
				return nil, err
			}
			return map[string]any{"node": p.Target, "delay": delay["delay"]}, nil
		}
		return nil, errors.New("test_delay 在 macOS 上需要指定 group 或 target")

	case "reset_smart":
		path := "/api/v1/smart/reset"
		if c.kind == TargetDocker {
			path = "/api/smart/reset"
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPost, path, map[string]any{"group": strings.TrimSpace(p.Group)}, &res, nil)
		return res, err

	case "close_connections":
		basePath := "/api/v1/connections"
		if c.kind == TargetDocker {
			basePath = "/api/connections"
		}
		if id := strings.TrimSpace(p.ConnectionID); id != "" {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodDelete, basePath+"/"+url.PathEscape(id), nil, &res, nil)
			return map[string]any{"ok": err == nil, "closedId": id}, err
		}
		filter := strings.ToLower(strings.TrimSpace(p.Filter))
		if filter == "" {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodDelete, basePath, nil, &res, nil)
			return map[string]any{"ok": err == nil, "closedAll": true}, err
		}
		var snap map[string]any
		if err := c.doJSON(ctx, http.MethodGet, basePath, nil, &snap, nil); err != nil {
			return nil, err
		}
		conns, _ := snap["connections"].([]any)
		closed := 0
		for _, item := range conns {
			m, ok := item.(map[string]any)
			if !ok || !jsonContainsFold(m, filter) {
				continue
			}
			id := strings.TrimSpace(fmt.Sprint(m["id"]))
			if id != "" && id != "<nil>" {
				if c.doJSON(ctx, http.MethodDelete, basePath+"/"+url.PathEscape(id), nil, nil, nil) == nil {
					closed++
				}
			}
		}
		return map[string]any{"ok": true, "filter": p.Filter, "closedCount": closed}, nil

	default:
		return nil, fmt.Errorf("未知的 egress action %q（支持：list, select, mode, test_delay, reset_smart, close_connections）", p.Action)
	}
}

// RulesParams specifies actions on custom routing rules and rule-sets.
type RulesParams struct {
	Action    string `json:"action"` // list | add | update | delete | move | update_set | refresh_sets
	ID        string `json:"id,omitempty"`
	Content   string `json:"content,omitempty"`
	RuleType  string `json:"ruleType,omitempty"`
	Matcher   string `json:"matcher,omitempty"`
	Policy    string `json:"policy,omitempty"`
	NoResolve bool   `json:"noResolve,omitempty"`
	Placement string `json:"placement,omitempty"`
	Note      string `json:"note,omitempty"`
	Enabled   *bool  `json:"enabled,omitempty"`
	Direction string `json:"direction,omitempty"`
	VerifyURL string `json:"verifyUrl,omitempty"`
}

func buildRuleContent(p RulesParams) (string, error) {
	if trimmed := strings.TrimSpace(p.Content); trimmed != "" {
		return trimmed, nil
	}
	rt := strings.ToUpper(strings.TrimSpace(p.RuleType))
	matcher := strings.TrimSpace(p.Matcher)
	pol := strings.TrimSpace(p.Policy)
	if rt == "" || matcher == "" || pol == "" {
		return "", errors.New("请提供完整的规则表达式 content，或同时提供 ruleType、matcher 与 policy")
	}
	expr := fmt.Sprintf("%s,%s,%s", rt, matcher, pol)
	if p.NoResolve {
		expr += ",no-resolve"
	}
	return expr, nil
}

// ManageRules inspects and mutates custom split-tunneling rules and rule-sets across macOS and Docker.
func (c *Client) ManageRules(ctx context.Context, p RulesParams) (map[string]any, error) {
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "list"
	}
	reqOpts := &RequestOptions{VerifyURL: p.VerifyURL}

	switch action {
	case "list":
		path := "/api/v1/rules"
		if c.kind == TargetDocker {
			path = "/api/rules/workspace"
		}
		var raw map[string]any
		if err := c.doJSON(ctx, http.MethodGet, path, nil, &raw, nil); err != nil {
			return nil, err
		}
		// Summarize ruleSets without verbose external download URLs to save LLM context tokens.
		if rawSets, ok := raw["ruleSets"].([]any); ok {
			compactSets := make([]any, 0, len(rawSets))
			for _, item := range rawSets {
				if m, ok := item.(map[string]any); ok {
					compactSets = append(compactSets, map[string]any{
						"id":       m["id"],
						"name":     m["name"],
						"policy":   m["policy"],
						"enabled":  m["enabled"],
						"behavior": m["behavior"],
					})
				}
			}
			raw["ruleSets"] = compactSets
		}
		return raw, nil

	case "add":
		expr, err := buildRuleContent(p)
		if err != nil {
			return nil, err
		}
		placement := strings.ToLower(strings.TrimSpace(p.Placement))
		if placement == "" {
			placement = "before"
		}
		body := map[string]any{
			"content":   expr,
			"placement": placement,
			"note":      strings.TrimSpace(p.Note),
		}
		if p.Enabled != nil {
			body["enabled"] = *p.Enabled
		}
		if c.kind == TargetMacOS {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodPost, "/api/v1/rules/custom", body, &res, reqOpts)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "added": expr, "summary": res["summary"]}, nil
		}
		var created map[string]any
		if err := c.doJSON(ctx, http.MethodPost, "/api/rules/custom", body, &created, nil); err != nil {
			return nil, err
		}
		ruleObj, _ := created["rule"].(map[string]any)
		newID := fmt.Sprint(ruleObj["id"])
		var applied map[string]any
		if applyErr := c.doJSON(ctx, http.MethodPost, "/api/rules/apply", map[string]any{}, &applied, reqOpts); applyErr != nil {
			var apiErr *APIError
			if (!errors.As(applyErr, &apiErr) || !apiErr.RolledBack) && newID != "" && newID != "<nil>" {
				_ = c.doJSON(ctx, http.MethodDelete, "/api/rules/custom/"+url.PathEscape(newID), nil, nil, nil)
			}
			return nil, applyErr
		}
		return map[string]any{"ok": true, "rule": ruleObj, "applied": applied}, nil

	case "update":
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return nil, errors.New("update 需要提供规则 id")
		}
		body := map[string]any{}
		if strings.TrimSpace(p.Content) != "" || strings.TrimSpace(p.RuleType) != "" {
			expr, err := buildRuleContent(p)
			if err != nil {
				return nil, err
			}
			body["content"] = expr
		}
		if strings.TrimSpace(p.Placement) != "" {
			body["placement"] = strings.ToLower(strings.TrimSpace(p.Placement))
		}
		if p.Note != "" {
			body["note"] = p.Note
		}
		if p.Enabled != nil {
			body["enabled"] = *p.Enabled
		}
		if c.kind == TargetMacOS {
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodPut, "/api/v1/rules/custom/"+url.PathEscape(id), body, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "id": id, "summary": res["summary"]}, nil
		}
		var updated map[string]any
		if err := c.doJSON(ctx, http.MethodPatch, "/api/rules/custom/"+url.PathEscape(id), body, &updated, nil); err != nil {
			return nil, err
		}
		var applied map[string]any
		if err := c.doJSON(ctx, http.MethodPost, "/api/rules/apply", map[string]any{}, &applied, reqOpts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "rule": updated["rule"], "applied": applied}, nil

	case "delete":
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return nil, errors.New("delete 需要提供自定义规则 id")
		}
		if c.kind == TargetMacOS {
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodDelete, "/api/v1/rules/custom/"+url.PathEscape(id), nil, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "deletedId": id, "summary": res["summary"]}, nil
		}
		if err := c.doJSON(ctx, http.MethodDelete, "/api/rules/custom/"+url.PathEscape(id), nil, nil, nil); err != nil {
			return nil, err
		}
		var applied map[string]any
		if err := c.doJSON(ctx, http.MethodPost, "/api/rules/apply", map[string]any{}, &applied, reqOpts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "deletedId": id, "applied": applied}, nil

	case "move":
		id := strings.TrimSpace(p.ID)
		dir := strings.ToLower(strings.TrimSpace(p.Direction))
		if id == "" || (dir != "up" && dir != "down") {
			return nil, errors.New("move 需要提供 id 与 direction (up | down)")
		}
		if c.kind == TargetMacOS {
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodPost, "/api/v1/rules/custom/"+url.PathEscape(id)+"/move", map[string]any{"direction": dir}, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "id": id, "direction": dir}, nil
		}
		if err := c.doJSON(ctx, http.MethodPost, "/api/rules/custom/"+url.PathEscape(id)+"/move", map[string]any{"direction": dir}, nil, nil); err != nil {
			return nil, err
		}
		var applied map[string]any
		if err := c.doJSON(ctx, http.MethodPost, "/api/rules/apply", map[string]any{}, &applied, reqOpts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "id": id, "direction": dir, "applied": applied}, nil

	case "update_set", "toggle_set":
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return nil, errors.New("update_set 需要提供规则集 id")
		}
		body := map[string]any{}
		if strings.TrimSpace(p.Policy) != "" {
			body["policy"] = strings.TrimSpace(p.Policy)
		}
		if p.Enabled != nil {
			body["enabled"] = *p.Enabled
		}
		if len(body) == 0 {
			return nil, errors.New("update_set 至少需要指定 policy 或 enabled")
		}
		if c.kind == TargetMacOS {
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodPut, "/api/v1/rules/sets/"+url.PathEscape(id), body, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "id": id, "summary": res["summary"]}, nil
		}
		if err := c.doJSON(ctx, http.MethodPatch, "/api/rules/rule-sets/"+url.PathEscape(id), body, nil, nil); err != nil {
			return nil, err
		}
		var applied map[string]any
		if err := c.doJSON(ctx, http.MethodPost, "/api/rules/apply", map[string]any{}, &applied, reqOpts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "id": id, "applied": applied}, nil

	case "refresh_sets":
		if c.kind == TargetMacOS {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodPost, "/api/v1/rules/sets/refresh", map[string]any{"id": strings.TrimSpace(p.ID)}, &res, nil)
			return res, err
		}
		if id := strings.TrimSpace(p.ID); id != "" {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodPost, "/api/rules/rule-sets/"+url.PathEscape(id)+"/refresh", map[string]any{}, &res, nil)
			return res, err
		}
		ws, err := c.ManageRules(ctx, RulesParams{Action: "list"})
		if err != nil {
			return nil, err
		}
		sets, _ := ws["ruleSets"].([]any)
		refreshed := 0
		for _, item := range sets {
			m, _ := item.(map[string]any)
			if enabled, _ := m["enabled"].(bool); enabled {
				sid := fmt.Sprint(m["id"])
				if c.doJSON(ctx, http.MethodPost, "/api/rules/rule-sets/"+url.PathEscape(sid)+"/refresh", map[string]any{}, nil, nil) == nil {
					refreshed++
				}
			}
		}
		return map[string]any{"ok": true, "refreshed": refreshed}, nil

	default:
		return nil, fmt.Errorf("未知的 rules action %q（支持：list, add, update, delete, move, update_set, refresh_sets）", p.Action)
	}
}

// SubscriptionsParams specifies actions on single or multi-subscription hybrid node pools.
type SubscriptionsParams struct {
	Action    string   `json:"action"` // list | set_active | toggle | refresh | add | delete
	ID        string   `json:"id,omitempty"`
	IDs       []string `json:"ids,omitempty"`
	Name      string   `json:"name,omitempty"`
	URL       string   `json:"url,omitempty"`
	YAML      string   `json:"yaml,omitempty"`
	Enabled   *bool    `json:"enabled,omitempty"`
	Activate  *bool    `json:"activate,omitempty"`
	VerifyURL string   `json:"verifyUrl,omitempty"`
}

// ManageSubscriptions lists and manages redacted subscriptions across macOS and Docker Gateway.
func (c *Client) ManageSubscriptions(ctx context.Context, p SubscriptionsParams) (map[string]any, error) {
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "list"
	}
	reqOpts := &RequestOptions{VerifyURL: p.VerifyURL}

	switch action {
	case "list":
		if c.kind == TargetMacOS {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodGet, "/api/v1/profiles", nil, &res, nil)
			return res, err
		}
		var subs map[string]any
		if err := c.doJSON(ctx, http.MethodGet, "/api/subscriptions", nil, &subs, nil); err != nil {
			return nil, err
		}
		var combos map[string]any
		if c.doJSON(ctx, http.MethodGet, "/api/combos", nil, &combos, nil) == nil && combos != nil {
			subs["combos"] = combos["combos"]
		}
		return subs, nil

	case "set_active":
		ids := make([]string, 0, len(p.IDs))
		for _, id := range p.IDs {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				ids = append(ids, trimmed)
			}
		}
		if len(ids) == 0 && strings.TrimSpace(p.ID) != "" {
			for _, part := range strings.Split(p.ID, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					ids = append(ids, trimmed)
				}
			}
		}
		if c.kind == TargetMacOS {
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodPut, "/api/v1/profiles/active", map[string]any{"profileIds": ids}, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "activeProfileIds": res["activeProfileIds"]}, nil
		}
		if len(ids) == 0 {
			return nil, errors.New("set_active 需要至少指定一个订阅 id")
		}
		for _, id := range ids {
			if err := c.doJSON(ctx, http.MethodPost, "/api/subscriptions/"+url.PathEscape(id)+"/activate", map[string]any{}, nil, reqOpts); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true, "activatedIds": ids}, nil

	case "toggle":
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return nil, errors.New("toggle 需要提供订阅 id")
		}
		if c.kind == TargetMacOS {
			body := map[string]any{}
			if p.Enabled != nil {
				body["enabled"] = *p.Enabled
			}
			var res map[string]any
			if err := c.doJSON(ctx, http.MethodPost, "/api/v1/profiles/"+url.PathEscape(id)+"/toggle", body, &res, reqOpts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "activeProfileIds": res["activeProfileIds"]}, nil
		}
		enable := true
		if p.Enabled != nil {
			enable = *p.Enabled
		}
		ep := "/activate"
		if !enable {
			ep = "/deactivate"
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPost, "/api/subscriptions/"+url.PathEscape(id)+ep, map[string]any{}, &res, reqOpts)
		return res, err

	case "refresh":
		id := strings.TrimSpace(p.ID)
		if c.kind == TargetMacOS {
			if id != "" {
				var res map[string]any
				err := c.doJSON(ctx, http.MethodPost, "/api/v1/profiles/"+url.PathEscape(id)+"/update", map[string]any{}, &res, reqOpts)
				return res, err
			}
			list, err := c.ManageSubscriptions(ctx, SubscriptionsParams{Action: "list"})
			if err != nil {
				return nil, err
			}
			activeIDs, _ := list["activeProfileIds"].([]any)
			updated := 0
			for _, rawID := range activeIDs {
				sid := strings.TrimSpace(fmt.Sprint(rawID))
				if sid != "" && c.doJSON(ctx, http.MethodPost, "/api/v1/profiles/"+url.PathEscape(sid)+"/update", map[string]any{}, nil, reqOpts) == nil {
					updated++
				}
			}
			return map[string]any{"ok": true, "updatedActiveCount": updated}, nil
		}
		if id != "" {
			var res map[string]any
			err := c.doJSON(ctx, http.MethodPost, "/api/subscriptions/"+url.PathEscape(id)+"/refresh", map[string]any{}, &res, nil)
			return res, err
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPost, "/api/subscriptions/gateway-pool/health-check", map[string]any{}, &res, nil)
		return res, err

	case "add":
		if c.kind == TargetMacOS {
			body := map[string]any{
				"name": strings.TrimSpace(p.Name),
				"url":  strings.TrimSpace(p.URL),
				"yaml": p.YAML,
			}
			if p.Activate != nil {
				body["activate"] = *p.Activate
			}
			var res map[string]any
			err := c.doJSON(ctx, http.MethodPost, "/api/v1/profiles", body, &res, reqOpts)
			return res, err
		}
		body := map[string]any{
			"name":    strings.TrimSpace(p.Name),
			"url":     strings.TrimSpace(p.URL),
			"enabled": true,
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPost, "/api/subscriptions", body, &res, nil)
		return res, err

	case "delete":
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return nil, errors.New("delete 需要提供订阅 id")
		}
		path := "/api/v1/profiles/" + url.PathEscape(id)
		if c.kind == TargetDocker {
			path = "/api/subscriptions/" + url.PathEscape(id)
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodDelete, path, nil, &res, reqOpts)
		return res, err

	default:
		return nil, fmt.Errorf("未知的 subscriptions action %q（支持：list, set_active, toggle, refresh, add, delete）", p.Action)
	}
}

// TailscaleParams specifies actions on the embedded macOS Tailscale mesh.
type TailscaleParams struct {
	Action    string `json:"action"` // status | ping | set_upstream | set_exit_node | enable | disable | logout
	Target    string `json:"target,omitempty"`
	Upstream  string `json:"upstream,omitempty"`
	ExitNode  string `json:"exitNode,omitempty"`
	VerifyURL string `json:"verifyUrl,omitempty"`
}

// ManageTailscale inspects and operates Egresscope's embedded Tailscale mesh on macOS.
func (c *Client) ManageTailscale(ctx context.Context, p TailscaleParams) (map[string]any, error) {
	if c.kind == TargetDocker {
		return nil, errors.New("Docker 网关版不包含内置 Tailscale 客户端，请在本机 macOS Egresscope 目标上使用 tailscale 命令")
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "status"
	}
	reqOpts := &RequestOptions{VerifyURL: p.VerifyURL}

	switch action {
	case "status":
		var res map[string]any
		err := c.doJSON(ctx, http.MethodGet, "/api/v1/tailscale", nil, &res, nil)
		return res, err

	case "ping":
		tgt := strings.TrimSpace(p.Target)
		if tgt == "" {
			return nil, errors.New("ping 需要提供对端 IP 或设备名 target")
		}
		if resolved := c.resolveTailscalePeerTarget(ctx, tgt); resolved != "" {
			tgt = resolved
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPost, "/api/v1/tailscale/ping", map[string]any{"addr": tgt}, &res, nil)
		return res, err

	case "set_upstream":
		var current map[string]any
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/tailscale", nil, &current, nil); err != nil {
			return nil, err
		}
		cfg, _ := current["config"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
		}
		up := strings.TrimSpace(p.Upstream)
		if strings.EqualFold(up, "DIRECT") {
			up = ""
		}
		cfg["defaultUpstream"] = up
		var res map[string]any
		if err := c.doJSON(ctx, http.MethodPut, "/api/v1/tailscale", cfg, &res, reqOpts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "defaultUpstream": p.Upstream, "tailscale": res["tailscale"]}, nil

	case "set_exit_node":
		var res map[string]any
		if err := c.doJSON(ctx, http.MethodPost, "/api/v1/tailscale/exit-node", map[string]any{"exitNode": strings.TrimSpace(p.ExitNode)}, &res, reqOpts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "exitNode": p.ExitNode, "tailscale": res["tailscale"]}, nil

	case "enable", "connect":
		var current map[string]any
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/tailscale", nil, &current, nil); err != nil {
			return nil, err
		}
		cfg, _ := current["config"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
		}
		cfg["enabled"] = true
		var res map[string]any
		if err := c.doJSON(ctx, http.MethodPut, "/api/v1/tailscale", cfg, &res, reqOpts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "enabled": true, "tailscale": res["tailscale"]}, nil

	case "disable":
		var current map[string]any
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/tailscale", nil, &current, nil); err != nil {
			return nil, err
		}
		cfg, _ := current["config"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
		}
		cfg["enabled"] = false
		var res map[string]any
		if err := c.doJSON(ctx, http.MethodPut, "/api/v1/tailscale", cfg, &res, reqOpts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "enabled": false}, nil

	case "logout":
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPost, "/api/v1/tailscale/logout", map[string]any{}, &res, reqOpts)
		return res, err

	default:
		return nil, fmt.Errorf("未知的 tailscale action %q（支持：status, ping, set_upstream, set_exit_node, enable, disable, logout）", p.Action)
	}
}

// CreateLease opens a Dead-Man's-Switch transaction lease on macOS egresscoped.
func (c *Client) CreateLease(ctx context.Context, ttlSeconds int) (map[string]any, error) {
	if c.kind != TargetMacOS {
		return nil, errors.New("显式 lease 事务仅支持 macOS 守护进程（Docker 网关在每次规则/策略变更时自动执行快照回滚）")
	}
	var res map[string]any
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/agent/lease", map[string]any{"ttlSeconds": ttlSeconds}, &res, nil)
	return res, err
}

// ConfirmLease commits an active Dead-Man's-Switch lease.
func (c *Client) ConfirmLease(ctx context.Context, leaseID string) (map[string]any, error) {
	var res map[string]any
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/agent/lease/confirm", map[string]any{"leaseId": strings.TrimSpace(leaseID)}, &res, nil)
	return res, err
}

// RollbackLease immediately restores the snapshot captured by an active lease.
func (c *Client) RollbackLease(ctx context.Context, leaseID string) (map[string]any, error) {
	var res map[string]any
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/agent/lease/rollback", map[string]any{"leaseId": strings.TrimSpace(leaseID)}, &res, nil)
	return res, err
}

// DevicesParams specifies actions on macOS LAN Gateway connected devices.
type DevicesParams struct {
	Action    string `json:"action"` // list | set | delete | disconnect
	ID        string `json:"id,omitempty"`
	IP        string `json:"ip,omitempty"`
	MAC       string `json:"mac,omitempty"`
	Name      string `json:"name,omitempty"`
	Icon      string `json:"icon,omitempty"`
	Policy    string `json:"policy,omitempty"`
	HasPolicy bool   `json:"hasPolicy,omitempty"`
	Note      string `json:"note,omitempty"`
	VerifyURL string `json:"verifyUrl,omitempty"`
}

// ManageDevices inspects and manages LAN client devices routed through macOS Gateway Mode.
func (c *Client) ManageDevices(ctx context.Context, p DevicesParams) (map[string]any, error) {
	if c.kind == TargetDocker {
		return nil, errors.New("Docker 网关设备管理请使用 Web 控制台或 /api/device-aliases 接口；egressctl devices 用于 macOS 网关模式")
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "list"
	}
	reqOpts := &RequestOptions{VerifyURL: p.VerifyURL}

	switch action {
	case "list":
		var res map[string]any
		err := c.doJSON(ctx, http.MethodGet, "/api/v1/gateway/devices", nil, &res, nil)
		return res, err

	case "set", "update", "add":
		selector := strings.TrimSpace(p.ID)
		if selector == "" {
			selector = strings.TrimSpace(p.IP)
		}
		if selector == "" {
			selector = strings.TrimSpace(p.MAC)
		}
		if selector == "" {
			return nil, errors.New("set 需要提供 --id、--ip 或 --mac")
		}
		// Fetch current device record so omitted fields (such as policy or name) are preserved.
		var snap map[string]any
		_ = c.doJSON(ctx, http.MethodGet, "/api/v1/gateway/devices", nil, &snap, nil)
		body := map[string]any{
			"id":   strings.TrimSpace(p.ID),
			"ip":   strings.TrimSpace(p.IP),
			"mac":  strings.TrimSpace(p.MAC),
			"name": strings.TrimSpace(p.Name),
			"icon": strings.TrimSpace(p.Icon),
			"note": strings.TrimSpace(p.Note),
		}
		if devs, ok := snap["devices"].([]any); ok {
			for _, item := range devs {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				idStr := strings.TrimSpace(fmt.Sprint(m["id"]))
				ipStr := strings.TrimSpace(fmt.Sprint(m["ip"]))
				macStr := strings.TrimSpace(fmt.Sprint(m["mac"]))
				if strings.EqualFold(selector, idStr) || selector == ipStr || (macStr != "" && strings.EqualFold(selector, macStr)) {
					if body["ip"] == "" {
						body["ip"] = ipStr
					}
					if body["mac"] == "" {
						body["mac"] = macStr
					}
					if body["name"] == "" {
						if alias, _ := m["alias"].(string); alias != "" {
							body["name"] = alias
						}
					}
					if body["icon"] == "" {
						if ic, _ := m["icon"].(string); ic != "" {
							body["icon"] = ic
						}
					}
					if body["note"] == "" {
						if nt, _ := m["note"].(string); nt != "" {
							body["note"] = nt
						}
					}
					if !p.HasPolicy {
						if pol, _ := m["policy"].(string); pol != "" {
							body["policy"] = pol
						}
					}
					break
				}
			}
		}
		if p.HasPolicy {
			body["policy"] = strings.TrimSpace(p.Policy)
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPut, "/api/v1/gateway/devices/"+url.PathEscape(selector), body, &res, reqOpts)
		return res, err

	case "delete", "remove":
		selector := strings.TrimSpace(p.ID)
		if selector == "" {
			selector = strings.TrimSpace(p.IP)
		}
		if selector == "" {
			return nil, errors.New("delete 需要提供 --id 或 --ip")
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodDelete, "/api/v1/gateway/devices/"+url.PathEscape(selector), nil, &res, reqOpts)
		return res, err

	case "disconnect", "kick":
		selector := strings.TrimSpace(p.ID)
		if selector == "" {
			selector = strings.TrimSpace(p.IP)
		}
		if selector == "" {
			return nil, errors.New("disconnect 需要提供 --id 或 --ip")
		}
		var res map[string]any
		err := c.doJSON(ctx, http.MethodPost, "/api/v1/gateway/devices/"+url.PathEscape(selector)+"/disconnect", map[string]any{}, &res, nil)
		return res, err

	default:
		return nil, fmt.Errorf("未知的 devices action %q（支持：list, set, delete, disconnect）", p.Action)
	}
}

func jsonContainsFold(v any, lowerNeedle string) bool {
	if lowerNeedle == "" {
		return true
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(raw)), lowerNeedle)
}

func compactConnectionView(m map[string]any) map[string]any {
	out := map[string]any{
		"id":       m["id"],
		"rule":     m["rule"],
		"chains":   m["chains"],
		"upload":   m["upload"],
		"download": m["download"],
		"start":    m["start"],
	}
	if rp, ok := m["rulePayload"]; ok && rp != "" {
		out["rulePayload"] = rp
	}
	if meta, ok := m["metadata"].(map[string]any); ok {
		out["host"] = meta["host"]
		out["destinationIP"] = meta["destinationIP"]
		out["destinationPort"] = meta["destinationPort"]
		out["network"] = meta["network"]
		if proc, ok := meta["process"]; ok && proc != "" {
			out["process"] = proc
		}
	} else {
		for _, k := range []string{"host", "destination", "device", "service", "network"} {
			if val, ok := m[k]; ok && val != nil && val != "" {
				out[k] = val
			}
		}
	}
	return out
}

func compactMacOSProxyGroups(proxiesMap map[string]any) []map[string]any {
	if len(proxiesMap) == 0 {
		return []map[string]any{}
	}
	latestDelay := func(node map[string]any) any {
		hist, _ := node["history"].([]any)
		if len(hist) == 0 {
			return nil
		}
		last, _ := hist[len(hist)-1].(map[string]any)
		if last == nil {
			return nil
		}
		return last["delay"]
	}

	names := make([]string, 0, len(proxiesMap))
	for name := range proxiesMap {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]map[string]any, 0)
	for _, name := range names {
		item, ok := proxiesMap[name].(map[string]any)
		if !ok {
			continue
		}
		all, ok := item["all"].([]any)
		if !ok || len(all) == 0 {
			continue
		}
		candidates := make([]map[string]any, 0, len(all))
		for _, cand := range all {
			cname := fmt.Sprint(cand)
			entry := map[string]any{"name": cname}
			if cnode, ok := proxiesMap[cname].(map[string]any); ok {
				if d := latestDelay(cnode); d != nil {
					entry["delay"] = d
				}
			}
			candidates = append(candidates, entry)
		}
		groupView := map[string]any{
			"name":           name,
			"type":           item["type"],
			"now":            item["now"],
			"candidateCount": len(all),
		}
		if d := latestDelay(item); d != nil {
			groupView["delay"] = d
		}
		if len(candidates) <= 24 {
			groupView["candidates"] = candidates
		} else {
			groupView["candidates"] = candidates[:24]
			groupView["truncatedCandidates"] = len(candidates) - 24
		}
		out = append(out, groupView)
	}
	return out
}
