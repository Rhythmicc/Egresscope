package mihomoengine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/config"

	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel"
)

// TraceRequest describes a dry-run DNS and rule evaluation query.
type TraceRequest struct {
	Target   string `json:"target"`
	Network  string `json:"network,omitempty"` // "tcp" (default) or "udp"
	Port     int    `json:"port,omitempty"`
	SourceIP string `json:"sourceIp,omitempty"`
	Process  string `json:"process,omitempty"`
}

// TraceStep captures one stage in the dry-run routing trace.
type TraceStep struct {
	Stage  string `json:"stage"`
	Detail string `json:"detail"`
	Result string `json:"result"`
}

// TraceResult summarizes the simulated DNS decision, matched rule, and unwrapped outbound chain
// without opening any external proxy connection or mutating Smart Bandit counters.
type TraceResult struct {
	Target        string      `json:"target"`
	Host          string      `json:"host"`
	ResolvedIP    string      `json:"resolvedIp,omitempty"`
	DNSMode       string      `json:"dnsMode"`
	Network       string      `json:"network"`
	Port          int         `json:"port"`
	SourceIP      string      `json:"sourceIp,omitempty"`
	Process       string      `json:"process,omitempty"`
	TunnelMode    string      `json:"tunnelMode"`
	MatchedRule   string      `json:"matchedRule"`
	RuleType      string      `json:"ruleType"`
	RulePayload   string      `json:"rulePayload,omitempty"`
	RuleIndex     int         `json:"ruleIndex"`
	RulesChecked  int         `json:"rulesChecked"`
	Policy        string      `json:"policy"`
	Chains        []string    `json:"chains"`
	FinalOutbound string      `json:"finalOutbound"`
	OutboundType  string      `json:"outboundType,omitempty"`
	SupportUDP    bool        `json:"supportUdp"`
	Steps         []TraceStep `json:"steps"`
}

// ParseTraceTarget normalizes a URL, host:port, IP literal, or bare hostname into (host, port, isIP).
func ParseTraceTarget(raw string, defaultPort int) (host string, port int, isIP bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", 0, false, errors.New("目标地址不能为空")
	}
	port = defaultPort
	if port <= 0 || port > 65535 {
		port = 443
	}

	if strings.Contains(trimmed, "://") {
		u, uerr := url.Parse(trimmed)
		if uerr != nil || strings.TrimSpace(u.Hostname()) == "" {
			return "", 0, false, fmt.Errorf("无效的目标 URL：%q", raw)
		}
		host = strings.TrimSpace(u.Hostname())
		if p := u.Port(); p != "" {
			if pv, perr := strconv.Atoi(p); perr == nil && pv >= 1 && pv <= 65535 {
				port = pv
			}
		} else if strings.EqualFold(u.Scheme, "http") {
			port = 80
		}
	} else if ip, iperr := netip.ParseAddr(strings.Trim(trimmed, "[]")); iperr == nil {
		return ip.Unmap().String(), port, true, nil
	} else if h, p, serr := net.SplitHostPort(trimmed); serr == nil {
		host = strings.TrimSpace(h)
		if pv, perr := strconv.Atoi(p); perr == nil && pv >= 1 && pv <= 65535 {
			port = pv
		}
	} else {
		host = trimmed
		if idx := strings.IndexByte(host, '/'); idx >= 0 {
			host = host[:idx]
		}
	}

	host = strings.TrimSuffix(strings.Trim(strings.TrimSpace(host), "[]"), ".")
	if host == "" {
		return "", 0, false, fmt.Errorf("无法解析目标主机：%q", raw)
	}
	if ip, iperr := netip.ParseAddr(host); iperr == nil {
		return ip.Unmap().String(), port, true, nil
	}
	return strings.ToLower(host), port, false, nil
}

// TraceRoute performs an in-memory dry-run DNS & rule walk against the live embedded Mihomo tunnel.
func (e *Engine) TraceRoute(ctx context.Context, req TraceRequest, magicDNSSuffix string, lookupMagicIP func(host string) string) (TraceResult, error) {
	host, port, isIP, err := ParseTraceTarget(req.Target, req.Port)
	if err != nil {
		return TraceResult{}, err
	}
	networkName := strings.ToLower(strings.TrimSpace(req.Network))
	if networkName != "udp" {
		networkName = "tcp"
	}
	cNet := C.TCP
	if networkName == "udp" {
		cNet = C.UDP
	}

	md := &C.Metadata{
		NetWork: cNet,
		DstPort: uint16(port),
		Process: strings.TrimSpace(req.Process),
	}
	if src := strings.TrimSpace(req.SourceIP); src != "" {
		srcAddr, perr := netip.ParseAddr(src)
		if perr != nil {
			return TraceResult{}, fmt.Errorf("无效的源 IP：%q", src)
		}
		md.SrcIP = srcAddr.Unmap()
	}

	res := TraceResult{
		Target:     strings.TrimSpace(req.Target),
		Host:       host,
		Network:    networkName,
		Port:       port,
		SourceIP:   strings.TrimSpace(req.SourceIP),
		Process:    md.Process,
		TunnelMode: strings.ToLower(tunnel.Mode().String()),
		Chains:     []string{},
		Steps:      []TraceStep{},
	}

	if isIP {
		addr, _ := netip.ParseAddr(host)
		addr = addr.Unmap()
		md.DstIP = addr
		res.ResolvedIP = addr.String()
		res.DNSMode = "ip-literal"
		res.Steps = append(res.Steps, TraceStep{
			Stage:  "dns",
			Detail: "输入为 IP 字面量，跳过域名解析",
			Result: addr.String(),
		})
	} else {
		md.Host = host
		suffix := strings.ToLower(strings.Trim(strings.TrimSpace(magicDNSSuffix), "."))
		isMagic := strings.HasSuffix(host, ".ts.net") || (suffix != "" && strings.HasSuffix(host, "."+suffix))
		switch {
		case isMagic:
			res.DNSMode = "tailscale-magicdns"
			if lookupMagicIP != nil {
				if ip := strings.TrimSpace(lookupMagicIP(host)); ip != "" {
					res.ResolvedIP = ip
					if addr, perr := netip.ParseAddr(ip); perr == nil {
						md.DstIP = addr.Unmap()
					}
				}
			}
			resultText := "MagicDNS"
			if res.ResolvedIP != "" {
				resultText = res.ResolvedIP
			}
			res.Steps = append(res.Steps, TraceStep{
				Stage:  "dns",
				Detail: "命中 Tailscale MagicDNS 后缀",
				Result: resultText,
			})
		case resolver.FakeIPEnabled():
			if config.IsFakeIPBypassedHost(host) {
				res.DNSMode = "fake-ip-bypass"
				res.Steps = append(res.Steps, TraceStep{
					Stage:  "dns",
					Detail: "命中 fake-ip-filter，使用直连真实 DNS 解析",
					Result: "fake-ip-bypass",
				})
			} else {
				res.DNSMode = "fake-ip"
				res.Steps = append(res.Steps, TraceStep{
					Stage:  "dns",
					Detail: "分配 Fake-IP 并在匹配阶段保留域名上下文",
					Result: "fake-ip",
				})
			}
		default:
			res.DNSMode = "normal"
			res.Steps = append(res.Steps, TraceStep{
				Stage:  "dns",
				Detail: "常规 DNS 解析模式",
				Result: "normal",
			})
		}
	}

	// Simulate Rule evaluation without touching Smart Bandit counters.
	mode := tunnel.Mode()
	switch mode {
	case tunnel.Global:
		res.MatchedRule = "GLOBAL"
		res.RuleType = "MODE"
		res.Policy = "GLOBAL"
		res.Steps = append(res.Steps, TraceStep{
			Stage:  "rule",
			Detail: "当前处于全局模式",
			Result: "GLOBAL",
		})
	case tunnel.Direct:
		res.MatchedRule = "DIRECT"
		res.RuleType = "MODE"
		res.Policy = "DIRECT"
		res.Steps = append(res.Steps, TraceStep{
			Stage:  "rule",
			Detail: "当前处于直连模式",
			Result: "DIRECT",
		})
	default:
		rules := tunnel.Rules()
		resolveAttempted := false
		helper := C.RuleMatchHelper{
			ResolveIP: func() {
				if resolveAttempted || md.DstIP.IsValid() || md.Host == "" {
					return
				}
				resolveAttempted = true
				rCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				defer cancel()
				if ip, rerr := resolver.ResolveIPv4(rCtx, md.Host); rerr == nil && ip.IsValid() {
					md.DstIP = ip.Unmap()
					res.ResolvedIP = md.DstIP.String()
					res.Steps = append(res.Steps, TraceStep{
						Stage:  "dns-resolve",
						Detail: "IP/GeoIP 规则触发真实 DNS 解析",
						Result: res.ResolvedIP,
					})
				}
			},
			FindProcess: func() {},
		}
		for i, rule := range rules {
			res.RulesChecked = i + 1
			matched, adapterName := rule.Match(md, helper)
			if !matched {
				continue
			}
			res.RuleIndex = i + 1
			res.RuleType = rule.RuleType().String()
			res.RulePayload = rule.Payload()
			res.Policy = adapterName
			if res.Policy == "" {
				res.Policy = rule.Adapter()
			}
			if res.RulePayload != "" {
				res.MatchedRule = fmt.Sprintf("%s,%s,%s", res.RuleType, res.RulePayload, res.Policy)
			} else {
				res.MatchedRule = fmt.Sprintf("%s,%s", res.RuleType, res.Policy)
			}
			res.Steps = append(res.Steps, TraceStep{
				Stage:  "rule",
				Detail: fmt.Sprintf("第 %d 条规则命中：%s", res.RuleIndex, res.MatchedRule),
				Result: res.Policy,
			})
			break
		}
		if res.Policy == "" {
			res.Policy = "DIRECT"
			res.RuleType = "FALLBACK"
			res.MatchedRule = "MATCH,DIRECT"
			res.Steps = append(res.Steps, TraceStep{
				Stage:  "rule",
				Detail: "未命中任何规则，回退至 DIRECT",
				Result: "DIRECT",
			})
		}
	}

	// Unwrap outbound chain with touch=false so dry-run tracing is completely side-effect free.
	proxies := tunnel.Proxies()
	if p := proxies[res.Policy]; p != nil {
		cur := p
		seen := make(map[string]bool)
		for depth := 0; depth < 12 && cur != nil; depth++ {
			name := cur.Name()
			if seen[name] {
				break
			}
			seen[name] = true
			res.Chains = append(res.Chains, name)
			res.FinalOutbound = name
			res.OutboundType = cur.Type().String()
			res.SupportUDP = cur.SupportUDP()
			next := cur.Unwrap(md, false)
			if next == nil || next.Name() == name {
				break
			}
			cur = next
		}
	} else {
		res.Chains = []string{res.Policy}
		res.FinalOutbound = res.Policy
		res.SupportUDP = res.Policy == "DIRECT"
	}

	res.Steps = append(res.Steps, TraceStep{
		Stage:  "outbound",
		Detail: strings.Join(res.Chains, " › "),
		Result: res.FinalOutbound,
	})
	return res, nil
}
