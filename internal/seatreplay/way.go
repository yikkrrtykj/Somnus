package seatreplay

import (
	"slices"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// Link is a cable from a switch towards the core.
type Link struct {
	Port, PortName         string
	Peer, PeerID, PeerPort string
}

// Step is one switch of the way.
type Step struct {
	ID, Name string
	Core     bool
	Up       []Link
}

// mostCables of an aggregate are listed.
const mostCables = 4

// WayOf is the shortest way from the switch from to a core over the links of
// g, nil when the switch is not in g. A way that reaches no core is the switch
// alone.
func WayOf(g topology.Graph, from string) []Step {
	if _, ok := g.Nodes[from]; !ok {
		return nil
	}
	adj := map[string][]string{}
	for _, e := range g.Edges {
		if e.A.Device != e.B.Device {
			adj[e.A.Device] = append(adj[e.A.Device], e.B.Device)
			adj[e.B.Device] = append(adj[e.B.Device], e.A.Device)
		}
	}
	before := map[string]string{from: ""}
	last := ""
	for queue := []string{from}; len(queue) > 0; queue = queue[1:] {
		if g.Nodes[queue[0]].Role == "core" {
			last = queue[0]
			break
		}
		for _, d := range slices.Compact(slices.Sorted(slices.Values(adj[queue[0]]))) {
			if _, seen := before[d]; !seen {
				before[d] = queue[0]
				queue = append(queue, d)
			}
		}
	}
	if last == "" {
		last = from
	}
	var ids []string
	for d := last; d != ""; d = before[d] {
		ids = append(ids, d)
	}
	slices.Reverse(ids)
	out := make([]Step, len(ids))
	for i, id := range ids {
		n := g.Nodes[id]
		out[i] = Step{ID: id, Name: n.Name, Core: n.Role == "core"}
		if i+1 < len(ids) {
			out[i].Up = cables(g, id, ids[i+1])
		}
	}
	return out
}

func cables(g topology.Graph, a, b string) []Link {
	var out []Link
	for _, e := range g.Edges {
		mine, other := e.A, e.B
		if mine.Device == b {
			mine, other = other, mine
		}
		if mine.Device == a && other.Device == b {
			out = append(out, Link{Port: mine.Port, PortName: mine.PortName, Peer: g.Nodes[b].Name, PeerID: b, PeerPort: other.PortName})
		}
	}
	slices.SortFunc(out, func(a, b Link) int {
		if len(a.PortName) != len(b.PortName) {
			return len(a.PortName) - len(b.PortName)
		}
		if a.PortName < b.PortName {
			return -1
		}
		return 1
	})
	out = slices.CompactFunc(out, func(a, b Link) bool { return a.Port == b.Port && a.Port != "" })
	return out[:min(len(out), mostCables)]
}

// CoresOf are the ways that begin at the cores of g, for a seat whose switch
// is not known.
func CoresOf(g topology.Graph) []Step {
	var out []Step
	for id, n := range g.Nodes {
		if n.Role == "core" {
			out = append(out, Step{ID: id, Name: n.Name, Core: true})
		}
	}
	slices.SortFunc(out, func(a, b Step) int { return strings.Compare(a.ID, b.ID) })
	return out
}
