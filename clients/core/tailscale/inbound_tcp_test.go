package tailscale

import (
	"testing"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

func TestIsProtectedLocalPort(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	svc := NewService(store, nil, nil)
	svc.SetLocalIPCPort(19098)
	bPort := svc.BridgePort()
	dPort := svc.DNSPort()

	// Internal control & bridge ports must always be blocked from remote tailnet peers.
	for _, blocked := range []uint16{0, 19098, 9090, uint16(bPort), uint16(dPort), 7890} {
		if !svc.isProtectedLocalPort(blocked) {
			t.Fatalf("expected port %d to be protected", blocked)
		}
	}

	// Host services (SSH 22, VNC/Screen Sharing 5900, SMB 445, HTTP 8080) must be allowed.
	for _, allowed := range []uint16{22, 445, 3283, 5900, 8080} {
		if svc.isProtectedLocalPort(allowed) {
			t.Fatalf("expected host service port %d to be allowed", allowed)
		}
	}

	// When AllowLAN or GatewayMode is enabled, mixedPort (7890) is intentionally shared.
	_, err = store.Update(func(st *config.AppState) error {
		st.Settings.GatewayMode = true
		return nil
	})
	if err != nil {
		t.Fatalf("store.Update: %v", err)
	}
	if svc.isProtectedLocalPort(7890) {
		t.Fatal("expected mixedPort 7890 to be allowed when GatewayMode is enabled")
	}
}
