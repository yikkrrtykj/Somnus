package players

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// storeFDB answers fixed classified locations per MAC and, like
// collect.Engine.LookupFDBEvidence, classifies every lookup in one B0 read
// transaction (inventory.ClassifyFDB on a real store), so each lookup
// carries the real per-call database cost (a lower bound: the switches
// are not inventoried, so fewer statements run per claim).
type storeFDB struct {
	repo  *inventory.Repository
	byMAC map[string][]collect.FDBEvidenceLocation
	calls atomic.Int64
}

func (f *storeFDB) LookupFDBEvidence(ctx context.Context, ws, mac string, p inventory.FDBEvidencePolicy, now time.Time) ([]collect.FDBEvidenceLocation, error) {
	f.calls.Add(1)
	locs := f.byMAC[mac]
	claims := make([]inventory.FDBEvidenceClaim, len(locs))
	for i, l := range locs {
		claims[i] = inventory.FDBEvidenceClaim{Address: l.Address, Confirmed: true, DeviceID: l.DeviceID, Epoch: l.BootEpoch,
			IfIndex: l.IfIndex, PortID: l.PortID, FDBID: l.FDBID, PortMACs: l.PortMACs, ObservedAt: l.ObservedAt}
	}
	if _, _, err := f.repo.ClassifyFDB(ctx, ws, snmp.ObservationSource, claims, p, now); err != nil {
		return nil, err
	}
	return locs, nil
}

// benchPing serves a Ping view with a current result (and a full trend)
// for every offered player target; ver is bumped per refresh.
type benchPing struct {
	ver  atomic.Int64
	now  time.Time
	src  func() []ping.Target
	view atomic.Pointer[ping.View]
}

func (p *benchPing) Get(ws string) (*ping.View, bool) {
	if v := p.view.Load(); v != nil && v.Version == p.ver.Load() {
		return v, true
	}
	var out []ping.Result
	for i, t := range p.src() {
		// Every seat's RTT changes with each Ping version (the worst case
		// for anything reused between views).
		rtt := float64(5+(i+int(p.ver.Load()))%20) + 0.25
		loss := 0.0
		var trend []ping.Point
		for k := 59; k >= 0; k-- {
			r := rtt
			trend = append(trend, ping.Point{At: timefmt.Format(p.now.Add(-time.Duration(k*5+1) * time.Second)), Valid: true, OK: true, RTTms: &r})
		}
		vu := timefmt.Format(p.now.Add(time.Minute))
		at := timefmt.Format(p.now.Add(-time.Second))
		out = append(out, ping.Result{Target: t, State: "up", Reachability: "up", Quality: "good", RTTms: &rtt, RTTMeanMs: &rtt, Loss: &loss,
			ValidSamples: 60, Coverage: 1, SampleAt: &at, ValidUntil: &vu, Source: "blackbox_icmp:player-ping", Trend: trend})
	}
	v := ping.NewView(ws, p.ver.Load(), 1, p.now.Add(time.Minute), out)
	p.view.Store(v)
	return v, true
}

type passValidator struct{}

func (passValidator) ValidatePlayerTargets(_ context.Context, _ string, ts []ping.Target) ([]ping.Target, map[string]string, error) {
	return ts, nil, nil
}

type playersRig struct {
	pl   *Runtime
	ping *benchPing
	fdb  *storeFDB
	ctx  context.Context
}

// newPlayersRig builds a 64-seat tournament (16 teams x 4) on 8 access
// switches: ~2500 ARP rows site wide, 64 wired players on ifAlias seat
// ports (each MAC confirmed on its seat edge port and suspected on two
// uplinks), 16 of them also on wireless, 60 other wired hosts on non-seat
// ports, 100 unknown wireless clients; real store (pins, seat bindings,
// activity checks) and a real target directory.
func newPlayersRig(b *testing.B) *playersRig {
	st := testutil.Store(b)
	testutil.Workspace(b, st, "ws-p")
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	fdb := &storeFDB{repo: inventory.New(st), byMAC: map[string][]collect.FDBEvidenceLocation{}}
	var arp []collect.ARPEvidenceEntry
	var seats []collect.DeviceSeatPort
	loc := func(sw, ifx int, level, role string) collect.FDBEvidenceLocation {
		return collect.FDBEvidenceLocation{
			FDBLocation: snmp.FDBLocation{Address: fmt.Sprintf("192.0.2.%d", 10+sw), DeviceID: fmt.Sprintf("sw-%d", sw), BootEpoch: "ep-1",
				IfIndex: ifx, PortID: fmt.Sprintf("p-%d-%d", sw, ifx), PortMapped: true, FDBID: 10, PortMACs: 1, ObservedAt: now.Add(-20 * time.Second)},
			Evidence: inventory.FDBEvidence{Level: level, PortRole: role, IdentityEvidence: "physical_identity"},
		}
	}
	gw := "192.0.2.1"
	for i := 0; i < 64; i++ {
		team, seat := i/4+1, i%4+1
		sw, ifx := i/8, 10101+i%8
		mac := fmt.Sprintf("02:00:00:00:%02x:%02x", team, seat)
		seats = append(seats, collect.DeviceSeatPort{Team: team, Seat: seat, Address: fmt.Sprintf("192.0.2.%d", 10+sw), DeviceID: fmt.Sprintf("sw-%d", sw),
			BootEpoch: "ep-1", IfIndex: ifx, PortID: fmt.Sprintf("p-%d-%d", sw, ifx), PortName: fmt.Sprintf("Gi1/0/%d", ifx-10100), OperStatus: 1})
		arp = append(arp, collect.ARPEvidenceEntry{Address: gw, IP: fmt.Sprintf("10.10.%d.%d", team, 10+seat), MAC: mac, ObservedAt: now.Add(-30 * time.Second), Confirmed: true})
		if i%4 == 0 {
			arp = append(arp, collect.ARPEvidenceEntry{Address: gw, IP: fmt.Sprintf("10.20.%d.%d", team, 10+seat), MAC: mac, ObservedAt: now.Add(-25 * time.Second), Confirmed: true})
		}
		fdb.byMAC[mac] = []collect.FDBEvidenceLocation{
			loc(sw, ifx, inventory.FDBConfirmed, inventory.PortRoleEdge),
			loc(sw, 10149, inventory.FDBSuspected, inventory.PortRoleUplink),
			loc(9, 10100+sw, inventory.FDBSuspected, inventory.PortRoleUplink),
		}
	}
	for i := 0; i < 60; i++ {
		mac := fmt.Sprintf("02:00:00:01:00:%02x", i)
		arp = append(arp, collect.ARPEvidenceEntry{Address: gw, IP: fmt.Sprintf("10.10.100.%d", i+1), MAC: mac, ObservedAt: now.Add(-30 * time.Second), Confirmed: true})
		fdb.byMAC[mac] = []collect.FDBEvidenceLocation{loc(i%8, 10120+i%20, inventory.FDBConfirmed, inventory.PortRoleEdge), loc(9, 10100+i%8, inventory.FDBSuspected, inventory.PortRoleUplink)}
	}
	for i := 0; i < 100; i++ {
		arp = append(arp, collect.ARPEvidenceEntry{Address: gw, IP: fmt.Sprintf("10.20.200.%d", i+1), MAC: fmt.Sprintf("02:00:00:02:00:%02x", i), ObservedAt: now.Add(-30 * time.Second), Confirmed: true})
	}
	for i := len(arp); i < 2500; i++ {
		arp = append(arp, collect.ARPEvidenceEntry{Address: gw, IP: fmt.Sprintf("10.%d.%d.%d", 30+i/60000, i/250%240, i%250+1), MAC: fmt.Sprintf("02:00:01:%02x:%02x:%02x", i>>16&255, i>>8&255, i&255),
			ObservedAt: now.Add(-40 * time.Second), Confirmed: true})
	}
	td, err := OpenTargetDir(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	bp := &benchPing{now: now}
	pl := &Runtime{Ping: bp, ARP: fakeARPLookup{rows: arp}, SeatPorts: fakeSeatLookup{rows: seats}, FDB: fdb, Store: st, TargetDir: &td,
		ActiveWorkspace: storeActive(st), Validator: passValidator{}, Now: func() time.Time { return now }}
	bp.src = func() []ping.Target { return pl.PingTargets("ws-p") }
	pcfg, err := ping.Validate("ws-p", ping.WorkspaceFile{Players: json.RawMessage(`{"enabled":true,"layout":"tournament-64-2layer",
		"wired_cidrs":["10.10.0.0/16"],"wireless_cidrs":["10.20.0.0/16"],"fdb_ids":[10]}`)})
	if err != nil {
		b.Fatal(err)
	}
	cfg, err := Parse(pcfg.Players)
	if err != nil {
		b.Fatal(err)
	}
	pl.Apply(map[string]Config{"ws-p": cfg})
	r := &playersRig{pl: pl, ping: bp, fdb: fdb, ctx: ctx}
	r.refresh()
	r.refresh()
	p, ok := pl.Get("ws-p")
	if !ok || p.Counts[StatusOnline] != 64 || len(pl.PingTargets("ws-p")) != 80 {
		b.Fatalf("setup: ok=%v counts=%v targets=%d warnings=%v", ok, p.Counts, len(pl.PingTargets("ws-p")), p.Warnings)
	}
	return r
}

func (r *playersRig) refresh() {
	r.ping.ver.Add(1)
	r.pl.Refresh(r.ctx)
}

// BenchmarkRuntimeRefreshTournament is one players refresh of a 64-seat
// tournament with a new Ping view (discovery, FDB evidence, view build,
// serialisation and seat binding sync).
func BenchmarkRuntimeRefreshTournament(b *testing.B) {
	r := newPlayersRig(b)
	r.fdb.calls.Store(0)
	b.ReportAllocs()
	b.ResetTimer()
	cpu := cpuNow()
	for b.Loop() {
		r.refresh()
	}
	b.ReportMetric(float64(cpuNow()-cpu)/float64(b.N), "cpu-ns/op")
	b.ReportMetric(float64(r.fdb.calls.Load())/float64(b.N), "fdb_lookups/op")
}

// cpuNow is the process CPU time (user + system, every thread: GC
// included), a measure less sensitive than wall time to other load.
func cpuNow() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
