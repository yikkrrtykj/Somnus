package app

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/seatreplay"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

type bound struct {
	team, seat           int
	network, ip          string
	device, port, ifname string
	from, to             time.Time
}

func bind(t *testing.T, x *incidents, list ...bound) {
	t.Helper()
	if err := x.app.Store.Write(context.Background(), func(tx *sql.Tx) error {
		for _, b := range list {
			var to any
			if !b.to.IsZero() {
				to = timefmt.Format(b.to)
			}
			if _, err := tx.Exec(`INSERT INTO player_seat_bindings (workspace_id, team, seat, network, device_id, port_id, port_name, ip, source, evidence_level, bound_at, valid_from, valid_to) VALUES ('w', ?, ?, ?, ?, ?, ?, ?, 'arp_fdb', 'confirmed', ?, ?, ?)`,
				b.team, b.seat, b.network, b.device, b.port, b.ifname, b.ip, timefmt.Format(b.from), timefmt.Format(b.from), to); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A player complains hours later, with another phone on the seat and the stage
// switch hung elsewhere: the answer is the phone and the cabling of the time.
func TestSeatReplayIsOfThatTime(t *testing.T) {
	ctx := context.Background()
	at := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	x := incidentsOf(t, record{}, [2]time.Time{at.Add(-time.Minute), at})
	x.app.Players = &players.Runtime{} // nobody is there now
	x.app.Syslog = &syslogRuntime{Store: &syslog.Store{DB: x.app.Store}}
	bind(t, x,
		bound{1, 2, "wired", "10.0.1.23", "stage1", "p3", "Gi1/0/3", at.Add(-30 * time.Minute), at.Add(20 * time.Minute)},
		bound{1, 2, "wired", "10.0.1.41", "stage1", "p3", "Gi1/0/3", at.Add(30 * time.Minute), time.Time{}},
		bound{1, 3, "wired", "10.0.1.24", "stage1", "p4", "Gi1/0/4", at.Add(-30 * time.Minute), time.Time{}},
	)
	graph := func(up string) topology.Graph {
		g := topology.NewGraph()
		for _, n := range []topology.Node{{ID: "core", Role: "core", Name: "Core"}, {ID: "foh", Role: "access", Name: "FOH"}, {ID: "stage1", Role: "access", Name: "Stage 1"}} {
			g.Nodes[n.ID] = n
		}
		g.Edges["a"] = topology.Edge{ID: "a", A: topology.End{Device: "foh", Port: "f1", PortName: "Te1/1/1"}, B: topology.End{Device: "core", Port: "c1", PortName: "Te2/1/1"}, Validity: topology.EvidenceValid}
		g.Edges["b"] = topology.Edge{ID: "b", A: topology.End{Device: "stage1", Port: "s1", PortName: "Gi1/0/24"}, B: topology.End{Device: up, Port: up + "9", PortName: "Gi1/0/9"}, Validity: topology.EvidenceValid}
		return g
	}
	rec := &topology.Recorder{Store: x.app.Store}
	for _, g := range []struct {
		up string
		at time.Time
	}{{"foh", at.Add(-time.Hour)}, {"core", at.Add(time.Hour)}} {
		if _, err := rec.RecordFenced(ctx, "w", graph(g.up), g.at, nil); err != nil {
			t.Fatal(err)
		}
	}
	way := func(r seatreplay.Replay) string {
		var out []string
		for _, h := range r.Hops {
			s := h.Kind + " " + h.Name
			for _, p := range h.Ports {
				s += " " + p.Port + ">" + p.Peer
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	r, err := x.SeatReplay(ctx, "w", auth.Visitor(), 1, 2, at)
	if err != nil {
		t.Fatal(err)
	}
	if r.Device == nil || r.Device.IP != "10.0.1.23" || r.Access == nil || r.Access.Port != "Gi1/0/3" || r.Way != seatreplay.WayThen {
		t.Errorf("%+v %+v %s", r.Device, r.Access, r.Way)
	}
	if got := way(r); got != "player , switch Stage 1 Gi1/0/24>FOH, switch FOH Te1/1/1>Core, core Core" {
		t.Errorf("%s", got)
	}
	if len(r.Events) != 2 || r.Events[0].Kind != incident.KindEnded || r.Logs != nil {
		t.Errorf("%+v %v", r.Events, r.Logs)
	}
	// Nothing measures here: that is said, not shown as zero.
	if !slices.Contains(r.Missing, "ports") || r.Hops[0].Ping != nil || r.Access.Periods != [3]*seatreplay.PortFigures{} {
		t.Errorf("%v %+v", r.Missing, r.Hops[0])
	}

	later, err := x.SeatReplay(ctx, "w", auth.Visitor(), 1, 2, at.Add(2*time.Hour))
	if err != nil || later.Device == nil || later.Device.IP != "10.0.1.41" || later.Device.To != "" || way(later) != "player , switch Stage 1 Gi1/0/24>Core, core Core" {
		t.Errorf("%+v %s %v", later.Device, way(later), err)
	}
	// Before the cabling was recorded, and a seat nobody ever had.
	if r, err = x.SeatReplay(ctx, "w", auth.Visitor(), 1, 2, at.Add(-2*time.Hour)); err != nil || r.Way != seatreplay.WayUnknown || r.Device != nil || r.Access == nil || !slices.Contains(r.Missing, "way") {
		t.Errorf("%+v %v", r, err)
	}
	if r, err = x.SeatReplay(ctx, "w", auth.Visitor(), 9, 9, at); err != nil || r.Device != nil || r.Access != nil || len(r.Devices) != 0 || !slices.Contains(r.Missing, "access") || way(r) != "player , core Core" {
		t.Errorf("%+v %v", r, err)
	}

	// A fault report counts the seats of that time as well.
	seats, err := x.seats(ctx, "w", at)
	if err != nil || len(seats["stage1"]) != 2 || seats["stage1"][0] != (incident.Seat{Team: 1, Seat: 2}) {
		t.Errorf("%+v %v", seats, err)
	}
	if seats, _ = x.seats(ctx, "w", at.Add(25*time.Minute)); len(seats["stage1"]) != 1 {
		t.Errorf("%+v", seats)
	}
}

// The logs are for who may read addresses.
func TestSeatReplayLogs(t *testing.T) {
	x := &seatRead{incidents: incidentsOf(t, record{}), by: auth.Visitor(), pub: &topology.Published{}}
	x.app.Syslog = &syslogRuntime{Store: &syslog.Store{DB: x.app.Store}}
	x.logs(context.Background(), nil)
	if x.out.Logs != nil {
		t.Error("a visitor reads the logs")
	}
	x.by = auth.Principal{ID: "a", Kind: "user", Bindings: []auth.Binding{{Role: auth.RoleAdmin}}}
	x.logs(context.Background(), nil)
	if x.out.Logs == nil {
		t.Error("no logs are an empty list for who may read them")
	}
}

// The answer of the port history, by the names it gives its series.
func TestSeriesOf(t *testing.T) {
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	res := &prom.Result{}
	for i, e := range prom.Templates["switch_port_history"].Expressions {
		// Two segments, the later one first.
		for _, d := range []int{30, 0} {
			res.Series = append(res.Series, prom.SeriesResult{Name: e.Name, Points: []prom.Point{{T: timefmt.Format(at.Add(time.Duration(d) * time.Second)), V: float64(i + d)}}})
		}
	}
	s := seriesOf(res)
	for name, list := range map[string][]seatreplay.Reading{"in": s.In, "out": s.Out, "status": s.Status, "speed": s.Speed, "errors in": s.Errors[0], "errors out": s.Errors[1], "discards in": s.Discards[0], "discards out": s.Discards[1]} {
		if len(list) != 2 || !list[0].At.Equal(at) || list[1].V != list[0].V+30 {
			t.Errorf("%s: %+v", name, list)
		}
	}
}

// An answer that is only partly there says so.
func TestFailedPortHistory(t *testing.T) {
	for status, want := range map[string]bool{"ok": false, "no_data": false, "partial": true, "error": true} {
		if err := failed(&prom.Result{Status: status, Errors: []string{"in: timeout"}}); (err != nil) != want {
			t.Errorf("%s: %v", status, err)
		}
	}
}

// Who is refused because too many read asks again, for a while.
func TestAgain(t *testing.T) {
	full, n := apperr.New(apperr.CodeRateLimited, "full"), 0
	v, err := again(context.Background(), apperr.CodeRateLimited, func() (int, error) {
		if n++; n < 3 {
			return 0, full
		}
		return n, nil
	})
	if v != 3 || err != nil {
		t.Errorf("%d %v", v, err)
	}
	n = 0
	if _, err = again(context.Background(), apperr.CodeUnavailable, func() (int, error) { n++; return 0, full }); n != 1 || err == nil {
		t.Errorf("%d %v", n, err)
	}
}
