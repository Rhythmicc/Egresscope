package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

//go:embed SKILL.md
var EmbeddedSkillMarkdown string

// MaybeRunSubcommand checks os.Args before daemon flag parsing and runs CLI / MCP / Skill mode
// when invoked as `egressctl ...` or `egresscoped ctl|mcp|skill ...`.
func MaybeRunSubcommand(args []string) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	base := filepath.Base(args[0])
	var subArgs []string
	switch {
	case base == "egressctl" || base == "egresscope-mcp":
		if base == "egresscope-mcp" {
			subArgs = append([]string{"mcp"}, args[1:]...)
		} else {
			subArgs = args[1:]
		}
	case len(args) > 1 && (args[1] == "ctl" || args[1] == "mcp" || args[1] == "skill"):
		if args[1] == "ctl" {
			subArgs = args[2:]
		} else {
			subArgs = args[1:]
		}
	default:
		return false, 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	code := RunCLI(ctx, subArgs, os.Stdin, os.Stdout, os.Stderr)
	return true, code
}

type boolPtrFlag struct {
	val *bool
}

func (b *boolPtrFlag) String() string {
	if b == nil || b.val == nil {
		return ""
	}
	if *b.val {
		return "true"
	}
	return "false"
}

func (b *boolPtrFlag) Set(s string) error {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		v := true
		b.val = &v
	case "0", "false", "no", "off":
		v := false
		b.val = &v
	default:
		return fmt.Errorf("expected boolean (true/false), got %q", s)
	}
	return nil
}

func (b *boolPtrFlag) IsBoolFlag() bool { return true }

// extractGlobalFlags pulls global connection/safety flags from anywhere in args so LLM-generated
// commands succeed regardless of whether global flags appear before or after subcommands.
func extractGlobalFlags(args []string, base Options) (Options, []string, error) {
	opts := base
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		key, inlineVal, hasInline := strings.Cut(arg, "=")
		nextVal := func() (string, error) {
			if hasInline {
				return inlineVal, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("参数 %s 缺少取值", key)
			}
			i++
			return args[i], nil
		}

		switch key {
		case "--gateway", "-gateway":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			opts.GatewayURL = strings.TrimSpace(v)
		case "--token", "-token":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			opts.Token = strings.TrimSpace(v)
		case "--data-dir", "-data-dir":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			opts.DataDir = strings.TrimSpace(v)
		case "--verify-url", "-verify-url":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			opts.VerifyURL = strings.TrimSpace(v)
		case "--no-rollback", "-no-rollback":
			if hasInline {
				opts.DisableRollback = strings.EqualFold(inlineVal, "true") || inlineVal == "1"
			} else {
				opts.DisableRollback = true
			}
		case "--require-connectivity", "-require-connectivity":
			if hasInline {
				opts.RequireConnectivity = strings.EqualFold(inlineVal, "true") || inlineVal == "1"
			} else {
				opts.RequireConnectivity = true
			}
		default:
			rest = append(rest, arg)
		}
	}
	return opts, rest, nil
}

// reorderFlagsFirst moves `-flag` / `--flag value` tokens ahead of positional tokens for a single subcommand
// so standard Go flag.FlagSet parses flags placed after positional sub-actions.
func reorderFlagsFirst(args []string, boolFlags map[string]bool) []string {
	flagsPart := make([]string, 0, len(args))
	posPart := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			posPart = append(posPart, a)
			continue
		}
		if a == "--" {
			posPart = append(posPart, args[i+1:]...)
			break
		}
		flagsPart = append(flagsPart, a)
		if strings.Contains(a, "=") {
			continue
		}
		cleanName := strings.TrimLeft(a, "-")
		if boolFlags[cleanName] {
			continue
		}
		if i+1 < len(args) {
			i++
			flagsPart = append(flagsPart, args[i])
		}
	}
	return append(flagsPart, posPart...)
}

// RunCLI executes an egressctl / egresscoped subcommand and returns a process exit code.
func RunCLI(ctx context.Context, rawArgs []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts, args, err := extractGlobalFlags(rawArgs, OptionsFromEnv())
	if err != nil {
		writeCLIError(stderr, err)
		return 2
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		printCLIUsage(stdout)
		return 0
	}

	cmd := strings.ToLower(strings.TrimSpace(args[0]))
	sub := args[1:]

	for _, tok := range sub {
		if tok == "--help" || tok == "-h" || tok == "-help" {
			printSubcommandHelp(stdout, cmd)
			return 0
		}
	}

	switch cmd {
	case "mcp":
		if err := ServeMCP(ctx, opts, stdin, stdout); err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		return 0

	case "skill":
		res, err := runSkillSubcommand(opts, sub)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		if rawText, ok := res["markdown"].(string); ok && len(res) == 1 {
			_, _ = io.WriteString(stdout, rawText)
			return 0
		}
		writeCLIJSON(stdout, res)
		return 0

	case "overview", "status":
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		res, err := client.GetOverview(ctx)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	case "diagnose":
		fs := flag.NewFlagSet("diagnose", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		target := fs.String("target", "", "domain, app/process keyword, or Tailscale peer IP")
		probe := fs.Bool("probe", false, "run live connectivity probes")
		ordered := reorderFlagsFirst(sub, map[string]bool{"probe": true})
		if err := fs.Parse(ordered); err != nil {
			writeCLIError(stderr, err)
			return 2
		}
		if *target == "" && fs.NArg() > 0 {
			*target = fs.Arg(0)
		}
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		res, err := client.DiagnoseTarget(ctx, DiagnoseParams{Target: *target, Probe: *probe})
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	case "trace":
		fs := flag.NewFlagSet("trace", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		srcIP := fs.String("src-ip", "", "simulated client source IP (e.g. 192.168.31.148)")
		port := fs.Int("port", 443, "destination port")
		udp := fs.Bool("udp", false, "simulate UDP instead of TCP")
		proc := fs.String("process", "", "simulated process name")
		if err := fs.Parse(reorderFlagsFirst(sub, map[string]bool{"udp": true})); err != nil {
			writeCLIError(stderr, err)
			return 2
		}
		if fs.NArg() == 0 {
			writeCLIError(stderr, errors.New("用法: egressctl trace <target> [--src-ip <ip>] [--udp] [--port <n>] [--process <name>]"))
			return 2
		}
		network := "tcp"
		if *udp {
			network = "udp"
		}
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		res, err := client.TraceTarget(ctx, TraceParams{
			Target:   fs.Arg(0),
			Network:  network,
			Port:     *port,
			SourceIP: *srcIP,
			Process:  *proc,
		})
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	case "egress", "proxies":
		action := "list"
		if len(sub) > 0 && !strings.HasPrefix(sub[0], "-") {
			action = strings.ReplaceAll(strings.ToLower(sub[0]), "-", "_")
			sub = sub[1:]
		}
		fs := flag.NewFlagSet("egress", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		group := fs.String("group", "", "strategy group name")
		target := fs.String("target", "", "target proxy/node name")
		mode := fs.String("mode", "", "outbound mode or lifecycle")
		actFlag := fs.String("action", "", "lifecycle or sub-action")
		testURL := fs.String("url", "", "latency probe URL")
		timeout := fs.Int("timeout", 0, "latency timeout ms")
		filter := fs.String("filter", "", "connection filter keyword")
		connID := fs.String("id", "", "connection ID")
		if err := fs.Parse(reorderFlagsFirst(sub, nil)); err != nil {
			writeCLIError(stderr, err)
			return 2
		}
		modeVal := *mode
		if modeVal == "" && *actFlag != "" && action == "mode" {
			modeVal = *actFlag
		}
		if action == "list" && *actFlag != "" {
			action = strings.ReplaceAll(strings.ToLower(*actFlag), "-", "_")
		}
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		res, err := client.ManageEgress(ctx, EgressParams{
			Action:       action,
			Group:        *group,
			Target:       *target,
			Mode:         modeVal,
			TestURL:      *testURL,
			TimeoutMs:    *timeout,
			Filter:       *filter,
			ConnectionID: *connID,
			VerifyURL:    opts.VerifyURL,
		})
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	case "rules", "rule":
		action := "list"
		if len(sub) > 0 && !strings.HasPrefix(sub[0], "-") {
			action = strings.ReplaceAll(strings.ToLower(sub[0]), "-", "_")
			sub = sub[1:]
		}
		fs := flag.NewFlagSet("rules", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		id := fs.String("id", "", "custom rule or rule-set id")
		content := fs.String("content", "", "full Clash rule expression")
		ruleType := fs.String("type", "", "rule type (DOMAIN-SUFFIX, DOMAIN, IP-CIDR, PROCESS-NAME, etc.)")
		matcher := fs.String("matcher", "", "rule matcher payload")
		policy := fs.String("policy", "", "target policy")
		noResolve := fs.Bool("no-resolve", false, "append no-resolve")
		placement := fs.String("placement", "before", "before or after")
		note := fs.String("note", "", "rule note")
		direction := fs.String("direction", "", "up or down")
		var enabledFlag boolPtrFlag
		fs.Var(&enabledFlag, "enabled", "enable or disable rule / rule-set")
		if err := fs.Parse(reorderFlagsFirst(sub, map[string]bool{"no-resolve": true})); err != nil {
			writeCLIError(stderr, err)
			return 2
		}
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		res, err := client.ManageRules(ctx, RulesParams{
			Action:    action,
			ID:        *id,
			Content:   *content,
			RuleType:  *ruleType,
			Matcher:   *matcher,
			Policy:    *policy,
			NoResolve: *noResolve,
			Placement: *placement,
			Note:      *note,
			Enabled:   enabledFlag.val,
			Direction: *direction,
			VerifyURL: opts.VerifyURL,
		})
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	case "subscriptions", "subs", "profiles":
		action := "list"
		if len(sub) > 0 && !strings.HasPrefix(sub[0], "-") {
			action = strings.ReplaceAll(strings.ToLower(sub[0]), "-", "_")
			sub = sub[1:]
		}
		fs := flag.NewFlagSet("subscriptions", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		id := fs.String("id", "", "subscription id")
		idsCSV := fs.String("ids", "", "comma-separated subscription ids")
		name := fs.String("name", "", "subscription name")
		subURL := fs.String("url", "", "subscription URL")
		var enabledFlag boolPtrFlag
		var activateFlag boolPtrFlag
		fs.Var(&enabledFlag, "enabled", "enable/disable subscription in active pool")
		fs.Var(&activateFlag, "activate", "activate newly added subscription")
		if err := fs.Parse(reorderFlagsFirst(sub, nil)); err != nil {
			writeCLIError(stderr, err)
			return 2
		}
		var ids []string
		if strings.TrimSpace(*idsCSV) != "" {
			for _, p := range strings.Split(*idsCSV, ",") {
				if trimmed := strings.TrimSpace(p); trimmed != "" {
					ids = append(ids, trimmed)
				}
			}
		}
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		res, err := client.ManageSubscriptions(ctx, SubscriptionsParams{
			Action:    action,
			ID:        *id,
			IDs:       ids,
			Name:      *name,
			URL:       *subURL,
			Enabled:   enabledFlag.val,
			Activate:  activateFlag.val,
			VerifyURL: opts.VerifyURL,
		})
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	case "tailscale", "mesh":
		action := "status"
		if len(sub) > 0 && !strings.HasPrefix(sub[0], "-") {
			action = strings.ReplaceAll(strings.ToLower(sub[0]), "-", "_")
			sub = sub[1:]
		}
		fs := flag.NewFlagSet("tailscale", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		target := fs.String("target", "", "peer IP or hostname")
		upstream := fs.String("upstream", "", "default upstream policy or DIRECT")
		exitNode := fs.String("exit-node", "", "exit node IP/ID or empty to clear")
		if err := fs.Parse(reorderFlagsFirst(sub, nil)); err != nil {
			writeCLIError(stderr, err)
			return 2
		}
		if *target == "" && fs.NArg() > 0 {
			*target = fs.Arg(0)
		}
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		res, err := client.ManageTailscale(ctx, TailscaleParams{
			Action:    action,
			Target:    *target,
			Upstream:  *upstream,
			ExitNode:  *exitNode,
			VerifyURL: opts.VerifyURL,
		})
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	case "devices", "device":
		action := "list"
		if len(sub) > 0 && !strings.HasPrefix(sub[0], "-") {
			action = strings.ReplaceAll(strings.ToLower(sub[0]), "-", "_")
			sub = sub[1:]
		}
		fs := flag.NewFlagSet("devices", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		id := fs.String("id", "", "device id, MAC, or IP")
		ip := fs.String("ip", "", "device LAN IPv4/IPv6 address")
		mac := fs.String("mac", "", "device MAC address")
		name := fs.String("name", "", "device display alias")
		icon := fs.String("icon", "", "device icon key (desktop|laptop|phone|tablet|tv|game|server|iot|router|generic)")
		policy := fs.String("policy", "", "routing policy (empty for follow rules, DIRECT, REJECT, or strategy group)")
		note := fs.String("note", "", "device note")
		if err := fs.Parse(reorderFlagsFirst(sub, nil)); err != nil {
			writeCLIError(stderr, err)
			return 2
		}
		hasPolicy := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "policy" {
				hasPolicy = true
			}
		})
		if *id == "" && *ip == "" && fs.NArg() > 0 {
			*ip = fs.Arg(0)
		}
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		res, err := client.ManageDevices(ctx, DevicesParams{
			Action:    action,
			ID:        *id,
			IP:        *ip,
			MAC:       *mac,
			Name:      *name,
			Icon:      *icon,
			Policy:    *policy,
			HasPolicy: hasPolicy,
			Note:      *note,
			VerifyURL: opts.VerifyURL,
		})
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	case "lease":
		action := "create"
		if len(sub) > 0 && !strings.HasPrefix(sub[0], "-") {
			action = strings.ToLower(sub[0])
			sub = sub[1:]
		}
		fs := flag.NewFlagSet("lease", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		ttl := fs.Int("ttl", 20, "lease TTL seconds (5..180)")
		id := fs.String("id", "", "lease ID")
		if err := fs.Parse(reorderFlagsFirst(sub, nil)); err != nil {
			writeCLIError(stderr, err)
			return 2
		}
		client, err := NewClient(opts)
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		var res map[string]any
		switch action {
		case "create":
			res, err = client.CreateLease(ctx, *ttl)
		case "confirm":
			res, err = client.ConfirmLease(ctx, *id)
		case "rollback":
			res, err = client.RollbackLease(ctx, *id)
		default:
			err = fmt.Errorf("未知的 lease 子命令 %q（支持：create, confirm, rollback）", action)
		}
		if err != nil {
			writeCLIError(stderr, err)
			return 1
		}
		writeCLIJSON(stdout, res)
		return 0

	default:
		writeCLIError(stderr, fmt.Errorf("未知的命令 %q；运行 `egressctl help` 查看支持的命令", cmd))
		return 2
	}
}

func runSkillSubcommand(opts Options, sub []string) (map[string]any, error) {
	action := "status"
	if len(sub) > 0 && !strings.HasPrefix(sub[0], "-") {
		action = strings.ToLower(sub[0])
		sub = sub[1:]
	}
	fs := flag.NewFlagSet("skill", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	binaryOverride := fs.String("binary", "", "explicit path to egresscoped binary")
	homeOverride := fs.String("home", "", "explicit home directory for installing CLI & skills")
	if err := fs.Parse(reorderFlagsFirst(sub, nil)); err != nil {
		return nil, err
	}

	homeDir := strings.TrimSpace(*homeOverride)
	if homeDir == "" {
		var err error
		homeDir, err = os.UserHomeDir()
		if err != nil || homeDir == "" {
			return nil, errors.New("无法解析当前用户主目录")
		}
	}

	targetBin := resolvePreferredDaemonBinary(*binaryOverride)

	switch action {
	case "print":
		return map[string]any{"markdown": EmbeddedSkillMarkdown}, nil

	case "mcp-config", "mcp_config":
		return BuildMCPConfigPayload(targetBin, opts.GatewayURL, opts.Token), nil

	case "status":
		return InspectAgentIntegration(homeDir, targetBin), nil

	case "install":
		return InstallAgentIntegration(homeDir, targetBin)

	default:
		return nil, fmt.Errorf("未知的 skill 操作 %q（支持：install, status, print, mcp-config）", action)
	}
}

func resolvePreferredDaemonBinary(explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	const stdBundleBin = "/Applications/Egresscope.app/Contents/MacOS/egresscoped"
	if st, err := os.Stat(stdBundleBin); err == nil && !st.IsDir() {
		return stdBundleBin
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil && resolved != "" {
			return resolved
		}
		return exe
	}
	return stdBundleBin
}

// BuildMCPConfigPayload generates ready-to-paste MCP server configuration JSON.
func BuildMCPConfigPayload(binaryPath, gatewayURL, token string) map[string]any {
	serverSpec := map[string]any{
		"command": binaryPath,
		"args":    []string{"mcp"},
	}
	if strings.TrimSpace(gatewayURL) != "" {
		envMap := map[string]string{
			"EGRESSCOPE_GATEWAY_URL": strings.TrimSpace(gatewayURL),
		}
		if strings.TrimSpace(token) != "" {
			envMap["EGRESSCOPE_AGENT_TOKEN"] = strings.TrimSpace(token)
		} else {
			envMap["EGRESSCOPE_AGENT_TOKEN"] = "<YOUR_EGA_TOKEN>"
		}
		serverSpec["env"] = envMap
	}
	return map[string]any{
		"mcpServers": map[string]any{
			"egresscope": serverSpec,
		},
	}
}

// InspectAgentIntegration reports whether ~/.local/bin/egressctl and global SKILL.md files are installed.
func InspectAgentIntegration(homeDir, targetBin string) map[string]any {
	cliPath := filepath.Join(homeDir, ".local", "bin", "egressctl")
	skillTargets := []string{
		filepath.Join(homeDir, ".agents", "skills", "egresscope", "SKILL.md"),
		filepath.Join(homeDir, ".claude", "skills", "egresscope", "SKILL.md"),
	}

	cliInstalled := false
	if dest, err := os.Readlink(cliPath); err == nil && dest != "" {
		if _, statErr := os.Stat(cliPath); statErr == nil {
			cliInstalled = true
		}
	} else if st, err := os.Stat(cliPath); err == nil && !st.IsDir() {
		cliInstalled = true
	}

	installedSkills := make([]string, 0, len(skillTargets))
	for _, p := range skillTargets {
		if raw, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(raw)) != "" {
			installedSkills = append(installedSkills, p)
		}
	}

	return map[string]any{
		"binaryPath":      targetBin,
		"cliPath":         cliPath,
		"cliInstalled":    cliInstalled,
		"skillPaths":      skillTargets,
		"installedSkills": installedSkills,
		"fullyInstalled":  cliInstalled && len(installedSkills) == len(skillTargets),
	}
}

// InstallAgentIntegration installs the `~/.local/bin/egressctl` symlink and global SKILL.md files.
func InstallAgentIntegration(homeDir, targetBin string) (map[string]any, error) {
	if strings.TrimSpace(targetBin) == "" {
		return nil, errors.New("未找到可链接的 egresscoped 二进制路径")
	}
	binDir := filepath.Join(homeDir, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建 %s 失败: %w", binDir, err)
	}
	cliPath := filepath.Join(binDir, "egressctl")
	tmpLink := filepath.Join(binDir, ".egressctl.tmp")
	_ = os.Remove(tmpLink)
	if err := os.Symlink(targetBin, tmpLink); err != nil {
		return nil, fmt.Errorf("创建符号链接失败: %w", err)
	}
	if err := os.Rename(tmpLink, cliPath); err != nil {
		_ = os.Remove(tmpLink)
		return nil, fmt.Errorf("更新 %s 失败: %w", cliPath, err)
	}

	skillTargets := []string{
		filepath.Join(homeDir, ".agents", "skills", "egresscope", "SKILL.md"),
		filepath.Join(homeDir, ".claude", "skills", "egresscope", "SKILL.md"),
	}
	for _, p := range skillTargets {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, fmt.Errorf("创建 Skill 目录失败 (%s): %w", p, err)
		}
		if err := os.WriteFile(p, []byte(EmbeddedSkillMarkdown), 0o644); err != nil {
			return nil, fmt.Errorf("写入 Skill 文件失败 (%s): %w", p, err)
		}
	}

	res := InspectAgentIntegration(homeDir, targetBin)
	res["ok"] = true
	return res, nil
}

func writeCLIJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeCLIError(w io.Writer, err error) {
	payload := map[string]any{
		"ok":    false,
		"error": err.Error(),
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		payload["statusCode"] = apiErr.StatusCode
		if apiErr.Code != "" {
			payload["code"] = apiErr.Code
		}
		if apiErr.RolledBack {
			payload["rolledBack"] = true
		}
		if apiErr.ProbeError != "" {
			payload["probeError"] = apiErr.ProbeError
		}
	}
	writeCLIJSON(w, payload)
}

func printCLIUsage(w io.Writer) {
	_, _ = io.WriteString(w, `egressctl — Egresscope AI Agent CLI & Slim MCP Controller (macOS App + Docker Gateway)

Usage:
  egressctl overview
  egressctl diagnose [--target <domain|app|peer>] [--probe]
  egressctl trace <target> [--src-ip <ip>] [--udp] [--port <n>] [--process <name>]
  egressctl egress <list|select|mode|test-delay|reset-smart|close-connections> [flags]
  egressctl rules <list|add|update|delete|move|update-set|refresh-sets> [flags]
  egressctl subscriptions <list|set-active|toggle|refresh|add|delete> [flags]
  egressctl tailscale <status|ping|set-upstream|set-exit-node|enable|disable|logout> [flags]
  egressctl devices <list|set|delete|disconnect> [flags]
  egressctl lease <create|confirm|rollback> [--ttl 20] [--id <leaseId>]
  egressctl skill <install|status|print|mcp-config>
  egressctl mcp

Global Flags (or Environment Variables):
  --gateway <url>       Target a remote Docker Gateway (env: EGRESSCOPE_GATEWAY_URL)
  --token <ega_...>     Bearer Agent token for Docker Gateway (env: EGRESSCOPE_AGENT_TOKEN)
  --data-dir <path>     Override macOS data directory (env: EGRESSCOPE_DATA_DIR)
  --verify-url <url>    Verify reachability of URL after write or auto-rollback (env: EGRESSCOPE_VERIFY_URL)
  --no-rollback         Skip post-write connectivity auto-rollback for this command
`)
}

func printSubcommandHelp(w io.Writer, cmd string) {
	switch cmd {
	case "trace":
		_, _ = io.WriteString(w, `Usage: egressctl trace <target> [--src-ip <ip>] [--udp] [--port <n>] [--process <name>]

Dry-run DNS & rule step-by-step trace without opening external connections or mutating Smart Bandit stats.
`)
	case "diagnose":
		_, _ = io.WriteString(w, `Usage: egressctl diagnose [--target <domain|app|peer>] [--probe]

Correlates live matching connections, custom rules & rule-sets, Smart Bandit site telemetry,
recent logs/events, and optional live egress/service/Tailscale probes.
`)
	case "egress", "proxies":
		_, _ = io.WriteString(w, `Usage:
  egressctl egress list
  egressctl egress select --group "<group>" --target "<node_or_subgroup>" [--verify-url <url>]
  egressctl egress mode --mode <rule|global|direct>
  egressctl egress mode --action <start|restart|stop>
  egressctl egress test-delay --group "<group>" [--url <url>] [--timeout <ms>]
  egressctl egress test-delay --target "<node>"
  egressctl egress reset-smart [--group "<group>"]
  egressctl egress close-connections [--filter <keyword>] [--id <connId>]

Notes:
  - "--action start" starts only the local mixed-port proxy kernel without changing System Proxy or TUN toggles.
  - "--action stop" is gated by "允许高危变更" (allowHighRisk) to prevent accidental network lockout.
`)
	case "rules", "rule":
		_, _ = io.WriteString(w, `Usage:
  egressctl rules list
  egressctl rules add --type <DOMAIN-SUFFIX|DOMAIN|IP-CIDR|PROCESS-NAME|...> --matcher <val> --policy "<policy>" [--placement before|after] [--note "..."] [--verify-url <url>]
  egressctl rules add --content "DOMAIN-SUFFIX,example.com,🇺🇸 美国" [--placement before|after]
  egressctl rules update --id <cr-...> [--enabled=true|false] [--content "..."] [--note "..."]
  egressctl rules move --id <cr-...> --direction <up|down>
  egressctl rules delete --id <cr-...>
  egressctl rules update-set --id <rs-...> [--enabled=true|false] [--policy "<policy>"]
  egressctl rules refresh-sets [--id <rs-...>]
`)
	case "subscriptions", "subs", "profiles":
		_, _ = io.WriteString(w, `Usage:
  egressctl subscriptions list
  egressctl subscriptions toggle --id <id> [--enabled=true|false]
  egressctl subscriptions set-active --ids <id1>,<id2>
  egressctl subscriptions refresh [--id <id>]
  egressctl subscriptions add --name "<name>" --url "<https://...>" [--activate=true|false]
  egressctl subscriptions delete --id <id>   (requires allowHighRisk)
`)
	case "tailscale", "mesh":
		_, _ = io.WriteString(w, `Usage:
  egressctl tailscale status
  egressctl tailscale ping --target <peer_ip_or_name>
  egressctl tailscale set-upstream --upstream "<policy_or_DIRECT>"
  egressctl tailscale set-exit-node --exit-node "<peer_or_empty>"
  egressctl tailscale enable
  egressctl tailscale disable   (requires allowHighRisk)
  egressctl tailscale logout    (requires allowHighRisk)
`)
	case "devices", "device":
		_, _ = io.WriteString(w, `Usage:
  egressctl devices list
  egressctl devices set --ip <lan_ip> [--name "<alias>"] [--icon <tv|laptop|phone|game|server|...>] [--policy "<policy_or_empty>"] [--note "..."]
  egressctl devices disconnect --ip <lan_ip>
  egressctl devices delete --id <id_or_ip>
`)
	case "lease":
		_, _ = io.WriteString(w, `Usage:
  egressctl lease create [--ttl 20]
  egressctl lease confirm --id <leaseId>
  egressctl lease rollback --id <leaseId>
`)
	case "skill":
		_, _ = io.WriteString(w, `Usage:
  egressctl skill install [--binary <path>]
  egressctl skill status
  egressctl skill mcp-config [--gateway <url> --token <ega_...>]
  egressctl skill print
`)
	default:
		printCLIUsage(w)
	}
}
