package players

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// RC.4 Phase B: the V1 red grace (PLAYER_OFFLINE_GRACE_SECONDS=300) on a
// fixed clock, with real target files, seat views and identity endings.

// gracePing serves a Ping view whose player results the test sets: per
// address the state and the times of successful probes.
type gracePing struct {
	ver    int64
	now    *time.Time
	srcErr string
	res    map[string]graceRes
	// candidate: addresses whose target was offered as a candidate.
	candidate map[string]bool
}

type graceRes struct {
	team, seat int
	state      string
	ok         []time.Time
}

func (g *gracePing) Get(ws string) (*ping.View, bool) {
	var out []ping.Result
	for addr, r := range g.res {
		var trend []ping.Point
		for _, at := range r.ok {
			rtt := 1.2
			trend = append(trend, ping.Point{At: timefmt.Format(at), Valid: true, OK: true, RTTms: &rtt})
		}
		var rtt *float64
		if r.state == "up" {
			v := 1.2
			rtt = &v
		}
		out = append(out, ping.Result{Target: ping.Target{Key: infra.PlayerPingJob + "|" + addr, Job: infra.PlayerPingJob, Address: addr,
			Team: r.team, Seat: r.seat, Network: NetworkWired, Scope: "ok", Candidate: g.candidate[addr]}, State: r.state, RTTms: rtt, Trend: trend})
	}
	v := ping.NewView(ws, g.ver, 1, g.now.Add(time.Minute), out)
	if g.srcErr != "" {
		v.SourceErrors[infra.PlayerPingJob] = g.srcErr
	}
	return v, true
}

type graceRig struct {
	t     *testing.T
	now   time.Time
	arp   *toggleARP
	fdb   *toggleFDB
	ping  *gracePing
	td    TargetDir
	pl    *Runtime
	ctx   context.Context
	cfg   Config
	seats *fakeSeatLookup
}

const (
	gWS   = "ws-g"
	gMAC1 = "02:00:00:00:01:01"
	gMAC2 = "02:00:00:00:02:02"
	gIP1  = "10.10.1.11"
	gIP2  = "10.10.1.12"
)

func newGraceRig(t *testing.T, players string) *graceRig {
	g := &graceRig{t: t, now: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC), ctx: context.Background()}
	g.arp = &toggleARP{}
	g.seats = &fakeSeatLookup{rows: []collect.DeviceSeatPort{
		{Team: 1, Seat: 1, Address: "192.0.2.10", DeviceID: "sw-1", BootEpoch: "ep-1", IfIndex: 10101, PortID: "p-10101", PortName: "Gi1/0/1"},
		{Team: 2, Seat: 1, Address: "192.0.2.10", DeviceID: "sw-1", BootEpoch: "ep-1", IfIndex: 10201, PortID: "p-10201", PortName: "Gi1/0/2"},
	}}
	g.fdb = &toggleFDB{fakeFDBEvidence: fakeFDBEvidence{byMAC: map[string][]collect.FDBEvidenceLocation{}}}
	g.ping = &gracePing{now: &g.now, res: map[string]graceRes{}}
	td, err := OpenTargetDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g.td = td
	g.pl = &Runtime{Ping: g.ping, ARP: g.arp, SeatPorts: g.seats, FDB: g.fdb, TargetDir: &g.td, ActiveWorkspace: activeAlways, Now: func() time.Time { return g.now }}
	pcfg, err := ping.Validate(gWS, ping.WorkspaceFile{Players: json.RawMessage(players)})
	if err != nil {
		t.Fatal(err)
	}
	if g.cfg, err = Parse(pcfg.Players); err != nil {
		t.Fatal(err)
	}
	g.pl.Apply(map[string]Config{gWS: g.cfg})
	return g
}

// on places mac (at ip) on seat team-1's port, fresh at the rig's clock.
func (g *graceRig) on(ip, mac string, team int) {
	g.arp.rows = append(g.arp.rows, collect.ARPEvidenceEntry{Address: "192.0.2.2", IP: ip, MAC: mac, ObservedAt: g.now.Add(-5 * time.Second), Confirmed: true})
	ifx, port := 10101, "p-10101"
	if team == 2 {
		ifx, port = 10201, "p-10201"
	}
	g.fdb.byMAC[mac] = []collect.FDBEvidenceLocation{{
		FDBLocation: snmp.FDBLocation{Address: "192.0.2.10", DeviceID: "sw-1", BootEpoch: "ep-1", IfIndex: ifx, PortID: port, PortMapped: true, ObservedAt: g.now.Add(-3 * time.Second)},
		Evidence:    inventory.FDBEvidence{Level: inventory.FDBConfirmed, PortRole: inventory.PortRoleEdge, IdentityEvidence: "physical_identity"},
	}}
}

// gone: discovery no longer finds anyone (cable pulled, ARP and FDB aged).
func (g *graceRig) gone() {
	g.arp.rows = nil
	g.fdb.byMAC = map[string][]collect.FDBEvidenceLocation{}
}

func (g *graceRig) at(d time.Duration) { g.now = g.now.Add(d) }

func (g *graceRig) refresh() {
	g.ping.ver++ // a new Ping view per refresh (the runtime rejects older ones)
	g.pl.Refresh(g.ctx)
}

func (g *graceRig) published(ip string) bool {
	return strings.Contains(readTargets(g.t, g.td, gWS), `"`+ip+`"`)
}

// seat returns the seat's status and the address of its deciding entry.
func (g *graceRig) seat(team, n int) (string, []SeatEntry) {
	p, ok := g.pl.Get(gWS)
	if !ok {
		g.t.Fatal("no players view")
	}
	for _, tm := range p.Teams {
		for _, s := range tm.Seats {
			if tm.Team == team && s.Seat == n {
				return s.Status, s.Entries
			}
		}
	}
	g.t.Fatalf("seat %d-%d missing", team, n)
	return "", nil
}

// attributed reports whether ip is a probed entry of seat team-n.
func (g *graceRig) attributed(ip string, team, n int) bool {
	_, es := g.seat(team, n)
	for _, e := range es {
		if e.Address == ip && e.Probed {
			return true
		}
	}
	return false
}

const graceCfg = `{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"]}`

// The 299 / 300 / 301 s boundaries of a player discovery lost after its
// last successful probe: red and probed before 300 s, grey and revoked
// from 300 s on.
func TestRedGraceBoundaryAfterDiscoveryLost(t *testing.T) {
	for _, tc := range []struct {
		after  time.Duration
		kept   bool
		status string
	}{
		{299 * time.Second, true, StatusOffline},
		{300 * time.Second, false, StatusNotDiscovered},
		{301 * time.Second, false, StatusNotDiscovered},
	} {
		g := newGraceRig(t, graceCfg)
		g.on(gIP1, gMAC1, 1)
		t0 := g.now
		g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{t0}}
		g.refresh()
		if st, _ := g.seat(1, 1); st != StatusOnline {
			t.Fatalf("baseline seat %s", st)
		}
		// The PC reboots: discovery loses it and the probe fails.
		g.gone()
		g.ping.res[gIP1] = graceRes{1, 1, "down", []time.Time{t0}}
		g.at(tc.after)
		g.refresh()
		st, _ := g.seat(1, 1)
		if g.published(gIP1) != tc.kept || st != tc.status {
			t.Fatalf("+%s: published=%v status=%s, want %v %s", tc.after, g.published(gIP1), st, tc.kept, tc.status)
		}
	}
}

// A seat still found by discovery but unreachable turns grey 300 s after
// its last trusted success and stays probed; a success returns it to
// normal at once.
func TestDiscoveredUnreachableTurnsGreyAndRecovers(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	g.on(gIP1, gMAC1, 1)
	t0 := g.now
	g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{t0}}
	g.refresh()
	g.ping.res[gIP1] = graceRes{1, 1, "down", []time.Time{t0}}
	for _, step := range []struct {
		d    time.Duration
		want string
	}{{299 * time.Second, StatusOffline}, {time.Second, StatusOfflineExpired}, {time.Second, StatusOfflineExpired}} {
		g.at(step.d)
		g.arp.rows, g.fdb.byMAC = nil, map[string][]collect.FDBEvidenceLocation{}
		g.on(gIP1, gMAC1, 1) // still found
		g.refresh()
		if st, _ := g.seat(1, 1); st != step.want || !g.published(gIP1) {
			t.Fatalf("at +%s: %s published=%v, want %s and probed", g.now.Sub(t0), st, g.published(gIP1), step.want)
		}
	}
	g.at(10 * time.Second)
	g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{t0, g.now}}
	g.refresh()
	if st, _ := g.seat(1, 1); st != StatusOnline {
		t.Fatalf("recovered seat %s", st)
	}
}

// Never successfully probed: grey at once, and never retained once
// discovery loses it (an address that never answered is not a player).
func TestNeverSucceededIsGreyAndNotRetained(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	g.on(gIP1, gMAC1, 1)
	g.ping.res[gIP1] = graceRes{1, 1, "down", nil}
	g.refresh()
	if st, _ := g.seat(1, 1); st != StatusOfflineExpired {
		t.Fatalf("never succeeded: %s", st)
	}
	g.gone()
	g.at(5 * time.Second)
	g.refresh()
	if g.published(gIP1) {
		t.Fatal("a never-successful address was retained")
	}
}

// Identity endings: the grace never waits when the identity changed.
func TestRedGraceEndsOnIdentityChange(t *testing.T) {
	setup := func() (*graceRig, time.Time) {
		g := newGraceRig(t, graceCfg)
		g.on(gIP1, gMAC1, 1)
		t0 := g.now
		g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{t0}}
		g.refresh()
		g.gone()
		g.ping.res[gIP1] = graceRes{1, 1, "down", []time.Time{t0}}
		g.at(30 * time.Second)
		return g, t0
	}

	t.Run("control_kept_without_contradiction", func(t *testing.T) {
		g, _ := setup()
		g.refresh()
		// Negative control of the assertion below: the same check sees
		// the retained address on the seat when nothing contradicts it.
		if !g.attributed(gIP1, 1, 1) || !g.published(gIP1) {
			t.Fatal("control: the retained address must be attributed and probed")
		}
		if st, es := g.seat(1, 1); st != StatusOffline || !es[0].Retained {
			t.Fatalf("control: %s %+v", st, es)
		}
	})
	t.Run("old_ip_reassigned_to_staff_device", func(t *testing.T) {
		g, _ := setup()
		// A staff laptop gets the old address: ARP shows another MAC, no
		// FDB evidence on any seat port. It answers pings.
		g.arp.rows = []collect.ARPEvidenceEntry{{Address: "192.0.2.2", IP: gIP1, MAC: gMAC2, ObservedAt: g.now.Add(-2 * time.Second), Confirmed: true}}
		g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now}}
		g.refresh()
		if g.attributed(gIP1, 1, 1) || g.published(gIP1) {
			t.Fatal("a reachable old address held by another device stayed the player's")
		}
		if st, _ := g.seat(1, 1); st == StatusOnline || st == StatusOffline {
			t.Fatalf("seat shows %s for a device that is not the player", st)
		}
	})
	t.Run("old_ip_taken_by_player_on_other_seat", func(t *testing.T) {
		g, _ := setup()
		g.on(gIP1, gMAC2, 2)
		g.ping.res[gIP1] = graceRes{2, 1, "up", []time.Time{g.now}}
		g.refresh()
		if g.attributed(gIP1, 1, 1) || !g.attributed(gIP1, 2, 1) {
			t.Fatal("the reassigned address was counted on both seats")
		}
	})
	t.Run("device_moved_to_other_address", func(t *testing.T) {
		g, _ := setup()
		// The player's MAC answers on another address outside the seat
		// evidence (no FDB): the old address is no longer the player.
		g.arp.rows = []collect.ARPEvidenceEntry{{Address: "192.0.2.2", IP: "10.10.9.9", MAC: gMAC1, ObservedAt: g.now.Add(-2 * time.Second), Confirmed: true}}
		g.refresh()
		if g.published(gIP1) {
			t.Fatal("old address retained after the MAC moved")
		}
	})
	t.Run("configuration_replaced", func(t *testing.T) {
		g, _ := setup()
		pcfg, err := ping.Validate(gWS, ping.WorkspaceFile{Players: json.RawMessage(`{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"],"arp_max_age_seconds":240}`)})
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := Parse(pcfg.Players)
		if err != nil {
			t.Fatal(err)
		}
		g.pl.Apply(map[string]Config{gWS: cfg})
		g.refresh()
		if g.published(gIP1) {
			t.Fatal("a retained target survived a configuration generation change")
		}
	})
}

// A failed player-ping source is unknown, not elapsed time: nothing ends
// on the clock while it fails; once it recovers the grace is evaluated on
// real probes.
func TestRedGraceDuringSourceFailure(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	g.on(gIP1, gMAC1, 1)
	t0 := g.now
	g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{t0}}
	g.refresh()
	g.gone()
	g.ping.srcErr = "prometheus_timeout"
	g.ping.res[gIP1] = graceRes{1, 1, "stale", nil}
	g.at(400 * time.Second)
	g.refresh()
	if !g.published(gIP1) {
		t.Fatal("source failure ended the grace on elapsed time")
	}
	if st, _ := g.seat(1, 1); st != StatusStale {
		t.Fatalf("seat during a source failure: %s, want stale", st)
	}
	g.ping.srcErr = ""
	g.ping.res[gIP1] = graceRes{1, 1, "down", nil}
	g.at(10 * time.Second)
	g.refresh()
	if g.published(gIP1) {
		t.Fatal("after recovery a target past its grace stayed")
	}
}

// A restarted process trusts discovery, never an old address alone: no
// retention without a discovery this process saw; a still-discovered seat
// takes its red / grey state from the probe history in the window.
func TestRedGraceAfterRestart(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	g.on(gIP1, gMAC1, 1)
	t0 := g.now
	g.ping.res[gIP1] = graceRes{1, 1, "down", []time.Time{t0.Add(-100 * time.Second)}}
	g.refresh()
	if st, _ := g.seat(1, 1); st != StatusOffline {
		t.Fatalf("restart with recent success in history: %s, want offline (red)", st)
	}
	// A second process: discovery finds nothing; the address is not kept.
	g2 := newGraceRig(t, graceCfg)
	g2.ping.res[gIP1] = graceRes{1, 1, "down", []time.Time{g2.now.Add(-30 * time.Second)}}
	g2.refresh()
	if g2.published(gIP1) {
		t.Fatal("a restarted process kept an undiscovered address from probe history")
	}
}

// Static (operator-fixed) targets are never revoked by the grace: grey on
// screen, still probed.
func TestStaticTargetNeverRevokedByGrace(t *testing.T) {
	g := newGraceRig(t, `{"enabled":true,"layout":"match-5v5","static":["1-1=10.20.0.5"]}`)
	t0 := g.now
	g.ping.res["10.20.0.5"] = graceRes{1, 1, "up", []time.Time{t0}}
	g.refresh()
	g.ping.res["10.20.0.5"] = graceRes{1, 1, "down", []time.Time{t0}}
	g.at(600 * time.Second)
	g.refresh()
	if !g.published("10.20.0.5") {
		t.Fatal("static target revoked")
	}
	if st, _ := g.seat(1, 1); st != StatusOfflineExpired {
		t.Fatalf("static target past grace: %s", st)
	}
}

// offline_grace_seconds: default 300, bounds 0..3600, 0 turns an
// unreachable seat grey at once (V1 PLAYER_OFFLINE_GRACE_SECONDS=0).
func TestOfflineGraceConfig(t *testing.T) {
	c, err := Parse(json.RawMessage(`{"enabled":true,"layout":"match-5v5"}`))
	if err != nil || c.OfflineGrace != 300*time.Second {
		t.Fatalf("default grace %v %v", c.OfflineGrace, err)
	}
	for _, bad := range []string{"-1", "3601"} {
		if _, err := Parse(json.RawMessage(`{"enabled":true,"layout":"match-5v5","offline_grace_seconds":` + bad + `}`)); err == nil {
			t.Fatalf("grace %s accepted", bad)
		}
	}
	g := newGraceRig(t, `{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"],"offline_grace_seconds":0}`)
	g.on(gIP1, gMAC1, 1)
	g.ping.res[gIP1] = graceRes{1, 1, "down", []time.Time{g.now.Add(-2 * time.Second)}}
	g.refresh()
	if st, _ := g.seat(1, 1); st != StatusOfflineExpired {
		t.Fatalf("grace 0: %s", st)
	}
}

// TestDisplayOnlyOrderChangeKeepsGeneration (RC.4 H2): a stage order change
// (the screens' team positions) keeps the seat runtime's generation, its
// view and its published targets: no seat goes stale, no target file is
// rewritten; the new order is drawn at the next refresh even without new
// Ping data. Negative control: any other change (here the grace) starts a
// new generation as before.
func TestDisplayOnlyOrderChangeKeepsGeneration(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	g.on(gIP1, gMAC1, 1)
	g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now}}
	g.refresh()
	p0, _ := g.pl.Get(gWS)
	file0 := readTargets(t, g.td, gWS)
	cfg := g.cfg
	cfg.Order = append([]int(nil), g.cfg.Order...)
	if len(cfg.Order) < 2 {
		t.Fatalf("layout order: %v", cfg.Order)
	}
	cfg.Order[0], cfg.Order[1] = cfg.Order[1], cfg.Order[0]
	cfg.Rows = cfg.Layout.Rows(func() []any {
		out := make([]any, len(cfg.Order))
		for i, v := range cfg.Order {
			out[i] = float64(v)
		}
		return out
	}())
	if !displayOnly(g.cfg, cfg) || cfgEqual(g.cfg, cfg) {
		t.Fatal("an order change is not display-only")
	}
	g.pl.Apply(map[string]Config{gWS: cfg})
	p1, ok := g.pl.Get(gWS)
	if !ok || p1.ConfigGeneration != p0.ConfigGeneration || p1.Version != p0.Version {
		t.Fatalf("order change reset the view: gen %d -> %d", p0.ConfigGeneration, p1.ConfigGeneration)
	}
	// Same Ping data: the view is redrawn with the new order, same generation.
	g.pl.Refresh(g.ctx)
	p2, _ := g.pl.Get(gWS)
	if p2.ConfigGeneration != p0.ConfigGeneration || !slices.Equal(p2.Order, cfg.Order) {
		t.Fatalf("new order not drawn: gen %d order %v", p2.ConfigGeneration, p2.Order)
	}
	if st, _ := g.seat(1, 1); st != StatusOnline {
		t.Fatalf("seat after an order change: %s", st)
	}
	if readTargets(t, g.td, gWS) != file0 {
		t.Fatal("target file rewritten by an order change")
	}
	// Negative control: a runtime change starts a new generation.
	c2 := cfg
	c2.OfflineGrace = cfg.OfflineGrace + time.Second
	g.pl.Apply(map[string]Config{gWS: c2})
	if p3, ok := g.pl.Get(gWS); ok && p3.ConfigGeneration == p0.ConfigGeneration {
		t.Fatal("a runtime change kept the generation")
	}
}

// Everybody has left, and the seats of the afternoon are still known.
func TestSeatAddressesAfterTheyLeft(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	g.pl.Store = testutil.Store(t)
	testutil.Workspace(t, g.pl.Store, gWS)
	begun := g.now
	g.on(gIP1, gMAC1, 1)
	g.refresh()
	g.ping.res[gIP1] = graceRes{team: 1, seat: 1, state: "up", ok: []time.Time{g.now}}
	g.refresh()
	g.gone()
	g.ping.res[gIP1] = graceRes{team: 1, seat: 1, state: "down"}
	g.at(time.Hour)
	g.refresh()
	g.at(9 * time.Hour)
	g.refresh()
	if _, es := g.seat(1, 1); len(es) != 0 {
		t.Fatalf("still there: %+v", es)
	}
	list, err := SeatAddresses(g.ctx, g.pl.Store, gWS, begun.Add(-time.Hour), g.now)
	if err != nil || len(list) != 1 || list[0].SeatKey != (SeatKey{Team: 1, Seat: 1}) || list[0].Address != gIP1 || !list[0].From.Equal(begun) || !list[0].To.Equal(begun.Add(time.Hour)) {
		t.Errorf("%+v %v", list, err)
	}
	if list, err = SeatAddresses(g.ctx, g.pl.Store, gWS, begun.Add(2*time.Hour), g.now); err != nil || len(list) != 0 {
		t.Errorf("%+v %v", list, err)
	}
}
