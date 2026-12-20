package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

// failingEcho is echoReader that can be made to fail.
type failingEcho struct {
	echoReader
	fail atomic.Bool
}

func (r *failingEcho) QueryRawSamples(ctx context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	if r.fail.Load() {
		return nil, errors.New("prometheus unavailable")
	}
	return r.echoReader.QueryRawSamples(ctx, q, at)
}

// A trend with unavailable seats is shared only briefly: once Prometheus
// answers again, screens see the data within seconds instead of keeping the
// failure for the whole 10 s trend TTL.
func TestTournamentTrendFailureIsCachedBriefly(t *testing.T) {
	e := setup(t)
	var mu sync.Mutex
	now := time.Now().UTC().Truncate(time.Second)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	rd := &failingEcho{}
	pl := &players.Runtime{}
	custom := &ping.CustomStore{Store: e.store}
	rt := ping.NewRuntime(ping.Options{Reader: rd, Custom: custom, Players: pl,
		Attributor: infra.StoreAttributor{Store: e.store}, ActiveWorkspace: collect.StoreChecker(e.store.Reader())})
	pl.Ping = rt
	pcfg, err := ping.Validate("demo", ping.WorkspaceFile{
		Custom:  ping.CustomFile{Enabled: false},
		Players: json.RawMessage(`{"enabled":true,"layout":"tournament-64-332","static":["1-1=10.10.1.11"],"macs":{"10.10.1.11":"02:00:00:00:00:01"}}`),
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
	e2 := e.serve(httpapi.Deps{Ping: rt, Custom: custom, History: hist, Players: pl, Now: clock})
	oper := e2.login("oper")
	ctx := context.Background()
	pl.Refresh(ctx)
	rt.Refresh(ctx, "demo")
	pl.Refresh(ctx)
	if err := e.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ping_target_windows (workspace_id, target_key, address, valid_from, valid_to)
			VALUES ('demo', 'player-ping|10.10.1.11', '10.10.1.11', ?, NULL)`, timefmt.Format(now.Add(-time.Hour)))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	seat := func() string {
		t.Helper()
		for _, s := range data(oper.do("GET", "/api/v2/workspaces/demo/projections/tournament/trend", nil, 200))["seats"].([]any) {
			m := s.(map[string]any)
			if m["team"].(float64) == 1 && m["seat"].(float64) == 1 {
				return m["status"].(string)
			}
		}
		t.Fatal("seat 1-1 missing")
		return ""
	}
	rd.fail.Store(true)
	if st := seat(); st != "unavailable" {
		t.Fatalf("failing history: seat 1-1 is %q", st)
	}
	rd.fail.Store(false)
	mu.Lock()
	now = now.Add(3 * time.Second)
	mu.Unlock()
	if st := seat(); st != "ok" {
		t.Fatalf("3 s after Prometheus recovered the trend still shows %q", st)
	}
	// A successful trend is still shared for the full TTL.
	calls := rd.calls.Load()
	mu.Lock()
	now = now.Add(5 * time.Second)
	mu.Unlock()
	seat()
	if rd.calls.Load() != calls {
		t.Fatal("a successful trend was recomputed within its TTL")
	}
}
