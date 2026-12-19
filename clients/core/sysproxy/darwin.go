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
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid proxy port %d", port)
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
		bypassArgs := append([]string{"-setproxybypassdomains", svc}, DefaultBypassDomains...)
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
		_ = m.saveActiveServices(enabled)
	}
	if len(enabled) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return enabled, nil
}

// Disable turns off HTTP, HTTPS, and SOCKS system proxies on previously modified services (or eligible services).
func (m *Manager) Disable(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	targets := m.loadActiveServices()
	if len(targets) == 0 {
		discovered, err := m.discoverEligible(ctx)
		if err != nil {
			return err
		}
		targets = discovered
	}

	var errs []string
	for _, svc := range targets {
		for _, flag := range []string{"-setwebproxystate", "-setsecurewebproxystate", "-setsocksfirewallproxystate"} {
			if _, err := m.runner.Run(ctx, "networksetup", flag, svc, "off"); err != nil {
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

// ActiveServices returns the service names recorded as modified by egresscoped.
func (m *Manager) ActiveServices() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	services := m.loadActiveServices()
	if services == nil {
		return []string{}
	}
	return services
}

func (m *Manager) discoverEligible(ctx context.Context) ([]string, error) {
	out, err := m.runner.Run(ctx, "networksetup", "-listnetworkserviceorder")
	if err != nil {
		return nil, err
	}
	parsed := ParseNetworkServiceOrder(string(out))
	return FilterEligibleServices(parsed), nil
}

func (m *Manager) saveActiveServices(services []string) error {
	raw, err := json.MarshalIndent(services, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return m.store.WriteFileAtomic(m.stateFilePath(), raw, 0o640)
}

func (m *Manager) loadActiveServices() []string {
	raw, err := os.ReadFile(m.stateFilePath())
	if err != nil {
		return []string{}
	}
	var out []string
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return []string{}
	}
	return out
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
