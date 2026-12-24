package sysproxy

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

const sampleNetworkServiceOrder = `An asterisk (*) denotes that a network service is disabled.
(*) USB 10/100/1000 LAN 2
(Hardware Port: USB 10/100/1000 LAN, Device: en8)

(1) USB 10/100/1000 LAN
(Hardware Port: USB 10/100/1000 LAN, Device: en14)

(2) USB 10/100/1G/2.5G LAN
(Hardware Port: USB 10/100/1G/2.5G LAN, Device: en16)

(3) Wi-Fi
(Hardware Port: Wi-Fi, Device: en0)

(4) iPhone USB
(Hardware Port: iPhone USB, Device: en12)

(5) 雷雳网桥
(Hardware Port: 雷雳网桥, Device: bridge0)

(6) Surge
(Hardware Port: com.nssurge.surge-mac, Device: )

(7) G94 Nexus
(Hardware Port: com.g94cloud.app, Device: )
`

func TestParseAndFilterEligibleServices(t *testing.T) {
	parsed := ParseNetworkServiceOrder(sampleNetworkServiceOrder)
	if len(parsed) != 8 {
		t.Fatalf("expected 8 parsed services, got %d: %+v", len(parsed), parsed)
	}
	if !parsed[0].Disabled || parsed[0].Name != "USB 10/100/1000 LAN 2" || parsed[0].Device != "en8" {
		t.Fatalf("unexpected first parsed entry: %+v", parsed[0])
	}

	got := FilterEligibleServices(parsed)
	want := []string{
		"USB 10/100/1000 LAN",
		"USB 10/100/1G/2.5G LAN",
		"Wi-Fi",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filtered services mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
}

type fakeRunner struct {
	calls [][]string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	if len(args) > 0 && args[0] == "-listnetworkserviceorder" {
		return []byte(sampleNetworkServiceOrder), nil
	}
	return []byte(""), nil
}

func TestEnableDisablePersistsActiveServices(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	runner := &fakeRunner{}
	mgr := NewManagerWithRunner(store, runner)

	enabled, err := mgr.Enable(context.Background(), 17890)
	if err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	want := []string{"USB 10/100/1000 LAN", "USB 10/100/1G/2.5G LAN", "Wi-Fi"}
	if !reflect.DeepEqual(enabled, want) {
		t.Fatalf("enabled mismatch: got %v, want %v", enabled, want)
	}
	if !reflect.DeepEqual(mgr.ActiveServices(), want) {
		t.Fatalf("ActiveServices mismatch: got %v, want %v", mgr.ActiveServices(), want)
	}

	// Verify bypass domains call was emitted for Wi-Fi.
	foundBypass := false
	for _, call := range runner.calls {
		if len(call) >= 4 && call[1] == "-setproxybypassdomains" && call[2] == "Wi-Fi" {
			foundBypass = true
			if !strings.Contains(strings.Join(call, " "), "192.168.0.0/16") {
				t.Fatalf("expected RFC1918 bypass range, got %v", call)
			}
		}
	}
	if !foundBypass {
		t.Fatal("expected -setproxybypassdomains command for Wi-Fi")
	}

	if err := mgr.Disable(context.Background()); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if len(mgr.ActiveServices()) != 0 {
		t.Fatalf("expected empty ActiveServices after Disable")
	}
	if _, err := os.Stat(filepath.Join(dir, "sysproxy-active.json")); !os.IsNotExist(err) {
		t.Fatalf("expected sysproxy-active.json removed, err=%v", err)
	}
}

func TestDisableIsNoOpWhenNotEnabledByEgresscope(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	runner := &fakeRunner{}
	mgr := NewManagerWithRunner(store, runner)

	if err := mgr.Disable(context.Background()); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("expected zero networksetup calls when Egresscope never enabled sysproxy, got %v", runner.calls)
	}
}

type externalProxyRunner struct {
	fakeRunner
}

func (r *externalProxyRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := r.fakeRunner.Run(ctx, name, args...)
	if len(args) >= 2 && (args[0] == "-getwebproxy" || args[0] == "-getsecurewebproxy" || args[0] == "-getsocksfirewallproxy") {
		if args[1] == "Wi-Fi" {
			return []byte("Enabled: Yes\nServer: 127.0.0.1\nPort: 6152\nAuthenticated Proxy Enabled: 0\n"), nil
		}
		return []byte("Enabled: Yes\nServer: 127.0.0.1\nPort: 17890\nAuthenticated Proxy Enabled: 0\n"), nil
	}
	return out, err
}

func TestDisableSkipsServiceOverwrittenByExternalProxy(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir, -1, -1)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	runner := &externalProxyRunner{}
	mgr := NewManagerWithRunner(store, runner)

	if _, err := mgr.Enable(context.Background(), 17890); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "sysproxy-active.json"))
	if err != nil {
		t.Fatalf("stat sysproxy-active.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected sysproxy-active.json mode 0600, got %o", info.Mode().Perm())
	}

	runner.calls = nil
	if err := mgr.Disable(context.Background()); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	for _, call := range runner.calls {
		if len(call) >= 3 && strings.HasPrefix(call[1], "-set") && call[2] == "Wi-Fi" {
			t.Fatalf("Disable must NOT modify Wi-Fi owned by external proxy (port 6152), got call %v", call)
		}
	}
}

func TestBypassDomainsForTailscaleUserModeOmitsCGNAT(t *testing.T) {
	domains := BypassDomainsForTailscaleUserMode()
	for _, d := range domains {
		if d == "100.64.0.0/10" {
			t.Fatalf("expected User Mode Tailscale bypass list to omit 100.64.0.0/10, got %v", domains)
		}
	}
	if len(domains) != len(DefaultBypassDomains)-1 {
		t.Fatalf("unexpected bypass count: got %d, want %d", len(domains), len(DefaultBypassDomains)-1)
	}
}
