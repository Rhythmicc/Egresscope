//go:build darwin && !ios

package core

import "testing"

func TestGatewayControllerLifecycle(t *testing.T) {
	sysctls := map[string]int{
		sysctlIPv4Forwarding: 0,
		sysctlIPv4Redirect:   1,
	}
	var firewallCalls int
	g := &gatewayController{
		logFn: func(string, string, string) {},
		readSysctl: func(name string) (int, error) {
			return sysctls[name], nil
		},
		writeSysctl: func(name string, val int) error {
			sysctls[name] = val
			return nil
		},
		unblockFirewall: func() {
			firewallCalls++
		},
	}

	if g.Active() {
		t.Fatal("expected inactive before Reconcile(true)")
	}

	// Idempotent disable when inactive should not touch sysctls.
	if active, err := g.Reconcile(false); err != nil || active {
		t.Fatalf("expected (false, nil), got (%v, %v)", active, err)
	}
	if sysctls[sysctlIPv4Forwarding] != 0 || sysctls[sysctlIPv4Redirect] != 1 {
		t.Fatalf("unexpected sysctl mutation while inactive: %v", sysctls)
	}

	// Enable gateway mode.
	active, err := g.Reconcile(true)
	if err != nil || !active {
		t.Fatalf("expected (true, nil), got (%v, %v)", active, err)
	}
	if sysctls[sysctlIPv4Forwarding] != 1 || sysctls[sysctlIPv4Redirect] != 0 {
		t.Fatalf("expected forwarding=1 redirect=0, got %v", sysctls)
	}
	if firewallCalls != 1 {
		t.Fatalf("expected unblockFirewall called once, got %d", firewallCalls)
	}
	if !g.Active() {
		t.Fatal("expected Active()=true")
	}

	// If external actor resets forwarding=0, Active() detects it and Reconcile(true) heals it.
	sysctls[sysctlIPv4Forwarding] = 0
	if g.Active() {
		t.Fatal("expected Active()=false when kernel forwarding dropped to 0")
	}
	if _, err := g.Reconcile(true); err != nil {
		t.Fatalf("re-assert Reconcile(true) failed: %v", err)
	}
	if sysctls[sysctlIPv4Forwarding] != 1 || firewallCalls != 1 {
		t.Fatalf("expected forwarding healed to 1 without duplicate firewall registration, got sysctls=%v calls=%d", sysctls, firewallCalls)
	}

	// Disable gateway mode restores defaults cleanly.
	active, err = g.Reconcile(false)
	if err != nil || active {
		t.Fatalf("expected (false, nil) on disable, got (%v, %v)", active, err)
	}
	if sysctls[sysctlIPv4Forwarding] != 0 || sysctls[sysctlIPv4Redirect] != 1 {
		t.Fatalf("expected forwarding=0 redirect=1 restored, got %v", sysctls)
	}
	if g.Active() {
		t.Fatal("expected Active()=false after disable")
	}
}
