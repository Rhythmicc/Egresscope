package tailscale

import "time"

// MeshPeer represents either the local node or a peer in the joined tailnet.
type MeshPeer struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	DNSName    string   `json:"dnsName,omitempty"`
	Addrs      []string `json:"addrs"`
	OS         string   `json:"os,omitempty"`
	Online     bool     `json:"online"`
	ExitOption bool     `json:"exitOption"`
	IsExitNode bool     `json:"isExitNode"`
	LastSeen   string   `json:"lastSeen,omitempty"`
	KeyExpiry  string   `json:"keyExpiry,omitempty"`
	Routes     []string `json:"routes,omitempty"`
	RxBytes    int64    `json:"rxBytes"`
	TxBytes    int64    `json:"txBytes"`
}

// RuntimeStatus describes the full live Tailscale mesh state exposed by egresscoped.
type RuntimeStatus struct {
	Enabled           bool       `json:"enabled"`
	State             string     `json:"state"` // disabled, starting, needs_login, needs_approval, connected, stopped, error
	LoginState        string     `json:"loginState,omitempty"`
	AuthURL           string     `json:"authUrl,omitempty"`
	LoginError        string     `json:"loginError,omitempty"`
	TailnetName       string     `json:"tailnetName,omitempty"`
	MagicDNSSuffix    string     `json:"magicDnsSuffix,omitempty"`
	Hostname          string     `json:"hostname,omitempty"`
	EffectiveUpstream string     `json:"effectiveUpstream"`
	TailscaleIP       string     `json:"tailscaleIp,omitempty"`
	Self              *MeshPeer  `json:"self,omitempty"`
	ExitNode          string     `json:"exitNode,omitempty"`
	Peers             []MeshPeer `json:"peers,omitempty"`
	OnlineCount       int        `json:"onlineCount"`
	Message           string     `json:"message,omitempty"`
	UpdatedAt         *time.Time `json:"updatedAt,omitempty"`
}

// PingResult reports the path and latency returned by LocalClient.Ping.
type PingResult struct {
	Target    string  `json:"target"`
	LatencyMs float64 `json:"latencyMs"`
	Path      string  `json:"path"` // direct, relay, peer
	Via       string  `json:"via,omitempty"`
	Error     string  `json:"error,omitempty"`
}

func clonePeer(p MeshPeer) MeshPeer {
	out := p
	if len(p.Addrs) > 0 {
		out.Addrs = append([]string(nil), p.Addrs...)
	} else {
		out.Addrs = []string{}
	}
	if len(p.Routes) > 0 {
		out.Routes = append([]string(nil), p.Routes...)
	}
	return out
}

func cloneStatus(s RuntimeStatus) RuntimeStatus {
	out := s
	if s.Self != nil {
		cp := clonePeer(*s.Self)
		out.Self = &cp
	}
	if len(s.Peers) > 0 {
		out.Peers = make([]MeshPeer, len(s.Peers))
		for i := range s.Peers {
			out.Peers[i] = clonePeer(s.Peers[i])
		}
	} else {
		out.Peers = []MeshPeer{}
	}
	if s.UpdatedAt != nil {
		t := *s.UpdatedAt
		out.UpdatedAt = &t
	}
	return out
}
