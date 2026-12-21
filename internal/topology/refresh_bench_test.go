package topology

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// siteSwitches is the backbone size of a large site: 1 core, 4
// distribution and 245 access switches with 52 ports each.
const siteSwitches = 250

func seedSite(b *testing.B, s *storage.Store) {
	ts := timefmt.Format(testutil.Clock(0))
	exp := timefmt.Format(testutil.Clock(600))
	err := s.Write(context.Background(), func(tx *sql.Tx) error {
		ex := func(q string, args ...any) error { _, err := tx.Exec(q, args...); return err }
		for i := 0; i < siteSwitches; i++ {
			id, role := fmt.Sprintf("sw%03d", i), "access"
			switch {
			case i == 0:
				role = "core"
			case i <= 4:
				role = "access"
			}
			if err := ex(`INSERT INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at) VALUES ('w', ?, 'switch', ?, 'verified', 'active', ?, ?, ?)`,
				id, role, id, ts, ts); err != nil {
				return err
			}
			if err := ex(`INSERT INTO management_addresses (workspace_id, device_id, address, source, valid_from) VALUES ('w', ?, ?, 'snmp', ?)`, id, fmt.Sprintf("10.2.%d.%d", i/250, i%250+1), ts); err != nil {
				return err
			}
			for p := 1; p <= 52; p++ {
				if err := ex(`INSERT INTO ports (workspace_id, device_id, id, name_key, display_name, kind, state, created_at, updated_at) VALUES ('w', ?, ?, ?, ?, 'physical', 'present', ?, ?)`,
					id, fmt.Sprintf("%s-p%d", id, p), fmt.Sprintf("gi%02d", p), fmt.Sprintf("Gi1/0/%d", p), ts, ts); err != nil {
					return err
				}
			}
		}
		link := func(id, a, ap, bd, bp string) error {
			if err := ex(`INSERT INTO links (workspace_id, id, a_device_id, a_port_id, b_device_id, b_port_id, state, first_seen, last_seen, expires_at) VALUES ('w', ?, ?, ?, ?, ?, 'active', ?, ?, ?)`,
				id, a, ap, bd, bp, ts, ts, exp); err != nil {
				return err
			}
			return ex(`INSERT INTO link_evidence (workspace_id, link_id, source, observed_at, expires_at) VALUES ('w', ?, 'lldp', ?, ?)`, id, ts, exp)
		}
		for d := 1; d <= 4; d++ {
			if err := link(fmt.Sprintf("Lc%d", d), "sw000", fmt.Sprintf("sw000-p%d", d), fmt.Sprintf("sw%03d", d), fmt.Sprintf("sw%03d-p52", d)); err != nil {
				return err
			}
		}
		for i := 5; i < siteSwitches; i++ {
			d := 1 + i%4
			if err := link(fmt.Sprintf("La%d", i), fmt.Sprintf("sw%03d", d), fmt.Sprintf("sw%03d-p%d", d, 1+i/4%51), fmt.Sprintf("sw%03d", i), fmt.Sprintf("sw%03d-p52", i)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
}

// sitePing serves a Ping view of a site: 1064 results, one bound to each
// switch (device targets), the rest unbound (APs, servers, players).
type sitePing struct {
	ver   atomic.Int64
	base  []ping.Result
	now   time.Time
	cache atomic.Pointer[ping.View]
}

func newSitePing(now time.Time) *sitePing {
	p := &sitePing{now: now}
	vu := timefmt.Format(now.Add(30 * time.Second))
	for i := 0; i < 1064; i++ {
		t := ping.Target{Key: fmt.Sprintf("infra-ap-ping|10.7.%d.%d", i/250, i%250+1), Job: "infra-ap-ping", Address: fmt.Sprintf("10.7.%d.%d", i/250, i%250+1), Scope: "ok"}
		if i < siteSwitches {
			t.Key, t.Job, t.DeviceID = fmt.Sprintf("infra-dist-ping|10.2.%d.%d", i/250, i%250+1), "infra-dist-ping", fmt.Sprintf("sw%03d", i)
		}
		rtt := 1.5
		var trend []ping.Point
		for k := 0; k < 30; k++ {
			trend = append(trend, ping.Point{At: timefmt.Format(now.Add(-time.Duration(k*2) * time.Second)), Valid: true, OK: true, RTTms: &rtt})
		}
		state := "up"
		if i%97 == 0 {
			state = "down"
		}
		v := vu
		p.base = append(p.base, ping.Result{Target: t, State: state, RTTms: &rtt, ValidUntil: &v, Trend: trend})
	}
	return p
}

func (p *sitePing) Get(ws string) (*ping.View, bool) {
	if v := p.cache.Load(); v != nil && v.Version == p.ver.Load() {
		return v, true
	}
	// Each version one more switch goes down and another recovers.
	rs := append([]ping.Result(nil), p.base...)
	ver := int(p.ver.Load())
	rs[ver%siteSwitches].State = "down"
	rs[(ver+siteSwitches/2)%siteSwitches].State = "up"
	v := ping.NewView(ws, p.ver.Load(), 1, p.now.Add(10*time.Second), rs)
	p.cache.Store(v)
	return v, true
}

func newSiteRuntime(b *testing.B) (*Runtime, *sitePing) {
	s := testutil.Store(b)
	testutil.Workspace(b, s, "w")
	seedSite(b, s)
	clock := testutil.Clock(10)
	sp := newSitePing(clock)
	sp.ver.Store(1)
	rt := &Runtime{Store: s, Recorder: &Recorder{Store: s}, Ping: sp, RedactKey: []byte("k"), Now: func() time.Time { return clock }}
	rt.Apply(map[string]Config{"w": {Enabled: true, RefreshSeconds: 15}})
	if err := rt.RefreshOne(context.Background(), "w"); err != nil {
		b.Fatal(err)
	}
	p, ok := rt.Get("w")
	if !ok || len(p.Nodes) != siteSwitches || len(p.Edges) != siteSwitches-1 {
		b.Fatalf("setup: ok=%v nodes=%d edges=%d", ok, len(p.Nodes), len(p.Edges))
	}
	return rt, sp
}

// BenchmarkOverlaySite is the per-tick topology work of a large site: the
// node health overlay of a new Ping version and its serialisation.
func BenchmarkOverlaySite(b *testing.B) {
	rt, sp := newSiteRuntime(b)
	b.ReportAllocs()
	b.ResetTimer()
	cpu := cpuNow()
	for b.Loop() {
		sp.ver.Add(1)
		if !rt.OverlayOne("w") {
			b.Fatal("overlay not published")
		}
	}
	b.ReportMetric(float64(cpuNow()-cpu)/float64(b.N), "cpu-ns/op")
}

// BenchmarkRefreshOneSite is one structural refresh of a large site
// (graph load, node metadata, change log, overlay and serialisation).
func BenchmarkRefreshOneSite(b *testing.B) {
	rt, _ := newSiteRuntime(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	cpu := cpuNow()
	for b.Loop() {
		if err := rt.RefreshOne(ctx, "w"); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(cpuNow()-cpu)/float64(b.N), "cpu-ns/op")
}

// cpuNow is the process CPU time (user + system, every thread: GC
// included), a measure less sensitive than wall time to other load.
func cpuNow() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
