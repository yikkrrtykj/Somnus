package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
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

// Six rounds a day, and after each every phone is unplugged: the ports of the
// players are told apart, and nothing of it is a fault or an alert.
func TestPhonesBetweenRounds(t *testing.T) {
	ctx := context.Background()
	noon := time.Now().AddDate(0, 0, -1).Truncate(time.Hour)
	x := incidentsOf(t, record{})
	x.app.Syslog = &syslogRuntime{Store: &syslog.Store{DB: x.app.Store}}
	if err := x.app.Store.Write(ctx, func(tx *sql.Tx) error {
		for round := range 6 {
			for port := 1; port <= 8; port++ {
				for i, state := range []string{"down", "up"} {
					at := noon.Add(time.Duration(round*30+i*5) * time.Minute).Add(time.Duration(port) * time.Second)
					for _, what := range []string{"%%LINEPROTO-5-UPDOWN: Line protocol on Interface GigabitEthernet1/0/%d, changed state to %s", "%%LINK-3-UPDOWN: Interface GigabitEthernet1/0/%d, changed state to %s"} {
						if _, err := tx.Exec(`INSERT INTO syslog_messages (workspace_id, received_at, source, severity, text) VALUES ('w', ?, '10.0.0.3', 3, ?)`, timefmt.Format(at), fmt.Sprintf(what, port, state)); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	line, err := x.Timeline(ctx, "w", noon.Add(-time.Minute), noon.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	for _, e := range line.Entries {
		if e.Kind == incident.KindPort {
			changes++
		}
	}
	if changes != 6*8*2 || len(line.Faults) != 0 {
		t.Errorf("%d changes, faults %+v", changes, line.Faults)
	}
	_, body, err := x.Day(ctx, "w", noon.In(notify.Location("")).Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	var d incident.Day
	if err := json.Unmarshal(body.Report, &d); err != nil || d.Outages != 0 || len(d.Faults) != 0 || len(d.Often) != 0 || len(d.Unwritten) != 0 || len(d.Others) != 0 {
		t.Errorf("%+v %v", d, err)
	}
}

func TestSeatPorts(t *testing.T) {
	loads := []topology.PortLoad{
		{PortID: "by-seat", Address: "10.0.0.3", Index: &topology.IndexWindow{IfIndex: 3}},
		{PortID: "by-name", Address: "10.0.0.3", Index: &topology.IndexWindow{IfIndex: 4}},
		{PortID: "other", Address: "10.0.0.3", Index: &topology.IndexWindow{IfIndex: 5}},
		{PortID: "elsewhere", Address: "10.0.0.4", Index: &topology.IndexWindow{IfIndex: 3}},
		{PortID: "uplink", Address: "10.0.0.3", PeerID: "d1", Index: &topology.IndexWindow{IfIndex: 6}},
	}
	got := seatPorts(loads, map[string]string{"by-name": "Team 1-2", "other": "camera", "uplink": "team 1-3"}, []players.Team{{Team: 1, Seats: []players.Seat{{Team: 1, Seat: 1, Port: &players.SeatPort{Device: "10.0.0.3", IfIndex: 3}}}}})
	for id, want := range map[string]bool{"by-seat": true, "by-name": true, "other": false, "elsewhere": false, "uplink": false} {
		if got[id] != want {
			t.Errorf("%s: %v", id, got[id])
		}
	}
	for state, want := range map[string]bool{"up": true, "down": true, "administratively down": false, "err-disabled": false} {
		if plugged(state) != want {
			t.Errorf("%s: %v", state, !want)
		}
	}
}

// The minutes a phone is unplugged and comes back in are no loss; what is lost
// while it is connected is.
func TestPlayed(t *testing.T) {
	at := func(v ...float64) []prom.Sample {
		out := make([]prom.Sample, len(v))
		for i, x := range v {
			out[i] = prom.Sample{T: float64(60 * i), V: x}
		}
		return out
	}
	for _, c := range []struct {
		name    string
		in      []prom.Sample
		loss    float64
		minutes int
	}{
		{"unplugged twice", at(0, 0, 0.6, 1, 1, 0.3, 0, 0, 0.9, 1, 0.2, 0), 0, 5},
		{"loses while connected", at(0, 0.1, 0.3, 0, 0), 0.08, 5},
		{"both", at(0.1, 0.1, 0.5, 1, 0.5, 0.1), 0.1, 3},
		{"unplugged for 40 seconds", at(0, 0, 1.66, 0.01, 0, 0), 0, 3},
		{"another address meanwhile", append(at(0, 0, 0.4), prom.Sample{T: 600, V: 0.7}, prom.Sample{T: 660, V: 0}), 0, 3},
		{"never there", at(1, 1, 1), 0, 0},
		{"not probed", at(0, 0.2, math.NaN(), 0.2, 0), 0, 2},
	} {
		out, sum := played(c.in), 0.0
		for _, p := range out {
			sum += p.V
		}
		if n := len(out); math.Abs(sum/float64(max(1, n))-c.loss) > 1e-9 || n != c.minutes {
			t.Errorf("%s: %v over %d", c.name, sum, n)
		}
	}
}

// lossOf is a Prometheus with the loss of each address by the minute.
type lossOf struct {
	record
	by map[string]func(at time.Time) (float64, bool)
}

func (r lossOf) QueryRange(ctx context.Context, q string, start, end time.Time, step time.Duration) ([]prom.RawSeries, error) {
	if !strings.Contains(q, "monitor_ping_lost_seconds_total") {
		return r.record.QueryRange(ctx, q, start, end, step)
	}
	var out []prom.RawSeries
	for a, f := range r.by {
		if !strings.Contains(q, strings.ReplaceAll(a, ".", `\\.`)) {
			continue
		}
		s := prom.RawSeries{Labels: map[string]string{"target_ip": a}}
		for t := start; !t.After(end); t = t.Add(step) {
			if v, ok := f(t); ok {
				s.Samples = append(s.Samples, prom.Sample{T: float64(t.Unix()), V: v})
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// The report of a day is made at night, when everybody has left: the seats are
// those of the day, each with the addresses it had, and no other's minutes.
func TestSeatsOfADayThatIsOver(t *testing.T) {
	ctx := context.Background()
	day := time.Now().In(notify.Location("")).AddDate(0, 0, -1)
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
	at := func(h, m int) time.Time { return from.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }
	x := incidentsOf(t, record{})
	x.app.Players = &players.Runtime{} // nobody is there now
	during := func(a, b time.Time, v float64) func(time.Time) (float64, bool) {
		return func(t time.Time) (float64, bool) { return v, !t.Before(a) && !t.After(b) }
	}
	x.Reader = lossOf{by: map[string]func(time.Time) (float64, bool){
		"10.0.1.1": func(t time.Time) (float64, bool) { // seat 1 loses nothing, then seat 2 has the address
			if t.After(at(16, 0)) {
				return 0.1, true
			}
			return 0, t.After(at(14, 0))
		},
		"10.0.1.2": during(at(14, 0), at(15, 0), 0.02),
		"10.0.1.3": during(at(14, 0), at(15, 0), 0.5), // WiFi of the phone of 1-2
		"10.0.1.4": during(at(14, 0), at(15, 0), 0.3), // the day before
	}}
	if err := x.app.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, b := range []struct {
			team, seat  int
			network, ip string
			from        time.Time
			to          any
		}{
			{1, 1, "wired", "10.0.1.1", at(14, 0), timefmt.Format(at(14, 30))},
			{1, 1, "wired", "10.0.1.1", at(14, 30), timefmt.Format(at(15, 55))}, // its port became known
			{1, 2, "wireless", "10.0.1.3", at(13, 0), timefmt.Format(at(18, 0))},
			{1, 2, "wired", "10.0.1.2", at(14, 0), timefmt.Format(at(15, 0))},
			{1, 2, "wired", "10.0.1.1", at(16, 0), nil},
			{1, 3, "wired", "10.0.1.4", from.Add(-9 * time.Hour), timefmt.Format(from.Add(-time.Hour))},
		} {
			if _, err := tx.Exec(`INSERT INTO player_seat_bindings (workspace_id, team, seat, network, ip, source, evidence_level, bound_at, valid_from, valid_to) VALUES ('w', ?, ?, ?, ?, 'arp_fdb', 'confirmed', ?, ?, ?)`,
				b.team, b.seat, b.network, b.ip, timefmt.Format(b.from), timefmt.Format(b.from), b.to); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, body, err := x.Day(ctx, "w", from.Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	var d incident.Day
	if err := json.Unmarshal(body.Report, &d); err != nil {
		t.Fatal(err)
	}
	// 1-2: an hour of 2 % and eight of 10 %.
	if d.Seats != 2 || len(d.SeatLoss) != 1 || d.SeatLoss[0].Seat != (incident.Seat{Team: 1, Seat: 2}) || math.Abs(d.SeatLoss[0].Loss-0.091) > 0.001 {
		t.Errorf("%d %+v", d.Seats, d.SeatLoss)
	}
}

// The counters got another label with 2.2.9: on the day of that update a seat
// has two series, and one loss.
func TestLossByMinuteIsOneSeriesToASeat(t *testing.T) {
	q := lossByMinute([]string{`10\.0\.0\.1`, `10\.0\.0\.2`})
	for _, m := range []string{"monitor_ping_lost_seconds_total", "monitor_ping_seconds_total"} {
		if !strings.Contains(q, `sum by (target_ip) (increase(`+m+`{job="monitor-ping",target_ip=~"10\\.0\\.0\\.1|10\\.0\\.0\\.2"}[1m]))`) {
			t.Errorf("%s", q)
		}
	}
	// Ten seconds without any answer mark their minute as one not connected.
	if !strings.Contains(q, `[10s])))[1m:5s]) >= bool 0.99)`) {
		t.Errorf("%s", q)
	}
}
