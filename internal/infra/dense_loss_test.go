package infra

import (
	"math"
	"testing"
	"time"

	"github.com/yikkrrtykj/somnus/internal/fastping"
)

// The dense pings give the figure and end the state with it; a state starts
// with the probes, so a single lost ping turns nothing yellow.
func TestDenseLossIsTheFigureAndNotTheState(t *testing.T) {
	good := icmp(coreGW.Job, coreGW.Address, end.Add(-2*time.Minute), end, 2*time.Second, always(1), nil, 5)
	lossy := icmp(coreGW.Job, coreGW.Address, end.Add(-2*time.Minute), end, 2*time.Second, func(at time.Time) float64 {
		if d := end.Sub(at); d >= 32*time.Second && d < 50*time.Second {
			return 0
		}
		return 1
	}, nil, 5)
	down := icmp(coreGW.Job, coreGW.Address, end.Add(-2*time.Minute), end, 2*time.Second, func(at time.Time) float64 {
		if end.Sub(at) < 7*time.Second {
			return 0
		}
		return 1
	}, nil, 5)
	for _, c := range []struct {
		name  string
		s     []Series
		dense *fastping.Loss
		loss  float64
		state string
		lossy bool
	}{
		{"one ping lost", good, &fastping.Loss{Fraction: 0.02}, 0.02, "up", false},
		{"a burst the probes missed", good, &fastping.Loss{Fraction: 0.3, Most: 5}, 0.3, "up", false},
		{"loss a moment ago", lossy, &fastping.Loss{}, 0, Degraded, true},
		{"none any more", lossy, &fastping.Loss{Clean: true}, 0, "up", false},
		{"no dense pings", lossy, nil, 0.3, Degraded, true},
		{"silent", down, &fastping.Loss{Fraction: 0.6, Row: 6}, 0.6, Down, true},
	} {
		q := testQuality
		q.Recent = func(a string) (fastping.Loss, bool) {
			if a != coreGW.Address || c.dense == nil {
				return fastping.Loss{}, false
			}
			return *c.dense, true
		}
		r := gw(c.s, nil, q, end)
		if r.Loss == nil || math.Abs(*r.Loss-c.loss) > 1e-9 || r.State != c.state || r.Lossy != c.lossy {
			t.Errorf("%s: loss %v state %s lossy %v", c.name, *r.Loss, r.State, r.Lossy)
		}
		if c.dense != nil && r.MostLost != c.dense.Most {
			t.Errorf("%s: %d lost in a row", c.name, r.MostLost)
		}
		if plain := gw(c.s, nil, testQuality, end); plain.Reachability != r.Reachability || plain.ConsecutiveFailures != r.ConsecutiveFailures {
			t.Errorf("%s: the dense pings changed what alerts are made of", c.name)
		}
	}
}

// A lost probe is loss, not an outage: the target keeps its state and the
// RTT of its last answer until it is silent. What the alerts count from says
// so at the first one.
func TestLostIsNotDown(t *testing.T) {
	lost := func(n int) []Series {
		return icmp(coreGW.Job, coreGW.Address, end.Add(-2*time.Minute), end, 2*time.Second, func(at time.Time) float64 {
			if end.Sub(at) < time.Duration(n)*2*time.Second {
				return 0
			}
			return 1
		}, nil, 5)
	}
	never := icmp(coreGW.Job, coreGW.Address, end.Add(-2*time.Minute), end, 2*time.Second, always(0), nil, 5)
	for _, c := range []struct {
		name  string
		s     []Series
		dense *fastping.Loss
		down  bool
	}{
		{"one probe, the pings between answered", lost(1), &fastping.Loss{Fraction: 0.05, Row: 1}, false},
		{"four probes, the pings between answered", lost(4), &fastping.Loss{Fraction: 0.3, Row: 2}, false},
		{"silent", lost(2), &fastping.Loss{Fraction: 0.3, Row: 6}, true},
		{"five probes, whatever the pings say", lost(5), &fastping.Loss{}, true},
		{"one probe, no dense pings", lost(1), nil, false},
		{"two probes, no dense pings", lost(2), nil, true},
		{"no answer in the window", never, &fastping.Loss{Row: 1}, true},
	} {
		q := testQuality
		q.Recent = func(string) (fastping.Loss, bool) {
			if c.dense == nil {
				return fastping.Loss{}, false
			}
			return *c.dense, true
		}
		r := gw(c.s, nil, q, end)
		if c.down {
			if r.State != Down || r.Reachability != Down || r.Lost || r.RTTms != nil {
				t.Errorf("%s: %s %s lost %v rtt %v", c.name, r.State, r.Reachability, r.Lost, r.RTTms)
			}
			continue
		}
		if r.State == Down || r.Reachability != "up" || !r.Lost || r.RTTms == nil || r.ConsecutiveFailures == 0 {
			t.Errorf("%s: %s %s lost %v rtt %v failures %d", c.name, r.State, r.Reachability, r.Lost, r.RTTms, r.ConsecutiveFailures)
		}
	}
}
