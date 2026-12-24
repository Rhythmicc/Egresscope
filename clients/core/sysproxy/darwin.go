package sysproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

// DefaultBypassDomains matches common macOS proxy bypass entries for localhost and private LAN ranges.
var DefaultBypassDomains = []string{
	"localhost",
	"127.0.0.1",
	"::1",
	"*.local",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"100.64.0.0/10",
	"fe80::/10",
}

// BypassDomainsForTailscaleUserMode omits 100.64.0.0/10 so browser traffic to Tailscale IPs
// still routes through Mihomo's Tailscale outbound when Service Mode (scoped TUN) is unavailable.
func BypassDomainsForTailscaleUserMode() []string {
	out := make([]string, 0, len(DefaultBypassDomains))
	for _, entry := range DefaultBypassDomains {
		if entry == "100.64.0.0/10" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

type activeState struct {
	Services []string `json:"services"`
	Port     int      `json:"port,omitempty"`
}

// NetworkService describes an entry parsed from `networksetup -listnetworkserviceorder`.
type NetworkService struct {
	Name         string
	Disabled     bool
	HardwarePort string
	Device       string
}

// CommandRunner abstracts OS command execution for unit testing.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// Manager manages macOS HTTP/HTTPS/SOCKS system proxy state across eligible LAN/Wi-Fi services.
type Manager struct {
	mu     sync.Mutex
	store  *config.Store
	runner CommandRunner
}

// NewManager creates a macOS system proxy manager backed by config.Store.
func NewManager(store *config.Store) *Manager {
	return &Manager{
		store:  store,
		runner: execRunner{},
	}
}

// NewManagerWithRunner constructs a Manager with a custom CommandRunner for testing.
func NewManagerWithRunner(store *config.Store, runner CommandRunner) *Manager {
	if runner == nil {
		runner = execRunner{}
	}
	return &Manager{
		store:  store,
		runner: runner,
	}
}

func (m *Manager) stateFilePath() string {
	return filepath.Join(m.store.DataDir(), "sysproxy-active.json")
}

// Enable sets HTTP, HTTPS, and SOCKS system proxies to 127.0.0.1:<port> on all eligible macOS services.
func (m *Manager) Enable(ctx context.Context, port int) ([]string, error) {
	return m.EnableWithBypass(ctx, port, DefaultBypassDomains)
}

// EnableWithBypass sets HTTP, HTTPS, and SOCKS system proxies using a custom bypass domain list.
func (m *Manager) EnableWithBypass(ctx context.Context, port int, bypassDomains []string) ([]string, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid proxy port %d", port)
	}
	if len(bypassDomains) == 0 {
		bypassDomains = DefaultBypassDomains
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	services, err := m.discoverEligible(ctx)
	if err != nil {
		return nil, err
	}
	if len(services) == 0 {
		return nil, errors.New("no eligible active macOS network services found (Wi-Fi or Ethernet)")
	}

	portStr := fmt.Sprintf("%d", port)
	enabled := make([]string, 0, len(services))
	var firstErr error
	for _, svc := range services {
		commands := [][]string{
			{"-setwebproxy", svc, "127.0.0.1", portStr},
			{"-setwebproxystate", svc, "on"},
			{"-setsecurewebproxy", svc, "127.0.0.1", portStr},
			{"-setsecurewebproxystate", svc, "on"},
			{"-setsocksfirewallproxy", svc, "127.0.0.1", portStr},
			{"-setsocksfirewallproxystate", svc, "on"},
		}
		bypassArgs := append([]string{"-setproxybypassdomains", svc}, bypassDomains...)
		commands = append(commands, bypassArgs)

		svcOK := true
		for _, args := range commands {
			if _, runErr := m.runner.Run(ctx, "networksetup", args...); runErr != nil {
				if firstErr == nil {
					firstErr = runErr
				}
				svcOK = false
				break
			}
		}
		if svcOK {
			enabled = append(enabled, svc)
		}
	}

	if len(enabled) > 0 {
		_ = m.saveActiveState(activeState{Services: enabled, Port: port})
	}
	if len(enabled) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return enabled, nil
}

// Disable turns off HTTP, HTTPS, and SOCKS system proxies ONLY on services previously enabled by Egresscope.
// If Egresscope never enabled macOS system proxy (no active state file), Disable is a safe no-op so
// external proxy tools (such as Surge) are never disrupted.
func (m *Manager) Disable(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	st := m.loadActiveState()
	if len(st.Services) == 0 {
		if err := os.Remove(m.stateFilePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}

	protocols := []struct {
		getFlag string
		setFlag string
	}{
		{"-getwebproxy", "-setwebproxystate"},
		{"-getsecurewebproxy", "-setsecurewebproxystate"},
		{"-getsocksfirewallproxy", "-setsocksfirewallproxystate"},
	}

	var errs []string
	for _, svc := range st.Services {
		for _, proto := range protocols {
			if st.Port > 0 && m.isOwnedByExternalProxy(ctx, proto.getFlag, svc, st.Port) {
				continue
			}
			if _, err := m.runner.Run(ctx, "networksetup", proto.setFlag, svc, "off"); err != nil {
				errs = append(errs, err.Error())
			}
		}
	}

	if err := os.Remove(m.stateFilePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err.Error())
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (m *Manager) isOwnedByExternalProxy(ctx context.Context, getFlag, svc string, expectedPort int) bool {
	out, err := m.runner.Run(ctx, "networksetup", getFlag, svc)
	if err != nil {
		return false
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return false
	}
	var enabled bool
	var server string
	var portStr string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "enabled":
			enabled = strings.EqualFold(val, "yes")
		case "server":
			server = val
		case "port":
			portStr = val
		}
	}
	if !enabled {
		return false
	}
	expectedPortStr := fmt.Sprintf("%d", expectedPort)
	return (server != "" && server != "127.0.0.1" && !strings.EqualFold(server, "localhost")) ||
		(portStr != "" && portStr != "0" && portStr != expectedPortStr)
}

// ActiveServices returns the service names recorded as modified by egresscoped.
func (m *Manager) ActiveServices() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.loadActiveState()
	if st.Services == nil {
		return []string{}
	}
	return st.Services
}

func (m *Manager) discoverEligible(ctx context.Context) ([]string, error) {
	out, err := m.runner.Run(ctx, "networksetup", "-listnetworkserviceorder")
	if err != nil {
		return nil, err
	}
	parsed := ParseNetworkServiceOrder(string(out))
	return FilterEligibleServices(parsed), nil
}

func (m *Manager) saveActiveState(st activeState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return m.store.WriteFileAtomic(m.stateFilePath(), raw, 0o600)
}

func (m *Manager) loadActiveState() activeState {
	raw, err := os.ReadFile(m.stateFilePath())
	if err != nil {
		return activeState{}
	}
	var st activeState
	if json.Unmarshal(raw, &st) == nil && len(st.Services) > 0 {
		return st
	}
	// Backward compatibility with legacy []string format.
	var legacy []string
	if json.Unmarshal(raw, &legacy) == nil && len(legacy) > 0 {
		return activeState{Services: legacy}
	}
	return activeState{}
}

var (
	serviceOrderHeaderRe = regexp.MustCompile(`^\((\*|\d+)\)\s+(.+)$`)
	hardwareDeviceRe     = regexp.MustCompile(`^\(Hardware Port:\s*(.*?),\s*Device:\s*(.*?)\)$`)
)

// ParseNetworkServiceOrder parses `networksetup -listnetworkserviceorder` stdout.
func ParseNetworkServiceOrder(output string) []NetworkService {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	var services []NetworkService
	var current *NetworkService

	flush := func() {
		if current != nil && current.Name != "" {
			services = append(services, *current)
			current = nil
		}
	}

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			flush()
			continue
		}
		if matches := serviceOrderHeaderRe.FindStringSubmatch(line); len(matches) == 3 {
			flush()
			current = &NetworkService{
				Name:     strings.TrimSpace(matches[2]),
				Disabled: matches[1] == "*",
			}
			continue
		}
		if current != nil {
			if matches := hardwareDeviceRe.FindStringSubmatch(line); len(matches) == 3 {
				current.HardwarePort = strings.TrimSpace(matches[1])
				current.Device = strings.TrimSpace(matches[2])
			}
		}
	}
	flush()
	return services
}

// FilterEligibleServices selects active non-virtual macOS Ethernet/Wi-Fi network services.
func FilterEligibleServices(services []NetworkService) []string {
	out := make([]string, 0, len(services))
	seen := make(map[string]struct{}, len(services))
	for _, svc := range services {
		if svc.Disabled || svc.Name == "" {
			continue
		}
		if !isEligibleService(svc) {
			continue
		}
		if _, dup := seen[svc.Name]; dup {
			continue
		}
		seen[svc.Name] = struct{}{}
		out = append(out, svc.Name)
	}
	return out
}

func isEligibleService(svc NetworkService) bool {
	if strings.HasPrefix(svc.Name, "*") {
		return false
	}

	// Only configure real BSD Ethernet/Wi-Fi interfaces (`en*`), avoiding `bridge*`, `utun*`, and empty virtual devices.
	dev := strings.ToLower(strings.TrimSpace(svc.Device))
	if !strings.HasPrefix(dev, "en") {
		return false
	}

	combined := strings.ToLower(svc.Name + " " + svc.HardwarePort)
	excludedSubstrings := []string{
		"iphone usb",
		"ipad usb",
		"thunderbolt bridge",
		"雷雳网桥",
		"bluetooth",
		"蓝牙",
		"surge",
		"g94",
		"clash",
		"mihomo",
		"shadowrocket",
		"tailscale",
		"zerotier",
		"wireguard",
		"openvpn",
		"vpn",
		"com.nssurge.",
		"com.g94cloud.",
	}
	for _, kw := range excludedSubstrings {
		if strings.Contains(combined, kw) {
			return false
		}
	}
	return true
}
