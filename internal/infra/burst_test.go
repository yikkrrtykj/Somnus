package infra

import (
	"math"
	"testing"
	"time"
)

// burst is an octet counter of a line at 10 Mbit/s that carries 1000 Mbit/s
// for a while, read every so many seconds, some moment after the burst began.
// renew: how often the device renews what it answers (0: at every read).
func burst(every, long, after, renew time.Duration) (samples []Sample, last time.Time) {
	begin := end.Add(-3 * time.Minute)
	last = end
	for at := end.Add(-16 * time.Minute); !at.After(end); at = at.Add(every) {
		t := at.Add(after)
		if renew > 0 {
			t = t.Truncate(renew)
		}
		over := min(max(t.Sub(begin), 0), long)
		octets := t.Sub(end.Add(-20*time.Minute)).Seconds()*10e6/8 + over.Seconds()*990e6/8
		samples = append(samples, Sample{At: at, V: math.Floor(octets)})
	}
	return samples, last
}

func highest(d Direction) float64 {
	var top float64
	for _, p := range d.Points {
		if p.BPS != nil {
			top = max(top, *p.BPS)
		}
	}
	return top / 1e6
}

// A speed test that fills the line for some seconds shows at (nearly) its
// speed, whenever the reads fall. It was the mean of a minute: a quarter.
func TestABurstShowsAtItsSpeed(t *testing.T) {
	always := Evidence{}
	for _, c := range []struct {
		name        string
		every, long time.Duration
		rules       RateRules
		least       float64 // Mbit/s, with the reads at the worst moment
	}{
		{"line 15 s", 10 * time.Second, 15 * time.Second, wanRules(10 * time.Second), 750},
		{"line 20 s", 10 * time.Second, 20 * time.Second, wanRules(10 * time.Second), 1000},
		{"line 30 s", 10 * time.Second, 30 * time.Second, wanRules(10 * time.Second), 1000},
		{"line 15 s, read every 5 s", 5 * time.Second, 15 * time.Second, wanRules(5 * time.Second), 1000},
		// Read every 30 s, a switch port still thins out what is shorter.
		{"port 30 s", 30 * time.Second, 30 * time.Second, RateRules{Mode: ModeRead, Window: 90 * time.Second, MaxGap: 75 * time.Second, MaxAge: PortMaxAge}, 500},
		{"port 60 s", 30 * time.Second, 60 * time.Second, RateRules{Mode: ModeRead, Window: 90 * time.Second, MaxGap: 75 * time.Second, MaxAge: PortMaxAge}, 1000},
	} {
		t.Run(c.name, func(t *testing.T) {
			worst, best := math.Inf(1), 0.0
			for after := time.Duration(0); after < c.every; after += 500 * time.Millisecond {
				samples, now := burst(c.every, c.long, after, 0)
				d := ComputeDirection(samples, always, c.rules, now, now)
				if d.Validity != "valid" || d.Averaged || d.MeanBPS == nil {
					t.Fatalf("%+v", d.Validity)
				}
				worst, best = min(worst, highest(d)), max(best, highest(d))
			}
			t.Logf("peak %.0f to %.0f Mbit/s", worst, best)
			if worst < c.least*0.99 || best > 1001 {
				t.Errorf("peak %.0f to %.0f Mbit/s, want at least %.0f and no more than the line carried", worst, best, c.least)
			}
		})
	}
}

// The number beside the curve is the newest read, and the alerts go by the
// mean of the minute.
func TestTheCurrentRateIsTheNewestReadAndAlertsGoByTheMinute(t *testing.T) {
	samples, _ := burst(10*time.Second, 20*time.Second, 0, 0)
	at := end.Add(-3*time.Minute + 20*time.Second) // the burst ends here
	d := ComputeDirection(samples[:len(samples)-16], Evidence{}, wanRules(10*time.Second), at, at)
	if d.BPS == nil || math.Abs(*d.BPS-1000e6) > 1e6 {
		t.Fatalf("now %v", deref(d.BPS))
	}
	if d.MeanBPS == nil || *d.MeanBPS < 350e6 || *d.MeanBPS > 450e6 {
		t.Fatalf("mean of the minute %v", deref(d.MeanBPS))
	}
	limit := 1000e6
	l := WANLine{Line: Line{Capacity: Capacity{State: "configured", DownBps: &limit, UpBps: &limit}}, In: d, Out: d}
	l.InUtilization, l.OutUtilization, _ = utilization(l)
	if in, _ := l.MeanUtilization(); in == nil || *in > 0.5 || *l.InUtilization < 0.99 {
		t.Fatalf("utilization %v, for the alerts %v", deref(l.InUtilization), deref(in))
	}
}

// Every read is told, also when the reads and the points of the curve do not
// fall together, and a missed read leaves no hole where the next one tells.
func TestEveryReadIsOnTheCurve(t *testing.T) {
	var samples []Sample
	octets := 0.0
	for i, at := 0, end.Add(-16*time.Minute); at.Before(end); i, at = i+1, at.Add(9700*time.Millisecond) {
		if i > 0 {
			octets += 9.7 * float64(1+i%7) * 1e6 / 8
		}
		if i != 40 { // missed
			samples = append(samples, Sample{At: at, V: math.Floor(octets)})
		}
	}
	d := ComputeDirection(samples, Evidence{}, wanRules(10*time.Second), end, end)
	if len(d.Points) != 91 {
		t.Fatal(len(d.Points))
	}
	for i, p := range d.Points {
		if p.BPS == nil {
			t.Errorf("point %d is empty", i)
		}
	}
	// 7 Mbit/s comes at every seventh read: about every 68 s.
	n := 0
	for _, p := range d.Points {
		if p.BPS != nil && math.Abs(*p.BPS-7e6) < 1e4 {
			n++
		}
	}
	if n < 12 {
		t.Errorf("the highest read shows %d times", n)
	}
}

// Reads that fail now and then do not cut the curve: up to a minute the next
// one tells what passed. Longer without a read is a hole, and the curve goes on
// after it.
func TestMissedReadsAndTheCurve(t *testing.T) {
	const every = 10 * time.Second
	for _, c := range []struct{ missed, holes int }{{0, 0}, {1, 0}, {3, 0}, {5, 0}, {6, 7}, {12, 13}} {
		for _, off := range []time.Duration{0, 4 * time.Second} { // reads on the points and between them
			var samples []Sample
			for i, at := 0, end.Add(-16*time.Minute-off); !at.After(end); i, at = i+1, at.Add(every) {
				if i < 40 || i >= 40+c.missed {
					samples = append(samples, Sample{At: at, V: at.Sub(t0).Seconds() * 80e6 / 8})
				}
			}
			d := ComputeDirection(samples, Evidence{}, wanRules(every), end, end)
			holes := 0
			for _, p := range d.Points {
				if p.BPS == nil {
					holes++
				} else if math.Abs(*p.BPS-80e6) > 1e3 {
					t.Errorf("%d missed: %s shows %.0f", c.missed, p.T, *p.BPS)
				}
			}
			if holes != c.holes {
				t.Errorf("%d missed, reads %s off: %d empty points, want %d", c.missed, off, holes, c.holes)
			}
		}
	}
}

// A firewall that renews its counters every 15 s and is read every 10 s
// answers with nothing new at times. Between two reads that would be more
// than the line carries: such a line keeps the mean of the minute.
func TestASlowCounterKeepsTheMeanOfTheMinute(t *testing.T) {
	slow := func(renew time.Duration) Direction {
		var samples []Sample
		for at := end.Add(-16 * time.Minute); !at.After(end); at = at.Add(10 * time.Second) {
			samples = append(samples, Sample{At: at, V: at.Truncate(renew).Sub(t0).Seconds() * 800e6 / 8})
		}
		return ComputeDirection(samples, Evidence{}, wanRules(10*time.Second), end, end)
	}
	for _, renew := range []time.Duration{12 * time.Second, 15 * time.Second, 20 * time.Second, 30 * time.Second} {
		if d := slow(renew); !d.Averaged || highest(d) > 1100 {
			t.Errorf("renewed every %s: averaged %v, up to %.0f Mbit/s", renew, d.Averaged, highest(d))
		}
	}
	for _, renew := range []time.Duration{time.Second, 5 * time.Second, 10 * time.Second} {
		if d := slow(renew); d.Averaged || math.Abs(highest(d)-800) > 1 {
			t.Errorf("renewed every %s: averaged %v, up to %.0f Mbit/s", renew, d.Averaged, highest(d))
		}
	}
	// A quiet line with a packet now and then is no slow counter.
	if slowCounter([]float64{-1, 800, 0, 900, 0, 800, 0, 700, 0, 900}) {
		t.Error("a quiet line taken for a slow counter")
	}
}
