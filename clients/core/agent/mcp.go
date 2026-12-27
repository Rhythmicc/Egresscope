package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Rhythmicc/Egresscope/clients/core/service"
)

const defaultMCPProtocolVersion = "2024-11-05"

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// MCPTools returns the 6 high-cohesion semantic tools exposed by Egresscope's slim MCP server.
func MCPTools() []mcpToolDef {
	return []mcpToolDef{
		{
			Name:        "egresscope_get_overview",
			Description: "Get Egresscope operational status, active subscriptions, egress IP/ASN, service probes, rule counts, Smart Bandit summary, Tailscale mesh state, and Agent safety policy.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "egresscope_diagnose_target",
			Description: "One-shot troubleshooting for an app, domain, keyword, or Tailscale peer IP (e.g. 'codex', 'api.anthropic.com', '100.64.0.7'). Correlates active connections, matched rules, Smart Bandit telemetry, logs, and optional live probes.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target": map[string]any{"type": "string", "description": "Domain, process/app keyword, or Tailscale peer IP/name to inspect."},
					"probe":  map[string]any{"type": "boolean", "description": "Run live egress/service reachability probes (and Tailscale ping for peer targets)."},
				},
				"required": []string{"target"},
			},
		},
		{
			Name:        "egresscope_manage_egress",
			Description: "List strategy groups and delays, switch proxy group selection, test latency, switch outbound mode (rule/global/direct/restart), reset Smart Bandit stats, or close stuck connections.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":    map[string]any{"type": "string", "enum": []string{"list", "select", "mode", "test_delay", "reset_smart", "close_connections"}},
					"group":     map[string]any{"type": "string", "description": "Proxy group name (for select, test_delay, reset_smart)."},
					"target":    map[string]any{"type": "string", "description": "Target proxy/sub-group name (for select or single-node test_delay)."},
					"mode":      map[string]any{"type": "string", "description": "For action=mode on macOS: rule | global | direct | start | restart | stop."},
					"filter":    map[string]any{"type": "string", "description": "For close_connections: close only connections matching this domain/process keyword."},
					"verifyUrl": map[string]any{"type": "string", "description": "Optional HTTPS URL verified after mutation before committing (auto-rolls back on failure)."},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "egresscope_manage_rules",
			Description: "List, add, update, move, or delete custom split-tunneling rules, or toggle/repoint existing rule-sets with automatic post-apply connectivity rollback.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":    map[string]any{"type": "string", "enum": []string{"list", "add", "update", "delete", "move", "update_set", "refresh_sets"}},
					"id":        map[string]any{"type": "string", "description": "Custom rule ID (cr-...) or rule-set ID (rs-...)."},
					"content":   map[string]any{"type": "string", "description": "Full Clash rule expression (e.g. 'DOMAIN-SUFFIX,openai.com,🇺🇸 美国智能')."},
					"ruleType":  map[string]any{"type": "string", "description": "Rule type when building structured rules (DOMAIN-SUFFIX, DOMAIN, DOMAIN-KEYWORD, IP-CIDR, PROCESS-NAME, etc.)."},
					"matcher":   map[string]any{"type": "string", "description": "Domain, CIDR, or process name when using ruleType."},
					"policy":    map[string]any{"type": "string", "description": "Target policy from availablePolicies (e.g. 'DIRECT', 'REJECT', or a region/strategy group)."},
					"placement": map[string]any{"type": "string", "enum": []string{"before", "after"}, "description": "Place custom rule before (higher priority) or after rule-sets."},
					"enabled":   map[string]any{"type": "boolean"},
					"direction": map[string]any{"type": "string", "enum": []string{"up", "down"}},
					"note":      map[string]any{"type": "string"},
					"verifyUrl": map[string]any{"type": "string", "description": "Optional HTTPS URL to probe after applying rules to prevent self-disconnection."},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "egresscope_manage_subscriptions",
			Description: "List redacted subscriptions/combos, toggle or combine active subscriptions in the hybrid node pool, refresh nodes, or add a subscription.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":    map[string]any{"type": "string", "enum": []string{"list", "set_active", "toggle", "refresh", "add", "delete"}},
					"id":        map[string]any{"type": "string", "description": "Subscription ID."},
					"ids":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Active subscription IDs for hybrid multi-subscription mode."},
					"enabled":   map[string]any{"type": "boolean"},
					"name":      map[string]any{"type": "string"},
					"url":       map[string]any{"type": "string"},
					"verifyUrl": map[string]any{"type": "string"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "egresscope_manage_tailscale",
			Description: "Inspect macOS embedded Tailscale mesh peers, ping peers, configure global Tailscale upstream proxy or exit node, or enable Tailscale.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":   map[string]any{"type": "string", "enum": []string{"status", "ping", "set_upstream", "set_exit_node", "enable", "disable", "logout"}},
					"target":   map[string]any{"type": "string", "description": "Peer Tailscale IP or hostname for ping."},
					"upstream": map[string]any{"type": "string", "description": "Upstream proxy group name or 'DIRECT' for Tailscale DERP/control traffic."},
					"exitNode": map[string]any{"type": "string", "description": "Exit node peer ID/IP, or empty string to clear."},
				},
				"required": []string{"action"},
			},
		},
	}
}

// ServeMCP runs a zero-dependency stdio MCP server over r and w.
// It resolves the target client lazily on each tool call so starting the MCP server succeeds
// even before Egresscope.app is launched, and automatically picks up daemon restarts / token rotations.
func ServeMCP(ctx context.Context, opts Options, r io.Reader, w io.Writer) error {
	br := bufio.NewReader(r)
	useContentLength := false

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		msgBytes, framed, err := readRPCFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if len(bytes.TrimSpace(msgBytes)) == 0 {
			continue
		}
		if framed {
			useContentLength = true
		}

		var req rpcRequest
		if err := json.Unmarshal(msgBytes, &req); err != nil {
			_ = writeRPCFrame(w, useContentLength, rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}

		// Notifications carry no ID and expect no response.
		if len(req.ID) == 0 || string(req.ID) == "null" && strings.HasPrefix(req.Method, "notifications/") {
			continue
		}

		resp := handleMCPRequest(ctx, opts, req)
		if err := writeRPCFrame(w, useContentLength, resp); err != nil {
			return err
		}
	}
}

func handleMCPRequest(ctx context.Context, opts Options, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		protoVer := defaultMCPProtocolVersion
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &initParams) == nil {
			switch initParams.ProtocolVersion {
			case "2024-11-05", "2025-03-26", "2025-06-18":
				protoVer = initParams.ProtocolVersion
			}
		}
		ver := service.DaemonVersion
		if ver == "" {
			ver = "0.2.3"
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protoVer,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "egresscope",
					"version": ver,
				},
				"instructions": "Egresscope network proxy, online Smart Bandit routing, multi-subscription pool, and Tailscale mesh controller. All secret tokens/URLs are redacted, high-risk actions are gated by user Settings, and routing changes auto-rollback if connectivity breaks.",
			},
		}

	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": MCPTools(),
			},
		}

	case "resources/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"resources": []any{}},
		}

	case "prompts/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"prompts": []any{}},
		}

	case "tools/call":
		var callParams struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &callParams); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()},
			}
		}
		payload, isKnown, callErr := dispatchMCPTool(ctx, opts, callParams.Name, callParams.Arguments)
		if !isKnown {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32601, Message: "unknown tool: " + callParams.Name},
			}
		}
		if callErr != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]any{
						{"type": "text", "text": callErr.Error()},
					},
				},
			}
		}
		formatted, _ := json.MarshalIndent(payload, "", "  ")
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"isError": false,
				"content": []map[string]any{
					{"type": "text", "text": string(formatted)},
				},
			},
		}

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func dispatchMCPTool(ctx context.Context, opts Options, name string, rawArgs json.RawMessage) (map[string]any, bool, error) {
	switch name {
	case "egresscope_get_overview",
		"egresscope_diagnose_target",
		"egresscope_manage_egress",
		"egresscope_manage_rules",
		"egresscope_manage_subscriptions",
		"egresscope_manage_tailscale":
	default:
		return nil, false, nil
	}

	client, err := NewClient(opts)
	if err != nil {
		return nil, true, err
	}

	if len(bytes.TrimSpace(rawArgs)) == 0 {
		rawArgs = json.RawMessage("{}")
	}

	switch name {
	case "egresscope_get_overview":
		res, err := client.GetOverview(ctx)
		return res, true, err

	case "egresscope_diagnose_target":
		var p DiagnoseParams
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return nil, true, err
		}
		res, err := client.DiagnoseTarget(ctx, p)
		return res, true, err

	case "egresscope_manage_egress":
		var p EgressParams
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return nil, true, err
		}
		res, err := client.ManageEgress(ctx, p)
		return res, true, err

	case "egresscope_manage_rules":
		var p RulesParams
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return nil, true, err
		}
		res, err := client.ManageRules(ctx, p)
		return res, true, err

	case "egresscope_manage_subscriptions":
		var p SubscriptionsParams
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return nil, true, err
		}
		res, err := client.ManageSubscriptions(ctx, p)
		return res, true, err

	case "egresscope_manage_tailscale":
		var p TailscaleParams
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return nil, true, err
		}
		res, err := client.ManageTailscale(ctx, p)
		return res, true, err
	}

	return nil, false, nil
}

// readRPCFrame auto-detects either newline-delimited JSON-RPC (standard MCP stdio)
// or LSP-style Content-Length framed JSON-RPC.
func readRPCFrame(br *bufio.Reader) ([]byte, bool, error) {
	for {
		b, err := br.Peek(1)
		if err != nil {
			return nil, false, err
		}
		if b[0] == ' ' || b[0] == '\t' || b[0] == '\r' || b[0] == '\n' {
			_, _ = br.ReadByte()
			continue
		}
		if b[0] == '{' || b[0] == '[' {
			line, err := br.ReadBytes('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, false, err
			}
			return bytes.TrimSpace(line), false, nil
		}

		// Header-framed message (e.g. Content-Length: N\r\n\r\n{...})
		contentLen := -1
		for {
			hdrLine, err := br.ReadString('\n')
			if err != nil {
				return nil, true, err
			}
			trimmed := strings.TrimRight(hdrLine, "\r\n")
			if trimmed == "" {
				break
			}
			if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
				k := strings.ToLower(strings.TrimSpace(trimmed[:idx]))
				v := strings.TrimSpace(trimmed[idx+1:])
				if k == "content-length" {
					n, err := strconv.Atoi(v)
					if err != nil || n < 0 || n > (16<<20) {
						return nil, true, fmt.Errorf("invalid Content-Length %q", v)
					}
					contentLen = n
				}
			}
		}
		if contentLen < 0 {
			return nil, true, errors.New("missing Content-Length header")
		}
		buf := make([]byte, contentLen)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, true, err
		}
		return buf, true, nil
	}
}

func writeRPCFrame(w io.Writer, useContentLength bool, resp rpcResponse) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	if useContentLength {
		header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(raw))
		if _, err := io.WriteString(w, header); err != nil {
			return err
		}
		_, err = w.Write(raw)
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}
