package topology

import (
	"net/netip"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

// PortLoad is one switch port of the published view with its current
// counters and what the cabling says is behind it.
type PortLoad struct {
	DeviceID, Device, Address string
	PortID, Port, Kind        string
	// LAG is the aggregate the port belongs to.
	LAG       string
	Index     *IndexWindow
	AdminDown bool
	Status    string
	Live      *infra.PortMetrics
	// PeerID, Peer and PeerPort are the other end of its cable, when that
	// is a known device; PeerKind is what that is.
	PeerID, Peer, PeerPort, PeerKind string
	// Link: it leads to a switch, a router or a firewall, also when the
	// neighbour was last heard some time ago or only its address is learned.
	Link bool
	// Uplink: the way to the core.
	Uplink bool
}

// Current returns the port's counters while they are valid at now.
func (l PortLoad) Current(now time.Time) *infra.PortMetrics {
	if l.Live == nil || l.Live.ValidUntil == nil {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, *l.Live.ValidUntil); err != nil || !now.Before(t) {
		return nil
	}
	return l.Live
}

// PortLoads lists the ports of every switch (no I/O).
func (p *Published) PortLoads() []PortLoad {
	type end struct{ device, port string }
	peer := map[string]end{}
	adj := map[string][]string{}
	link := map[string]bool{}
	for _, f := range p.FirewallPorts {
		link[f.PortID] = true
	}
	for _, e := range p.Edges {
		for _, x := range [][2]End{{e.A, e.B}, {e.B, e.A}} {
			if i, ok := p.byNode[x[1].Device]; ok && carries(p.Nodes[i].Kind) {
				link[x[0].Port] = true
				if x[0].LAG != "" {
					link[x[0].LAG] = true
				}
			}
		}
		if e.Validity != EvidenceValid {
			continue
		}
		adj[e.A.Device] = append(adj[e.A.Device], e.B.Device)
		adj[e.B.Device] = append(adj[e.B.Device], e.A.Device)
		for _, x := range [][2]End{{e.A, e.B}, {e.B, e.A}} {
			peer[x[0].Port] = end{x[1].Device, x[1].PortName}
			if x[0].LAG != "" {
				peer[x[0].LAG] = end{x[1].Device, ""}
			}
		}
	}
	// up is the next device on the way to the core.
	up := map[string]string{}
	var queue []string
	for _, n := range p.Nodes {
		if n.Role == "core" {
			up[n.ID] = ""
			queue = append(queue, n.ID)
		}
	}
	for ; len(queue) > 0; queue = queue[1:] {
		for _, d := range adj[queue[0]] {
			if _, seen := up[d]; !seen {
				up[d] = queue[0]
				queue = append(queue, d)
			}
		}
	}
	var out []PortLoad
	for _, n := range p.Nodes {
		if n.Kind != "switch" && n.Kind != "router" {
			continue
		}
		m := p.meta[n.ID]
		address := ""
		for _, a := range m.ManagementAddresses {
			if x, err := netip.ParseAddr(a); err == nil && x.Is4() {
				address = x.String()
				break
			}
		}
		for _, port := range m.Ports {
			l := PortLoad{DeviceID: n.ID, Device: n.Name, Address: address, PortID: port.ID, Port: port.Name, Kind: port.Kind, LAG: port.LAG,
				Index: port.Index, AdminDown: port.AdminDown, Status: port.Operational.Status, Live: port.Live,
				Link: link[port.ID] || port.LAG != "" && link[port.LAG]}
			if x, ok := peer[port.ID]; ok {
				l.PeerID, l.PeerPort = x.device, x.port
				if i, ok := p.byNode[x.device]; ok {
					l.Peer, l.PeerKind = p.Nodes[i].Name, p.Nodes[i].Kind
				}
				l.Uplink = up[n.ID] != "" && up[n.ID] == x.device
			}
			out = append(out, l)
		}
	}
	return out
}

// carries: a device of this kind passes on the traffic of others.
func carries(kind string) bool { return kind == "switch" || kind == "router" || kind == "firewall" }

// NetworkAddresses are the management addresses of the switches, routers and
// firewalls.
func (p *Published) NetworkAddresses() []string {
	var out []string
	for _, n := range p.Nodes {
		if carries(n.Kind) {
			out = append(out, p.meta[n.ID].ManagementAddresses...)
		}
	}
	return out
}

// Device returns the name and the management addresses of a node.
func (p *Published) Device(id string) (name string, addresses []string, ok bool) {
	i, ok := p.byNode[id]
	if !ok {
		return "", nil, false
	}
	return p.Nodes[i].Name, append([]string(nil), p.meta[id].ManagementAddresses...), true
}
