//go:build darwin && !ios

package core

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

const (
	sysctlIPv4Forwarding = "net.inet.ip.forwarding"
	sysctlIPv4Redirect   = "net.inet.ip.redirect"
	macFirewallBin       = "/usr/libexec/ApplicationFirewall/socketfilterfw"
)

type gatewayController struct {
	mu              sync.Mutex
	active          bool
	logFn           func(source, level, msg string)
	readSysctl      func(name string) (int, error)
	writeSysctl     func(name string, val int) error
	unblockFirewall func()
}

func newGatewayController(logFn func(source, level, msg string)) *gatewayController {
	if logFn == nil {
		logFn = func(string, string, string) {}
	}
	return &gatewayController{
		logFn:           logFn,
		readSysctl:      darwinReadSysctlInt,
		writeSysctl:     darwinWriteSysctlInt,
		unblockFirewall: darwinAllowSelfInApplicationFirewall,
	}
}

func (g *gatewayController) Reconcile(want bool) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if want {
		if err := g.writeSysctl(sysctlIPv4Forwarding, 1); err != nil {
			g.logFn("gateway", "error", fmt.Sprintf("enable %s=1 failed: %v", sysctlIPv4Forwarding, err))
			return false, err
		}
		if err := g.writeSysctl(sysctlIPv4Redirect, 0); err != nil {
			g.logFn("gateway", "warning", fmt.Sprintf("set %s=0 failed: %v", sysctlIPv4Redirect, err))
		}
		if !g.active {
			if g.unblockFirewall != nil {
				g.unblockFirewall()
			}
			g.active = true
			g.logFn("gateway", "info", "activated macOS LAN L3 gateway mode (ip.forwarding=1, ip.redirect=0, dns=0.0.0.0:53)")
		}
		return true, nil
	}

	if !g.active {
		return false, nil
	}
	g.active = false
	if err := g.writeSysctl(sysctlIPv4Forwarding, 0); err != nil {
		g.logFn("gateway", "warning", fmt.Sprintf("restore %s=0 failed: %v", sysctlIPv4Forwarding, err))
	}
	if err := g.writeSysctl(sysctlIPv4Redirect, 1); err != nil {
		g.logFn("gateway", "warning", fmt.Sprintf("restore %s=1 failed: %v", sysctlIPv4Redirect, err))
	}
	g.logFn("gateway", "info", "deactivated macOS LAN L3 gateway mode (ip.forwarding=0)")
	return false, nil
}

func (g *gatewayController) Active() bool {
	g.mu.Lock()
	active := g.active
	reader := g.readSysctl
	g.mu.Unlock()
	if !active {
		return false
	}
	if reader != nil {
		if val, err := reader(sysctlIPv4Forwarding); err == nil {
			return val == 1
		}
	}
	return true
}

func darwinReadSysctlInt(name string) (int, error) {
	out, err := exec.Command("/usr/sbin/sysctl", "-n", name).Output()
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

func darwinWriteSysctlInt(name string, val int) error {
	out, err := exec.Command("/usr/sbin/sysctl", "-w", fmt.Sprintf("%s=%d", name, val)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func darwinAllowSelfInApplicationFirewall() {
	if _, err := os.Stat(macFirewallBin); err != nil {
		return
	}
	stateOut, err := exec.Command(macFirewallBin, "--getglobalstate").Output()
	if err != nil {
		return
	}
	// Only touch socketfilterfw rules if the macOS Application Firewall is actually enabled.
	lower := strings.ToLower(string(stateOut))
	if !strings.Contains(lower, "enabled") && !strings.Contains(lower, "state = 1") && !strings.Contains(lower, "state = 2") {
		return
	}
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return
	}
	_ = exec.Command(macFirewallBin, "--add", exe).Run()
	_ = exec.Command(macFirewallBin, "--unblockapp", exe).Run()
}
