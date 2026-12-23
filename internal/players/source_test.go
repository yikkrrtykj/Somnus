package players

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// promDown fails every query as an unreachable Prometheus does.
type promDown struct{}

func (promDown) QueryRawSamples(context.Context, string, time.Time) ([]prom.RawSeries, error) {
	return nil, &prom.QueryError{Kind: "unavailable", Detail: "connection refused"}
}

// TestScreenSourceState (UX-03): the event screen projection states its
// data source, so a Prometheus outage is not shown as every player
// dropping out under a "live" badge.
func TestScreenSourceState(t *testing.T) {
	for _, c := range []struct {
		name   string
		reader infra.Reader
		want   string
	}{
		{"prometheus unreachable", promDown{}, SourceError},
		{"query ok, no current sample", &promRecorder{}, SourceNoSamples},
	} {
		t.Run(c.name, func(t *testing.T) {
			now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
			clock := func() time.Time { return now }
			pl := &Runtime{Now: clock}
			pr := ping.NewRuntime(ping.Options{Reader: c.reader, Players: pl, Now: clock})
			pl.Ping = pr
			pcfg, err := ping.Validate("w1", ping.WorkspaceFile{Players: json.RawMessage(`{"enabled":true,"layout":"match-5v5","static":["1-1=10.10.1.11"]}`)})
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := Parse(pcfg.Players)
			if err != nil {
				t.Fatal(err)
			}
			pl.Apply(map[string]Config{"w1": cfg})
			pr.Apply([]ping.Config{pcfg})
			ctx := context.Background()
			pl.Refresh(ctx)
			pr.Refresh(ctx, "w1")
			pl.Refresh(ctx)
			p, ok := pl.Get("w1")
			if !ok {
				t.Fatal("no view")
			}
			if p.Source != c.want {
				t.Fatalf("source %q, want %q", p.Source, c.want)
			}
			var k struct {
				Source string `json:"source"`
			}
			if err := json.Unmarshal(p.ScreenBody(), &k); err != nil || k.Source != c.want {
				t.Fatalf("screen source %q (%v), want %q", k.Source, err, c.want)
			}
		})
	}
}

func TestSourceStateRules(t *testing.T) {
	seat := func(es ...SeatEntry) View {
		return View{Teams: []Team{{Team: 1, Seats: []Seat{{Team: 1, Seat: 1, Entries: es}}}}}
	}
	probed := func(state string) SeatEntry { return SeatEntry{PingKey: "player-ping|10.0.0.1", PingState: state} }
	for _, c := range []struct {
		name string
		err  string
		v    View
		want string
	}{
		{"query failed wins", "unavailable", seat(probed("up")), SourceError},
		{"measured up", "", seat(probed("up")), SourceOK},
		{"measured down is data", "", seat(probed("down")), SourceOK},
		{"one measured among stale", "", seat(probed("stale"), probed("up")), SourceOK},
		{"all stale or unknown", "", seat(probed("stale"), probed("unknown"), probed(ping.StateExpired)), SourceNoSamples},
		{"no probed seat", "", seat(SeatEntry{}), SourceOK},
		{"empty view", "", View{}, SourceOK},
	} {
		if got := SourceState(c.err, c.v); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
