package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// echoReader answers a raw history query with samples labelled by the
// query's own matcher: one success (4 ms) and one loss per target.
type echoReader struct{ calls atomic.Int64 }

var labelRe = regexp.MustCompile(`(job|instance|target_ip)="([^"]+)"`)

func (r *echoReader) QueryRawSamples(_ context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	r.calls.Add(1)
	base := map[string]string{}
	for _, m := range labelRe.FindAllStringSubmatch(q, -1) {
		base[m[1]] = m[2]
	}
	lbl := func(name string) map[string]string {
		m := map[string]string{"__name__": name}
		for k, v := range base {
			m[k] = v
		}
		if name == "probe_icmp_duration_seconds" {
			m["phase"] = "rtt"
		}
		return m
	}
	t1, t2 := float64(at.Add(-2*time.Minute).Unix()), float64(at.Add(-time.Minute).Unix())
	return []prom.RawSeries{
		{Labels: lbl("up"), Samples: []prom.Sample{{T: t1, V: 1}, {T: t2, V: 1}}},
		{Labels: lbl("probe_success"), Samples: []prom.Sample{{T: t1, V: 1}, {T: t2, V: 0}}},
		{Labels: lbl("probe_icmp_duration_seconds"), Samples: []prom.Sample{{T: t1, V: 0.004}}},
	}, nil
}

func (*echoReader) QueryRange(context.Context, string, time.Time, time.Time, time.Duration) ([]prom.RawSeries, error) {
	return nil, nil
}

// V2.0-D D-R01/D-R04: the seat trend is one projection for the event
// view, its fullscreen and the big screen: team/seat keyed points with real
// timestamps, no address, MAC or target key; bounded parameters; shared.
func TestTournamentTrendProjection(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC().Truncate(time.Second)
	rd := &echoReader{}
	pl := &players.Runtime{}
	custom := &ping.CustomStore{Store: e.store}
	rt := ping.NewRuntime(ping.Options{Reader: rd, Custom: custom, Players: pl,
		Attributor: infra.StoreAttributor{Store: e.store}, ActiveWorkspace: collect.StoreChecker(e.store.Reader())})
	pl.Ping = rt
	pcfg, err := ping.Validate("demo", ping.WorkspaceFile{
		Custom:  ping.CustomFile{Enabled: false},
		Players: json.RawMessage(`{"enabled":true,"layout":"tournament-64-332","static":["1-1=10.10.1.11","2-3=10.10.2.13"],"macs":{"10.10.1.11":"02:00:00:00:00:01"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	plc, err := players.Parse(pcfg.Players)
	if err != nil {
		t.Fatal(err)
	}
	pl.Apply(map[string]players.Config{"demo": plc})
	rt.Apply([]ping.Config{pcfg})
	hist := &ping.Historian{Reader: rd, Windows: custom, Custom: custom, Attributor: infra.StoreAttributor{Store: e.store},
		Store: e.store, Claims: rt.TargetClaims, Retention: ping.MaxHistorySpan, Timeout: 5 * time.Second}
	hist.Init()
	e2 := e.serve(httpapi.Deps{Ping: rt, Custom: custom, History: hist, Players: pl})
	oper := e2.login("oper")
	// Players not yet published: explicit unavailable, never an empty success.
	oper.do("GET", "/api/v2/workspaces/demo/projections/tournament/trend", nil, 503)
	ctx := context.Background()
	pl.Refresh(ctx)
	rt.Refresh(ctx, "demo")
	pl.Refresh(ctx)

	// B3-R3: only probe authorization windows make history readable; seat
	// 2-3 has none, so its trend is reported unattributed, never empty-ok.
	if err := e.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ping_target_windows (workspace_id, target_key, address, valid_from, valid_to)
			VALUES ('demo', 'player-ping|10.10.1.11', '10.10.1.11', ?, NULL)`, timefmt.Format(now.Add(-time.Hour)))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	oper.do("GET", "/api/v2/workspaces/demo/projections/tournament/trend?range=7d", nil, 400)
	oper.do("GET", "/api/v2/workspaces/demo/projections/tournament/trend?target=x", nil, 400)

	tv := &client{env: &e2}
	body := tv.do("GET", "/api/v2/workspaces/demo/projections/tournament/trend", nil, 200)
	raw, _ := json.Marshal(body)
	if ipv4.Match(raw) || macAddress.Match(raw) || strings.Contains(string(raw), "player-ping") || strings.Contains(string(raw), "key") {
		t.Fatalf("screen trend leaks identity values: %s", raw)
	}
	d := data(body)
	if d["range"] != "15m" {
		t.Fatalf("default range: %v", d["range"])
	}
	seats := d["seats"].([]any)
	if len(seats) != 64 {
		t.Fatalf("seats: %d", len(seats))
	}
	got := map[string]map[string]any{}
	for _, s := range seats {
		m := s.(map[string]any)
		got[jsonKey(m["team"], m["seat"])] = m
	}
	one := got["1-1"]
	if one["status"] != "ok" {
		t.Fatalf("seat 1-1: %v", one)
	}
	pts := one["points"].([]any)
	if len(pts) != 2 {
		t.Fatalf("seat 1-1 points: %v", pts)
	}
	p0, p1 := pts[0].([]any), pts[1].([]any)
	// Real timestamps; a loss is a null RTT with loss 1, never a zero RTT.
	if p0[1].(float64) != 4 || p0[2].(float64) != 0 || p1[1] != nil || p1[2].(float64) != 1 {
		t.Fatalf("points: %v", pts)
	}
	if ts := int64(p0[0].(float64)); ts < now.Add(-3*time.Minute).Unix() || ts > now.Add(time.Minute).Unix() {
		t.Fatalf("timestamp %d not real (now %d)", ts, now.Unix())
	}
	if got["2-3"]["status"] != "unattributed" || got["5-1"]["status"] != "no_target" || len(got["5-1"]["points"].([]any)) != 0 {
		t.Fatalf("seat statuses: %v %v", got["2-3"], got["5-1"])
	}
	// Shared: a second screen within the TTL does not query Prometheus.
	calls := rd.calls.Load()
	oper.do("GET", "/api/v2/workspaces/demo/projections/tournament/trend", nil, 200)
	if rd.calls.Load() != calls {
		t.Fatal("trend was recomputed within its TTL")
	}
	e2.login("stranger").do("GET", "/api/v2/workspaces/demo/projections/tournament/trend", nil, 200)

	// The last minute, asked for by 100 screens at once: one read (a read of
	// two seats is a few queries; the next second may begin meanwhile).
	const minute = "/api/v2/workspaces/demo/projections/tournament/trend?range=1m"
	calls = rd.calls.Load()
	if d := data(tv.do("GET", minute, nil, 200)); d["range"] != "1m" {
		t.Fatalf("range: %v", d["range"])
	}
	one1 := rd.calls.Load() - calls
	time.Sleep(1100 * time.Millisecond)
	calls = rd.calls.Load()
	began := time.Now()
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() { tv.do("GET", minute, nil, 200) })
	}
	wg.Wait()
	if n := rd.calls.Load() - calls; n > one1*int64(1+time.Since(began)/time.Second) {
		t.Errorf("100 screens made %d queries, one makes %d", n, one1)
	}
	time.Sleep(1100 * time.Millisecond)
	calls = rd.calls.Load()
	tv.do("GET", minute, nil, 200)
	if rd.calls.Load() == calls {
		t.Error("the last minute was not read again after a second")
	}
}

func jsonKey(team, seat any) string {
	b, _ := json.Marshal([]any{team, seat})
	s := strings.Trim(string(b), "[]")
	return strings.Replace(s, ",", "-", 1)
}
