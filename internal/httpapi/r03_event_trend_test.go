package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strconv"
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
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// probeTSDB is a Prometheus stand-in for gateway probe history: series
// carry the labels the V2 publisher and relabelling write (job,
// target_ip, workspace_id) and a query gets exactly the series its
// matchers select, as Prometheus does. A query without a workspace_id
// matcher therefore also gets other Workspaces' series.
type probeTSDB struct {
	mu     sync.Mutex
	series []probeRun
}

type probeRun struct {
	ws, job, addr string
	from, to      time.Time
	rttMs         float64
}

var probeMatcherRe = regexp.MustCompile(`(job|target_ip|workspace_id)="([^"]*)"`)
var probeWindowRe = regexp.MustCompile(`\[(\d+)s\]\s*$`)

func (d *probeTSDB) add(r probeRun) { d.mu.Lock(); d.series = append(d.series, r); d.mu.Unlock() }

func (d *probeTSDB) QueryRawSamples(_ context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	m := map[string]string{}
	for _, x := range probeMatcherRe.FindAllStringSubmatch(q, -1) {
		m[x[1]] = x[2]
	}
	w := probeWindowRe.FindStringSubmatch(q)
	if m["target_ip"] == "" || w == nil {
		return nil, nil
	}
	secs, _ := strconv.Atoi(w[1])
	lo := at.Add(-time.Duration(secs) * time.Second)
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []prom.RawSeries
	for _, r := range d.series {
		if r.job != m["job"] || r.addr != m["target_ip"] {
			continue
		}
		if ws, ok := m["workspace_id"]; ok && ws != r.ws {
			continue
		}
		var up, ok, rtt []prom.Sample
		for t := r.from; !t.After(r.to); t = t.Add(2 * time.Second) {
			if t.Before(lo) || t.After(at) {
				continue
			}
			ts := float64(t.Unix())
			up = append(up, prom.Sample{T: ts, V: 1})
			ok = append(ok, prom.Sample{T: ts, V: 1})
			rtt = append(rtt, prom.Sample{T: ts, V: r.rttMs / 1000})
		}
		if len(up) == 0 {
			continue
		}
		lbl := func(name string) map[string]string {
			l := map[string]string{"__name__": name, "job": r.job, "target_ip": r.addr, "workspace_id": r.ws}
			if name == "probe_icmp_duration_seconds" {
				l["phase"] = "rtt"
			}
			return l
		}
		out = append(out, prom.RawSeries{Labels: lbl("up"), Samples: up}, prom.RawSeries{Labels: lbl("probe_success"), Samples: ok},
			prom.RawSeries{Labels: lbl("probe_icmp_duration_seconds"), Samples: rtt})
	}
	return out, nil
}

func (*probeTSDB) QueryRange(context.Context, string, time.Time, time.Time, time.Duration) ([]prom.RawSeries, error) {
	return nil, nil
}

// eventInfra serves an infrastructure snapshot with the configured game
// servers; every read is a new sequence so the event trend is recomputed.
type eventInfra struct {
	seq     atomic.Int64
	mu      sync.Mutex
	servers [][2]string // name, address
}

func (f *eventInfra) set(s ...[2]string) { f.mu.Lock(); f.servers = s; f.mu.Unlock() }

func (f *eventInfra) Get(ws string, _ bool) (infra.View, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap := &infra.Snapshot{Schema: 1, WorkspaceID: ws, ConfigGeneration: 1, Sequence: f.seq.Add(1)}
	for i, s := range f.servers {
		snap.Gateways = append(snap.Gateways, infra.GatewayResult{GatewayTarget: infra.GatewayTarget{
			ID: fmt.Sprintf("srv%d", i), Name: s[0], Kind: "server", Address: s[1], Job: "infra-srv-ping", Origin: "configured", Scope: "ok"}})
	}
	return infra.View{Snapshot: snap}, true
}

// RC.4 R03 closure, through the real event trend route, the real
// revision/operation history (wsconfig.ProbeSince) and the real history
// read (ping.Historian.ProbeTrend): a probe's trend holds only samples its
// own Workspace's probe took since the runtime took the configuration; an
// unprovable start (not yet applied, failed read) is unattributed and
// empty, never started at the request time.
func TestEventTrendProbeAttribution(t *testing.T) {
	ctx := context.Background()
	tsdb := &probeTSDB{}
	inf := &eventInfra{}
	var hist *ping.Historian
	var rt *ping.Runtime
	e := setupWith(t, func(d *httpapi.Deps) {
		pl := &players.Runtime{}
		custom := &ping.CustomStore{Store: d.Store}
		rt = ping.NewRuntime(ping.Options{Reader: tsdb, Custom: custom, Players: pl,
			Attributor: infra.StoreAttributor{Store: d.Store}, ActiveWorkspace: collect.StoreChecker(d.Store.Reader())})
		pl.Ping = rt
		hist = &ping.Historian{Reader: tsdb, Windows: custom, Custom: custom, Attributor: infra.StoreAttributor{Store: d.Store},
			Store: d.Store, Claims: rt.TargetClaims, Retention: ping.MaxHistorySpan, Timeout: 5 * time.Second}
		hist.Init()
		d.Ping, d.Custom, d.History, d.Players, d.Infra = rt, custom, hist, pl, inf
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	})
	pcfg, err := ping.Validate("demo", ping.WorkspaceFile{Custom: ping.CustomFile{Enabled: false}})
	if err != nil {
		t.Fatal(err)
	}
	rt.Apply([]ping.Config{pcfg})
	rt.Refresh(ctx, "demo")
	oper := e.login("oper")

	now := time.Now().UTC().Truncate(time.Second)
	ago := func(m float64) time.Time { return now.Add(-time.Duration(m * float64(time.Minute))) }
	execSQL := func(q string, args ...any) {
		t.Helper()
		if err := e.store.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
			t.Fatal(err)
		}
	}
	var rev int
	if err := e.store.Reader().QueryRow(`SELECT config_revision FROM workspaces WHERE id='demo'`).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	// putRev writes the next revision of demo (servers: name, address) at
	// written; state is its operation's final state ("" none), done its
	// completion.
	putRev := func(written time.Time, state string, done time.Time, servers ...[2]string) {
		t.Helper()
		gws := []any{}
		for _, s := range servers {
			gws = append(gws, map[string]any{"name": s[0], "kind": "server", "address": s[1]})
		}
		var m map[string]any
		raw, _ := json.Marshal(wsconfig.Default())
		_ = json.Unmarshal(raw, &m)
		inf, _ := json.Marshal(map[string]any{"gateways": gws})
		m["infra"] = json.RawMessage(inf)
		b, _ := json.Marshal(m)
		rev++
		execSQL(`INSERT INTO workspace_config (workspace_id, revision, schema_version, body, source, actor, created_at) VALUES ('demo', ?, ?, ?, 'test', 'test', ?)`,
			rev, wsconfig.SchemaVersion, string(b), timefmt.Format(written))
		execSQL(`UPDATE workspaces SET config_revision=? WHERE id='demo'`, rev)
		if state == "" {
			return
		}
		kind := "apply"
		if state == "recovered" {
			kind = "recovery"
		}
		id := fmt.Sprintf("op_r03_%04d", rev)
		execSQL(`INSERT INTO config_operations (workspace_id, id, request_key, request_digest, kind, from_revision, to_revision, generation, modules, state, steps, deadline_at, actor, created_at, updated_at)
			VALUES ('demo', ?, ?, 'd', ?, ?, ?, 1, '["infra"]', ?, '{}', ?, 'test', ?, ?)`,
			id, "key_"+id, kind, rev-1, rev, state, timefmt.Format(written.Add(time.Hour)), timefmt.Format(written), timefmt.Format(done))
	}
	type series struct {
		Status string        `json:"status"`
		Points [][3]*float64 `json:"points"`
	}
	trend := func(c *client) []series {
		t.Helper()
		body := c.do("GET", "/api/v2/workspaces/demo/projections/event/trend", nil, 200)
		raw, _ := json.Marshal(data(body)["servers"])
		var out []series
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// check: the server's status, its first point no earlier than from,
	// and no point carrying another probe's RTT.
	check := func(what string, s series, status string, from time.Time, foreign float64) {
		t.Helper()
		if s.Status != status {
			t.Fatalf("%s: status %q, want %q", what, s.Status, status)
		}
		if status != "ok" {
			if len(s.Points) != 0 {
				t.Fatalf("%s: an unattributed trend has %d points", what, len(s.Points))
			}
			return
		}
		if len(s.Points) == 0 {
			t.Fatalf("%s: no points", what)
		}
		for _, p := range s.Points {
			if at := time.Unix(int64(*p[0]), 0); at.Before(from) {
				t.Fatalf("%s: a sample at %v is before the proven start %v", what, at, from)
			}
			if p[1] != nil && *p[1] == foreign {
				t.Fatalf("%s: another probe's sample (%v ms) is drawn", what, foreign)
			}
		}
	}

	const a1, a2 = "198.51.100.1", "198.51.100.2"
	// A probed a1 in demo for the last 20 minutes at 3 ms.
	tsdb.add(probeRun{ws: "demo", job: "infra-srv-ping", addr: a1, from: ago(20), to: now, rttMs: 3})

	// 1. Written but not applied: no start, unattributed, empty (the old
	// fallback started it at the request time).
	inf.set([2]string{"A", a1})
	putRev(ago(12), "pending", ago(12), [2]string{"A", a1})
	check("pending", trend(oper)[0], "unattributed", now, 0)

	// 2. Applied: only samples since the operation completed, not since the
	// revision was written.
	execSQL(`UPDATE config_operations SET state='applied', updated_at=? WHERE workspace_id='demo' AND to_revision=?`, timefmt.Format(ago(10)), rev)
	check("applied", trend(oper)[0], "ok", ago(10), 0)

	// 3. Removed, then re-added: the re-added probe starts again.
	inf.set()
	putRev(ago(8), "applied", ago(8))
	inf.set([2]string{"A", a1})
	putRev(ago(5), "applied", ago(4), [2]string{"A", a1})
	check("re-added", trend(oper)[0], "ok", ago(4), 0)

	// 4. A failed apply handing a1 to B, and its recovery: the run restarts
	// when the recovery completed.
	putRev(ago(3.5), "failed", ago(3.4), [2]string{"B", a1})
	putRev(ago(3.4), "recovered", ago(3), [2]string{"A", a1})
	check("recovered", trend(oper)[0], "ok", ago(3), 0)

	// 5. The database read fails: unattributed and empty, never a request
	// time start.
	execSQL(`ALTER TABLE config_operations RENAME TO config_operations_r03`)
	check("store read failure", trend(oper)[0], "unattributed", now, 0)
	execSQL(`ALTER TABLE config_operations_r03 RENAME TO config_operations`)
	check("store back", trend(oper)[0], "ok", ago(3), 0)

	// 6. An address re-homed from another Workspace: "other" probed a2 (at
	// 77 ms) until now; demo configured a2 two minutes ago but its own
	// probe has no sample yet. Demo's trend never shows other's samples.
	tsdb.add(probeRun{ws: "other", job: "infra-srv-ping", addr: a2, from: ago(30), to: now, rttMs: 77})
	inf.set([2]string{"A", a1}, [2]string{"C", a2})
	putRev(ago(2.5), "applied", ago(2), [2]string{"A", a1}, [2]string{"C", a2})
	s := trend(oper)
	check("a1 with a2 added", s[0], "ok", ago(3), 0)
	if s[1].Status != "ok" || len(s[1].Points) != 0 {
		t.Fatalf("re-homed address: status %q, %d points (another Workspace's samples)", s[1].Status, len(s[1].Points))
	}
	tsdb.add(probeRun{ws: "demo", job: "infra-srv-ping", addr: a2, from: ago(1), to: now, rttMs: 5})
	check("re-homed address, own samples", trend(oper)[1], "ok", ago(2), 77)

	// Kiosk: the same trend, no address and no probe key.
	cred := data(oper.do("POST", "/api/v2/workspaces/demo/kiosk-credentials", map[string]int{"ttl_seconds": 3600}, 201, "X-CSRF-Token", oper.csrf))
	tv := &client{env: e}
	tv.do("POST", "/api/v2/auth/kiosk", map[string]string{"token": cred["token"].(string)}, 200)
	raw, _ := json.Marshal(tv.do("GET", "/api/v2/workspaces/demo/projections/event/trend", nil, 200))
	if ipv4.Match(raw) || strings.Contains(string(raw), "infra-srv-ping") {
		t.Fatalf("kiosk event trend leaks identity values: %s", raw)
	}
}
