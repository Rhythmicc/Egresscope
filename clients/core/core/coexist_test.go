package core

import (
	"net"
	"net/netip"
	"testing"
)

func TestDetectExternalTailscaleFromInterfaces(t *testing.T) {
	cases := []struct {
		name      string
		ifaces    []ifaceSummary
		wantIface string
		wantFound bool
	}{
		{
			name: "detects active macOS Tailscale utun5",
			ifaces: []ifaceSummary{
				{Name: "en0", Flags: net.FlagUp, Addrs: []netip.Addr{netip.MustParseAddr("192.168.31.236")}},
				{Name: "utun4", Flags: net.FlagUp, Addrs: []netip.Addr{netip.MustParseAddr("198.18.0.1")}},
				{Name: "utun5", Flags: net.FlagUp, Addrs: []netip.Addr{netip.MustParseAddr("100.64.0.4")}},
			},
			wantIface: "utun5",
			wantFound: true,
		},
		{
			name: "detects Linux tailscale0",
			ifaces: []ifaceSummary{
				{Name: "tailscale0", Flags: net.FlagUp, Addrs: []netip.Addr{netip.MustParseAddr("100.100.1.5")}},
			},
			wantIface: "tailscale0",
			wantFound: true,
		},
		{
			name: "ignores down utun and non-tunnel CGNAT",
			ifaces: []ifaceSummary{
				{Name: "en0", Flags: net.FlagUp, Addrs: []netip.Addr{netip.MustParseAddr("100.64.10.2")}},
				{Name: "utun9", Flags: 0, Addrs: []netip.Addr{netip.MustParseAddr("100.64.0.2")}},
				{Name: "utun4", Flags: net.FlagUp, Addrs: []netip.Addr{netip.MustParseAddr("198.18.0.1")}},
			},
			wantIface: "",
			wantFound: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotIface, gotFound := detectExternalTailscaleFromInterfaces(tc.ifaces)
			if gotFound != tc.wantFound || gotIface != tc.wantIface {
				t.Fatalf("got (%q, %v), want (%q, %v)", gotIface, gotFound, tc.wantIface, tc.wantFound)
			}
		})
	}
}
