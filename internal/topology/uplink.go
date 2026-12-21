package topology

import (
	"sort"
	"strings"
)

// Uplink audit states.
const (
	UplinkHealthy  = "healthy"
	UplinkDegraded = "degraded"
	UplinkUnknown  = "unknown"
)

// UplinkRow is one switch whose upstream path runs over an aggregate (V1
// audit_uplink_redundancy). A switch with a single physical uplink and no
// aggregate is not listed: that is a valid design, not a failure.
type UplinkRow struct {
	Device  string
	Name    string
	Address string
	// Aggregate is the name of the aggregate on the upstream path;
	// Members its member ports and Active the members that are up.
	Aggregate string
	Members   []string
	Active    []string
	// State: healthy (aggregate up with at least two members up),
	// degraded (fewer, or the aggregate down) or unknown (no member data,
	// or a member or the aggregate whose state was not read, so
	// redundancy cannot be confirmed either way).
	State string
}

// UplinkAudit checks the upstream redundancy of every switch: a
// breadth-first walk over the valid edges from the core switches gives
// each device a depth; a switch's uplinks are its edges to a shallower
// neighbour, and when one of them is an aggregate or an aggregate member,
// that aggregate must be up with at least two members up.
func (p *Published) UplinkAudit() []UplinkRow {
	depth := map[string]int{}
	var queue []string
	for _, n := range p.structNodes {
		if n.Role == "core" {
			depth[n.ID] = 0
			queue = append(queue, n.ID)
		}
	}
	adj := map[string][]string{}
	// The valid edges of each device, so a switch's upstream ports cost its
	// own edges, not every edge of the graph.
	byNode := map[string][]Edge{}
	for _, e := range p.Edges {
		if e.Validity != EvidenceValid {
			continue
		}
		byNode[e.A.Device] = append(byNode[e.A.Device], e)
		if e.B.Device != e.A.Device {
			byNode[e.B.Device] = append(byNode[e.B.Device], e)
		}
		if e.A.Device == "" || e.B.Device == "" || e.A.Device == e.B.Device {
			continue
		}
		adj[e.A.Device] = append(adj[e.A.Device], e.B.Device)
		adj[e.B.Device] = append(adj[e.B.Device], e.A.Device)
	}
	for i := 0; i < len(queue); i++ {
		for _, nb := range adj[queue[i]] {
			if _, ok := depth[nb]; !ok {
				depth[nb] = depth[queue[i]] + 1
				queue = append(queue, nb)
			}
		}
	}
	var rows []UplinkRow
	for _, n := range p.structNodes {
		d, ok := depth[n.ID]
		if n.Kind != "switch" || !ok || d == 0 {
			continue
		}
		up := map[string]bool{} // this device's port IDs on the upstream path
		for _, e := range byNode[n.ID] {
			mine, other := e.A, e.B
			if e.B.Device == n.ID {
				mine, other = e.B, e.A
			} else if e.A.Device != n.ID {
				continue
			}
			if od, ok := depth[other.Device]; !ok || od >= d {
				continue
			}
			if mine.Port != "" {
				up[mine.Port] = true
			}
			if mine.LAG != "" {
				up[mine.LAG] = true
			}
		}
		if len(up) == 0 {
			continue
		}
		m := p.meta[n.ID]
		ports := map[string]InspectorPort{}
		for _, pt := range m.Ports {
			ports[pt.ID] = pt
		}
		var agg *InspectorPort
		for _, pt := range m.Ports {
			isLAG := len(pt.Members) > 0 || pt.Kind == "lag"
			if !isLAG {
				continue
			}
			hit := up[pt.ID]
			for _, mb := range pt.Members {
				hit = hit || up[mb]
			}
			if hit && (agg == nil || len(pt.Members) > len(agg.Members)) {
				pt := pt
				agg = &pt
			}
		}
		if agg == nil {
			continue
		}
		row := UplinkRow{Device: n.ID, Name: n.Name, Aggregate: agg.Name, State: UplinkUnknown}
		if len(m.ManagementAddresses) > 0 {
			row.Address = m.ManagementAddresses[0]
		}
		unread := agg.Operational.Status != "up" && agg.Operational.Status != "down"
		for _, id := range agg.Members {
			mp := ports[id]
			name := mp.Name
			if name == "" {
				name = id
			}
			row.Members = append(row.Members, name)
			switch mp.Operational.Status {
			case "up":
				row.Active = append(row.Active, name)
			case "down":
			default:
				unread = true
			}
		}
		switch {
		case len(row.Members) == 0:
		case agg.Operational.Status == "up" && len(row.Members) >= 2 && len(row.Active) >= 2:
			row.State = UplinkHealthy
		case unread:
		default:
			row.State = UplinkDegraded
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := strings.ToLower(rows[i].Name), strings.ToLower(rows[j].Name)
		if a != b {
			return a < b
		}
		return rows[i].Device < rows[j].Device
	})
	return rows
}
