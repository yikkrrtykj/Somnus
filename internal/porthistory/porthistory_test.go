package porthistory

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
)

const (
	pc  = "a4:bb:6d:10:22:0b" // the computer in the OB room
	cam = "a4:bb:6d:10:22:0c"
)

// site is a core with two access switches; the tables are set by the test.
type site struct {
	tables []snmp.FDBSnapshotDevice
	arp    []collect.ARPEvidenceEntry
	alias  map[string]string
	next   map[string]bool // PortsToSwitches
	pub    *topology.Published
}

func (s *site) FDBTables(context.Context, string, time.Time) ([]snmp.FDBSnapshotDevice, error) {
	return s.tables, nil
}
func (s *site) LookupARPEvidence(context.Context, string, time.Time) ([]collect.ARPEvidenceEntry, error) {
	return s.arp, nil
}
func (s *site) PortAliases(string) map[string]string              { return s.alias }
func (s *site) PortsToSwitches(string, time.Time) map[string]bool { return maps.Clone(s.next) }
func (s *site) Get(string) (*topology.Published, bool)            { return s.pub, s.pub != nil }

type entry struct {
	mac, port string
	macs      int
}

// see sets what every switch's table shows at.
func (s *site) see(at time.Time, by map[string][]entry) {
	s.tables = nil
	for _, dev := range []string{"core", "ob", "office"} {
		list, ok := by[dev]
		if !ok {
			continue
		}
		d := snmp.FDBSnapshotDevice{Address: "10.0.0.1", DeviceID: dev, ReadAt: at}
		for _, e := range list {
			d.Entries = append(d.Entries, snmp.FDBSnapshotEntry{MAC: e.mac, PortID: e.port, PortMACs: max(e.macs, 1), Seen: at})
		}
		s.tables = append(s.tables, d)
	}
}

func (s *site) has(at time.Time, ip, mac string) {
	s.arp = []collect.ARPEvidenceEntry{{IP: ip, MAC: mac, ObservedAt: at, Confirmed: true}, {IP: "172.16.30.1", MAC: "00:00:5e:00:01:01", ObservedAt: at, Confirmed: true, Own: true}}
}

func newSite(t *testing.T) (*site, *Service) {
	t.Helper()
	store := testutil.Store(t)
	testutil.Workspace(t, store, "ws1")
	seed(t, store)
	s := &site{alias: map[string]string{"ob-8": "导播间 PC-3", "ob-12": "team 1-2", "office-1": "打印机"}}
	s.pub = &topology.Published{
		Nodes: []topology.NodeView{node("core", "core"), node("ob", "access"), node("office", "access")},
		Edges: []topology.Edge{edge("core", "core-3", "ob", "ob-49"), edge("core", "core-4", "office", "office-49")},
	}
	return s, New(store, s, s)
}

func node(id, role string) topology.NodeView {
	return topology.NodeView{Node: topology.Node{ID: id, Kind: "switch", Role: role, IdentityState: "verified"}}
}

func edge(a, ap, b, bp string) topology.Edge {
	return topology.Edge{ID: a + b, A: topology.End{Device: a, Port: ap}, B: topology.End{Device: b, Port: bp}, Validity: topology.EvidenceValid}
}

func seed(t *testing.T, store *storage.Store) {
	t.Helper()
	at := timefmt.Format(t0)
	err := store.Write(ctx, func(tx *sql.Tx) error {
		for _, d := range [][3]string{{"core", "Core-01", "core"}, {"ob", "OB-01", "access"}, {"office", "Office-01", "access"}} {
			if _, err := tx.Exec(`INSERT INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at) VALUES ('ws1', ?, 'switch', ?, 'verified', 'active', ?, ?, ?)`, d[0], d[2], d[1], at, at); err != nil {
				return err
			}
		}
		for dev, ports := range map[string][]int{"core": {3, 4, 9}, "ob": {8, 12, 80, 49}, "office": {1, 49}} {
			for _, n := range ports {
				if _, err := tx.Exec(`INSERT INTO ports (workspace_id, device_id, id, name_key, display_name, kind, state, created_at, updated_at) VALUES ('ws1', ?, ?, ?, ?, 'physical', 'present', ?, ?)`,
					dev, fmt.Sprintf("%s-%d", dev, n), fmt.Sprintf("gi1/0/%d", n), fmt.Sprintf("GigabitEthernet1/0/%d", n), at, at); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(`INSERT INTO management_addresses (workspace_id, device_id, address, source, valid_from) VALUES ('ws1', 'ob', '10.0.0.24', 'test', ?)`, at)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func tick(t *testing.T, s *Service, at time.Time) {
	t.Helper()
	if err := s.Tick(ctx, "ws1", at); err != nil {
		t.Fatal(err)
	}
}

func find(t *testing.T, s *Service, q string, at time.Time) Lookup {
	t.Helper()
	l, err := s.Find(ctx, "ws1", q, at)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// The computer is learned on its own port and on every uplink; it was moved
// from one port to another, and both are found by its IP and MAC.
func TestFindsThePortThenAndNow(t *testing.T) {
	s, svc := newSite(t)
	at := t0
	for i := 0; i < 5; i++ {
		s.see(at, map[string][]entry{"core": {{pc, "core-3", 2}, {cam, "core-3", 2}}, "ob": {{pc, "ob-12", 1}, {cam, "ob-80", 1}}, "office": {{pc, "office-49", 2}}})
		s.has(at, "172.16.30.8", pc)
		tick(t, svc, at)
		at = at.Add(5 * time.Minute)
	}
	moved := at
	for i := 0; i < 5; i++ {
		s.see(at, map[string][]entry{"core": {{pc, "core-3", 2}}, "ob": {{pc, "ob-8", 1}}, "office": {}})
		s.has(at, "172.16.30.8", pc)
		tick(t, svc, at)
		at = at.Add(5 * time.Minute)
	}
	for _, q := range []string{"172.16.30.8", pc, "A4BB.6D10.220B", " 172.16.30.8 "} {
		l := find(t, svc, q, at)
		if len(l.Stays) != 2 || l.Stays[0].PortID != "ob-8" || !l.Stays[0].Current || l.Stays[1].PortID != "ob-12" || l.Stays[1].Current {
			t.Fatalf("%s: %+v", q, l)
		}
		if x := l.Stays[0]; x.Description != "导播间 PC-3" || x.Device != "OB-01" || x.IP != "172.16.30.8" || x.MAC != pc || x.From != timefmt.Format(moved) {
			t.Fatalf("%s: %+v", q, x)
		}
		if l.Stays[1].To != timefmt.Format(moved.Add(-5*time.Minute)) || l.Since != timefmt.Format(t0) {
			t.Fatalf("%s: old stay %+v, since %s", q, l.Stays[1], l.Since)
		}
	}
	moves, err := svc.Moves(ctx, "ws1", t0, at, 10)
	if err != nil || len(moves) != 1 || moves[0].From.PortID != "ob-12" || moves[0].To.PortID != "ob-8" || moves[0].IP != "172.16.30.8" {
		t.Fatalf("moves: %+v %v", moves, err)
	}
	on, _, err := svc.OnPort(ctx, "ws1", "ob-12", t0, at)
	if err != nil || len(on) != 1 || on[0].IP != "172.16.30.8" {
		t.Fatalf("on the old port: %+v %v", on, err)
	}
	if on, _, _ = svc.OnPort(ctx, "ws1", "ob-12", moved, at); len(on) != 0 {
		t.Fatalf("after the move: %+v", on)
	}
	if h := svc.Here(ctx, "ws1"); len(h["ob-8"]) != 1 || h["ob-8"][0].IP != "172.16.30.8" || len(h["ob-12"]) != 0 {
		t.Fatalf("here: %+v", h)
	}
}

// While the access switch does not answer, the computer is only seen on the
// core's port to it: that is no move.
func TestSilentSwitchIsNoMove(t *testing.T) {
	s, svc := newSite(t)
	s.pub.Edges = nil // the link evidence is gone too
	s.see(t0, map[string][]entry{"core": {{pc, "core-3", 5}}, "ob": {{pc, "ob-8", 1}}})
	tick(t, svc, t0)
	at := t0.Add(16 * time.Minute)
	s.see(at, map[string][]entry{"core": {{pc, "core-3", 5}}})
	tick(t, svc, at)
	if l := find(t, svc, pc, at); len(l.Stays) != 1 || l.Stays[0].PortID != "ob-8" {
		t.Fatalf("%+v", l.Stays)
	}
}

func TestEquallyGoodPortsAreNoAnswer(t *testing.T) {
	s, svc := newSite(t)
	s.see(t0, map[string][]entry{"ob": {{pc, "ob-8", 1}}, "office": {{pc, "office-1", 1}}})
	s.has(t0, "172.16.30.8", pc)
	tick(t, svc, t0)
	l := find(t, svc, "172.16.30.8", t0)
	if len(l.Stays) != 0 || l.Reason != ReasonNoPort || l.MAC != pc {
		t.Fatalf("%+v", l)
	}
	if l = find(t, svc, "172.16.30.99", t0); l.Reason != ReasonNoAddress {
		t.Fatalf("%+v", l)
	}
}

// An unchanged stay is one row whose end is written now and then; a restart
// goes on with it, and a shutdown loses nothing.
func TestStaysSurviveARestart(t *testing.T) {
	s, svc := newSite(t)
	at := t0
	for i := 0; i < 8; i++ {
		s.see(at, map[string][]entry{"ob": {{pc, "ob-8", 1}}})
		tick(t, svc, at)
		at = at.Add(time.Minute)
	}
	last := at.Add(-time.Minute)
	if err := svc.save(ctx, "ws1", true); err != nil {
		t.Fatal(err)
	}
	again := New(svc.Store, s, s)
	s.see(at, map[string][]entry{"ob": {{pc, "ob-8", 1}}})
	if l := find(t, again, pc, at); len(l.Stays) != 1 || l.Stays[0].To != timefmt.Format(last) {
		t.Fatalf("after the shutdown: %+v", l.Stays)
	}
	tick(t, again, at)
	l := find(t, again, pc, at)
	if len(l.Stays) != 1 || l.Stays[0].From != timefmt.Format(t0) || l.Stays[0].To != timefmt.Format(at) || !l.Stays[0].Current {
		t.Fatalf("%+v", l.Stays)
	}
	// Away for longer than a gap: a new stay.
	at = at.Add(maxGap + time.Minute)
	s.see(at, map[string][]entry{"ob": {{pc, "ob-8", 1}}})
	tick(t, again, at)
	if l = find(t, again, pc, at); len(l.Stays) != 2 {
		t.Fatalf("%+v", l.Stays)
	}
	if err := again.Prune(ctx, "ws1", at.Add(Retention).Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if l = find(t, again, pc, at); len(l.Stays) != 1 {
		t.Fatalf("after the retention: %+v", l.Stays)
	}
}

// The device page of a firewall leads to its ports: their page opens, while a
// search still answers with switch ports only.
func TestFirewallPortOpens(t *testing.T) {
	_, svc := newSite(t)
	at := timefmt.Format(t0)
	err := svc.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at) VALUES ('ws1', 'fw', 'firewall', 'firewall', 'verified', 'active', 'FW-251', ?, ?)`, at, at); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO ports (workspace_id, device_id, id, name_key, display_name, kind, state, created_at, updated_at) VALUES ('ws1', 'fw', 'fw-4', 'ethernet0/4', 'ethernet0/4', 'physical', 'present', ?, ?)`, at, at)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if p, ok, err := svc.Port(ctx, "ws1", "fw-4"); err != nil || !ok || p.Device != "FW-251" || p.Port != "ethernet0/4" {
		t.Errorf("firewall port: %+v %v %v", p, ok, err)
	}
	if _, _, err := svc.OnPort(ctx, "ws1", "fw-4", t0.Add(-time.Hour), t0); err != nil {
		t.Error(err)
	}
	if l := find(t, svc, "ethernet0/4", t0); len(l.Ports) != 0 {
		t.Errorf("search: %+v", l.Ports)
	}
	if _, ok, err := svc.Port(ctx, "ws1", "gone"); ok || err != nil {
		t.Errorf("no such port: %v %v", ok, err)
	}
}

func TestFindsPortsByName(t *testing.T) {
	_, svc := newSite(t)
	for q, want := range map[string][]string{
		"导播间": {"ob-8"}, "pc-3": {"ob-8"}, "OB-01 Gi1/0/8": {"ob-8"}, "ob-01 gigabitethernet1/0/80": {"ob-80"}, "OB-01 1/0/8": {"ob-8"},
		"1-2": {"ob-12"}, "team 1-2": {"ob-12"}, "1队2号位": {"ob-12"}, "1 队 2 号": {"ob-12"}, "OB-01": {"ob-8", "ob-12", "ob-49", "ob-80"},
		"10.0.0.24": {"ob-8", "ob-12", "ob-49", "ob-80"}, "team 9-9": {}, "Office-01 打印机": {"office-1"},
	} {
		l := find(t, svc, q, t0)
		got := []string{}
		for _, p := range l.Ports {
			got = append(got, p.PortID)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v, want %v", q, got, want)
		}
		if len(want) == 0 && l.Reason != ReasonNoMatch {
			t.Errorf("%s: reason %q", q, l.Reason)
		}
	}
}

func TestLimits(t *testing.T) {
	_, svc := newSite(t)
	v := func(x float64) *float64 { return &x }
	for _, c := range []struct {
		port    string
		in, out *float64
	}{{"none", v(1), nil}, {"ob-8", v(0), nil}, {"ob-8", nil, v(-1)}, {"ob-8", v(1e9), nil}} {
		if err := svc.SetLimit(ctx, "ws1", "u1", c.port, c.in, c.out, t0); err == nil {
			t.Errorf("%+v was taken", c)
		}
	}
	if err := svc.SetLimit(ctx, "ws1", "u1", "ob-8", nil, v(150), t0); err != nil {
		t.Fatal(err)
	}
	if l, err := svc.Limits(ctx, "ws1"); err != nil || len(l) != 1 || l["ob-8"].InMbps != nil || *l["ob-8"].OutMbps != 150 {
		t.Fatalf("%+v %v", l, err)
	}
	if err := svc.SetLimit(ctx, "ws1", "u1", "ob-8", nil, nil, t0); err != nil {
		t.Fatal(err)
	}
	if l, _ := svc.Limits(ctx, "ws1"); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
}

// An AP behind a switch that has no cable in the topology yet: the core port
// the switch is on is not the AP's, not now and not from what was recorded
// before; once the switch is read the AP is on that one's port.
func TestAPBehindASwitchIsNotOnTheCore(t *testing.T) {
	s, h := newSite(t)
	s.pub.Edges = s.pub.Edges[:1] // office is not linked
	now := time.Now().UTC().Truncate(time.Second)
	s.see(now.Add(-2*time.Minute), map[string][]entry{"core": {{pc, "core-4", 1}}})
	tick(t, h, now.Add(-2*time.Minute))
	at := func(ticked time.Time) string {
		t.Helper()
		tick(t, h, ticked)
		for port, list := range h.Here(ctx, "ws1") {
			for _, x := range list {
				if x.MAC == pc {
					return port
				}
			}
		}
		last, err := h.Last(ctx, "ws1", []string{pc}, now.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return last[pc].PortID
	}
	if got := at(now.Add(-2 * time.Minute)); got != "core-4" {
		t.Fatalf("nothing says a switch is there: %q", got)
	}
	s.next = map[string]bool{"core-4": true}
	s.see(now.Add(-time.Minute), map[string][]entry{"core": {{pc, "core-4", 1}}})
	if got := at(now.Add(-time.Minute)); got != "" {
		t.Fatalf("on the core port of a switch: %q", got)
	}
	s.see(now, map[string][]entry{"core": {{pc, "core-4", 1}}, "office": {{pc, "office-1", 1}}})
	if got := at(now); got != "office-1" {
		t.Fatalf("on %q", got)
	}
}
