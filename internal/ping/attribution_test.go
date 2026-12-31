package ping

import (
	"context"
	"database/sql"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

type promqlFake struct {
	mu     sync.Mutex
	series []infra.Series
}

var promqlMatcherRe = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)(=~?)"([^"]*)"`)

func (f *promqlFake) QueryRawSamples(_ context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	matchers := promqlMatcherRe.FindAllStringSubmatch(q, -1)
	var out []prom.RawSeries
	for _, s := range f.series {
		ok := true
		for _, m := range matchers {
			lbl, op, pat := m[1], m[2], m[3]
			if u, err := strconv.Unquote("\"" + pat + "\""); err == nil {
				pat = u
			}
			val := s.Labels[lbl]
			if op == "=" {
				if val != pat {
					ok = false
					break
				}
			} else {
				re, err := regexp.Compile("^(?:" + pat + ")$")
				if err != nil || !re.MatchString(val) {
					ok = false
					break
				}
			}
		}
		if !ok {
			continue
		}
		rs := prom.RawSeries{Labels: s.Labels}
		for _, p := range s.Samples {
			if !p.At.After(at) && !strings.Contains(q, "[") || (!p.At.After(at)) {
				rs.Samples = append(rs.Samples, prom.Sample{T: float64(p.At.UnixMilli()) / 1000, V: p.V})
			}
		}
		out = append(out, rs)
	}
	return out, nil
}

func seedDeviceB0(t *testing.T, st *storage.Store, ws, devID, kind, role, idState, lifecycle, addr string, validFrom time.Time, validTo *time.Time) {
	t.Helper()
	nowS := timefmt.Format(validFrom)
	var vTo sql.NullString
	if validTo != nil {
		vTo = sql.NullString{String: timefmt.Format(*validTo), Valid: true}
	}
	err := st.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO workspaces (id, name, mode, status, created_at) VALUES (?, ?, 'live', 'active', ?)`, ws, ws, nowS); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, ws, devID, kind, role, idState, lifecycle, devID, nowS, nowS); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO management_addresses (workspace_id, device_id, address, source, valid_from, valid_to)
			VALUES (?, ?, ?, 'snmp', ?, ?)`, ws, devID, addr, nowS, vTo)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func activeWSCheck(st *storage.Store) func(context.Context, string) (bool, error) {
	return func(ctx context.Context, ws string) (bool, error) {
		var status string
		err := st.Reader().QueryRowContext(ctx, `SELECT status FROM workspaces WHERE id=?`, ws).Scan(&status)
		if err == sql.ErrNoRows {
			return false, nil
		}
		return err == nil && status == "active", err
	}
}

type fakeResolverFunc func(ctx context.Context, name string) Answer

func (f fakeResolverFunc) ResolveA(ctx context.Context, name string) Answer { return f(ctx, name) }

func ptr[T any](v T) *T { return &v }

// TestB3R01AttributionAndHistoryIsolation runs the B3-R01 scenario
// (TestRealPrometheusB3R01) against the in-process fakes.
func TestB3R01AttributionAndHistoryIsolation(t *testing.T) {
	runB3R01(t, func(all []infra.Series) (infra.Reader, RangeReader) {
		return &promqlFake{series: all}, &rangeFake{series: all}
	})
}

// B3-R02: DNS commitHook race fence + TargetDir full publish/revoke/orphan/retry/PrometheusConsumed lifecycle.
func TestB3R02DNSFenceAndTargetDirLifecycle(t *testing.T) {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-a")

	dirPath := filepath.Join(t.TempDir(), "custom-targets")
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	td, err := OpenTargetDir(dirPath)
	if err != nil {
		t.Fatal(err)
	}
	// Seed orphan file from a previous run / removed workspace.
	if _, err := td.Publish("orphan-ws", []PublishTarget{{ID: "id1", Name: "o", Group: "Server", IP: "198.51.100.99", Revision: 1}}); err != nil {
		t.Fatal(err)
	}

	clk := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cs := &CustomStore{Store: st, Now: func() time.Time { return clk }}
	pol := func(netip.Addr) (string, string) { return PolicyOK, "" }
	ctDNS, err := cs.Create(context.Background(), &allowGuard{}, "ws-a", CustomChange{
		Name: ptr("api-dns"), Group: ptr("Remote"), Kind: ptr(KindDNS), Address: ptr("dns.example.test"), Enabled: ptr(true),
	}, pol)
	if err != nil {
		t.Fatal(err)
	}

	rd := &promqlFake{}
	var hookFn atomic.Value
	cs.commitHook = func() {
		if fn, ok := hookFn.Load().(func()); ok && fn != nil {
			fn()
		}
	}

	ns := netip.MustParseAddrPort("192.0.2.53:53")
	rt := NewRuntime(Options{
		Reader:    rd,
		Custom:    cs,
		TargetDir: &td,
		NewResolver: func([]netip.AddrPort) Resolver {
			return fakeResolverFunc(func(context.Context, string) Answer {
				return Answer{IPs: []netip.Addr{netip.MustParseAddr("8.8.4.4")}, TTL: 60, StartedAt: clk}
			})
		},
		Attributor:      infra.StoreAttributor{Store: st},
		ActiveWorkspace: activeWSCheck(st),
		Now:             func() time.Time { return clk },
	})

	cfgPub := Config{WorkspaceID: "ws-a", LossPct: 5, RTTMs: 100, Custom: CustomConfig{Enabled: true, Publish: true, Nameservers: []netip.AddrPort{ns}}}
	rt.Apply([]Config{cfgPub})
	// Simulate config change inside DNS commitHook -> CommitWithFence must fence stale commit!
	hookFired := false
	hookFn.Store(func() {
		if !hookFired {
			hookFired = true
			cfgNew := cfgPub
			cfgNew.RTTMs = 150
			rt.Apply([]Config{cfgNew})
		}
	})
	rt.Refresh(context.Background(), "ws-a")
	if stats := rt.Stats(); stats.StaleCommits < 1 {
		t.Fatalf("expected >=1 stale commit from ConfigGen fence race, got %+v", stats)
	}
	hookFn.Store(func() {})

	// Next refresh with stable config succeeds -> file published, PrometheusConsumed="pending".
	clk = clk.Add(3 * time.Second)
	rt.Refresh(context.Background(), "ws-a")
	v, ok := rt.Get("ws-a")
	if !ok || !v.PublicationStatus.FilePublished || v.PublicationStatus.PrometheusConsumed != PromConsumedPending {
		t.Fatalf("expected published + prom pending, got %+v", v)
	}
	if exists, _ := td.Exists("ws-a"); !exists {
		t.Fatal("target file ws-a missing after publish")
	}
	if exists, _ := td.Exists("orphan-ws"); exists {
		t.Fatal("orphan-ws target file was not cleaned up")
	}

	// Provide Prometheus sample -> PrometheusConsumed becomes "confirmed"!
	rd.mu.Lock()
	rd.series = probes(map[string]string{"job": "custom-ping", "target_ip": "8.8.4.4", "instance": ctDNS.ID, "custom_id": ctDNS.ID},
		clk.Add(time.Second), clk.Add(2*time.Second), time.Second, always(1), nil, 12)
	rd.mu.Unlock()
	clk = clk.Add(2 * time.Second)
	rt.Refresh(context.Background(), "ws-a")
	v, _ = rt.Get("ws-a")
	if v.PublicationStatus.PrometheusConsumed != PromConsumedConfirmed || !v.PublicationStatus.NewGenerationSampled {
		t.Fatalf("expected prom confirmed, got %+v", v.PublicationStatus)
	}

	// Make the revocation fail, then set Publish=false -> RetryPending=true
	// (PublishRevokeFailed). The published file is replaced by a directory
	// at the same path: a permission bit would not stop a root test run.
	blocked := td.Path("ws-a")
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgNoPub := cfgPub
	cfgNoPub.Custom.Publish = false
	rt.Apply([]Config{cfgNoPub})
	clk = clk.Add(2 * time.Second)
	rt.Refresh(context.Background(), "ws-a")
	v, _ = rt.Get("ws-a")
	if v.Publication != PublishRevokeFailed || !v.PublicationStatus.RetryPending {
		t.Fatalf("expected revoke_failed + RetryPending when dir unwritable, got pub=%s status=%+v", v.Publication, v.PublicationStatus)
	}
	// Clear the obstruction -> the retry succeeds and nothing is left.
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	clk = clk.Add(2 * time.Second)
	rt.Refresh(context.Background(), "ws-a")
	v, _ = rt.Get("ws-a")
	if v.Publication != PublishRevoked || v.PublicationStatus.RetryPending || v.PublicationStatus.FilePublished {
		t.Fatalf("expected revoked after retry, got pub=%s status=%+v", v.Publication, v.PublicationStatus)
	}
	if exists, _ := td.Exists("ws-a"); exists {
		t.Fatal("target file ws-a must be removed when Publish=false")
	}
}

// B3-R03: 0.0ms RTT preservation, up=0/probe_success!=0|1 invalidation,
// raw vs aggregate parity, percentile sample count rules, and Singleflight isolation.
func TestB3R03ProbeValidityParityPercentilesAndSingleflight(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	labels := func(name, ip string) map[string]string {
		m := map[string]string{"__name__": name, "job": "infra-core-ping", "target_ip": ip, "instance": ip}
		if name == "probe_icmp_duration_seconds" {
			m["phase"] = "rtt"
		}
		return m
	}

	// Build 3h window for parity + threshold checks on 10.1.1.1:
	// - Every timestamp at +30s step:
	//   - Include RTT=0.0s on first sample (0.0ms MUST be preserved!), plus normal 2ms..10ms
	//   - Include an up=0 with probe_success=1 (must be ScrapeFailure, NOT Probe!)
	//   - Include an up=1 with probe_success=0.5 (must be ScrapeFailure!)
	start3h := now.Add(-3 * time.Hour)
	var upPts, succPts, rttPts []infra.Sample
	for i := 0; i < 360; i++ {
		at := start3h.Add(time.Duration(i)*30*time.Second + 5*time.Second)
		switch {
		case i == 0 || i == 359:
			upPts = append(upPts, infra.Sample{At: at, V: 1})
			succPts = append(succPts, infra.Sample{At: at, V: 1})
			rttPts = append(rttPts, infra.Sample{At: at, V: 0.0}) // 0.0ms!
		case i == 1:
			upPts = append(upPts, infra.Sample{At: at, V: 0})
			succPts = append(succPts, infra.Sample{At: at, V: 1}) // scrape failed!
		case i == 2:
			upPts = append(upPts, infra.Sample{At: at, V: 1})
			succPts = append(succPts, infra.Sample{At: at, V: 0.5}) // non-binary invalid!
		case i%10 == 0:
			upPts = append(upPts, infra.Sample{At: at, V: 1})
			succPts = append(succPts, infra.Sample{At: at, V: 0})
		default:
			upPts = append(upPts, infra.Sample{At: at, V: 1})
			succPts = append(succPts, infra.Sample{At: at, V: 1})
			rttPts = append(rttPts, infra.Sample{At: at, V: float64(i%5+1) / 1000})
		}
	}
	rd := &rangeFake{series: []infra.Series{
		{Labels: labels("up", "10.1.1.1"), Samples: upPts},
		{Labels: labels("probe_success", "10.1.1.1"), Samples: succPts},
		{Labels: labels("probe_icmp_duration_seconds", "10.1.1.1"), Samples: rttPts},
	}}

	// Compute realtime trend on 10.1.1.1 -> must preserve 0.0ms RTT point and count up=0 as invalid!
	resRT := Compute(Input{Targets: []Target{{Key: "infra-core-ping|10.1.1.1", Job: "infra-core-ping", Address: "10.1.1.1", Scope: "ok"}}, Series: rd.series[:3]}, now)
	if len(resRT[0].Trend) == 0 || resRT[0].Trend[len(resRT[0].Trend)-1].RTTms == nil || *resRT[0].Trend[len(resRT[0].Trend)-1].RTTms != 0 {
		t.Fatalf("realtime Compute must preserve 0.0ms RTT: %+v", resRT[0].Trend)
	}

	// Raw vs Aggregate parity: compare rawStatsBounded directly against Historian 3h aggregate!
	rawProm := make([]prom.RawSeries, 3)
	for si, s := range rd.series {
		rawProm[si] = prom.RawSeries{Labels: s.Labels}
		for _, p := range s.Samples {
			rawProm[si].Samples = append(rawProm[si].Samples, prom.Sample{T: float64(p.At.UnixMilli()) / 1000, V: p.V})
		}
	}
	_, directStats := rawStatsBounded(rawProm, start3h, now, false, false)

	h := authorizedHistorian(t, rd, "w1", "infra-core-ping", "10.1.1.1", start3h.Add(-time.Hour))
	tgt := Result{Target: Target{Key: "infra-core-ping|10.1.1.1", Job: "infra-core-ping", Address: "10.1.1.1", Scope: "ok"}}
	resAgg, err := h.Read(context.Background(), "w1", viewOf(tgt), HistoryRequest{Keys: []string{tgt.Key}, Start: start3h, End: now}, func(string) time.Duration { return 30 * time.Second })
	if err != nil {
		t.Fatal(err)
	}
	aggStats := resAgg.Series[0].Segments[0].Stats
	if aggStats.Probes != directStats.Probes || aggStats.Failures != directStats.Failures ||
		aggStats.ScrapeFailures != directStats.ScrapeFailures || aggStats.RTTSamples != directStats.RTTSamples ||
		*aggStats.RTTMinMs != 0 || *aggStats.RTTMinMs != *directStats.RTTMinMs || *aggStats.RTTMaxMs != *directStats.RTTMaxMs {
		t.Fatalf("raw vs aggregate parity mismatch: agg=%+v raw=%+v", aggStats, directStats)
	}

	// Percentile thresholds on raw queries: 10 samples (<20), 25 samples (20..99), 105 samples (>=100).
	checkPct := func(n int, wantP95, wantP99 bool) {
		var u, p, r []infra.Sample
		for i := 0; i < n; i++ {
			at := now.Add(-time.Duration(n-i) * time.Second)
			u = append(u, infra.Sample{At: at, V: 1})
			p = append(p, infra.Sample{At: at, V: 1})
			r = append(r, infra.Sample{At: at, V: float64(i+1) / 1000})
		}
		h2 := authorizedHistorian(t, &rangeFake{series: []infra.Series{
			{Labels: labels("up", "10.1.1.2"), Samples: u},
			{Labels: labels("probe_success", "10.1.1.2"), Samples: p},
			{Labels: labels("probe_icmp_duration_seconds", "10.1.1.2"), Samples: r},
		}}, "w1", "infra-core-ping", "10.1.1.2", now.Add(-time.Hour))
		t2 := Result{Target: Target{Key: "infra-core-ping|10.1.1.2", Job: "infra-core-ping", Address: "10.1.1.2", Scope: "ok"}}
		res, err := h2.Read(context.Background(), "w1", viewOf(t2), HistoryRequest{Keys: []string{t2.Key}, Start: now.Add(-10 * time.Minute), End: now}, func(string) time.Duration { return time.Second })
		if err != nil {
			t.Fatal(err)
		}
		st := res.Series[0].Segments[0].Stats
		if st.RTTP50Ms == nil || (st.RTTP95Ms != nil) != wantP95 || (st.RTTP99Ms != nil) != wantP99 {
			t.Fatalf("n=%d percentiles unexpected: %+v", n, st)
		}
	}
	checkPct(10, false, false)
	checkPct(25, true, false)
	checkPct(105, true, true)

	// Singleflight key includes ConfigGeneration & CustomRevision (different gens do NOT merge; identical ones merge).
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	sfReader := slowFakeReader{onRead: func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
	}}
	hsf := authorizedHistorian(t, sfReader, "w1", "infra-core-ping", "10.1.1.1", now.Add(-time.Hour))
	first := viewOf(tgt)
	first.ConfigGeneration, first.CustomRevision = 1, 1
	second := viewOf(tgt)
	second.ConfigGeneration, second.CustomRevision = 1, 2
	req := HistoryRequest{Keys: []string{tgt.Key}, Start: now.Add(-10 * time.Minute), End: now}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		_, _ = hsf.Read(context.Background(), "w1", first, req, nil)
	}()
	<-entered
	go func() {
		defer wg.Done()
		_, _ = hsf.Read(context.Background(), "w1", first, req, nil) // merges!
	}()
	go func() {
		defer wg.Done()
		_, _ = hsf.Read(context.Background(), "w1", second, req, nil) // separate CustomRevision -> does NOT merge!
	}()
	// Wait until waiter joins before releasing.
	deadline := time.Now().Add(2 * time.Second)
	for hsf.Stats().FlightsMerged == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	if hsf.Stats().FlightsMerged < 1 || calls.Load() != 2 {
		t.Fatalf("expected 1 merged flight and 2 separate backend calls across CustomRevision, got merged=%d calls=%d", hsf.Stats().FlightsMerged, calls.Load())
	}
}

type slowFakeReader struct {
	onRead func()
}

func (s slowFakeReader) QueryRawSamples(context.Context, string, time.Time) ([]prom.RawSeries, error) {
	s.onRead()
	return nil, nil
}
