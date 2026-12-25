package ping

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/fastping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// A chart across the upgrade: the probes tell the loss until the counters
// begin, the counters from then on, a restart of the monitor counts nothing.
func TestHistoryRunsOnAcrossTheUpgrade(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	const addr = "10.10.1.11"
	mk := func(name, job string) infra.Series {
		return infra.Series{Labels: map[string]string{"__name__": name, "job": job, "target_ip": addr}}
	}
	up, ok := mk("up", "infra-core-ping"), mk("probe_success", "infra-core-ping")
	all, lost := mk(fastping.MetricSeconds, fastping.JobName), mk(fastping.MetricLostSeconds, fastping.JobName)
	a, l := 0.0, 0.0
	for i := range 90 {
		at := t0.Add(time.Duration(i) * 2 * time.Second)
		v := 1.0
		if i == 10 || i == 50 || i >= 80 {
			v = 0
		}
		up.Samples = append(up.Samples, infra.Sample{At: at, V: 1})
		ok.Samples = append(ok.Samples, infra.Sample{At: at, V: v})
		if i < 40 {
			continue
		}
		if i == 60 {
			a, l = 0, 0
		}
		a += 2
		switch {
		case i == 45: // one of ten
			l += 0.2
		case i >= 80:
			l += 2
		}
		c := at.Add(700 * time.Millisecond)
		all.Samples = append(all.Samples, infra.Sample{At: c, V: a})
		lost.Samples = append(lost.Samples, infra.Sample{At: c, V: l})
	}
	f := &rangeFake{series: []infra.Series{up, ok, all, lost}}
	h := NewHistorian(f, nil)
	end := t0.Add(178 * time.Second)
	seg, err := h.segment(context.Background(), Target{Job: "infra-core-ping", Address: addr}, Window{Address: addr, From: t0, To: end}, 2*time.Second)
	if err != nil || len(seg.Points) != 90 {
		t.Fatalf("%d points, %v", len(seg.Points), err)
	}
	for i, p := range seg.Points {
		if at, _ := timefmt.Parse(p.At); !at.Equal(t0.Add(time.Duration(i) * 2 * time.Second)) {
			t.Fatalf("point %d at %s", i, p.At)
		}
		switch {
		case i <= 38 && p.Loss != nil:
			t.Fatalf("point %d has a counter's loss before there were any", i)
		case i > 41 && i < 59 && p.Loss == nil:
			t.Fatalf("point %d without", i)
		}
	}
	near := func(i int, want float64) {
		t.Helper()
		if p := seg.Points[i]; p.Loss == nil || math.Abs(*p.Loss-want) > 0.01 {
			t.Errorf("point %d: %v, want %v", i, p.Loss, want)
		}
	}
	near(44, 0)
	near(45, 0.09)
	near(50, 0.09) // the probe itself, lost between answered pings
	near(70, 0)
	near(85, 1)
	if seg.Points[60].Loss != nil {
		t.Errorf("a restarted counter was read: %v", *seg.Points[60].Loss)
	}
	if s := seg.Stats.Loss; s == nil || math.Abs(*s-(1+0.09+0.09+10)/90) > 0.002 || seg.Stats.Failures != 12 {
		t.Errorf("stats %v, %d failures", *s, seg.Stats.Failures)
	}
	// Without counters the history is what it always was.
	f.series = f.series[:2]
	seg, err = h.segment(context.Background(), Target{Job: "infra-core-ping", Address: addr}, Window{Address: addr, From: t0, To: end}, 2*time.Second)
	if err != nil || seg.Points[85].Loss != nil || math.Abs(*seg.Stats.Loss-12.0/90) > 1e-9 {
		t.Fatalf("old history changed: %v %+v", err, seg.Stats)
	}
}

func TestPingEvery(t *testing.T) {
	c, err := Validate("ws", WorkspaceFile{PingPerSecond: map[string]float64{"switch": 1, "ap": 0}})
	if err != nil {
		t.Fatal(err)
	}
	for job, want := range map[string]time.Duration{"player-ping": 200 * time.Millisecond, "infra-fw-ping": 200 * time.Millisecond, "infra-fw-unit-ping": 200 * time.Millisecond,
		"infra-isp-ping": 500 * time.Millisecond, WANJob: 500 * time.Millisecond, "infra-core-ping": time.Second, "infra-dist-ping": time.Second, "infra-ap-ping": 0,
		"infra-srv-ping": 500 * time.Millisecond, "custom-ping": 500 * time.Millisecond, "nope": 0} {
		if got := c.PingEvery(job); got != want {
			t.Errorf("%s every %s, want %s", job, got, want)
		}
	}
	for _, g := range WallGroups {
		if _, ok := classRates[classOfGroup[g]]; !ok {
			t.Errorf("group %s has no rate", g)
		}
	}
	for _, bad := range []map[string]float64{{"switch": 6}, {"switch": -1}, {"switch": 0.01}, {"phones": 1}} {
		if _, err := Validate("ws", WorkspaceFile{PingPerSecond: bad}); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	d := c
	d.PingPerSecond = nil
	if sameConfig(c, d) {
		t.Error("a changed rate is no change")
	}
}
