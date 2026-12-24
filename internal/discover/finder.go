package discover

import (
	"context"
	"database/sql"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

const (
	// Interval between two sweeps of the same ranges; a changed range is
	// swept at once.
	Interval = 5 * time.Minute
	// Between two sweeps only the addresses that did not answer are tried,
	// one request each, evenly spread over quickEvery and never closer than
	// quickGap: a switch that is plugged in is found within seconds, those
	// already found get no request more, and the gateway, which looks for
	// every silent address by ARP, has ten a second to do at most.
	quickEvery = 10 * time.Second
	quickGap   = 100 * time.Millisecond
	// Retention keeps a confirmed switch that stopped answering (V1
	// DEFAULT_RETENTION_SECONDS): it stays monitored, so its outage
	// alerts, and leaves by itself once it has clearly been taken away.
	Retention = 24 * time.Hour

	probeWorkers = 32
	maxName      = 64
)

// ProbeFunc reads the SNMP identity of one address.
type ProbeFunc func(ctx context.Context, a netip.Addr, cred snmp.Credentials) (Identity, error)

// SNMPProbe is the real probe: one request, repeated once when lost.
func SNMPProbe(ctx context.Context, a netip.Addr, cred snmp.Credentials) (Identity, error) {
	lim := snmp.DefaultLimits()
	lim.RequestTimeout, lim.Retries = time.Second, 1
	id, err := snmp.ReadIdentity(ctx, netip.AddrPortFrom(a, 161), cred, lim)
	return Identity{Descr: id.SysDescr, ObjectID: id.SysObjectID, Name: id.SysName, Services: id.SysServices}, err
}

// SNMPQuickProbe is a single request. One that is lost is asked again in
// the next round.
func SNMPQuickProbe(ctx context.Context, a netip.Addr, cred snmp.Credentials) (Identity, error) {
	lim := snmp.DefaultLimits()
	lim.RequestTimeout, lim.Retries = time.Second, 0
	id, err := snmp.ReadIdentity(ctx, netip.AddrPortFrom(a, 161), cred, lim)
	return Identity{Descr: id.SysDescr, ObjectID: id.SysObjectID, Name: id.SysName, Services: id.SysServices}, err
}

// Found is one switch in a range.
type Found struct {
	Address netip.Addr
	Name    string
	// Role by the present ranges: access or stage.
	Role      string
	FirstSeen time.Time
	LastSeen  time.Time
}

// Unconfirmed is an address that answers SNMP without being recognised as
// a switch; the operator can still list it by hand.
type Unconfirmed struct {
	Address netip.Addr
	Name    string
	Verdict Verdict
}

// Status is the state of one Workspace's discovery.
type Status struct {
	Addresses int
	Running   bool
	// LastSweep is when the last complete sweep of the current ranges
	// ended (zero: none yet).
	LastSweep   time.Time
	Found       []Found
	Unconfirmed []Unconfirmed
}

type wsState struct {
	spec        collect.Discovery
	running     bool
	due         bool
	lastSweep   time.Time
	found       map[netip.Addr]Found
	unconfirmed []Unconfirmed
	// spoke are the addresses that answered and are no switch to monitor.
	spoke map[netip.Addr]bool
	// epoch changes with the ranges and is never used twice, also when the
	// discovery is removed and set up again: a sweep of the previous ranges
	// never writes its result over the new ones.
	epoch int
}

// Finder sweeps the ranges of every Workspace and keeps what it found.
type Finder struct {
	Store  *storage.Store
	Logger *slog.Logger
	Probe  ProbeFunc
	// QuickProbe tries a silent address between two sweeps (nil: none is).
	QuickProbe ProbeFunc
	// OnChange runs after a sweep added, renamed or removed a switch.
	OnChange func(ctx context.Context)
	Now      func() time.Time

	mu     sync.Mutex
	ws     map[string]*wsState
	listed map[netip.Addr]bool
	// owned are the devices each Workspace lists by hand outside the
	// collection section, by the plan that lists them ("infra", "monitor").
	owned  map[string]map[netip.Addr]map[string]bool
	epochs int
	wake   chan struct{}
	loaded bool
	rows   map[string]map[netip.Addr]Found
}

// New builds a finder.
func New(st *storage.Store, log *slog.Logger) *Finder {
	return &Finder{Store: st, Logger: log, Probe: SNMPProbe, Now: time.Now, ws: map[string]*wsState{}, rows: map[string]map[netip.Addr]Found{}, wake: make(chan struct{}, 1)}
}

// Configure sets the ranges of every Workspace and the addresses that are
// configured by hand anywhere: those are never probed and never listed as
// found. A Workspace not named has no discovery.
func (f *Finder) Configure(ctx context.Context, specs map[string]collect.Discovery, listed map[netip.Addr]bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadLocked(ctx)
	f.listed = listed
	for id := range f.ws {
		if _, ok := specs[id]; !ok {
			delete(f.ws, id)
		}
	}
	kick := false
	for id, spec := range specs {
		st := f.ws[id]
		if st == nil {
			st = &wsState{found: f.rows[id]}
			if st.found == nil {
				st.found = map[netip.Addr]Found{}
			}
			f.ws[id] = st
		} else if sameSpec(st.spec, spec) {
			st.spec = spec
			continue
		} else {
			st.lastSweep, st.unconfirmed, st.spoke = time.Time{}, nil, nil
		}
		f.epochs++
		st.epoch = f.epochs
		st.spec, st.due, kick = spec, true, true
	}
	if kick {
		select {
		case f.wake <- struct{}{}:
		default:
		}
	}
}

// Own replaces the devices that the Workspaces list by hand in one plan.
// Such a device stays with its Workspace: no other one finds it.
func (f *Finder) Own(plan string, devices map[netip.Addr]map[string]bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owned == nil {
		f.owned = map[string]map[netip.Addr]map[string]bool{}
	}
	f.owned[plan] = devices
}

// takenLocked reports whether ws leaves a alone: it is a collection target
// or a firewall, or another Workspace lists it by hand.
func (f *Finder) takenLocked(ws string, a netip.Addr) bool {
	if f.listed[a] {
		return true
	}
	other := false
	for _, plan := range f.owned {
		if plan[a][ws] {
			return false
		}
		other = other || len(plan[a]) > 0
	}
	return other
}

// Workspaces lists the Workspaces with a found switch, sorted.
func (f *Finder) Workspaces() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for id := range f.ws {
		if len(f.visibleLocked(id)) > 0 {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func sameSpec(a, b collect.Discovery) bool {
	if a.Role != b.Role || a.Credential != b.Credential || len(a.Addresses) != len(b.Addresses) {
		return false
	}
	for i := range a.Addresses {
		if a.Addresses[i] != b.Addresses[i] {
			return false
		}
	}
	return true
}

// loadLocked reads the stored switches once, so that they are monitored
// from the first plan after a restart.
func (f *Finder) loadLocked(ctx context.Context) {
	if f.loaded {
		return
	}
	rows, err := f.Store.Reader().QueryContext(ctx, `SELECT workspace_id, address, name, first_seen_at, last_seen_at FROM discovered_switches`)
	if err != nil {
		f.Logger.Warn("found switches unreadable; retried at the next reload", "error", err.Error())
		return
	}
	defer rows.Close()
	all := map[string]map[netip.Addr]Found{}
	for rows.Next() {
		var ws, addr, name, first, last string
		if err := rows.Scan(&ws, &addr, &name, &first, &last); err != nil {
			f.Logger.Warn("found switches unreadable; retried at the next reload", "error", err.Error())
			return
		}
		a, errA := netip.ParseAddr(addr)
		fs, errF := timefmt.Parse(first)
		ls, errL := timefmt.Parse(last)
		if errA != nil || errF != nil || errL != nil {
			continue
		}
		if all[ws] == nil {
			all[ws] = map[netip.Addr]Found{}
		}
		all[ws][a] = Found{Address: a, Name: name, FirstSeen: fs, LastSeen: ls}
	}
	if rows.Err() == nil {
		f.rows, f.loaded = all, true
		// A Workspace configured while the read failed takes them now.
		for id, st := range f.ws {
			for a, x := range all[id] {
				if _, ok := st.found[a]; !ok {
					st.found[a] = x
				}
			}
		}
	}
}

// visibleLocked lists the switches of ws that are inside its present
// ranges, not configured by hand and not already found by a Workspace
// earlier in ID order (one device is polled for one Workspace).
func (f *Finder) visibleLocked(ws string) []Found {
	st := f.ws[ws]
	if st == nil {
		return nil
	}
	in := map[netip.Addr]bool{}
	for _, a := range st.spec.Addresses {
		in[a] = !f.takenLocked(ws, a)
	}
	for id, o := range f.ws {
		if id >= ws {
			continue
		}
		mine := map[netip.Addr]bool{}
		for _, a := range o.spec.Addresses {
			mine[a] = true
		}
		for a := range o.found {
			if mine[a] && !f.takenLocked(id, a) {
				in[a] = false
			}
		}
	}
	var out []Found
	for a, x := range st.found {
		if in[a] {
			x.Role = st.spec.RoleOf(a)
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address.Less(out[j].Address) })
	return out
}

// Found returns the switches of ws to monitor.
func (f *Finder) Found(ws string) []Found {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.visibleLocked(ws)
}

// Status returns the discovery state of ws; false when it has no range.
func (f *Finder) Status(ws string) (Status, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.ws[ws]
	if st == nil {
		return Status{}, false
	}
	return Status{Addresses: len(st.spec.Addresses), Running: st.running || st.due, LastSweep: st.lastSweep,
		Found: f.visibleLocked(ws), Unconfirmed: append([]Unconfirmed(nil), st.unconfirmed...)}, true
}

// Run sweeps until ctx ends.
func (f *Finder) Run(ctx context.Context) {
	tick := time.NewTicker(Interval)
	defer tick.Stop()
	var quick sync.WaitGroup
	defer quick.Wait()
	quick.Go(func() { f.runQuick(ctx) })
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			f.mu.Lock()
			for _, st := range f.ws {
				st.due = true
			}
			f.mu.Unlock()
		case <-f.wake:
		}
		f.sweepDue(ctx)
	}
}

func (f *Finder) sweepDue(ctx context.Context) {
	f.mu.Lock()
	var ids []string
	for id, st := range f.ws {
		if st.due {
			ids = append(ids, id)
		}
	}
	f.mu.Unlock()
	sort.Strings(ids)
	changed := false
	for _, id := range ids {
		changed = f.sweep(ctx, id) || changed
	}
	if changed && f.OnChange != nil && ctx.Err() == nil {
		f.OnChange(ctx)
	}
}

type reading struct {
	id Identity
	ok bool
}

// sweep probes the ranges of one Workspace once and reports whether the
// switches to monitor changed.
func (f *Finder) sweep(ctx context.Context, ws string) bool {
	f.mu.Lock()
	st := f.ws[ws]
	if st == nil {
		f.mu.Unlock()
		return false
	}
	st.due, st.running = false, true
	spec, epoch := st.spec, st.epoch
	var addrs []netip.Addr
	for _, a := range spec.Addresses {
		if !f.takenLocked(ws, a) {
			addrs = append(addrs, a)
		}
	}
	f.mu.Unlock()

	got := make([]reading, len(addrs))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(probeWorkers, len(addrs)) {
		wg.Go(func() {
			for i := range next {
				id, err := f.Probe(ctx, addrs[i], spec.Credential)
				got[i] = reading{id, err == nil}
			}
		})
	}
	for i := range addrs {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()

	now := f.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	st = f.ws[ws]
	if st == nil {
		return false
	}
	st.running = false
	if ctx.Err() != nil || st.epoch != epoch {
		return false
	}
	before := f.visibleLocked(ws)
	found, unconfirmed, answered := merge(st.found, addrs, got, now)
	inRange := map[netip.Addr]bool{}
	for _, a := range addrs {
		inRange[a] = true
	}
	for a, x := range found {
		// Outside the ranges or configured by hand: no longer ours. A
		// silent switch leaves after Retention, but only while something
		// else answers: when nothing does, the monitor itself is cut off.
		if !inRange[a] || answered && now.Sub(x.LastSeen) > Retention {
			delete(found, a)
		}
	}
	if err := f.save(ctx, ws, found); err != nil {
		// Kept in memory all the same; the next sweep writes again.
		f.Logger.Warn("found switches not stored", "workspace", ws, "error", err.Error())
	}
	spoke := map[netip.Addr]bool{}
	for i, a := range addrs {
		if _, ours := found[a]; got[i].ok && !ours {
			spoke[a] = true
		}
	}
	st.found, st.unconfirmed, st.spoke, st.lastSweep = found, unconfirmed, spoke, now
	f.rows[ws] = found
	return !sameFound(before, f.visibleLocked(ws))
}

// silent is one address to try between two sweeps.
type silent struct {
	ws    string
	epoch int
	addr  netip.Addr
	cred  snmp.Credentials
}

// silentLocked reports whether x is still to be tried: nothing answered
// there, and no sweep is running that asks anyway.
func (f *Finder) silentLocked(x silent) bool {
	st := f.ws[x.ws]
	if st == nil || st.epoch != x.epoch || st.lastSweep.IsZero() || st.running || st.due || f.takenLocked(x.ws, x.addr) {
		return false
	}
	for _, o := range f.ws {
		if _, ok := o.found[x.addr]; ok || o.spoke[x.addr] {
			return false
		}
	}
	return true
}

// silentAddresses lists them, by Workspace.
func (f *Finder) silentAddresses() []silent {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []silent
	for _, id := range slices.Sorted(maps.Keys(f.ws)) {
		st := f.ws[id]
		for _, a := range st.spec.Addresses {
			if x := (silent{id, st.epoch, a, st.spec.Credential}); f.silentLocked(x) {
				out = append(out, x)
			}
		}
	}
	return out
}

// runQuick tries the silent addresses round after round until ctx ends.
func (f *Finder) runQuick(ctx context.Context) {
	if f.QuickProbe == nil {
		return
	}
	var probes sync.WaitGroup
	defer probes.Wait()
	wait := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	for {
		list := f.silentAddresses()
		if len(list) == 0 {
			if !wait(quickGap * 10) {
				return
			}
			continue
		}
		gap := max(quickEvery/time.Duration(len(list)), quickGap)
		for _, x := range list {
			f.mu.Lock()
			ask := f.silentLocked(x)
			f.mu.Unlock()
			if !ask {
				continue
			}
			probes.Go(func() {
				if id, err := f.QuickProbe(ctx, x.addr, x.cred); err == nil && f.quickAnswer(ctx, x, id) && f.OnChange != nil && ctx.Err() == nil {
					f.OnChange(ctx)
				}
			})
			if !wait(gap) {
				return
			}
		}
	}
}

// quickAnswer takes in the first answer of an address and reports whether
// the switches to monitor changed. It says nothing about any other address:
// only a sweep, which asks all of them, lets one expire.
func (f *Finder) quickAnswer(ctx context.Context, x silent, id Identity) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.ws[x.ws]
	if st == nil || st.epoch != x.epoch {
		return false
	}
	if _, ok := st.found[x.addr]; ok || st.spoke[x.addr] {
		return false // the sweep was first
	}
	before := f.visibleLocked(x.ws)
	found, unconfirmed, _ := merge(st.found, []netip.Addr{x.addr}, []reading{{id, true}}, f.Now().UTC())
	if _, ok := found[x.addr]; !ok {
		if st.spoke == nil {
			st.spoke = map[netip.Addr]bool{}
		}
		st.spoke[x.addr] = true
		st.unconfirmed = append(slices.Clone(st.unconfirmed), unconfirmed...)
		return false
	}
	if err := f.save(ctx, x.ws, found); err != nil {
		f.Logger.Warn("found switches not stored", "workspace", x.ws, "error", err.Error())
	}
	st.found = found
	f.rows[x.ws] = found
	return !sameFound(before, f.visibleLocked(x.ws))
}

// merge applies one sweep's readings to the switches known before.
func merge(known map[netip.Addr]Found, addrs []netip.Addr, got []reading, now time.Time) (found map[netip.Addr]Found, unconfirmed []Unconfirmed, answered bool) {
	found = make(map[netip.Addr]Found, len(known))
	for a, x := range known {
		found[a] = x
	}
	for i, a := range addrs {
		if !got[i].ok {
			continue
		}
		answered = true
		name := displayName(got[i].id.Name)
		v := Classify(got[i].id)
		old, had := found[a]
		switch {
		case v == NotSwitch:
			delete(found, a)
		case v == Switch || had:
			x := Found{Address: a, Name: name, FirstSeen: now, LastSeen: now}
			if had {
				x.FirstSeen = old.FirstSeen
				if name == "" {
					x.Name = old.Name
				}
			}
			found[a] = x
			continue
		}
		unconfirmed = append(unconfirmed, Unconfirmed{Address: a, Name: name, Verdict: v})
	}
	return found, unconfirmed, answered
}

// displayName is sysName when it can serve as a name ("" otherwise).
func displayName(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if r := []rune(s); len(r) > maxName {
		s = strings.TrimSpace(string(r[:maxName]))
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return ""
	}
	return s
}

func sameFound(a, b []Found) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Address != b[i].Address || a[i].Name != b[i].Name {
			return false
		}
	}
	return true
}

func (f *Finder) save(ctx context.Context, ws string, found map[netip.Addr]Found) error {
	return f.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM discovered_switches WHERE workspace_id=?`, ws); err != nil {
			return err
		}
		for a, x := range found {
			if _, err := tx.ExecContext(ctx, `INSERT INTO discovered_switches (workspace_id, address, name, first_seen_at, last_seen_at) VALUES (?,?,?,?,?)`,
				ws, a.String(), x.Name, timefmt.Format(x.FirstSeen), timefmt.Format(x.LastSeen)); err != nil {
				return err
			}
		}
		return nil
	})
}
