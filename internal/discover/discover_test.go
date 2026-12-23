package discover

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
)

// The expected verdicts were produced by V1 classify_identity.
func TestClassifyMatchesV1(t *testing.T) {
	for _, c := range []struct {
		id   Identity
		want Verdict
	}{
		{Identity{Descr: "Cisco IOS Software, C2960X Software (C2960X-UNIVERSALK9-M), Version 15.2(4)E10", ObjectID: "1.3.6.1.4.1.9.1.1208", Services: 2}, Switch},
		{Identity{Descr: "Cisco IOS Software [Fuji], Catalyst L3 Switch Software (CAT9K_IOSXE), Version 16.9.5", ObjectID: "1.3.6.1.4.1.9.1.2494", Services: 6}, Switch},
		{Identity{Descr: "Cisco IOS Software, ISR Software (X86_64_LINUX_IOSD-UNIVERSALK9-M)", ObjectID: "1.3.6.1.4.1.9.1.1", Services: 78}, NotSwitch},
		{Identity{Descr: "H3C Comware Platform Software, S5130S-28P-EI", ObjectID: "1.3.6.1.4.1.25506.1.1", Services: 78}, Switch},
		{Identity{Descr: "S5735-L24T4X-A V200R021", ObjectID: "1.3.6.1.4.1.2011.2.23.1"}, Switch},
		{Identity{Descr: "HP LaserJet, JETDIRECT,EEPROM", ObjectID: "1.3.6.1.4.1.11.2.3.9.1", Services: 64}, NotSwitch},
		{Identity{Descr: "Linux nas 5.10", ObjectID: "1.3.6.1.4.1.8072.3.2.10", Services: 72}, NotSwitch},
		{Identity{ObjectID: "1.3.6.1.4.1.4881.1.1", Services: 2}, Switch},
		{Identity{ObjectID: "1.3.6.1.4.1.4881.1.1", Services: 6}, Unknown},
		{Identity{ObjectID: "1.3.6.1.4.1.4881.1.1"}, Unknown},
		{Identity{ObjectID: "1.3.6.1.4.1.4881.1.1", Services: 72}, NotSwitch},
		{Identity{ObjectID: "1.3.6.1.4.1.99999.1", Services: 2}, Unknown},
		{Identity{}, Unknown},
		{Identity{Descr: "Gigabit Smart Switch"}, Switch},
		{Identity{Descr: "AP-505 Aruba", ObjectID: "1.3.6.1.4.1.14823.1", Services: 2}, NotSwitch},
		{Identity{Descr: "Cisco IOS LAN BASE", ObjectID: "1.3.6.1.4.1.9.1.1", Services: 2}, Switch},
		{Identity{Descr: "Ruijie Gigabit Ethernet Switch(S2910)", ObjectID: "1.3.6.1.4.1.4881.1.1.10", Services: 2}, Switch},
		{Identity{Descr: "DELL PowerConnect 5524", ObjectID: ".1.3.6.1.4.1.674.10895", Services: 2}, Switch},
	} {
		if got := Classify(c.id); got != c.want {
			t.Errorf("%+v: %s, V1 says %s", c.id, got, c.want)
		}
	}
}

type net struct {
	mu     sync.Mutex
	agents map[string]Identity
	probed map[string]int
}

func (n *net) set(addr string, id *Identity) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if id == nil {
		delete(n.agents, addr)
		return
	}
	n.agents[addr] = *id
}

func (n *net) probe(_ context.Context, a netip.Addr, _ snmp.Credentials) (Identity, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.probed[a.String()]++
	id, ok := n.agents[a.String()]
	if !ok {
		return Identity{}, errors.New("no response")
	}
	return id, nil
}

func sw(name string) *Identity {
	return &Identity{Descr: "Cisco IOS Software, C2960X Software", Name: name}
}

func open(t *testing.T, path string) *storage.Store {
	t.Helper()
	st, err := storage.Open(context.Background(), path, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func spec(t *testing.T, ranges ...string) collect.Discovery {
	t.Helper()
	a, err := collect.ParseRanges(ranges)
	if err != nil {
		t.Fatal(err)
	}
	return collect.Discovery{Addresses: a, Role: "access"}
}

func names(fs []Found) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Address.String()+"="+f.Name)
	}
	return strings.Join(out, " ")
}

func TestFinder(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	st := open(t, path)
	defer func() { _ = st.Close() }()
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('a','a','live','active','2026-11-30T00:00:00Z'),('b','b','live','active','2026-11-30T00:00:00Z')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	n := &net{agents: map[string]Identity{}, probed: map[string]int{}}
	n.set("10.20.0.10", sw("core"))
	n.set("10.20.0.11", sw("SW-11"))
	n.set("10.20.0.12", sw("10.20.0.12"))
	n.set("10.20.0.13", &Identity{Descr: "HP LaserJet printer", Name: "print"})
	n.set("10.20.0.14", &Identity{ObjectID: "1.3.6.1.4.1.4881.1.1", Services: 6, Name: "L3"})
	now := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	newFinder := func() *Finder {
		f := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
		f.Probe, f.Now = n.probe, func() time.Time { return now }
		return f
	}
	f := newFinder()
	changes := 0
	f.OnChange = func(context.Context) { changes++ }
	listed := map[netip.Addr]bool{netip.MustParseAddr("10.20.0.10"): true}
	specs := map[string]collect.Discovery{"a": spec(t, "10.20.0.10-40")}
	round := func() {
		f.mu.Lock()
		for _, s := range f.ws {
			s.due = true
		}
		f.mu.Unlock()
		f.sweepDue(ctx)
	}

	// Only confirmed switches are found; a device listed by hand is left
	// alone, 26 empty addresses, a printer and an unclear device are not
	// switches.
	f.Configure(ctx, specs, listed)
	if s, ok := f.Status("a"); !ok || !s.Running || !s.LastSweep.IsZero() || len(s.Found) != 0 {
		t.Fatalf("before the first sweep: %+v", s)
	}
	f.sweepDue(ctx)
	if got := names(f.Found("a")); got != "10.20.0.11=SW-11 10.20.0.12=" {
		t.Fatalf("found %q", got)
	}
	if s, _ := f.Status("a"); s.Running || s.Addresses != 31 || len(s.Unconfirmed) != 2 || !s.LastSweep.Equal(now) {
		t.Fatalf("status %+v", s)
	}
	if n.probed["10.20.0.10"] != 0 || changes != 1 {
		t.Fatalf("listed device probed %d times, %d changes", n.probed["10.20.0.10"], changes)
	}
	round()
	f.Configure(ctx, specs, listed)
	if changes != 1 {
		t.Fatal("an unchanged sweep reported a change")
	}

	// A switch that goes silent stays monitored, across a restart too, and
	// leaves after a day; not while nothing at all answers.
	n.set("10.20.0.11", nil)
	now = now.Add(23 * time.Hour)
	round()
	f = newFinder()
	f.Configure(ctx, specs, listed)
	if got := names(f.Found("a")); got != "10.20.0.11=SW-11 10.20.0.12=" {
		t.Fatalf("after a restart: %q", got)
	}
	n.set("10.20.0.12", nil)
	n.set("10.20.0.13", nil)
	n.set("10.20.0.14", nil)
	now = now.Add(48 * time.Hour)
	round()
	if len(f.Found("a")) != 2 {
		t.Fatal("switches dropped while the monitor itself is cut off")
	}
	n.set("10.20.0.12", sw("SW-12"))
	round()
	if got := names(f.Found("a")); got != "10.20.0.12=SW-12" {
		t.Fatalf("after a day of silence: %q", got)
	}

	// The next event uses another network: the old switches go at once and
	// the new range is searched.
	n.set("172.16.8.20", sw("VENUE-2"))
	specs = map[string]collect.Discovery{"a": spec(t, "172.16.8.10-40")}
	f.Configure(ctx, specs, nil)
	if len(f.Found("a")) != 0 {
		t.Fatal("switches of the previous range still monitored")
	}
	f.sweepDue(ctx)
	if got := names(f.Found("a")); got != "172.16.8.20=VENUE-2" {
		t.Fatalf("new range: %q", got)
	}

	// Overlapping ranges: one Workspace polls the switch.
	specs["b"] = spec(t, "172.16.8.0/24")
	f.Configure(ctx, specs, nil)
	f.sweepDue(ctx)
	if len(f.Found("a")) != 1 || len(f.Found("b")) != 0 {
		t.Fatalf("a %q b %q", names(f.Found("a")), names(f.Found("b")))
	}
	// Listed by hand from now on, and discovery switched off.
	f.Configure(ctx, specs, map[netip.Addr]bool{netip.MustParseAddr("172.16.8.20"): true})
	if len(f.Found("a"))+len(f.Found("b")) != 0 {
		t.Fatal("a device listed by hand is still found")
	}
	f.Configure(ctx, nil, nil)
	if _, ok := f.Status("a"); ok {
		t.Fatal("discovery still on")
	}
}

// Ranges changed during a sweep: its result belongs to the old ranges.
func TestSweepOfOldRangesIsDropped(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "m.db"))
	defer func() { _ = st.Close() }()
	f := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	next := spec(t, "10.0.1.1-2")
	var once sync.Once
	f.Probe = func(ctx context.Context, a netip.Addr, _ snmp.Credentials) (Identity, error) {
		once.Do(func() { f.Configure(ctx, map[string]collect.Discovery{"a": next}, nil) })
		return *sw("x"), nil
	}
	f.Configure(context.Background(), map[string]collect.Discovery{"a": spec(t, "10.0.0.1-2")}, nil)
	f.sweepDue(context.Background())
	if s, _ := f.Status("a"); !s.LastSweep.IsZero() || !s.Running || len(s.Found) != 0 {
		t.Fatalf("%+v", s)
	}
}

// Discovery removed and set up again during a sweep: the running sweep
// belongs to neither the removed nor the new setup.
func TestSweepBeforeRemovalIsDropped(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "m.db"))
	defer func() { _ = st.Close() }()
	f := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	next := spec(t, "10.0.1.1-2")
	var once sync.Once
	f.Probe = func(ctx context.Context, a netip.Addr, _ snmp.Credentials) (Identity, error) {
		once.Do(func() {
			f.Configure(ctx, nil, nil)
			f.Configure(ctx, map[string]collect.Discovery{"a": next}, nil)
		})
		return *sw("x"), nil
	}
	f.Configure(context.Background(), map[string]collect.Discovery{"a": spec(t, "10.0.0.1-2")}, nil)
	f.sweepDue(context.Background())
	if s, _ := f.Status("a"); !s.LastSweep.IsZero() || !s.Running || len(s.Found) != 0 {
		t.Fatalf("%+v", s)
	}
}

// A switch another Workspace lists by hand is not found here; the Workspace
// that lists it still finds it in its own range.
func TestSwitchOwnedByAnotherWorkspace(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "m.db"))
	defer func() { _ = st.Close() }()
	f := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	f.Probe = func(context.Context, netip.Addr, snmp.Credentials) (Identity, error) { return *sw("x"), nil }
	ctx := context.Background()
	f.Configure(ctx, map[string]collect.Discovery{"a": spec(t, "10.0.0.1-2"), "b": spec(t, "10.0.0.1-2")}, nil)
	f.sweepDue(ctx)
	if got := names(f.Found("a")) + "|" + names(f.Found("b")); got != "10.0.0.1=x 10.0.0.2=x|" {
		t.Fatal(got)
	}
	f.Own("infra", map[netip.Addr]map[string]bool{netip.MustParseAddr("10.0.0.2"): {"b": true}})
	if got := names(f.Found("a")) + "|" + names(f.Found("b")); got != "10.0.0.1=x|10.0.0.2=x" {
		t.Fatal(got)
	}
	if got := strings.Join(f.Workspaces(), " "); got != "a b" {
		t.Fatal(got)
	}
}

func TestRunSweepsAtOnceAndStops(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "m.db"))
	defer func() { _ = st.Close() }()
	f := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	f.Probe = func(context.Context, netip.Addr, snmp.Credentials) (Identity, error) { return *sw("x"), nil }
	changed := make(chan struct{}, 1)
	f.OnChange = func(context.Context) { changed <- struct{}{} }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	f.Configure(ctx, map[string]collect.Discovery{"a": spec(t, "10.0.0.1-200")}, nil)
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("a new range was not swept at once")
	}
	cancel()
	<-done
}

// Between two sweeps a new switch is found within one quick round. Nothing
// that ever answered, and nothing listed by hand, gets a request more.
func TestQuickRoundsAskSilentAddressesOnly(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "m.db"))
	defer func() { _ = st.Close() }()
	f := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	n := &net{agents: map[string]Identity{}, probed: map[string]int{}}
	quick := &net{agents: n.agents, probed: map[string]int{}}
	n.set("10.0.0.1", sw("core"))
	n.set("10.0.0.2", &Identity{Descr: "HP LaserJet printer", Services: 72})
	f.Probe = n.probe
	f.QuickProbe = func(ctx context.Context, a netip.Addr, c snmp.Credentials) (Identity, error) {
		n.mu.Lock()
		quick.probed[a.String()]++
		id, ok := n.agents[a.String()]
		n.mu.Unlock()
		if !ok {
			return Identity{}, errors.New("no response")
		}
		return id, nil
	}
	changed := make(chan struct{}, 10)
	f.OnChange = func(context.Context) { changed <- struct{}{} }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	hand := map[netip.Addr]bool{netip.MustParseAddr("10.0.0.3"): true}
	// 100 addresses: a round is ten seconds, a request every tenth of one.
	f.Configure(ctx, map[string]collect.Discovery{"a": spec(t, "10.0.0.1-100")}, hand)
	wait := func(what string) {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(15 * time.Second):
			t.Fatal(what)
		}
	}
	wait("the first sweep found nothing")
	before, _ := f.Status("a")
	start := time.Now()
	n.set("10.0.0.20", sw("new"))
	n.set("10.0.0.21", &Identity{Descr: "HP LaserJet printer", Services: 72})
	n.set("10.0.0.1", nil) // a silent switch is no quick round's business
	wait("a switch that was plugged in was not found between two sweeps")
	t.Logf("found after %s", time.Since(start).Round(100*time.Millisecond))
	time.Sleep(time.Second)
	after, _ := f.Status("a")
	if got := names(after.Found); got != "10.0.0.1=core 10.0.0.20=new" || !after.LastSweep.Equal(before.LastSweep) || len(after.Unconfirmed) != len(before.Unconfirmed)+1 {
		t.Fatalf("found %s, sweep %s then %s, unconfirmed %v", got, before.LastSweep, after.LastSweep, after.Unconfirmed)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	total := 0
	for a, c := range quick.probed {
		total += c
		if a == "10.0.0.1" || a == "10.0.0.2" || a == "10.0.0.3" || (a == "10.0.0.20" || a == "10.0.0.21") && c != 1 {
			t.Errorf("%s was asked %d times between the sweeps", a, c)
		}
	}
	if perSecond := float64(total) / time.Since(start).Seconds(); perSecond > 12 {
		t.Errorf("%.1f requests a second", perSecond)
	}
	if n.probed["10.0.0.1"] != 1 {
		t.Errorf("the known switch was swept %d times", n.probed["10.0.0.1"])
	}
}
