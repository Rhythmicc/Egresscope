package core

import (
	"context"
	"net/netip"
	"strings"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
)

// TraceRequest aliases mihomoengine.TraceRequest for core/api callers.
type TraceRequest = mihomoengine.TraceRequest

// TraceStep aliases mihomoengine.TraceStep for core/api callers.
type TraceStep = mihomoengine.TraceStep

// TraceResult aliases mihomoengine.TraceResult for core/api callers.
type TraceResult = mihomoengine.TraceResult

// TraceRoute runs a side-effect-free dry-run DNS and rule trace for the requested target.
// Uses the live embedded Mihomo engine when available, with a static config fallback when stopped.
func (m *Manager) TraceRoute(ctx context.Context, req TraceRequest) (TraceResult, error) {
	var magicSuffix string
	var lookupMagic func(host string) string
	if m.ts != nil {
		magicSuffix = m.ts.MagicDNSSuffix()
		lookupMagic = func(host string) string {
			target := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
			st := m.ts.Status()
			if st.Self != nil && strings.ToLower(strings.TrimSuffix(st.Self.DNSName, ".")) == target && len(st.Self.Addrs) > 0 {
				return st.Self.Addrs[0]
			}
			for _, p := range st.Peers {
				if strings.ToLower(strings.TrimSuffix(p.DNSName, ".")) == target && len(p.Addrs) > 0 {
					return p.Addrs[0]
				}
			}
			return ""
		}
	}

	m.mu.Lock()
	emb := m.embedded
	running := m.running
	m.mu.Unlock()

	if running {
		if tracer, ok := emb.(interface {
			TraceRoute(context.Context, mihomoengine.TraceRequest, string, func(string) string) (mihomoengine.TraceResult, error)
		}); ok {
			return tracer.TraceRoute(ctx, req, magicSuffix, lookupMagic)
		}
	}

	return m.traceRouteStaticFallback(req, magicSuffix, lookupMagic)
}

func (m *Manager) traceRouteStaticFallback(req TraceRequest, magicSuffix string, lookupMagic func(string) string) (TraceResult, error) {
	host, port, isIP, err := mihomoengine.ParseTraceTarget(req.Target, req.Port)
	if err != nil {
		return TraceResult{}, err
	}
	netName := strings.ToLower(strings.TrimSpace(req.Network))
	if netName != "udp" {
		netName = "tcp"
	}
	st := m.store.GetState()
	res := TraceResult{
		Target:     strings.TrimSpace(req.Target),
		Host:       host,
		Network:    netName,
		Port:       port,
		SourceIP:   strings.TrimSpace(req.SourceIP),
		Process:    strings.TrimSpace(req.Process),
		TunnelMode: st.Settings.Mode,
		Chains:     []string{},
		Steps:      []TraceStep{},
	}
	if isIP {
		res.ResolvedIP = host
		res.DNSMode = "ip-literal"
		res.Steps = append(res.Steps, TraceStep{Stage: "dns", Detail: "输入为 IP 字面量", Result: host})
	} else if strings.HasSuffix(host, ".ts.net") || (magicSuffix != "" && strings.HasSuffix(host, "."+strings.ToLower(magicSuffix))) {
		res.DNSMode = "tailscale-magicdns"
		if lookupMagic != nil {
			res.ResolvedIP = lookupMagic(host)
		}
		res.Steps = append(res.Steps, TraceStep{Stage: "dns", Detail: "命中 Tailscale MagicDNS", Result: res.ResolvedIP})
	} else if config.IsFakeIPBypassedHost(host) {
		res.DNSMode = "fake-ip-bypass"
		res.Steps = append(res.Steps, TraceStep{Stage: "dns", Detail: "命中 fake-ip-filter", Result: "fake-ip-bypass"})
	} else {
		res.DNSMode = "fake-ip"
		res.Steps = append(res.Steps, TraceStep{Stage: "dns", Detail: "Fake-IP 模式（静态评估）", Result: "fake-ip"})
	}

	if st.Settings.Mode == "direct" {
		res.MatchedRule = "DIRECT"
		res.RuleType = "MODE"
		res.Policy = "DIRECT"
	} else if st.Settings.Mode == "global" {
		res.MatchedRule = "GLOBAL"
		res.RuleType = "MODE"
		res.Policy = "GLOBAL"
	} else {
		// Check device policy overrides first.
		if res.SourceIP != "" {
			if srcAddr, perr := netip.ParseAddr(res.SourceIP); perr == nil {
				srcStr := srcAddr.Unmap().String()
				for _, dev := range st.Devices {
					if dev.IP == srcStr && strings.TrimSpace(dev.Policy) != "" {
						res.RuleIndex = 1
						res.RulesChecked = 1
						res.RuleType = "SRC-IP-CIDR"
						res.RulePayload = srcStr + "/32"
						res.Policy = dev.Policy
						res.MatchedRule = "SRC-IP-CIDR," + srcStr + "/32," + dev.Policy
						break
					}
				}
			}
		}
		// Match enabled custom rules.
		if res.Policy == "" {
			for i, cr := range st.Rules.CustomRules {
				if !cr.Enabled {
					continue
				}
				parsed := config.ParseRuleContent(cr.Content)
				if !parsed.Valid {
					continue
				}
				res.RulesChecked = i + 1
				if matchStaticRule(parsed, host, isIP, res.Process) {
					res.RuleIndex = i + 1
					res.RuleType = parsed.Type
					res.RulePayload = parsed.Payload
					res.Policy = parsed.Policy
					res.MatchedRule = cr.Content
					break
				}
			}
		}
		if res.Policy == "" {
			res.RuleType = "FALLBACK"
			res.Policy = config.FinalPolicy
			res.MatchedRule = "MATCH," + config.FinalPolicy
		}
	}
	res.Chains = []string{res.Policy}
	res.FinalOutbound = res.Policy
	res.SupportUDP = res.Policy == "DIRECT"
	res.Steps = append(res.Steps,
		TraceStep{Stage: "rule", Detail: res.MatchedRule, Result: res.Policy},
		TraceStep{Stage: "outbound", Detail: res.Policy + "（核心未运行，仅静态规则评估）", Result: res.FinalOutbound},
	)
	return res, nil
}

func matchStaticRule(r config.ParsedRule, host string, isIP bool, proc string) bool {
	payload := strings.ToLower(strings.TrimSpace(r.Payload))
	switch r.Type {
	case "DOMAIN":
		return !isIP && host == payload
	case "DOMAIN-SUFFIX":
		return !isIP && (host == payload || strings.HasSuffix(host, "."+payload))
	case "DOMAIN-KEYWORD":
		return !isIP && strings.Contains(host, payload)
	case "PROCESS-NAME":
		return proc != "" && strings.EqualFold(proc, strings.TrimSpace(r.Payload))
	case "IP-CIDR", "IP-CIDR6":
		if !isIP {
			return false
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return false
		}
		pfx, err := netip.ParsePrefix(strings.TrimSpace(r.Payload))
		if err != nil {
			return false
		}
		return pfx.Contains(ip.Unmap())
	default:
		return false
	}
}
