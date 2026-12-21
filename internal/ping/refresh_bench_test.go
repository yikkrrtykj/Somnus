package ping

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// benchProm answers ICMP selectors from series precomputed per job and
// address (no per-query sample conversion), so the benchmark measures the
// runtime, not the fake.
type benchProm struct {
	byAddr map[string][]prom.RawSeries // job|address -> series
}

var benchRangeRe = regexp.MustCompile(`\[(\d+)s\]$`)

func (f *benchProm) QueryRawSamples(_ context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	job := jobRe.FindStringSubmatch(q)[1]
	m := inSetRe.FindStringSubmatch(q)
	secs, _ := strconv.Atoi(benchRangeRe.FindStringSubmatch(q)[1])
	from, to := float64(at.Add(-time.Duration(secs)*time.Second).UnixMilli())/1000, float64(at.UnixMilli())/1000
	var out []prom.RawSeries
	for _, v := range strings.Split(strings.ReplaceAll(m[2], `\\.`, "."), "|") {
		for _, s := range f.byAddr[job+"|"+v] {
			// The range selector: samples in (at - range, at].
			i := sort.Search(len(s.Samples), func(i int) bool { return s.Samples[i].T > from })
			j := sort.Search(len(s.Samples), func(i int) bool { return s.Samples[i].T > to })
			out = append(out, prom.RawSeries{Labels: s.Labels, Samples: s.Samples[i:j]})
		}
	}
	return out, nil
}

func (f *benchProm) add(labels map[string]string, from, to time.Time, step time.Duration, rttMs float64, addrLabel string) {
	for _, s := range probes(labels, from, to, step, always(1), nil, rttMs) {
		rs := prom.RawSeries{Labels: s.Labels}
		for _, p := range s.Samples {
			rs.Samples = append(rs.Samples, prom.Sample{T: float64(p.At.UnixMilli()) / 1000, V: p.V})
		}
		k := labels["job"] + "|" + labels[addrLabel]
		f.byAddr[k] = append(f.byAddr[k], rs)
	}
}

// benchAttributor resolves through the real store attributor and binds
// every LAN subject (core, distribution, firewall) to a device for the
// whole window, as an inventoried site does.
type benchAttributor struct{ infra.StoreAttributor }

func (a benchAttributor) Resolve(ctx context.Context, ws string, subs []infra.Subject, addrs []string, from, to time.Time) (infra.Bindings, error) {
	b, err := a.StoreAttributor.Resolve(ctx, ws, subs, addrs, from, to)
	if err != nil || !b.Active {
		return b, err
	}
	if b.By == nil {
		b.By = map[string]infra.Binding{}
	}
	for _, s := range subs {
		if strings.HasPrefix(s.Key, "infra-core-") || strings.HasPrefix(s.Key, "infra-dist-") || strings.HasPrefix(s.Key, "infra-fw-") {
			b.By[s.Key] = infra.Binding{State: infra.BindingBound, Fingerprint: "dev-" + s.Address,
				Segments: []infra.Seg{{From: from.Add(-time.Hour), DeviceID: "dev-" + s.Address, PortID: "p1", IfIndex: 1, Epoch: "e1"}}}
		}
	}
	return b, nil
}

type staticPlayers []Target

func (p staticPlayers) PingTargets(string) []Target { return append([]Target(nil), p...) }

// benchPingRuntime builds a realistic site: 1000 configured (the Validate maximum) targets (core,
// distribution, firewalls, ISPs, servers, APs) and 64 player targets, all
// with open authorization windows, real store attribution and samples for
// every target over its loss window.
func benchPingRuntime(b *testing.B) (*Runtime, context.Context, func()) {
	st := testutil.Store(b)
	testutil.Workspace(b, st, "ws-a")
	ctx := context.Background()
	start := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	now := start
	// Samples run benchTicks ticks ahead: each refresh sees the newest
	// samples move on by one 2 s tick, as in production.
	end := start.Add(benchTicks * 2 * time.Second)
	fp := &benchProm{byAddr: map[string][]prom.RawSeries{}}
	var tfs []TargetFile
	addJob := func(job string, n, oct int, step time.Duration, window time.Duration) {
		for i := 0; i < n; i++ {
			addr := fmt.Sprintf("10.%d.%d.%d", oct, i/250, i%250+1)
			tfs = append(tfs, TargetFile{Job: job, Address: addr, Name: fmt.Sprintf("%s-%d", job, i)})
			fp.add(map[string]string{"job": job, "target_ip": addr, "instance": addr}, start.Add(-window-10*time.Second), end, step, float64(1+i%30), "target_ip")
		}
	}
	addJob("infra-core-ping", 8, 1, 2*time.Second, infra.GatewayWindow)
	addJob("infra-dist-ping", 250, 2, 2*time.Second, infra.GatewayWindow)
	addJob("infra-fw-ping", 4, 3, 2*time.Second, infra.GatewayWindow)
	addJob("infra-fw-unit-ping", 4, 4, 2*time.Second, infra.GatewayWindow)
	addJob("infra-isp-ping", 4, 5, 2*time.Second, infra.GatewayWindow)
	addJob("infra-srv-ping", 30, 6, 2*time.Second, infra.GatewayWindow)
	addJob("infra-ap-ping", 700, 7, 5*time.Second, infra.APWindow)
	var players staticPlayers
	var addrs []string
	for i := 0; i < 64; i++ {
		addr := fmt.Sprintf("10.9.%d.%d", i/8, i%8+11)
		addrs = append(addrs, addr)
		players = append(players, Target{Key: "player-ping|" + addr, Job: "player-ping", Category: CategoryPlayer, Group: GroupPlayer,
			Name: fmt.Sprintf("T%d-S%d", i/5+1, i%5+1), Address: addr, Origin: OriginPlayer, Team: i/5 + 1, Seat: i%5 + 1, Network: "wired", Scope: "ok"})
		fp.add(map[string]string{"job": "player-ping", "instance": addr}, start.Add(-infra.APWindow-10*time.Second), end, 5*time.Second, 12, "instance")
	}
	cfg, err := Validate("ws-a", WorkspaceFile{Targets: tfs})
	if err != nil {
		b.Fatal(err)
	}
	opened := now.Add(-time.Hour)
	if err := SyncTargetWindows(ctx, st, []Config{cfg}, opened); err != nil {
		b.Fatal(err)
	}
	if err := SyncPlayerWindows(ctx, st, map[string][]string{"ws-a": addrs}, nil, opened); err != nil {
		b.Fatal(err)
	}
	rt := NewRuntime(Options{Reader: fp, Store: st, Attributor: benchAttributor{infra.StoreAttributor{Store: st}}, ActiveWorkspace: activeWSCheck(st),
		Players: players, Now: func() time.Time { return now }})
	tick := func() {
		if now = now.Add(2 * time.Second); now.After(end) {
			now = start
		}
	}
	rt.Apply([]Config{cfg})
	rt.Refresh(ctx, "ws-a")
	v, ok := rt.Get("ws-a")
	if !ok || len(v.Targets) != len(tfs)+len(players) {
		b.Fatalf("setup view: ok=%v", ok)
	}
	up := 0
	for _, r := range v.Targets {
		if r.State == "up" {
			up++
		}
	}
	if up < len(v.Targets)*9/10 {
		cnt := map[string]int{}
		for _, r := range v.Targets {
			cnt[r.Job+" "+r.State+" "+r.Reason+" "+r.Scope]++
		}
		b.Log(cnt)
		b.Fatalf("setup: only %d of %d targets up", up, len(v.Targets))
	}
	return rt, ctx, tick
}

// benchTicks is how many 2 s ticks the samples run ahead (the benchmark
// then starts over).
const benchTicks = 60

// BenchmarkRuntimeRefreshSite is one Ping tick of a realistic site, the
// clock and the samples moving on by one tick each time.
func BenchmarkRuntimeRefreshSite(b *testing.B) {
	rt, ctx, tick := benchPingRuntime(b)
	b.ReportAllocs()
	b.ResetTimer()
	cpu := cpuNow()
	for b.Loop() {
		tick()
		rt.Refresh(ctx, "ws-a")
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
