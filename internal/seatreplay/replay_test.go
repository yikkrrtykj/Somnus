package seatreplay

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

var noon = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// sec is a time so many seconds from the moment.
func sec(n int) time.Time { return noon.Add(time.Duration(n) * time.Second) }

func window() Window { return NewWindow(noon, noon.Add(time.Hour)) }

// told writes findings as "kind bad from..to value".
func told(list []Finding) string {
	var out []string
	for _, f := range list {
		a, _ := timefmt.Parse(f.From)
		b, _ := timefmt.Parse(f.To)
		out = append(out, fmt.Sprintf("%s%s %s %d..%d %.4g", map[bool]string{true: f.Port + " "}[f.Port != ""], f.Kind, f.Bad, int(a.Sub(noon).Seconds()), int(b.Sub(noon).Seconds()), *f.Value))
	}
	return strings.Join(out, ", ")
}

// pinged is a probe every two seconds: rtt gives its latency, negative when it
// was lost, or its loss below -1 as -1-share.
func pinged(from, to int, rtt func(s int) float64) []Probe {
	var out []Probe
	for s := from; s <= to; s += 2 {
		v := rtt(s)
		p := Probe{At: sec(s), OK: v >= 0}
		if v >= 0 {
			p.RTT = &v
		}
		if v < -1 {
			share, ms := -1-v, 5.0
			p.OK, p.Loss, p.RTT = true, &share, &ms
		}
		out = append(out, p)
	}
	return out
}

func TestPingOf(t *testing.T) {
	limits := LossLimits(40, 80, 5)
	for _, c := range []struct {
		name string
		rtt  func(s int) float64
		want string
		at   float64 // the loss of the moment
	}{
		{"fine", func(int) float64 { return 4 }, "", 0},
		{"one lost ping is nothing", func(s int) float64 {
			if s == 0 {
				return -1
			}
			return 4
		}, "", 1.0 / 30},
		{"gone for eight seconds", func(s int) float64 {
			if s >= -14 && s < -6 {
				return -1
			}
			return 4
		}, "lost critical -16..-8 8", 4.0 / 30},
		{"partly lost right before and after it", func(s int) float64 {
			switch {
			case s >= -14 && s < -6:
				return -1
			case s == -16 || s == -6:
				return -1.6
			}
			return 4
		}, "lost critical -16..-8 8", 5.2 / 30},
		{"loses here and there", func(s int) float64 {
			if s >= -20 && s <= 20 && s%4 == 0 {
				return -1.4
			}
			return 4
		}, "loss critical -22..20 0.2095", 11 * 0.4 / 30},
		{"slow from the moment on", func(s int) float64 {
			if s >= -30 {
				return 60
			}
			return 4
		}, "slow degraded -30..300 60", 0},
		{"very slow after it", func(s int) float64 {
			if s >= 30 {
				return 90
			}
			return 4
		}, "slow critical 30..300 90", 0},
		{"nobody ever answered", func(int) float64 { return -1 }, "lost critical -302..300 602", 1},
	} {
		p, found := PingOf("player", window(), pinged(-300, 300, c.rtt), 2*time.Second, limits)
		if got := told(found); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if got := *p.Periods[1].Loss; math.Abs(got-c.at) > 1e-9 || p.Periods[1].Probes != 30 {
			t.Errorf("%s: loss %v, want %v of %d", c.name, got, c.at, p.Periods[1].Probes)
		}
	}
	// Only the figure that is bad is marked.
	p, _ := PingOf("player", window(), pinged(-300, 300, func(s int) float64 {
		if s >= -14 && s < -6 {
			return -1
		}
		return 4
	}), 2*time.Second, limits)
	if p.BadLoss != [3]string{"", Critical, ""} || p.BadRTT != [3]string{} || *p.Periods[1].RTTms != 4 {
		t.Errorf("%+v", p)
	}
}

// What is not over yet, or was not recorded, is not known; it is never zero.
func TestNothingIsNotZero(t *testing.T) {
	w := NewWindow(noon, sec(10))
	p, _ := PingOf("x", w, pinged(-100, 10, func(int) float64 { return 3 }), 2*time.Second, Limits{})
	if p.Periods[2] != nil || p.Periods[0].Probes != 35 || p.Periods[1].Probes != 21 {
		t.Errorf("%+v %+v", p.Periods[0], p.Periods[1])
	}
	port, found := PortOf(Port{Port: "Gi1/0/1"}, Role{}, w, PortSeries{}, nil, false)
	if port.Periods != [3]*PortFigures{} || port.SpeedMbps != nil || len(found) != 0 {
		t.Errorf("%+v %+v", port, found)
	}
	if r := RateOf(w, nil, nil, 10*time.Second, time.Minute); r.Periods != [3]*RateFigures{} {
		t.Errorf("%+v", r)
	}
	if f := Order(nil); f == nil {
		t.Error("no findings are an empty list")
	}
}

// The cable is pulled after a round: that the phone is gone is no loss.
func TestPresent(t *testing.T) {
	list := pinged(-300, 300, func(s int) float64 {
		if s < -200 || s > 100 || s >= 10 && s <= 20 {
			return -1
		}
		return 4
	})
	got := Trim(Present(list, sec(-240), sec(120), []Span{{sec(8), sec(20)}}), true, true, []Span{{sec(8), sec(20)}})
	if len(got) == 0 || !got[0].At.Equal(sec(-200)) || !got[len(got)-1].At.Equal(sec(100)) {
		t.Fatalf("%d", len(got))
	}
	if _, found := PingOf("player", window(), got, 2*time.Second, LossLimits(40, 80, 5)); len(found) != 0 {
		t.Errorf("%s", told(found))
	}
	if got := Trim(pinged(0, 10, func(int) float64 { return -1 }), true, false, nil); got != nil {
		t.Errorf("%v", got)
	}
}

// The same phone goes in again before the next round: until it has its address
// back nothing is lost, but one that stays silent is told.
func TestPluggedInAgain(t *testing.T) {
	for _, c := range []struct {
		back int
		want string
	}{{66, ""}, {300, "lost critical 90..200 110"}} {
		list := pinged(-300, 300, func(s int) float64 {
			if s >= 20 && s < c.back && s <= 200 {
				return -1
			}
			return 4
		})
		got := Present(list, time.Time{}, time.Time{}, []Span{{sec(20), sec(60)}})
		if _, found := PingOf("player", window(), got, 2*time.Second, LossLimits(40, 80, 5)); told(found) != c.want {
			t.Errorf("back after %d: %q", c.back, told(found))
		}
	}
}

// What does not count is left out of the curve too, and only that.
func TestLeft(t *testing.T) {
	list := pinged(-10, 10, always(4))
	kept := Present(list, sec(-6), time.Time{}, []Span{{sec(2), sec(5)}})
	got := Left(list, kept)
	at := func(a, b int) Off { return Off{timefmt.Format(sec(a)), timefmt.Format(sec(b))} }
	if want := []Off{at(-10, -8), at(2, 4)}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got := Left(list, list); got != nil {
		t.Errorf("%v", got)
	}
	if got := Left(list, nil); !slices.Equal(got, []Off{at(-10, 10)}) {
		t.Errorf("%v", got)
	}
}

// A switch that sends no logs: the port is read every half minute, and that
// the phone is gone is no loss either.
func TestPlugged(t *testing.T) {
	list := pinged(-300, 300, func(s int) float64 {
		if s >= 40 && s <= 130 || s >= -200 && s <= -180 {
			return -1
		}
		return 4
	})
	status := readings(-300, 330, func(s int) float64 {
		if s >= 60 && s <= 120 {
			return 2
		}
		return 1
	})
	down := DownRead(window(), status)
	if len(down) != 1 || !down[0].From.Equal(sec(30)) || !down[0].To.Equal(sec(120)) {
		t.Fatalf("%v", down)
	}
	_, found := PingOf("player", window(), Plugged(list, down), 2*time.Second, LossLimits(40, 80, 5))
	if len(found) != 1 || found[0].Kind != Lost || *found[0].Value > 25 {
		t.Errorf("only what was lost with the port up is told: %s", told(found))
	}
	if got := Plugged(list, nil); len(got) != len(list) {
		t.Errorf("%d of %d", len(got), len(list))
	}
}

// The phone was silent long before its cable was pulled: what it lost with the
// port up is told, and only what it lost with the port down is left out.
func TestSilentBeforeItWasUnplugged(t *testing.T) {
	lost := func(from, to int) []Probe {
		return pinged(-300, 300, func(s int) float64 {
			if s >= from && s <= to {
				return -1
			}
			return 4
		})
	}
	down := func(from, to int) []Span { // by the readings
		got := DownRead(window(), readings(-300, 330, func(s int) float64 {
			if s >= from+30 && s <= to {
				return 2
			}
			return 1
		}))
		if len(got) != 1 || !got[0].From.Equal(sec(from)) || !got[0].To.Equal(sec(to)) {
			t.Fatalf("%v", got)
		}
		return got
	}
	for _, c := range []struct {
		name     string
		from, to int
		down     []Span
		want     string // what is left of the silence
	}{
		{"silent for minutes, then pulled", -240, 120, down(30, 120), "-240..30"},
		{"pulled between two readings", 4, 132, down(30, 120), ""},
		{"silent just longer than that", -2, 132, down(30, 120), "-2..30"},
		{"answers after half a minute", 40, 150, down(30, 120), ""},
		{"silent with the port up again", 40, 240, down(30, 120), "152..240"},
		{"both", -240, 240, down(30, 120), "-240..30, 152..240"},
		{"it answered before it was pulled", -20, 10, down(30, 120), "-20..10"},
		{"it answered after it came back", 124, 140, down(30, 120), "124..140"},
		{"pulled twice", -240, 240, append(down(30, 60), down(210, 240)...), "-240..30, 92..210"},
	} {
		list := lost(c.from, c.to)
		kept := Plugged(list, c.down)
		var left []string
		for i := 0; i < len(kept); i++ {
			if !kept[i].gone() {
				continue
			}
			k := i
			for k+1 < len(kept) && kept[k+1].gone() && kept[k+1].At.Sub(kept[k].At) <= 2*time.Second {
				k++
			}
			left = append(left, fmt.Sprintf("%d..%d", int(kept[i].At.Sub(noon).Seconds()), int(kept[k].At.Sub(noon).Seconds())))
			i = k
		}
		if got := strings.Join(left, ", "); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if n := len(list) - len(kept); n > (c.to-c.from)/2+1 {
			t.Errorf("%s: %d left out, some of them answered", c.name, n)
		}
	}
	list := lost(-240, 120)
	kept := Plugged(list, down(30, 120))
	ping, found := PingOf("player", window(), kept, 2*time.Second, LossLimits(40, 80, 5))
	if told(found) != "lost critical -242..30 272" || ping.BadLoss != [3]string{Critical, Critical, Fine} {
		t.Errorf("%s %v", told(found), ping.BadLoss)
	}
	if off := Left(list, kept); len(off) != 1 || off[0] != (Off{timefmt.Format(sec(32)), timefmt.Format(sec(120))}) {
		t.Errorf("left out of the curve: %v", off)
	}
}

// It left when its cable was pulled, as logged or as read. What it lost before
// that is told too; without a port that went down nothing says when it left.
func TestLeftSilent(t *testing.T) {
	for _, c := range []struct {
		silent int // from then on
		down   []Span
		want   int // the last one that counts
	}{
		{-240, []Span{{sec(30), sec(300)}}, 30},
		{-240, []Span{{sec(-290), sec(-280)}, {sec(30), sec(120)}}, 30},
		{28, []Span{{sec(30), sec(300)}}, 26}, // the pull itself
		{-240, []Span{{sec(-290), sec(-280)}}, -242},
		{-240, nil, -242},
	} {
		list := pinged(-300, 300, func(s int) float64 {
			if s >= c.silent {
				return -1
			}
			return 4
		})
		for name, seen := range map[string][]Probe{"logged": Present(list, time.Time{}, sec(300), c.down), "read": Plugged(list, c.down)} {
			got := Trim(seen, false, true, c.down)
			want := c.want
			if name == "logged" { // to the second: the pull itself is no loss
				want = min(want, 28)
			}
			if len(got) == 0 || !got[len(got)-1].At.Equal(sec(want)) {
				t.Errorf("%s, silent from %d, down %v: %d left", name, c.silent, c.down, len(got))
			}
		}
	}
}

// Logs of another hour of the day tell nothing of the window.
func TestLogged(t *testing.T) {
	for s, want := range map[int]bool{-3600: false, -301: false, -300: true, 0: true, 300: true, 301: false} {
		if got := window().Logged([]Change{{At: sec(s)}}); got != want {
			t.Errorf("%d: %v", s, got)
		}
	}
	if window().Logged(nil) {
		t.Error("nothing was logged")
	}
}

func readings(from, to int, v func(s int) float64) []Reading {
	var out []Reading
	for s := from; s <= to; s += 30 {
		out = append(out, Reading{sec(s), v(s)})
	}
	return out
}

func always(v float64) func(int) float64 { return func(int) float64 { return v } }

func TestPortOf(t *testing.T) {
	good := func() PortSeries {
		return PortSeries{In: readings(-300, 330, always(2e6)), Out: readings(-300, 330, always(1e6)),
			Errors: [][]Reading{readings(-300, 330, always(7)), readings(-300, 330, always(0))}, Discards: [][]Reading{readings(-300, 330, always(0))},
			Status: readings(-300, 330, always(1)), Speed: readings(-300, 330, always(1000))}
	}
	w := window()
	p, found := PortOf(Port{Port: "Gi1/0/1"}, Role{Hop: "s"}, w, good(), nil, false)
	for i, f := range p.Periods {
		if f == nil || !*f.Up || *f.InBPS != 2e6 || *f.Errors != 0 || *f.Discards != 0 || p.Bad[i] != "" {
			t.Errorf("%d %+v", i, f)
		}
	}
	if len(found) != 0 || *p.SpeedMbps != 1000 {
		t.Errorf("%s", told(found))
	}

	// The errors of the moment, a counter that began anew after a restart, and
	// a cable that came up at 100M.
	s := good()
	s.Errors[0] = readings(-300, 330, func(n int) float64 {
		switch {
		case n < 30:
			return 7
		case n < 90:
			return 135
		}
		return 4
	})
	s.Speed = readings(-300, 330, always(100))
	p, found = PortOf(Port{Port: "Gi1/0/1"}, Role{Hop: "s"}, w, s, nil, false)
	if got, want := told(found), "Gi1/0/1 errors critical -30..30 128, Gi1/0/1 errors degraded 30..300 4, Gi1/0/1 speed degraded -300..300 100"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	if p.Bad != [3]string{"", Critical, Degraded} {
		t.Errorf("%v", p.Bad)
	}

	// Down by the readings: known to half a minute; by the log to the second,
	// and a player's cable is no fault.
	s = good()
	s.Status = readings(-300, 330, func(n int) float64 {
		if n >= 0 && n <= 60 {
			return 2
		}
		return 1
	})
	p, found = PortOf(Port{Port: "Te1/1/1"}, Role{Hop: "s"}, w, s, nil, false)
	if got := told(found); got != "Te1/1/1 port_down critical -30..60 90" || *p.Periods[1].Up || !*p.Periods[0].Up {
		t.Errorf("%s", got)
	}
	down := DownOf([]Change{{sec(-12), false}, {sec(47), true}}, w.From, w.To)
	p, found = PortOf(Port{Port: "Gi1/0/3"}, Role{Access: true}, w, s, down, true)
	if got := told(found); got != "Gi1/0/3 port_down degraded -12..47 59" || p.Bad != [3]string{"", Degraded, Degraded} {
		t.Errorf("%s %v", got, p.Bad)
	}
	// A 100M port that can do no more, and one with its bandwidth used up.
	s = good()
	s.Speed, s.In = readings(-300, 330, always(100)), readings(-300, 330, always(95e6))
	if _, found = PortOf(Port{Port: "FastEthernet0/1"}, Role{Hop: "s"}, w, s, nil, false); !strings.HasPrefix(told(found), "FastEthernet0/1 busy degraded -300..-30 0.95") || strings.Contains(told(found), "speed") {
		t.Errorf("%s", told(found))
	}
}

func TestDownOf(t *testing.T) {
	a, b := sec(-300), sec(300)
	for _, c := range []struct {
		in   []Change
		want []Span
	}{
		{nil, nil},
		{[]Change{{sec(0), true}}, []Span{{a, sec(0)}}},
		{[]Change{{sec(0), false}}, []Span{{sec(0), b}}},
		{[]Change{{sec(0), false}, {sec(3), false}, {sec(9), true}, {sec(20), false}}, []Span{{sec(0), sec(9)}, {sec(20), b}}},
		{[]Change{{sec(-900), true}, {sec(-600), false}, {sec(-500), true}}, []Span{{sec(-600), sec(-500)}}},
	} {
		if got := DownOf(c.in, a, b); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%v: %v", c.in, got)
		}
	}
}

func TestRateOf(t *testing.T) {
	r := RateOf(window(), readings(-300, 330, func(s int) float64 {
		if s == 30 { // the mean of the minute that ends then: the moment
			return 9
		}
		return 1
	}), nil, 10*time.Second, time.Minute)
	if *r.Periods[0].InBPS != 1 || *r.Periods[1].InBPS != 5 || *r.Periods[2].InBPS != 1 || r.Periods[1].OutBPS != nil || r.EveryS != 10 {
		t.Errorf("%v %v %v", *r.Periods[0].InBPS, *r.Periods[1].InBPS, *r.Periods[2].InBPS)
	}
}

// One phone after another on a seat: they are found late and given up late,
// and the switch says when the cable went in and out.
func TestStays(t *testing.T) {
	stay := func(ip string, from, to int) players.SeatStay {
		s := players.SeatStay{Network: players.NetworkWired, Address: ip, PortID: "p3", From: sec(from)}
		if to != 0 {
			s.To = sec(to)
		}
		return s
	}
	changes := []Change{{sec(-2000), true}, {sec(-400), false}, {sec(-250), true}, {sec(100), false}}
	got := Stays([]players.SeatStay{stay("a", -1900, -160), stay("b", -160, 0)}, "p3", changes, sec(200))
	var out []string
	for _, s := range got {
		out = append(out, fmt.Sprint(s.Address, " ", int(s.From.Sub(noon).Seconds()), "..", int(s.To.Sub(noon).Seconds())))
	}
	if g := strings.Join(out, ", "); g != "a -2000..-400, b -250..100" {
		t.Errorf("%s", g)
	}
	// Pulled for a moment: the same phone goes on.
	if s := Stays([]players.SeatStay{stay("a", -1900, 0)}, "p3", changes[:3], sec(200))[0]; !s.To.IsZero() || !s.From.Equal(sec(-2000)) {
		t.Errorf("%+v", s)
	}
	// No log, or another port: as it was found.
	if s := Stays([]players.SeatStay{stay("a", -1900, 60)}, "p4", changes, sec(200))[0]; !s.From.Equal(sec(-1900)) || !s.To.Equal(sec(60)) {
		t.Errorf("%+v", s)
	}

	wifi := stay("w", -3000, 0)
	wifi.Network = players.NetworkWireless
	for _, c := range []struct {
		name string
		list []players.SeatStay
		at   int
		want string
	}{
		{"there", got, 0, "b"},
		{"between two phones", got, -300, "a"},
		{"after the last", got, 150, "b"},
		{"long after", got, 900, ""},
		{"long before", got, -2900, ""},
		{"the cable before WiFi", append([]players.SeatStay{wifi}, got...), 0, "b"},
		{"WiFi while the cable is out", append([]players.SeatStay{wifi}, got...), -300, "w"},
	} {
		s, ok := Then(c.list, sec(c.at))
		if s.Address != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q %v", c.name, s.Address, ok)
		}
	}
}

func TestWayOf(t *testing.T) {
	g := topology.NewGraph()
	for _, n := range []topology.Node{{ID: "core", Role: "core", Name: "Core"}, {ID: "foh", Role: "access", Name: "FOH"}, {ID: "stage", Role: "access", Name: "Stage"}, {ID: "alone", Role: "access", Name: "Alone"}} {
		g.Nodes[n.ID] = n
	}
	link := func(id, a, ap, b, bp string) {
		g.Edges[id] = topology.Edge{ID: id, A: topology.End{Device: a, Port: a + ap, PortName: ap}, B: topology.End{Device: b, Port: b + bp, PortName: bp}}
	}
	link("1", "foh", "Gi1/0/1", "stage", "Te1/1/1")
	link("2", "foh", "Te1/1/10", "core", "Te2/1/2")
	link("3", "core", "Te2/1/1", "foh", "Te1/1/9") // two cables, one drawn the other way round
	var out []string
	for _, s := range WayOf(g, "stage") {
		w := s.Name
		for _, u := range s.Up {
			w += " " + u.PortName + ">" + u.Peer + ":" + u.PeerPort
		}
		out = append(out, w)
	}
	if got := strings.Join(out, ", "); got != "Stage Te1/1/1>FOH:Gi1/0/1, FOH Te1/1/9>Core:Te2/1/1 Te1/1/10>Core:Te2/1/2, Core" {
		t.Errorf("%s", got)
	}
	if s := WayOf(g, "alone"); len(s) != 1 || s[0].Core {
		t.Errorf("%+v", s)
	}
	if s := WayOf(g, "gone"); s != nil {
		t.Errorf("%+v", s)
	}
	if s := CoresOf(g); len(s) != 1 || s[0].ID != "core" {
		t.Errorf("%+v", s)
	}
}

func TestOrder(t *testing.T) {
	list := Order([]Finding{found("a", Slow, Degraded, "", Span{sec(-9), sec(0)}, 1), found("a", Lost, Critical, "", Span{sec(5), sec(9)}, 1), found("a", Loss, Critical, "", Span{sec(-5), sec(9)}, 1)})
	if got := told(list); got != "loss critical -5..9 1, lost critical 5..9 1, slow degraded -9..0 1" {
		t.Errorf("%s", got)
	}
}
