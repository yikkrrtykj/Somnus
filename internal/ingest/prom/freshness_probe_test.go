package prom

import (
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Expressions that share a source metric get one freshness probe for it,
// and every expression still gets the same verdict as a probe of its own.
func TestFreshnessProbesEachSourceOnce(t *testing.T) {
	e := newTestEnv(t, testLimits())
	ip := "192.0.2.106"
	ref := T0.Add(150 * time.Minute)
	one := func(time.Time) string { return "1" }
	e.fake.add(map[string]string{"__name__": "ifHCInOctets", "instance": ip, "ifIndex": "5"}, T0, ref, time.Minute, one)
	e.fake.add(map[string]string{"__name__": "ifHCOutOctets", "instance": ip, "ifIndex": "5"}, T0, ref.Add(-time.Hour), time.Minute, one)
	tpl := Templates["interface_traffic"]
	base := tpl.Expressions
	tpl.Expressions = append(append(append([]Expression{}, base...), base...), base...)
	seg := Segment{From: T0, To: ref, BindingFrom: T0, Target: ip, IfIndex: 5}
	series := make([]SeriesResult, len(tpl.Expressions))
	for i := range series {
		series[i].Points = []Point{{T: timefmt.Format(ref)}}
	}
	before := e.fake.instants.Load()
	e.svc.freshness(ctx, tpl, Request{End: ref}, seg, &Result{}, series)
	if n := e.fake.instants.Load() - before; n != int64(len(base)) {
		t.Fatalf("%d freshness probes for %d sources", n, len(base))
	}
	for i, s := range series {
		want := "fresh"
		if tpl.Expressions[i].Source == "ifHCOutOctets" {
			want = "stale"
		}
		if s.Freshness != want {
			t.Fatalf("expression %d (%s): freshness %s, want %s", i, tpl.Expressions[i].Source, s.Freshness, want)
		}
	}
}
