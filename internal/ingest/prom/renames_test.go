package prom

import (
	"testing"
	"time"
)

func rawOf(labels map[string]string, from, to, step, v float64) RawSeries {
	s := RawSeries{Labels: labels}
	for t := from; t < to; t += step {
		s.Samples = append(s.Samples, Sample{T: t, V: v})
	}
	return s
}

func called(name string, more ...string) map[string]string {
	l := map[string]string{"__name__": "up", "job": "infra-switch-ifmib", "target_ip": "192.0.2.5", "instance": name, "workspace_id": "a"}
	for i := 0; i+1 < len(more); i += 2 {
		l[more[i]] = more[i+1]
	}
	return l
}

func TestJoinRenames(t *testing.T) {
	old, now := rawOf(called("office"), 0, 300, 30, 1), rawOf(called("core-1", "workspace_id", "b"), 300, 600, 30, 1)
	for name, c := range map[string]struct {
		in   []RawSeries
		want int
	}{
		"renamed":              {[]RawSeries{now, old}, 1},
		"renamed and back":     {[]RawSeries{old, now, rawOf(called("office"), 600, 700, 30, 1)}, 1},
		"another port":         {[]RawSeries{old, rawOf(called("core-1", "ifIndex", "7"), 300, 600, 30, 1)}, 2},
		"names left out":       {[]RawSeries{rawOf(called("office", "ifIndex", "7", "ifName", "Gi1/0/7", "ifDescr", "GigabitEthernet1/0/7", "ifAlias", "team 1-1"), 0, 300, 30, 1), rawOf(called("office", "ifIndex", "7"), 300, 600, 30, 1)}, 1},
		"names only":           {[]RawSeries{rawOf(called("office", "ifName", "Gi1/0/7"), 0, 300, 30, 1), rawOf(called("office", "ifName", "Gi1/0/8"), 300, 600, 30, 1)}, 2},
		"another switch":       {[]RawSeries{old, rawOf(called("core-1", "target_ip", "192.0.2.6"), 300, 600, 30, 1)}, 2},
		"at the same instants": {[]RawSeries{old, rawOf(called("core-1"), 0, 300, 30, 1)}, 2},
		"side by side":         {[]RawSeries{old, rawOf(called("core-1"), 10, 300, 30, 1)}, 2},
		// Without target_ip the instance is the address, not a name.
		"by address": {[]RawSeries{{Labels: map[string]string{"instance": "192.0.2.5"}, Samples: old.Samples}, {Labels: map[string]string{"instance": "192.0.2.6"}, Samples: now.Samples}}, 2},
	} {
		got := JoinRenames(c.in)
		n, m := 0, 0
		for _, s := range c.in {
			n += len(s.Samples)
		}
		for _, s := range got {
			m += len(s.Samples)
			for i := 1; i < len(s.Samples); i++ {
				if s.Samples[i].T <= s.Samples[i-1].T {
					t.Fatalf("%s: samples out of order", name)
				}
			}
		}
		if len(got) != c.want || n != m {
			t.Fatalf("%s: %d series with %d of %d samples, want %d series", name, len(got), m, n, c.want)
		}
	}
	if got := JoinRenames([]RawSeries{old, now})[0]; got.Labels["instance"] != "core-1" {
		t.Fatalf("name: %v", got.Labels)
	}
}

func TestJoinPoints(t *testing.T) {
	const reach, step = 2 * time.Minute, 30 * time.Second
	rate, last, worst := "rate(ifHCInOctets{%s}[%ds]) * 8", "ifInErrors{%s}", "max_over_time(ifOperStatus{%s}[%ds])"
	// Renamed at 600: the old name still has points until 690.
	old, now := rawOf(called("office"), 0, 720, 30, 2), rawOf(called("core-1"), 600, 1200, 30, 1)
	at := func(s RawSeries, t float64) float64 {
		for _, x := range s.Samples {
			if x.T == t {
				return x.V
			}
		}
		return -1
	}
	for _, c := range []struct {
		e    string
		want float64
	}{{rate, 3}, {"(" + rate + ") unless on(instance) (resets(ifHCInOctets) > 0)", 3}, {last, 1}, {worst, 2}} {
		s, ok := JoinPoints([]RawSeries{now, old}, c.e, reach, step)
		if !ok || len(s.Samples) != 40 || at(s, 570) != 2 || at(s, 630) != c.want || at(s, 720) != 1 {
			t.Fatalf("%s: ok=%v %+v", c.e, ok, s.Samples)
		}
	}
	for name, in := range map[string][]RawSeries{
		"two sources":        {rawOf(called("office"), 0, 1200, 30, 2), rawOf(called("core-1"), 0, 1200, 30, 1)},
		"the second later":   {rawOf(called("office"), 0, 1200, 30, 2), rawOf(called("core-1"), 300, 1200, 30, 1)},
		"another job":        {old, rawOf(called("core-1", "job", "snmp"), 600, 1200, 30, 1)},
		"both, a short time": {rawOf(called("office"), 0, 90, 30, 2), rawOf(called("core-1"), 0, 90, 30, 1)},
	} {
		if _, ok := JoinPoints(in, rate, reach, step); ok {
			t.Fatalf("%s: taken for one", name)
		}
	}
}
