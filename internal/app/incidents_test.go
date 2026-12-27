package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// record is a Prometheus that reached the monitor at every step but between
// from and to.
type record struct {
	from, to time.Time
	empty    bool
}

func (r record) QueryRange(_ context.Context, q string, start, end time.Time, step time.Duration) ([]prom.RawSeries, error) {
	if r.empty || !strings.Contains(q, "up{") {
		return nil, nil
	}
	s := prom.RawSeries{}
	for t := start; !t.After(end); t = t.Add(step) {
		v := 1.0
		if t.After(r.from) && t.Before(r.to) {
			v = 0
		}
		s.Samples = append(s.Samples, prom.Sample{T: float64(t.UnixMilli()) / 1000, V: v})
	}
	return []prom.RawSeries{s}, nil
}

func incidentsOf(t *testing.T, rec record, alerts ...[2]time.Time) *incidents {
	t.Helper()
	db := testutil.Store(t)
	testutil.Workspace(t, db, "w")
	if err := db.Write(context.Background(), func(tx *sql.Tx) error {
		for i, a := range alerts {
			if _, err := tx.Exec(`INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
				VALUES ('w', ?, ?, 'infra', 'FOH', '{"device_id":"d2"}', ?, ?, ?, 'recovered')`, "event-0"+string(rune('1'+i)), "infra:sw|10.0.0.2", timefmt.Format(a[0]), timefmt.Format(a[0]), timefmt.Format(a[1])); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := &App{Store: db, Logger: slog.New(slog.DiscardHandler), Notify: &notify.Service{Store: db}}
	return &incidents{app: a, Reader: rec, Store: incident.Store{DB: db}}
}

// With the other parts absent the reports still come, and say what is missing
// instead of leaving it out.
func TestFaultFromTheStore(t *testing.T) {
	ctx := context.Background()
	at := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	x := incidentsOf(t, record{from: at.Add(-3 * time.Minute), to: at.Add(-2 * time.Minute)}, [2]time.Time{at, at.Add(80 * time.Second)})
	head, body, notes, err := x.Fault(ctx, "w", "event-01")
	if err != nil || head.Ref != "event-01" || len(notes) != 0 {
		t.Fatalf("%+v %v", head, err)
	}
	var f incident.Fault
	if err := json.Unmarshal(body.Report, &f); err != nil {
		t.Fatal(err)
	}
	if f.Fault.Seconds != 80 || len(f.Gaps) != 1 || f.Gaps[0].Reason != incident.GapMonitor || len(f.Suspects) != 0 || strings.Join(f.Missing, " ") != "records probes" {
		t.Errorf("%+v", f)
	}
	if _, _, _, err := x.Fault(ctx, "w", "event-09"); !apperr.Is(err, apperr.CodeNotFound) {
		t.Errorf("an alert that is not there: %v", err)
	}
	if _, err := x.Store.Write(ctx, "w", "event-01", "ops", incident.Written{Action: "换跳线"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, body, notes, err = x.Fault(ctx, "w", "event-01"); err != nil || len(notes) != 1 || !strings.Contains(strings.Join(body.Text["zh-CN"].Lines(), "\n"), "换跳线") {
		t.Errorf("%+v %v", notes, err)
	}
	raw, err := x.Package(ctx, "w", at.Add(-time.Hour), at.Add(time.Hour))
	if err != nil || len(raw) == 0 {
		t.Errorf("%d %v", len(raw), err)
	}
}

// The report of a day is saved once after the day, and not for a day without
// any record.
func TestYesterdayIsSavedOnce(t *testing.T) {
	ctx := context.Background()
	loc := notify.Location("")
	now := time.Now().In(loc)
	noon := time.Date(now.Year(), now.Month(), now.Day()-1, 12, 0, 0, 0, loc)
	x := incidentsOf(t, record{}, [2]time.Time{noon, noon.Add(time.Minute)})
	morning := time.Date(now.Year(), now.Month(), now.Day(), 0, 20, 0, 0, loc)
	for range 3 {
		if err := x.yesterday(ctx, "w", morning); err != nil {
			t.Fatal(err)
		}
	}
	list, err := x.Saved(ctx, "w")
	if err != nil || len(list) != 1 || list[0].Ref != noon.Format(time.DateOnly) || list[0].CreatedBy != "system" {
		t.Fatalf("%+v %v", list, err)
	}
	_, body, err := x.Report(ctx, "w", list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var d incident.Day
	if err := json.Unmarshal(body.Report, &d); err != nil || d.Outages != 1 || d.OutageS != 60 || d.Partial || len(d.Unwritten) != 1 {
		t.Errorf("%+v %v", d, err)
	}
	// Shortly after midnight the day before may not be written up yet.
	x = incidentsOf(t, record{})
	if err := x.yesterday(ctx, "w", time.Date(now.Year(), now.Month(), now.Day(), 0, 5, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := x.Store.Has(ctx, "w", incident.KindDaily, noon.Format(time.DateOnly)); ok {
		t.Error("saved before the day was settled")
	}
	x = incidentsOf(t, record{empty: true})
	if err := x.yesterday(ctx, "w", morning); err != nil {
		t.Fatal(err)
	}
	if list, _ := x.Saved(ctx, "w"); len(list) != 0 {
		t.Errorf("a day without a record: %+v", list)
	}
	for _, day := range []string{"2026-13-01", "x", now.AddDate(0, 0, 2).Format(time.DateOnly), now.AddDate(0, 0, -40).Format(time.DateOnly)} {
		if _, _, err := x.Day(ctx, "w", day); !apperr.Is(err, apperr.CodeBadRequest) {
			t.Errorf("%s: %v", day, err)
		}
	}
}

func TestCabling(t *testing.T) {
	end := func(d, p string) topology.End { return topology.End{Device: d, Port: d + p, PortName: p} }
	pub := &topology.Published{}
	for _, d := range []topology.Node{{ID: "d1", Name: "Core", Role: "core"}, {ID: "d2", Name: "FOH", Role: "access"}, {ID: "d3", Name: "Stage", Role: "access"}, {ID: "d5", Name: "Alone", Role: "access"}} {
		pub.Nodes = append(pub.Nodes, topology.NodeView{Node: d})
	}
	pub.Edges = []topology.Edge{{ID: "a", A: end("d2", "Gi24"), B: end("d1", "Te1"), Validity: topology.EvidenceExpired}, {ID: "b", A: end("d2", "Gi1"), B: end("d3", "Gi24")}}
	n := cabling(pub, []httpapi.AP{{Address: "10.0.9.1", DeviceID: "d3", PortID: "d3Gi5", Port: "Gi5"}, {Address: "10.0.9.2"}})
	if n.Up["d2"] != "d1" || n.Up["d3"] != "d2" || !n.Above("d1", "d3") || !n.Above("d2", incident.APNode("10.0.9.1")) || n.Above("d1", "d5") {
		t.Errorf("%+v", n)
	}
	if p := n.UpPorts["d3"]; len(p) != 1 || p[0].DeviceID != "d2" || p[0].Name != "Gi1" {
		t.Errorf("%+v", p)
	}
	if p := n.UpPorts[incident.APNode("10.0.9.1")]; len(p) != 1 || p[0].PortID != "d3Gi5" {
		t.Errorf("%+v", p)
	}
	if b := n.Below("d2"); len(b) != 1 || b[0] != "d3" {
		t.Errorf("%v", b)
	}
}
