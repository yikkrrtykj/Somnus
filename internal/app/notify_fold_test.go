package app

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// cardTransport records the title and first lines of every card. Several
// cards of one tick are delivered concurrently.
type cardTransport struct {
	mu    sync.Mutex
	cards []string
}

func (c *cardTransport) Post(_ context.Context, _ notify.Endpoint, _ string, body map[string]any) error {
	card := body["card"].(map[string]any)
	title := card["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cards = append(c.cards, title+" / "+card["elements"].([]any)[0].(map[string]any)["content"].(string))
	return nil
}

// foldSite: core - dist - stage-1..3, an AP known only by its address on
// stage-1, neighbour evidence that lasts 15 minutes and is not renewed once
// the devices are down.
type foldSite struct {
	t   *testing.T
	st  *storage.Store
	now time.Time
	rt  *topology.Runtime
	svc *notify.Service
	tr  *cardTransport
	// downAt / upAt: when each device stops / answers again.
	downAt, upAt map[string]time.Time
}

func (f *foldSite) exec(q string, a ...any) {
	f.t.Helper()
	if err := f.st.Write(context.Background(), func(tx *sql.Tx) error { _, e := tx.Exec(q, a...); return e }); err != nil {
		f.t.Fatal(q, err)
	}
}

const foldHold = 15 * time.Minute

func (f *foldSite) link(id, a, pa, b, pb string, seen time.Time) {
	if a+"-p"+pa > b+"-p"+pb {
		a, pa, b, pb = b, pb, a, pa
	}
	at, exp := timefmt.Format(seen), timefmt.Format(seen.Add(foldHold))
	f.exec(`INSERT INTO links (workspace_id, id, a_device_id, a_port_id, b_device_id, b_port_id, state, first_seen, last_seen, expires_at) VALUES ('w', ?, ?, ?, ?, ?, 'active', ?, ?, ?)`,
		id, a, a+"-p"+pa, b, b+"-p"+pb, at, at, exp)
	f.exec(`INSERT INTO link_evidence VALUES ('w', ?, 'lldp', ?, ?)`, id, at, exp)
}

func newFoldSite(t *testing.T) *foldSite {
	f := &foldSite{t: t, st: testutil.Store(t), now: testutil.Clock(1000), tr: &cardTransport{}, downAt: map[string]time.Time{}, upAt: map[string]time.Time{}}
	testutil.Workspace(t, f.st, "w")
	ts := timefmt.Format(f.now)
	for id, role := range map[string]string{"core": "core", "dist": "access", "dist-2": "access", "stage-1": "stage", "stage-2": "stage", "stage-3": "stage"} {
		f.exec(`INSERT INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at) VALUES ('w', ?, 'switch', ?, 'verified', 'active', ?, ?, ?)`, id, role, id, ts, ts)
		for _, p := range []string{"1", "2", "3", "4"} {
			f.exec(`INSERT INTO ports (workspace_id, device_id, id, name_key, display_name, kind, state, created_at, updated_at) VALUES ('w', ?, ?, ?, ?, 'physical', 'present', ?, ?)`, id, id+"-p"+p, "gi"+p, "Gi1/0/"+p, ts, ts)
		}
	}
	f.rt = &topology.Runtime{Store: f.st, Recorder: &topology.Recorder{Store: f.st, CheckpointChanges: 50, CheckpointInterval: time.Hour, Retention: 24 * time.Hour},
		Now: func() time.Time { return f.now }, RedactKey: []byte("0123456789abcdef0123456789abcdef")}
	f.rt.Apply(map[string]topology.Config{"w": {Enabled: true, RefreshSeconds: 15}})
	ep, err := notify.ParseWebhook("abcdef123456")
	if err != nil {
		t.Fatal(err)
	}
	rules := notify.Rules{Sustain: notify.DefaultSustain, Recover: notify.DefaultRecover, Withdraw: notify.DefaultWithdraw, Classes: notify.DefaultClasses(),
		Enabled: map[string]bool{notify.CategoryInfra: true, notify.CategoryAPICMP: true}}
	f.svc = &notify.Service{Store: f.st, Transport: f.tr,
		Scopes: func(context.Context) ([]notify.Scope, error) { return []notify.Scope{{ID: "w", Active: true}}, nil },
		Channel: func(context.Context, string) (notify.Channel, error) {
			return notify.Channel{Enabled: true, Endpoint: ep, Language: "zh-CN", Rules: rules}, nil
		},
		Signals: func(string, time.Time) []notify.Signal { return f.signals() }}
	return f
}

func (f *foldSite) status(id string) notify.Status {
	at, went := f.downAt[id]
	if back, ok := f.upAt[id]; went && !f.now.Before(at) && (!ok || f.now.Before(back)) {
		return notify.StatusProblem
	}
	return notify.StatusOK
}

func (f *foldSite) signals() []notify.Signal {
	var sigs []notify.Signal
	for _, id := range []string{"core", "dist", "dist-2", "stage-1", "stage-2", "stage-3"} {
		sigs = append(sigs, devSig(id, id, f.status(id)))
	}
	sigs = append(sigs, notify.Signal{Key: "ap", Category: notify.CategoryAPICMP, Class: notify.ClassAP, Subject: "AP-1", Status: f.status("ap"),
		Detail: map[string]string{notify.DetailAddress: "10.20.9.1"}})
	if pub, ok := f.rt.Get("w"); ok {
		p := *pub
		p.Fold.Switch = map[string]string{"10.20.9.1": "stage-1"} // see topology.locateAPs
		suppressDownstream(sigs, &p)
	}
	return sigs
}

// run evaluates every 5 s for d and returns the cards of that time.
func (f *foldSite) run(d time.Duration) []string {
	f.t.Helper()
	from := len(f.tr.cards)
	for end := f.now.Add(d); f.now.Before(end); f.now = f.now.Add(5 * time.Second) {
		f.rt.Refresh(context.Background())
		if e := f.rt.LastError("w"); e != "" {
			f.t.Fatal(e)
		}
		if err := f.svc.Tick(context.Background(), f.now); err != nil {
			f.t.Fatal(err)
		}
	}
	return f.tr.cards[from:]
}

func wantCards(t *testing.T, when string, got []string, want ...string) {
	t.Helper()
	ok := len(got) == len(want)
	for i := range want {
		ok = ok && strings.Contains(got[i], want[i])
	}
	if !ok {
		t.Fatalf("%s: %d cards %q, want %q", when, len(got), got, want)
	}
}

// A distribution switch loses power for two hours: one card, however long
// it lasts, and one when it is back, although everything below boots later.
func TestLongUpstreamOutageStaysOneCard(t *testing.T) {
	f := newFoldSite(t)
	f.link("L0", "core", "1", "dist", "1", f.now)
	f.link("L1", "dist", "2", "stage-1", "1", f.now)
	f.link("L2", "dist", "3", "stage-2", "1", f.now)
	f.link("L3", "dist", "4", "stage-3", "1", f.now)
	wantCards(t, "healthy", f.run(time.Minute))
	off := []string{"dist", "stage-1", "stage-2", "stage-3", "ap"}
	for _, id := range off {
		f.downAt[id] = f.now
	}
	wantCards(t, "first minute", f.run(time.Minute), "dist")
	wantCards(t, "next two hours", f.run(2*time.Hour))
	for i, id := range off {
		f.upAt[id] = f.now.Add(time.Duration(i) * 5 * time.Second)
	}
	wantCards(t, "power back", f.run(10*time.Minute), "dist")
}

// What does not come back after the upstream did gets its own card.
func TestDeviceStillDownAfterUpstreamReturnsAlerts(t *testing.T) {
	f := newFoldSite(t)
	f.link("L0", "core", "1", "dist", "1", f.now)
	f.link("L1", "dist", "2", "stage-1", "1", f.now)
	f.run(time.Minute)
	f.downAt["dist"], f.downAt["stage-1"] = f.now, f.now
	wantCards(t, "outage", f.run(30*time.Minute), "dist")
	f.upAt["dist"] = f.now
	wantCards(t, "dist back, first seconds", f.run(25*time.Second), "dist")
	wantCards(t, "stage-1 still down", f.run(2*time.Minute), "stage-1")
}

// stage-1 was moved from dist to dist-2 an hour ago. dist failing later
// must not hide stage-1, and the old cable must not count.
func TestRecabledDeviceIsNotFoldedUnderItsOldUpstream(t *testing.T) {
	f := newFoldSite(t)
	f.link("old", "dist", "2", "stage-1", "1", f.now.Add(-time.Hour))
	f.link("L0", "core", "1", "dist", "1", f.now)
	f.link("L4", "core", "2", "dist-2", "1", f.now)
	f.link("L5", "dist-2", "2", "stage-1", "2", f.now)
	f.run(time.Minute)
	f.downAt["dist"], f.downAt["stage-1"] = f.now, f.now
	got := f.run(30 * time.Minute)
	if len(got) != 2 {
		t.Fatalf("both failures need a card: %q", got)
	}
}

// A switch that answers proves its path works: a failure below it is its
// own, even when another switch above is down.
func TestAnsweringDeviceEndsTheFold(t *testing.T) {
	f := newFoldSite(t)
	f.link("L0", "core", "1", "dist", "1", f.now)
	f.link("L1", "dist", "2", "stage-1", "1", f.now)
	f.run(time.Minute)
	f.downAt["dist"], f.downAt["ap"] = f.now, f.now // stage-1 has another path
	if got := f.run(time.Minute); len(got) != 2 {
		t.Fatalf("the AP below an answering switch needs its own card: %q", got)
	}
}
