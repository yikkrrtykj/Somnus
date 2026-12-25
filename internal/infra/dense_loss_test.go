package infra

import (
	"math"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/fastping"
)

// The dense pings give the figure; the state keeps to the probes, so it
// neither starts sooner nor flickers, and it ends half a minute after the
// last loss instead of when the window has passed.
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
		{"a burst the probes missed", good, &fastping.Loss{Fraction: 0.3}, 0.3, "up", false},
		{"loss a moment ago", lossy, &fastping.Loss{}, 0, Degraded, true},
		{"none since half a minute", lossy, &fastping.Loss{Clean: true}, 0, "up", false},
		{"no dense pings", lossy, nil, 0.3, Degraded, true},
		{"down by the probes alone", down, &fastping.Loss{Fraction: 0.6}, 0.6, Down, true},
	} {
		q := v1Quality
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
		if plain := gw(c.s, nil, v1Quality, end); plain.Reachability != r.Reachability || plain.ConsecutiveFailures != r.ConsecutiveFailures {
			t.Errorf("%s: the dense pings changed what alerts are made of", c.name)
		}
	}
}
