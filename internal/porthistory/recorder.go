// Package porthistory remembers which switch port every device was on, so
// "the computer in the OB room lagged at 14:20" can be answered with the
// port it was on then.
//
// It reads no switch: the forwarding (FDB) and ARP tables are those the
// collector reads anyway. Once a minute each MAC is placed on its edge port
// and each IP on its MAC; a stay at one port is one row whose end moves
// on, a move is a new row. Rows are kept 30 days.
package porthistory

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

const (
	// Interval is how often the tables are looked at (memory only).
	Interval = time.Minute
	// extendEvery is how often the end of an unchanged stay is written; the
	// current end is always known in memory.
	extendEvery = 10 * time.Minute
	// maxGap ends a stay: seen again later, the device gets a new row.
	maxGap = 30 * time.Minute
	// Retention is how long a stay is kept after its end.
	Retention = 30 * 24 * time.Hour
	// maxRows bounds each table per Workspace, maxTracked the stays
	// followed at once (a MAC flood must not fill the database).
	maxRows    = 200_000
	maxTracked = 20_000
	// batch bounds one write transaction, so the shared writer is not held.
	batch = 500
)

// Source is the collector.
type Source interface {
	FDBTables(ctx context.Context, ws string, now time.Time) ([]snmp.FDBSnapshotDevice, error)
	LookupARPEvidence(ctx context.Context, ws string, now time.Time) ([]collect.ARPEvidenceEntry, error)
	PortAliases(ws string) map[string]string
	PortsToSwitches(ws string, now time.Time) map[string]bool
}

// Topology is the published cabling: a port that leads to another switch
// is never where a device is plugged in.
type Topology interface {
	Get(ws string) (*topology.Published, bool)
}

// Service records and looks up stays.
type Service struct {
	Store    *storage.Store
	Source   Source
	Topology Topology // may be nil

	mu sync.Mutex
	ws map[string]*tracked
	// limits are the traffic limits read so far; limitsGen changes with
	// every write, so a read from before one is not kept.
	limits    map[string]map[string]Limit
	limitsGen int
}

// tracked is what is followed in one Workspace.
type tracked struct {
	places    map[string]*stay // MAC
	addresses map[string]*stay // IP|MAC
	ended     []change         // stays a new one replaced, not stored yet
}

// stay is one row being extended.
type stay struct {
	device, port string // places only
	macs         int
	first, last  time.Time
	written      time.Time // last_seen in the database; zero: not stored yet
	storedMACs   int
	present      bool // seen in the newest table
}

// New returns a Service.
func New(store *storage.Store, src Source, topo Topology) *Service {
	return &Service{Store: store, Source: src, Topology: topo, ws: map[string]*tracked{}}
}

// Run records every active Workspace until ctx ends, then writes the ends
// of the stays it follows.
func (s *Service) Run(ctx context.Context, active func(context.Context) ([]string, error), report func(ws string, err error)) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			end, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			for _, ws := range s.followed() {
				if err := s.save(end, ws, true); err != nil {
					report(ws, err)
				}
			}
			return
		case now := <-t.C:
			list, err := active(ctx)
			if err != nil {
				report("", err)
				continue
			}
			for _, ws := range list {
				if err := s.Tick(ctx, ws, now); err != nil && ctx.Err() == nil {
					report(ws, err)
				}
			}
			s.keep(list)
		}
	}
}

func (s *Service) followed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.ws))
	for ws := range s.ws {
		out = append(out, ws)
	}
	return out
}

// keep forgets the Workspaces that are not active any more.
func (s *Service) keep(active []string) {
	on := map[string]bool{}
	for _, ws := range active {
		on[ws] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for ws := range s.ws {
		if !on[ws] {
			delete(s.ws, ws)
		}
	}
}

// Tick places every device of ws as the tables show it now.
func (s *Service) Tick(ctx context.Context, ws string, now time.Time) error {
	if err := s.load(ctx, ws, now); err != nil {
		return err
	}
	tables, err := s.Source.FDBTables(ctx, ws, now)
	if err != nil {
		return err
	}
	arp, err := s.Source.LookupARPEvidence(ctx, ws, now)
	if err != nil {
		return err
	}
	uplink, core := s.uplinks(ws, now)
	found := place(tables, uplink, core)
	read := map[string]time.Time{}
	for _, t := range tables {
		read[t.DeviceID] = t.ReadAt
	}
	s.mu.Lock()
	w := s.ws[ws]
	if w == nil { // forgotten meanwhile
		s.mu.Unlock()
		return nil
	}
	for mac, cur := range w.places {
		if _, ok := found[mac]; !ok {
			cur.present = false
		}
	}
	for mac, p := range found {
		cur := w.places[mac]
		// The switch the device was on has not answered lately: its uplink
		// on the next switch is no proof of a move.
		if cur != nil && cur.port != p.port && now.Sub(cur.last) < maxGap {
			if _, ok := read[cur.device]; !ok {
				continue
			}
		}
		w.follow(w.places, mac, p, false)
	}
	seen := map[string]bool{}
	for _, a := range arp {
		mac := snmp.NormalizeMAC(a.MAC)
		if !a.Confirmed || a.Own || a.IP == "" || mac == "" {
			continue
		}
		k := a.IP + "|" + mac
		seen[k] = true
		w.follow(w.addresses, k, stay{first: a.ObservedAt, last: a.ObservedAt, macs: 1, present: true}, true)
	}
	for k, cur := range w.addresses {
		cur.present = seen[k]
	}
	s.mu.Unlock()
	return s.save(ctx, ws, false)
}

// follow extends the stay of key by what is seen now, or starts a new one.
func (w *tracked) follow(m map[string]*stay, key string, now stay, addr bool) {
	cur := m[key]
	switch {
	case cur == nil:
		if len(m) < maxTracked {
			m[key] = &now
		}
	case cur.port == now.port && now.last.Sub(cur.last) <= maxGap:
		if now.last.After(cur.last) {
			cur.last = now.last
		}
		cur.macs, cur.present = now.macs, true
	case now.last.After(cur.last): // an older read never moves a device
		if cur.last.After(cur.written) {
			w.ended = append(w.ended, change{key, addr, *cur})
		}
		m[key] = &now
	}
}

// uplinks are the ports that lead to another switch: those the topology has a
// cable for, and those whose neighbour is a switch it could not link yet. core
// are the core switches.
func (s *Service) uplinks(ws string, now time.Time) (uplink, core map[string]bool) {
	uplink, core = s.Source.PortsToSwitches(ws, now), map[string]bool{}
	if uplink == nil {
		uplink = map[string]bool{}
	}
	var pub *topology.Published
	if s.Topology != nil {
		pub, _ = s.Topology.Get(ws)
	}
	if pub == nil {
		return uplink, core
	}
	isSwitch := map[string]bool{}
	for _, n := range pub.Nodes {
		core[n.ID] = n.Role == "core"
		isSwitch[n.ID] = (n.Kind == "switch" || n.Kind == "router") && n.IdentityState == "verified"
	}
	for _, e := range pub.Edges {
		if e.Validity != topology.EvidenceValid {
			continue
		}
		for _, x := range [][2]topology.End{{e.A, e.B}, {e.B, e.A}} {
			if isSwitch[x[1].Device] {
				uplink[x[0].Port] = true
				if x[0].LAG != "" {
					uplink[x[0].LAG] = true
				}
			}
		}
	}
	return uplink, core
}

// place finds the port each MAC is plugged into: of the ports it is
// learned on, those that lead to another switch are left out and the one
// with the fewest MACs is taken, an access switch before the core. Two
// equally good ports are no answer.
func place(tables []snmp.FDBSnapshotDevice, uplink, core map[string]bool) map[string]stay {
	type candidate struct {
		stay
		tie bool
	}
	best := map[string]candidate{}
	for _, t := range tables {
		for _, x := range t.Entries {
			if uplink[x.PortID] || !unicast(x.MAC) {
				continue
			}
			c := candidate{stay: stay{device: t.DeviceID, port: x.PortID, macs: max(x.PortMACs, 1), first: x.Seen, last: x.Seen, present: true}}
			b, ok := best[x.MAC]
			if !ok {
				best[x.MAC] = c
				continue
			}
			if b.port == c.port {
				continue // the same MAC in another VLAN
			}
			switch {
			case c.macs < b.macs || c.macs == b.macs && core[b.device] && !core[c.device]:
				best[x.MAC] = c
			case c.macs == b.macs && core[b.device] == core[c.device]:
				b.tie = true
				best[x.MAC] = b
			}
		}
	}
	out := make(map[string]stay, len(best))
	for mac, c := range best {
		if !c.tie {
			out[mac] = c.stay
		}
	}
	return out
}

// unicast: a MAC of one device (not multicast, broadcast or empty).
func unicast(mac string) bool {
	return len(mac) == 17 && mac != "00:00:00:00:00:00" && !strings.ContainsRune("13579bdf", rune(mac[1]))
}

// load reads the newest stays of ws once after a start, so a restart
// extends them instead of beginning new rows.
func (s *Service) load(ctx context.Context, ws string, now time.Time) error {
	s.mu.Lock()
	_, ok := s.ws[ws]
	s.mu.Unlock()
	if ok {
		return nil
	}
	w := &tracked{places: map[string]*stay{}, addresses: map[string]*stay{}}
	since := timefmt.Format(now.Add(-maxGap))
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return errors.Join(
			each(ctx, tx, func(r *sql.Rows) error {
				var mac, first, last string
				c := &stay{}
				if err := r.Scan(&mac, &c.device, &c.port, &c.macs, &first, &last); err != nil {
					return err
				}
				if err := c.times(first, last); err != nil {
					return err
				}
				if b := w.places[mac]; b == nil || c.last.After(b.last) {
					w.places[mac] = c
				}
				return nil
			}, `SELECT mac, device_id, port_id, port_macs, first_seen, last_seen FROM port_attachments WHERE workspace_id=? AND last_seen>=?`, ws, since),
			each(ctx, tx, func(r *sql.Rows) error {
				var ip, mac, first, last string
				c := &stay{macs: 1}
				if err := r.Scan(&ip, &mac, &first, &last); err != nil {
					return err
				}
				if err := c.times(first, last); err != nil {
					return err
				}
				if b := w.addresses[ip+"|"+mac]; b == nil || c.last.After(b.last) {
					w.addresses[ip+"|"+mac] = c
				}
				return nil
			}, `SELECT ip, mac, first_seen, last_seen FROM address_macs WHERE workspace_id=? AND last_seen>=?`, ws, since),
		)
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.ws[ws] == nil {
		s.ws[ws] = w
	}
	s.mu.Unlock()
	return nil
}

func (c *stay) times(first, last string) (err error) {
	if c.first, err = timefmt.Parse(first); err != nil {
		return err
	}
	c.last, err = timefmt.Parse(last)
	c.written, c.storedMACs = c.last, c.macs
	return err
}

func each(ctx context.Context, tx *sql.Tx, scan func(*sql.Rows) error, q string, args ...any) error {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// change is one row to write.
type change struct {
	key  string // MAC, or IP|MAC
	addr bool
	row  stay
}

func (c change) id() string { return c.key + "|" + timefmt.Format(c.row.first) }

// save writes the stays that are new, moved on by extendEvery or changed
// their number of MACs; all writes every end that is not stored yet.
func (s *Service) save(ctx context.Context, ws string, all bool) error {
	var list []change
	s.mu.Lock()
	w := s.ws[ws]
	if w == nil {
		s.mu.Unlock()
		return nil
	}
	list = append(list, w.ended...)
	for addr, m := range map[bool]map[string]*stay{false: w.places, true: w.addresses} {
		for k, c := range m {
			// A device that left: its end is written once.
			due := c.written.IsZero() || c.last.Sub(c.written) >= extendEvery || c.storedMACs == 1 != (c.macs == 1) ||
				c.last.After(c.written) && (all || !c.present)
			if due {
				list = append(list, change{k, addr, *c})
			}
		}
	}
	s.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].key < list[j].key })
	for len(list) > 0 {
		n := min(len(list), batch)
		if err := s.Store.Write(ctx, func(tx *sql.Tx) error { return write(ctx, tx, ws, list[:n]) }); err != nil {
			return err
		}
		s.stored(ws, list[:n])
		list = list[n:]
	}
	return nil
}

func write(ctx context.Context, tx *sql.Tx, ws string, list []change) error {
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM workspaces WHERE id=?`, ws).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	place, err := tx.PrepareContext(ctx, `INSERT INTO port_attachments (workspace_id, mac, device_id, port_id, port_macs, first_seen, last_seen) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT (workspace_id, mac, first_seen) DO UPDATE SET last_seen=excluded.last_seen, port_macs=excluded.port_macs`)
	if err != nil {
		return err
	}
	defer place.Close()
	address, err := tx.PrepareContext(ctx, `INSERT INTO address_macs (workspace_id, ip, mac, first_seen, last_seen) VALUES (?,?,?,?,?)
		ON CONFLICT (workspace_id, ip, mac, first_seen) DO UPDATE SET last_seen=excluded.last_seen`)
	if err != nil {
		return err
	}
	defer address.Close()
	for _, c := range list {
		first, last := timefmt.Format(c.row.first), timefmt.Format(c.row.last)
		if c.addr {
			ip, mac, _ := strings.Cut(c.key, "|")
			_, err = address.ExecContext(ctx, ws, ip, mac, first, last)
		} else {
			_, err = place.ExecContext(ctx, ws, c.key, c.row.device, c.row.port, c.row.macs, first, last)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// stored notes what the database now holds.
func (s *Service) stored(ws string, list []change) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.ws[ws]
	if w == nil {
		return
	}
	done := map[string]bool{}
	for _, c := range list {
		done[c.id()] = true
	}
	w.ended = slices.DeleteFunc(w.ended, func(c change) bool { return done[c.id()] })
	for _, c := range list {
		m := w.places
		if c.addr {
			m = w.addresses
		}
		if cur := m[c.key]; cur != nil && cur.first.Equal(c.row.first) {
			cur.written, cur.storedMACs = c.row.last, c.row.macs
		}
	}
}

// Prune deletes the stays that ended before the retention, and the oldest
// beyond the row bound.
func (s *Service) Prune(ctx context.Context, ws string, now time.Time) error {
	s.forget(ws, now)
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{"port_attachments", "address_macs"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE workspace_id=? AND last_seen<?`, ws, timefmt.Format(now.Add(-Retention))); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE workspace_id=? AND last_seen<=(SELECT last_seen FROM `+table+`
				WHERE workspace_id=? ORDER BY last_seen DESC LIMIT 1 OFFSET ?)`, ws, ws, maxRows); err != nil {
				return err
			}
		}
		return nil
	})
}

// forget stops following what left long ago.
func (s *Service) forget(ws string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.ws[ws]
	if w == nil {
		return
	}
	for _, m := range []map[string]*stay{w.places, w.addresses} {
		for k, c := range m {
			if !c.present && !c.last.After(c.written) && now.Sub(c.last) > maxGap {
				delete(m, k)
			}
		}
	}
}
