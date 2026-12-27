package seatreplay

import (
	"slices"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

func parse(s string) time.Time {
	t, _ := timefmt.Parse(s)
	return t
}

// Reading is one value at a time.
type Reading struct {
	At time.Time
	V  float64
}

// PortSeries is what was read of a port around the window. Rates are bits per
// second over the minute before, the counters as the switch gave them, Status
// the worst since the reading before (1: up).
type PortSeries struct {
	In, Out          []Reading
	Errors, Discards [][]Reading // of the directions
	Status, Speed    []Reading
}

// lag is how much later than what it tells of a reading comes: the switch is
// read every thirty seconds, and a rate is that of the last minute.
const lag = 30 * time.Second

// ReadUntil is until when readings may still tell of the window.
func (w Window) ReadUntil(now time.Time) time.Time {
	if t := w.To.Add(lag); t.Before(now) {
		return t
	}
	return now
}

func (w Window) told(at time.Time) int { return w.period(at.Add(-lag)) }

func means(w Window, list []Reading) (out [3]*float64) {
	var sum [3]float64
	var n [3]int
	for _, r := range list {
		if i := w.told(r.At); i >= 0 {
			sum[i] += r.V
			n[i]++
		}
	}
	for i := range out {
		if n[i] > 0 {
			v := sum[i] / float64(n[i])
			out[i] = &v
		}
	}
	return out
}

// counted is what the counters grew by in each period. A counter that went
// back was reset by a restart and counts from zero.
func counted(w Window, dirs [][]Reading) (out [3]*float64) {
	for _, list := range dirs {
		for k := 1; k < len(list); k++ {
			i := w.told(list[k].At)
			if i < 0 {
				continue
			}
			d := list[k].V - list[k-1].V
			if d < 0 {
				d = list[k].V
			}
			if out[i] == nil {
				out[i] = new(float64)
			}
			*out[i] += d
		}
	}
	return out
}

// From when on a count of errors or discards of a period, and a use of the
// bandwidth, is told of.
const (
	someErrors   = 3
	manyErrors   = 100
	someDiscards = 100
	busyFrom     = 0.9
)

// Role is what a port of the way is.
type Role struct {
	Hop string
	// Access: the port of the seat. Its cable is pulled after every round,
	// which is no fault.
	Access bool
}

// PortOf fills in the figures of p, whose cable was out during down as the
// switch logged it (known false: nothing was logged, the readings tell).
func PortOf(p Port, role Role, w Window, s PortSeries, down []Span, known bool) (Port, []Finding) {
	p.EveryS = int(lag / time.Second)
	in, out, errs, disc := means(w, s.In), means(w, s.Out), counted(w, s.Errors), counted(w, s.Discards)
	up := [3]*bool{}
	set := func(i int, v bool) {
		if up[i] == nil || !v {
			up[i] = &v
		}
	}
	for _, r := range s.Status {
		if i := w.told(r.At); i >= 0 {
			set(i, r.V == 1 || known)
		}
	}
	if known {
		for i := range up {
			a, b := w.bounds(i)
			for _, d := range down {
				if d.From.Before(b) && d.To.After(a) {
					set(i, false)
				}
			}
		}
	} else {
		down = DownRead(w, s.Status)
	}
	for _, r := range s.Speed { // a port that is down may name any speed
		off := slices.ContainsFunc(s.Status, func(o Reading) bool { return o.At.Equal(r.At) && o.V != 1 })
		if r.V > 0 && !off && (p.SpeedMbps == nil || !r.At.After(w.At.Add(lag))) {
			v := r.V
			p.SpeedMbps = &v
		}
	}
	var list []Finding
	add := func(kind, bad string, at Span, value float64) {
		list = append(list, found(role.Hop, kind, bad, p.Port, at, value))
	}
	downBad := Critical
	if role.Access {
		downBad = Degraded
	}
	for _, d := range down {
		if d.From.Before(w.From) {
			d.From = w.From
		}
		if d.To.After(w.To) {
			d.To = w.To
		}
		if d.To.After(d.From) {
			add(PortDown, downBad, d, d.seconds())
		}
	}
	for i := range p.Periods {
		if in[i] == nil && out[i] == nil && errs[i] == nil && disc[i] == nil && up[i] == nil {
			continue
		}
		p.Periods[i] = &PortFigures{Up: up[i], InBPS: in[i], OutBPS: out[i], Errors: errs[i], Discards: disc[i]}
		a, b := w.bounds(i)
		at := Span{a, b}
		mark := func(kind, bad string, value float64) {
			p.Bad[i] = worse(p.Bad[i], bad)
			add(kind, bad, at, value)
		}
		if up[i] != nil && !*up[i] {
			p.Bad[i] = worse(p.Bad[i], downBad)
		}
		if n := errs[i]; n != nil && *n >= someErrors {
			mark(Errors, map[bool]string{true: Critical, false: Degraded}[*n >= manyErrors], *n)
		}
		if n := disc[i]; n != nil && *n >= someDiscards {
			mark(Discards, Degraded, *n)
		}
		if p.SpeedMbps != nil {
			top := 0.0
			for _, v := range []*float64{in[i], out[i]} {
				if v != nil {
					top = max(top, *v/(*p.SpeedMbps*1e6))
				}
			}
			if top >= busyFrom {
				mark(Busy, Degraded, top)
			}
		}
	}
	// A port that can do more came up at 100M or less: mostly the cable.
	if p.SpeedMbps != nil && *p.SpeedMbps < 1000 && !strings.HasPrefix(strings.ToLower(p.Port), "fa") {
		add(Speed, Degraded, Span{w.From, w.To}, *p.SpeedMbps)
	}
	return p, list
}

// DownRead are the times the port was down by the readings of its status, for
// a switch that sends no logs: half a minute is all they tell.
func DownRead(w Window, status []Reading) []Span {
	var out []Span
	for k, r := range status {
		if r.V == 1 || w.told(r.At) < 0 {
			continue
		}
		if n := len(out); n > 0 && k > 0 && status[k-1].V != 1 {
			out[n-1].To = r.At
		} else {
			out = append(out, Span{r.At.Add(-lag), r.At})
		}
	}
	return out
}

// Change is the state a port took: up, or anything else.
type Change struct {
	At time.Time
	Up bool
}

// Logged: the switch logged a change of the port within the window, so its
// logs tell when it was down, and not the readings.
func (w Window) Logged(changes []Change) bool {
	return slices.ContainsFunc(changes, func(c Change) bool { return !c.At.Before(w.From) && !c.At.After(w.To) })
}

// DownOf are the times the port was down by its logged changes, sorted by
// time, up to end.
func DownOf(changes []Change, begin, end time.Time) []Span {
	var out []Span
	open := false
	for k, c := range changes {
		switch {
		case !c.Up && !open:
			out, open = append(out, Span{From: c.At, To: end}), true
		case c.Up && open:
			out[len(out)-1].To, open = c.At, false
		case c.Up && k == 0:
			out = append(out, Span{From: begin, To: c.At})
		}
	}
	return slices.DeleteFunc(out, func(s Span) bool { return !s.To.After(s.From) })
}

// RateOf sums up the rates of a line, each the mean of the window before it.
func RateOf(w Window, in, out []Reading, every, window time.Duration) *Rate {
	at := func(list []Reading) [3]*float64 {
		moved := make([]Reading, len(list))
		for i, r := range list {
			moved[i] = Reading{r.At.Add(lag - window/2), r.V}
		}
		return means(w, moved)
	}
	a, b := at(in), at(out)
	r := &Rate{EveryS: int(every / time.Second)}
	for i := range r.Periods {
		if a[i] != nil || b[i] != nil {
			r.Periods[i] = &RateFigures{InBPS: a[i], OutBPS: b[i]}
		}
	}
	return r
}
