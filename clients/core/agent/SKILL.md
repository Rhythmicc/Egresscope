---
name: egresscope
description: >-
  Inspect, diagnose, and configure the Egresscope network proxy, online Smart
  Bandit routing, multi-subscription node pool, custom split-tunneling rules, and
  Tailscale mesh on macOS Desktop or remote Docker Gateway via the `egressctl`
  CLI. Use whenever the user asks to check proxy/VPN status, troubleshoot why an
  app/domain/CLI (e.g. Codex, Claude, Gemini, GitHub, TikTok, Tailscale peer) is
  slow or reconnecting, add/modify routing rules, switch proxy regions or nodes,
  test latency, manage subscriptions, or ping/configure Tailscale.
---

# Egresscope Agent Control (`egressctl`)

Operate Egresscope safely with structured JSON output, automatic secret redaction, tiered permissions, and **post-mutation anti-lockout auto-rollback** (preventing bad routing edits from severing your own LLM or remote network connection).

## 1. Binary & Target Selection

Resolve `egressctl` in order:
1. `egressctl` (installed in `~/.local/bin/egressctl` via Egresscope Settings -> **AI Agent 接入**)
2. `/Applications/Egresscope.app/Contents/MacOS/egresscoped ctl`

By default, `egressctl` auto-discovers the local running **macOS Egresscope App** (`runtime.json`).
To manage a **remote Docker Gateway** (e.g. NAS `https://proxy.example.com`) instead, pass `--gateway <url> --token <ega_...>` (or export `EGRESSCOPE_GATEWAY_URL` and `EGRESSCOPE_AGENT_TOKEN`).

All commands return structured JSON on `stdout`.

## 2. Core Workflows (Prefer High-Cohesion Commands)

### A. Quick Status & Health Overview
```bash
egressctl overview
```
Returns active target (`macos` or `docker`), proxy/TUN/SystemProxy takeover status, active hybrid subscriptions, egress IP/country/ASN, service reachability probes, rule counts, Smart Bandit decision metrics, Tailscale mesh status, and active Agent permission policy.

### B. One-Shot Troubleshooting ("Why is X slow / reconnecting / blocked?")
```bash
egressctl diagnose --target codex --probe
egressctl diagnose --target api.anthropic.com --probe
egressctl diagnose --target 100.64.0.7 --probe
```
Correlates in one call:
- Live matching connections (process, host, matched rule, proxy chain, traffic),
- Matching custom rules & enabled rule-sets + `availablePolicies`,
- Smart Bandit per-site telemetry (TTFB, failure rate, city anchor),
- Recent warning/error logs or gateway events,
- Live egress/service probes (and Tailscale peer ping when target is a Tailnet IP/peer).

### C. Manage Split-Tunneling Rules (with Anti-Lockout Verification)
1. Check existing rules and exact `availablePolicies` names first (note: top-level region groups like `"🇺🇸 美国"` automatically route through `"🇺🇸 美国智能"` by default):
   ```bash
   egressctl rules list
   ```
2. Add, update, reorder, or delete custom rules (always pass `--verify-url` if modifying routes that could affect your current API endpoint):
   ```bash
   # Structured add (automatically reloads Mihomo and rolls back if connectivity breaks)
   egressctl rules add --type DOMAIN-SUFFIX --matcher openai.com --policy "🇺🇸 美国" --placement before --note "OpenAI route" --verify-url https://api.openai.com

   # Or raw Clash rule expression
   egressctl rules add --content "PROCESS-NAME,Codex,🇺🇸 美国" --placement before --note "Codex CLI"

   # Toggle / update / move / delete custom rule
   egressctl rules update --id cr-xxxxxx --enabled=false
   egressctl rules move --id cr-xxxxxx --direction up
   egressctl rules delete --id cr-xxxxxx

   # Toggle or repoint an existing rule-set, or refresh rule providers
   egressctl rules update-set --id v2-ai --policy "🇺🇸 美国" --enabled=true
   egressctl rules refresh-sets
   ```
3. After changing a rule for a sticky long-lived app (e.g. WebSocket/HTTP2 reconnecting CLI), close its old connections so it immediately re-dials over the new route:
   ```bash
   egressctl egress close-connections --filter openai.com
   ```

### D. Switch Proxy Nodes, Modes, Latency Tests & Smart Bandit
```bash
# List strategy groups, current selections, candidate delays, and Smart anchors
egressctl egress list

# Switch a Selector group (auto-rolls back if outbound probe fails)
egressctl egress select --group "🚀 节点选择" --target "🇺🇸 美国"

# Test latency for a group or specific node (returns aliveCount, timedOutCount, and delays)
egressctl egress test-delay --group "🇺🇸 美国最佳"

# Switch outbound mode on macOS (rule | global | direct)
egressctl egress mode --mode rule

# Core proxy lifecycle & LAN L3 Gateway Mode on macOS (stop / gateway-on / gateway-off require allowHighRisk)
egressctl egress mode --action start
egressctl egress mode --action restart
egressctl egress mode --action stop
egressctl egress mode --action gateway-on
egressctl egress mode --action gateway-off

# Reset online Smart Bandit statistics (all groups or one group)
egressctl egress reset-smart --group "🇺🇸 美国智能"
```

### E. Multi-Subscription Hybrid Pool
```bash
egressctl subscriptions list
egressctl subscriptions toggle --id <sub_id> --enabled=true
egressctl subscriptions set-active --ids <id1>,<id2>
egressctl subscriptions refresh --id <sub_id>
egressctl subscriptions add --name "MySub" --url "https://..."
```

### F. Tailscale Mesh (macOS Embedded Tailnet)
```bash
egressctl tailscale status
egressctl tailscale ping --target 100.64.0.7
egressctl tailscale set-upstream --upstream "DIRECT"
egressctl tailscale set-exit-node --exit-node ""
egressctl tailscale enable
```

### G. LAN Gateway Device Management (macOS Gateway Mode)
```bash
egressctl devices list
egressctl devices set --ip 192.168.31.120 --name "客厅 Apple TV" --icon tv --policy "🇯🇵 日本"
egressctl devices set --ip 192.168.31.120 --policy ""   # 恢复跟随 App 工作模式与默认规则
egressctl devices disconnect --ip 192.168.31.120
egressctl devices delete --ip 192.168.31.120
```

## 3. Safety & Permission Guardrails

- **Secret Redaction**: Subscription URLs, delivery tokens, proxy passwords, and Tailscale AuthKeys are masked by the daemon and never returned. Never ask the user to paste secrets unless they explicitly want to add a new subscription.
- **Tiered High-Risk Gate**: Destructive actions (stopping the proxy, deleting subscriptions, resetting all rule-sets, disabling/logging out Tailscale, changing listening ports) return `[agent_high_risk_blocked]` by default. If the user explicitly requested one of these actions, tell them they can either perform it in the UI or temporarily enable **「允许高危变更」** under **设置 → AI Agent 接入**.
- **Anti-Lockout Rollback**: Every network-affecting write automatically verifies outbound connectivity and rolls back (`[connectivity_rollback]`) if connectivity breaks. For multi-step remote changes over Tailscale/SSH, you can also wrap edits in a dead-man's-switch lease (`egressctl lease create --ttl 25` ... `egressctl lease confirm --id <leaseId>`).
