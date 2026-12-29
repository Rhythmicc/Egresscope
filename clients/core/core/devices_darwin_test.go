//go:build darwin && !ios

package core

import (
	"net"
	"testing"
)

func TestParseDarwinARPOutput(t *testing.T) {
	_, subnet, _ := net.ParseCIDR("192.168.31.0/24")
	raw := `
? (192.168.31.1) at a4:a9:30:4b:f3:e9 on en0 ifscope [ethernet]
? (192.168.31.108) at a4:5e:60:1:2:3 on en0 ifscope [ethernet]
? (192.168.31.120) at (incomplete) on en0 ifscope [ethernet]
? (192.168.31.236) at d0:11:e5:e2:53:2e on en0 ifscope permanent [ethernet]
? (192.168.31.255) at ff:ff:ff:ff:ff:ff on en0 ifscope [ethernet]
? (10.64.128.32) at 2e:55:1c:a9:a:6f on feth2667 ifscope [ethernet]
? (192.168.139.2) at da:9b:d0:54:e2:80 on bridge101 ifscope [bridge]
`
	neighbors := parseDarwinARPOutput(raw, "en0", "192.168.31.236", "192.168.31.1", subnet)
	if len(neighbors) != 1 {
		t.Fatalf("expected exactly 1 valid LAN client neighbor on en0, got %+v", neighbors)
	}
	if neighbors[0].IP != "192.168.31.108" || neighbors[0].MAC != "a4:5e:60:01:02:03" {
		t.Fatalf("unexpected neighbor: %+v", neighbors[0])
	}
}
