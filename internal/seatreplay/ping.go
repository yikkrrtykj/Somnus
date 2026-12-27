package seatreplay

import (
	"cmp"
	"slices"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Probe is one ping, or the pings since the one before.
type Probe struct {
	At time.Time
	OK bool
	// RTT is nil when nothing answered; Loss is the share lost of the pings
	// since the probe before, nil where OK alone tells.
	RTT, Loss *float64
}

func (p Probe) loss() float64 {
	switch {
	case p.Loss != nil:
		return *p.Loss
	case p.OK:
		return 0
	}
	return 1
}

// gone: none of its pings was answered.
func (p Probe) gone() bool { return p.loss() > 0.99 }

// Limits are from when on a latency (ms) and a loss (0..1) are bad.
type Limits struct{ SlowMs, VerySlowMs, Loss, HighLoss float64 }

// critical is the loss that nobody plays with.
const critical = 0.10

// LossLimits are the limits with the site's own loss limit, in percent.
func LossLimits(slow, verySlow, lossPct float64) Limits {
	l := Limits{SlowMs: slow, VerySlowMs: verySlow, Loss: lossPct / 100}
	l.HighLoss = max(critical, l.Loss)
	return l
}

func (l Limits) rtt(ms *float64) string {
	switch {
	case ms == nil:
		return Fine
	case l.VerySlowMs > 0 && *ms >= l.VerySlowMs:
		return Critical
	case l.SlowMs > 0 && *ms >= l.SlowMs:
		return Degraded
	}
	return Fine
}

func (l Limits) lost(share *float64) string {
	switch {
	case share == nil || l.Loss <= 0:
		return Fine
	case *share >= l.HighLoss:
		return Critical
	case *share >= l.Loss:
		return Degraded
	}
	return Fine
}

// settle is how long a device may take to have an address again after its
// cable went in: only what it does not answer after that is a loss.
const settle = 30 * time.Second

// Present are the probes while the device was on the seat with its port up
// and had answered since. What was lost before its first answer and after its
// last is it coming and going: the binding of a seat ends minutes after the
// cable was pulled.
func Present(probes []Probe, came, left time.Time, down []Span) []Probe {
	var out []Probe
	for _, p := range probes {
		if p.At.Before(came) || !left.IsZero() && p.At.After(left) || inside(down, p.At) {
			continue
		}
		if p.loss() > 0 && slices.ContainsFunc(down, func(d Span) bool {
			return p.At.After(d.To) && p.At.Sub(d.To) <= settle && (len(out) == 0 || out[len(out)-1].At.Before(d.To))
		}) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// Plugged leaves out the probes nobody answered while the port was read to be
// down (DownRead), and those right before and after: the device was unplugged
// somewhere between two readings.
func Plugged(probes []Probe, down []Span) []Probe {
	var out []Probe
	for i := 0; i < len(probes); {
		k := i
		for k < len(probes) && probes[k].gone() {
			k++
		}
		if k == i {
			k++
		} else if a, b := probes[i].At.Add(-lag), probes[k-1].At.Add(lag); slices.ContainsFunc(down, func(d Span) bool { return !a.After(d.To) && !b.Before(d.From) }) {
			i = k
			continue
		}
		out = append(out, probes[i:k]...)
		i = k
	}
	return out
}

// Trim cuts the unanswered probes at the start when the device came within
// the window, and at the end when it left in it.
func Trim(probes []Probe, came, left bool) []Probe {
	if came {
		i := slices.IndexFunc(probes, func(p Probe) bool { return !p.gone() })
		if i < 0 {
			return nil
		}
		probes = probes[i:]
	}
	if left {
		for len(probes) > 0 && probes[len(probes)-1].gone() {
			probes = probes[:len(probes)-1]
		}
	}
	return probes
}

// Left are the runs of probes that are not in kept, a part of them.
func Left(probes, kept []Probe) []Off {
	var out []Off
	open := false
	for _, p := range probes {
		if len(kept) > 0 && kept[0].At.Equal(p.At) {
			kept, open = kept[1:], false
			continue
		}
		if !open {
			out, open = append(out, Off{From: timefmt.Format(p.At)}), true
		}
		out[len(out)-1].To = timefmt.Format(p.At)
	}
	return out
}

func figures(probes []Probe) *Figures {
	if len(probes) == 0 {
		return nil
	}
	f := &Figures{Probes: len(probes)}
	var rtt []float64
	sum := 0.0
	for _, p := range probes {
		sum += p.loss()
		if p.RTT != nil && !p.gone() {
			rtt = append(rtt, *p.RTT)
		}
	}
	loss := sum / float64(len(probes))
	f.Loss = &loss
	if len(rtt) > 0 {
		slices.Sort(rtt)
		mid, top := (rtt[(len(rtt)-1)/2]+rtt[len(rtt)/2])/2, rtt[len(rtt)-1]
		f.RTTms, f.MaxMs = &mid, &top
	}
	return f
}

// most outages of one hop that are told of, the longest.
const mostOutages = 3

// PingOf sums up the probes of a hop, sorted by time and taken every so often,
// and tells what was wrong with them.
func PingOf(hop string, w Window, probes []Probe, every time.Duration, l Limits) (*Ping, []Finding) {
	parts := [3][]Probe{}
	for _, p := range probes {
		if i := w.period(p.At); i >= 0 {
			parts[i] = append(parts[i], p)
		}
	}
	out := &Ping{EveryS: every.Seconds()}
	for i, part := range parts {
		f := figures(part)
		out.Periods[i] = f
		if f != nil {
			out.BadRTT[i], out.BadLoss[i] = l.rtt(f.RTTms), l.lost(f.Loss)
		}
	}
	runs := outages(probes, every)
	var list []Finding
	for _, r := range runs {
		list = append(list, found(hop, Lost, Critical, "", r, r.seconds()))
	}
	return out, append(append(list, scattered(hop, parts, runs, every, l)...), slow(hop, w, out)...)
}

// outages are the longest runs of two and more probes without any answer. One
// lasted from when its first pings were sent to its last.
func outages(probes []Probe, every time.Duration) []Span {
	var out []Span
	for i := 0; i < len(probes); {
		k := i
		for k < len(probes) && probes[k].gone() && (k == i || probes[k].At.Sub(probes[k-1].At) <= 3*every) {
			k++
		}
		if k-i >= 2 {
			out = append(out, Span{probes[i].At.Add(-every), probes[k-1].At})
		}
		i = max(k, i+1)
	}
	slices.SortStableFunc(out, func(a, b Span) int { return cmp.Compare(b.To.Sub(b.From), a.To.Sub(a.From)) })
	out = out[:min(len(out), mostOutages)]
	slices.SortFunc(out, func(a, b Span) int { return a.From.Compare(b.From) })
	return out
}

// scattered is the loss besides the outages: one finding for neighbouring
// periods with too much of it, from its first lost ping to its last. The probe
// right before an outage and the one right after are partly lost with it.
func scattered(hop string, parts [3][]Probe, runs []Span, every time.Duration, l Limits) []Finding {
	var out []Finding
	var some []Probe
	bad := Fine
	flush := func() {
		if bad != Fine {
			i := slices.IndexFunc(some, func(p Probe) bool { return p.loss() > 0 })
			last := i
			for k := range some {
				if some[k].loss() > 0 {
					last = k
				}
			}
			f := figures(some[i : last+1])
			out = append(out, found(hop, Loss, bad, "", Span{some[i].At.Add(-every), some[last].At}, *f.Loss))
		}
		some, bad = nil, Fine
	}
	for _, part := range parts {
		var rest []Probe
		for _, p := range part {
			if !slices.ContainsFunc(runs, func(r Span) bool { return p.At.After(r.From.Add(-every/2)) && p.At.Before(r.To.Add(every*3/2)) }) {
				rest = append(rest, p)
			}
		}
		f := figures(rest)
		if f == nil || l.lost(f.Loss) == Fine {
			flush()
			continue
		}
		bad, some = worse(bad, l.lost(f.Loss)), append(some, rest...)
	}
	flush()
	return out
}

// slow is a latency too high, one finding for neighbouring periods.
func slow(hop string, w Window, p *Ping) []Finding {
	var out []Finding
	open := false
	for i, f := range p.Periods {
		if p.BadRTT[i] == Fine {
			open = false
			continue
		}
		a, b := w.bounds(i)
		if !open {
			out = append(out, found(hop, Slow, p.BadRTT[i], "", Span{a, b}, *f.RTTms))
			open = true
			continue
		}
		last := &out[len(out)-1]
		*last = found(hop, Slow, worse(last.Bad, p.BadRTT[i]), "", Span{parse(last.From), b}, max(*last.Value, *f.RTTms))
	}
	return out
}
