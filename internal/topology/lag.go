package topology

import (
	"context"
	"database/sql"
	"sort"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// lagMemory is how long a member that is down stays part of the aggregate it
// left: where nothing names a broken member's aggregate any more (PAgP,
// static), the next inventory ends its membership minutes into the fault.
const lagMemory = 72 * time.Hour

// LAG is one aggregate with at least two members, as the alerts see it.
type LAG struct {
	Device, DeviceName, Address string
	Port, Name                  string
	Status                      string // of the aggregate: up, down, unknown
	AdminDown                   bool   // the aggregate is shut down on the switch
	Members                     []LAGMember
	// Peer is the device at the other end ("" when no neighbour link names
	// exactly one), and PeerPort its aggregate ("" without one).
	Peer, PeerName, PeerPort string
}

// LAGMember is one member port.
type LAGMember struct {
	Port, Name, Status string
	AdminDown          bool // shut down on the switch
}

// lagLinks is what the database remembers about aggregates: the aggregate a
// port left within lagMemory, and the neighbour port each port was last
// linked to within foldMemory (a link of a dead port runs out of evidence).
type lagLinks struct {
	left  map[string]string // member port -> aggregate port
	peers map[string]End    // port -> the other end
}

func loadLAGLinks(ctx context.Context, tx *sql.Tx, ws string, now time.Time) (lagLinks, error) {
	out := lagLinks{left: map[string]string{}, peers: map[string]End{}}
	rows, err := tx.QueryContext(ctx, `SELECT m.member_port_id, m.lag_port_id FROM lag_members m
		WHERE m.workspace_id=? AND m.valid_to > ? AND NOT EXISTS (SELECT 1 FROM lag_members c
			WHERE c.workspace_id=m.workspace_id AND c.member_port_id=m.member_port_id AND c.valid_to IS NULL)
		ORDER BY m.valid_to DESC, m.lag_port_id`, ws, timefmt.Format(now.Add(-lagMemory)))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var member, lag string
		if err := rows.Scan(&member, &lag); err != nil {
			return out, err
		}
		if _, ok := out.left[member]; !ok {
			out.left[member] = lag
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	links, err := tx.QueryContext(ctx, `SELECT a_device_id, a_port_id, b_device_id, b_port_id FROM links
		WHERE workspace_id=? AND last_seen > ? ORDER BY last_seen DESC, id LIMIT ?`,
		ws, timefmt.Format(now.Add(-foldMemory)), MaxEdges+1)
	if err != nil {
		return out, err
	}
	defer links.Close()
	for links.Next() {
		var a, b End
		if err := links.Scan(&a.Device, &a.Port, &b.Device, &b.Port); err != nil {
			return out, err
		}
		for _, e := range [][2]End{{a, b}, {b, a}} {
			if _, ok := out.peers[e[0].Port]; !ok && e[0].Port != "" {
				out.peers[e[0].Port] = e[1]
			}
		}
	}
	return out, links.Err()
}

// currentStatus prefers the scraped counters' state (every 30 s) over the
// one the collector read.
func (p InspectorPort) currentStatus() string {
	if p.Live != nil && (p.Live.Status == "up" || p.Live.Status == "down") {
		return p.Live.Status
	}
	if s := p.Operational.Status; s == "up" || s == "down" {
		return s
	}
	return OperUnknown
}

// lagsOf lists the aggregates of nodes with their members and far ends.
func lagsOf(nodes []Node, meta map[string]nodeMeta, links lagLinks) []LAG {
	names, lagOf := map[string]string{}, map[string]string{}
	for _, n := range nodes {
		names[n.ID] = n.Name
		for _, p := range meta[n.ID].Ports {
			if p.LAG != "" {
				lagOf[p.ID] = p.LAG
			} else if l := links.left[p.ID]; l != "" {
				lagOf[p.ID] = l
			}
			if len(p.Members) > 0 || p.Kind == "lag" {
				lagOf[p.ID] = p.ID
			}
		}
	}
	var out []LAG
	for _, n := range nodes {
		m := meta[n.ID]
		members := map[string][]InspectorPort{}
		for _, p := range m.Ports {
			switch l := links.left[p.ID]; {
			case p.LAG != "":
				members[p.LAG] = append(members[p.LAG], p)
			case l != "" && p.currentStatus() == "down":
				members[l] = append(members[l], p)
			}
		}
		for _, p := range m.Ports {
			ms := members[p.ID]
			if len(ms) < 2 {
				continue
			}
			l := LAG{Device: n.ID, DeviceName: n.Name, Port: p.ID, Name: p.Name, Status: p.currentStatus(), AdminDown: p.AdminDown}
			if len(m.ManagementAddresses) > 0 {
				l.Address = m.ManagementAddresses[0]
			}
			peers := map[string]string{} // device -> its aggregate
			for _, x := range append([]InspectorPort{p}, ms...) {
				if x.ID != p.ID {
					l.Members = append(l.Members, LAGMember{Port: x.ID, Name: x.Name, Status: x.currentStatus(), AdminDown: x.AdminDown})
				}
				if far, ok := links.peers[x.ID]; ok && far.Device != n.ID && (peers[far.Device] == "" || lagOf[far.Port] != "") {
					peers[far.Device] = lagOf[far.Port]
				}
			}
			if len(peers) == 1 {
				for d, port := range peers {
					l.Peer, l.PeerName, l.PeerPort = d, names[d], port
				}
			}
			sort.Slice(l.Members, func(i, j int) bool { return l.Members[i].Name < l.Members[j].Name })
			out = append(out, l)
		}
	}
	return out
}
