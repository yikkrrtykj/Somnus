package players

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

type countingFDB struct {
	byMAC map[string][]collect.FDBEvidenceLocation
	fail  map[string]int // mac -> failures left
	calls map[string]int
}

func (f *countingFDB) LookupFDBEvidence(_ context.Context, _ string, mac string, _ inventory.FDBEvidencePolicy, _ time.Time) ([]collect.FDBEvidenceLocation, error) {
	f.calls[mac]++
	if f.fail[mac] > 0 {
		f.fail[mac]--
		return nil, errors.New("busy")
	}
	return f.byMAC[mac], nil
}

// The per-job memo answers each MAC once with the inner lookup's result;
// a failed lookup is not kept (the next call retries), and a call with
// another Workspace, policy or time is passed through.
func TestFDBMemoOncePerJob(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	loc := collect.FDBEvidenceLocation{FDBLocation: snmp.FDBLocation{Address: "192.0.2.10", IfIndex: 3}, Evidence: inventory.FDBEvidence{Level: inventory.FDBConfirmed}}
	inner := &countingFDB{byMAC: map[string][]collect.FDBEvidenceLocation{"m1": {loc}}, fail: map[string]int{"m2": 1}, calls: map[string]int{}}
	pol := inventory.FDBEvidencePolicy{FDBIDs: map[int]bool{10: true}, MaxAge: 5 * time.Minute}
	m := newFDBMemo(inner, "ws", pol, now)
	ctx := context.Background()
	samePol := inventory.FDBEvidencePolicy{FDBIDs: map[int]bool{10: true}, MaxAge: 5 * time.Minute}
	for i := 0; i < 3; i++ {
		got, err := m.LookupFDBEvidence(ctx, "ws", "m1", samePol, now)
		if err != nil || !reflect.DeepEqual(got, []collect.FDBEvidenceLocation{loc}) {
			t.Fatalf("m1: %v %v", got, err)
		}
		if got, err := m.LookupFDBEvidence(ctx, "ws", "m3", pol, now); err != nil || got != nil {
			t.Fatalf("m3 (never learned): %v %v", got, err)
		}
	}
	if inner.calls["m1"] != 1 || inner.calls["m3"] != 1 {
		t.Fatalf("calls: %v", inner.calls)
	}
	if _, err := m.LookupFDBEvidence(ctx, "ws", "m2", pol, now); err == nil {
		t.Fatal("failure not passed on")
	}
	if _, err := m.LookupFDBEvidence(ctx, "ws", "m2", pol, now); err != nil || inner.calls["m2"] != 2 {
		t.Fatalf("failed lookup not retried: %v %v", err, inner.calls)
	}
	for _, c := range []struct {
		ws  string
		pol inventory.FDBEvidencePolicy
		at  time.Time
	}{{"other", pol, now}, {"ws", inventory.FDBEvidencePolicy{FDBIDs: map[int]bool{20: true}, MaxAge: 5 * time.Minute}, now},
		{"ws", inventory.FDBEvidencePolicy{FDBIDs: pol.FDBIDs, MaxAge: time.Minute}, now}, {"ws", pol, now.Add(time.Second)}} {
		before := inner.calls["m1"]
		if _, err := m.LookupFDBEvidence(ctx, c.ws, "m1", c.pol, c.at); err != nil || inner.calls["m1"] != before+1 {
			t.Fatalf("%+v not passed through: %v", c, inner.calls)
		}
	}
}

// One refresh looks each MAC up once: discovery and the view build share
// the job's lookups (wired players are looked up by both).
func TestRefreshLooksUpEachMACOnce(t *testing.T) {
	g := newGraceRig(t, `{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"]}`)
	g.on(gIP1, gMAC1, 1)
	g.on(gIP2, gMAC2, 2)
	g.ping.res[gIP1] = graceRes{team: 1, seat: 1, state: "up", ok: []time.Time{g.now}}
	g.ping.res[gIP2] = graceRes{team: 2, seat: 1, state: "up", ok: []time.Time{g.now}}
	g.refresh()
	counter := &countingFDB{byMAC: g.fdb.byMAC, calls: map[string]int{}}
	g.pl.FDB = counter
	g.refresh()
	if counter.calls[gMAC1] != 1 || counter.calls[gMAC2] != 1 {
		t.Fatalf("lookups per MAC: %v", counter.calls)
	}
	p, ok := g.pl.Get(gWS)
	if !ok || p.Teams[0].Seats[0].Entries[0].Position != PositionConfirmed || p.Teams[1].Seats[0].Entries[0].Position != PositionConfirmed {
		t.Fatalf("positions: %+v", p)
	}
}

// ARP addresses claimed by more than one distinct MAC are reported once
// each, sorted, exactly as the former per-address MAC sets found them.
func TestDiscoverARPConflictsMatchMACSets(t *testing.T) {
	r := rand.New(rand.NewSource(13))
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	c := Config{ARPMaxAge: 5 * time.Minute}
	for i := 0; i < 300; i++ {
		var rows []collect.ARPEvidenceEntry
		for n := r.Intn(40); n > 0; n-- {
			rows = append(rows, collect.ARPEvidenceEntry{IP: fmt.Sprintf("10.10.0.%d", r.Intn(12)), MAC: fmt.Sprintf("02:00:00:00:00:%02x", r.Intn(4)),
				ObservedAt: now.Add(-time.Duration(r.Intn(400)) * time.Second), Confirmed: r.Intn(5) > 0})
		}
		// Reference: per-address MAC sets of the valid rows.
		sets := map[string]map[string]bool{}
		for _, row := range rows {
			if !row.Confirmed || now.Sub(row.ObservedAt) > c.ARPMaxAge {
				continue
			}
			if sets[row.IP] == nil {
				sets[row.IP] = map[string]bool{}
			}
			sets[row.IP][row.MAC] = true
		}
		var want []string
		for ip, macs := range sets {
			if len(macs) > 1 {
				want = append(want, "arp_ip_conflict:"+ip)
			}
		}
		sort.Strings(want)
		res := Discover(context.Background(), "ws", c, fakeARPLookup{rows: rows}, nil, nil, now)
		var got []string
		for _, w := range res.Warnings {
			if len(w) > 16 && w[:16] == "arp_ip_conflict:" {
				got = append(got, w)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("conflicts %v, want %v", got, want)
		}
	}
}
