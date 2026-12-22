package topology

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Alert folding needs to know what hangs under a device after it died. By
// then the evidence is gone: neighbours of a dead switch expire after a few
// collection periods, and its forwarding table ages out. Fold keeps the last
// known cabling for that purpose only; the drawn topology does not use it.

// Fold is the last known cabling below each device.
type Fold struct {
	// Links are neighbour links that are not valid backbone edges.
	Links []FoldLink
	// Switch is, per AP address, the switch it was last learned on.
	Switch map[string]string
}

// FoldLink is a link that ran out of evidence, or one with an AP. LastA /
// LastB tell whether it was still valid when the device at that end was
// last heard of, on any link: true for the links a device had when it went
// down, false for one it had lost before (re-cabled).
type FoldLink struct {
	A, B         string
	LastA, LastB bool
}

const (
	// foldMemory bounds how long lost cabling is remembered.
	foldMemory = 7 * 24 * time.Hour
	// foldRelocate is how often a located AP is looked up again, and
	// foldLookups how many lookups one refresh makes.
	foldRelocate = time.Minute
	foldLookups  = 128
)

// loadFoldLinks reads the links of the last foldMemory between devices that
// are not retired, APs included. A link that is a valid edge of g is left
// out; of the links on one port only the newest counts.
func loadFoldLinks(ctx context.Context, tx *sql.Tx, ws string, g Graph, now time.Time) ([]FoldLink, error) {
	rows, err := tx.QueryContext(ctx, `SELECT l.id, l.a_device_id, l.a_port_id, l.b_device_id, l.b_port_id, l.last_seen, l.expires_at
		FROM links l
		JOIN devices da ON da.workspace_id=l.workspace_id AND da.id=l.a_device_id AND da.lifecycle <> 'retired'
		JOIN devices db ON db.workspace_id=l.workspace_id AND db.id=l.b_device_id AND db.lifecycle <> 'retired'
		WHERE l.workspace_id=? AND l.last_seen > ? ORDER BY l.last_seen DESC, l.id LIMIT ?`,
		ws, timefmt.Format(now.Add(-foldMemory)), MaxEdges+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type row struct{ id, a, b, expires string }
	var list []row
	lastHeard := map[string]string{} // device -> newest last_seen
	portTaken := map[string]bool{}
	for rows.Next() {
		var r row
		var pa, pb, seen string
		if err := rows.Scan(&r.id, &r.a, &pa, &r.b, &pb, &seen, &r.expires); err != nil {
			return nil, err
		}
		for _, d := range []string{r.a, r.b} {
			if seen > lastHeard[d] {
				lastHeard[d] = seen
			}
		}
		if r.a == r.b || portTaken[pa] || portTaken[pb] {
			continue
		}
		portTaken[pa], portTaken[pb] = true, true
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []FoldLink
	for _, r := range list {
		if e, ok := g.Edges[r.id]; ok && e.Validity == EvidenceValid {
			continue
		}
		l := FoldLink{A: r.a, B: r.b, LastA: r.expires > lastHeard[r.a], LastB: r.expires > lastHeard[r.b]}
		if l.LastA || l.LastB {
			out = append(out, l)
		}
	}
	return out, nil
}

// apPlace is where an AP address was last learned: at is when (device ""
// while it never was, or too long ago) and tried when it was last looked up,
// found or not.
type apPlace struct {
	device    string
	at, tried time.Time
}

// locateAPs updates where the AP Ping targets are learned: the switch whose
// non-uplink port holds the AP's MAC (its port also learns the wireless
// clients, so it need not be a single-device edge port). An AP that cannot
// be located now keeps its last place.
func locateAPs(ctx context.Context, ws string, known map[string]apPlace, pv *ping.View, swPorts map[string]SwitchPortRef, arp ARPLookup, fdb FDBLookup, now time.Time) map[string]apPlace {
	next := map[string]apPlace{}
	var due []string
	for _, t := range pv.Targets {
		if t.Group != ping.GroupAP || t.Address == "" {
			continue
		}
		p := known[t.Address]
		if now.Sub(p.at) > foldMemory {
			p.device = ""
		}
		next[t.Address] = p
		if p.device == "" || now.Sub(p.at) >= foldRelocate {
			due = append(due, t.Address)
		}
	}
	if len(due) == 0 || arp == nil || fdb == nil {
		return next
	}
	rows, err := arp.LookupARPEvidence(ctx, ws, now)
	if err != nil {
		return next
	}
	macs := arpIndex(rows)
	// The longest unchecked first, so every AP gets its turn: by the last
	// attempt, since an AP that cannot be located would stay in front.
	sort.Slice(due, func(i, j int) bool {
		if a, b := next[due[i]].tried, next[due[j]].tried; !a.Equal(b) {
			return a.Before(b)
		}
		return due[i] < due[j]
	})
	looked := 0
	for _, addr := range due {
		if len(macs[addr]) != 1 {
			continue
		}
		if looked++; looked > foldLookups {
			break
		}
		for mac := range macs[addr] {
			locs, err := fdb.LookupFDBEvidence(ctx, ws, mac, inventory.FDBEvidencePolicy{}, now)
			if err != nil {
				return next
			}
			p := next[addr]
			p.tried = now
			next[addr] = p
			on := map[string]bool{}
			for _, l := range locs {
				if l.Evidence.Level == inventory.FDBUnknown || l.Evidence.PortRole != inventory.PortRoleEdge && l.Evidence.PortRole != inventory.PortRoleShared {
					continue
				}
				if ref, ok := swPorts[l.Address+"|"+strconv.Itoa(l.IfIndex)]; ok {
					on[ref.DeviceID] = true
				}
			}
			if len(on) != 1 {
				continue
			}
			for dev := range on {
				next[addr] = apPlace{device: dev, at: now, tried: now}
			}
		}
	}
	return next
}
