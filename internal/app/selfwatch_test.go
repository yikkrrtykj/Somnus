package app

import (
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

func TestDiskStatus(t *testing.T) {
	for _, c := range []struct {
		free, total float64 // GiB
		want        notify.Status
	}{
		{4.9, 500, notify.StatusProblem}, {5.5, 500, notify.StatusHold}, {6.1, 500, notify.StatusOK},
		{1.9, 20, notify.StatusProblem}, {2.5, 20, notify.StatusOK},
		{0.9, 4, notify.StatusProblem}, {1.3, 4, notify.StatusOK},
		{0.6, 1, notify.StatusOK},
	} {
		if got := (diskSpace{Free: uint64(c.free * gib), Total: uint64(c.total * gib)}).status(); got != c.want {
			t.Errorf("%v of %v GiB: %s, want %s", c.free, c.total, got, c.want)
		}
	}
}

func TestSamplingOf(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	target := func(age time.Duration, reason string) ping.Result {
		r := ping.Result{Target: ping.Target{Scope: "ok"}, Reason: reason}
		if age >= 0 {
			at := timefmt.Format(now.Add(-age))
			r.SampleAt = &at
		}
		return r
	}
	view := func(errs map[string]string, list ...ping.Result) *ping.View {
		return &ping.View{ComputedAt: timefmt.Format(now), Targets: list, SourceErrors: errs}
	}
	none := time.Duration(-1)
	old := view(nil, target(5*time.Minute, ""))
	old.ComputedAt = timefmt.Format(now.Add(-5 * time.Minute))
	for name, c := range map[string]struct {
		v    *ping.View
		want notify.Status
		why  string
	}{
		"nothing watched":      {view(nil), notify.StatusUnknown, ""},
		"never answered only":  {view(nil, target(none, infra.ReasonNeverAnswered)), notify.StatusUnknown, ""},
		"one of them is fresh": {view(map[string]string{"x": "timeout"}, target(none, "scrape_failed"), target(3*time.Second, "")), notify.StatusOK, ""},
		"probe gone":           {view(nil, target(none, "scrape_failed"), target(none, "scrape_failed")), notify.StatusProblem, notify.StoppedProbe},
		"prometheus gone":      {view(map[string]string{"network-device-ping": "connect"}, target(none, "source_error")), notify.StatusProblem, notify.StoppedPrometheus},
		"samples refused":      {view(map[string]string{"attribution": "x"}, target(time.Minute, "newest_scrape_too_old")), notify.StatusProblem, notify.StoppedData},
		"runtime stuck":        {old, notify.StatusProblem, notify.StoppedMonitor},
	} {
		if st, why := samplingOf(c.v, now); st != c.want || why != c.why {
			t.Errorf("%s: %s %q, want %s %q", name, st, why, c.want, c.why)
		}
	}
}

func TestClockGuard(t *testing.T) {
	now := time.Now()
	var g clockGuard
	if g.see(8*time.Hour, now) || g.see(8*time.Hour, now.Add(50*time.Second)) {
		t.Fatal("corrected at once")
	}
	if g.see(0, now.Add(55*time.Second)) || g.see(8*time.Hour, now.Add(70*time.Second)) {
		t.Fatal("the clock was right in between")
	}
	if !g.see(8*time.Hour, now.Add(131*time.Second)) {
		t.Fatal("not corrected")
	}
	g = clockGuard{}
	g.see(365*24*time.Hour, now)
	if g.see(365*24*time.Hour, now.Add(time.Hour)) || g.read() < clockMost {
		t.Fatal("a server that starts in the past must not lose its data")
	}
}

func TestLineQuality(t *testing.T) {
	v := &ping.View{LossPct: 5, RTTMs: 50}
	at := func(loss, rtt float64) ping.Result {
		loss /= 100
		return ping.Result{Target: ping.Target{Key: "k", Name: "ISP-A", Address: "192.0.2.1"}, LossMinute: &loss, RTTMedianMs: &rtt}
	}
	lost := func(r ping.Result, n int) ping.Result {
		r.ConsecutiveFailures, r.IntervalSeconds = n, 0.5
		return r
	}
	noMedian := func(r ping.Result) ping.Result {
		r.RTTMedianMs = nil
		return r
	}
	for _, c := range []struct {
		r    ping.Result
		up   notify.Status
		want notify.Status
		over string
	}{
		{at(0, 5), notify.StatusOK, notify.StatusOK, ""},
		{at(3, 5), notify.StatusOK, notify.StatusHold, ""},
		{at(30, 5), notify.StatusOK, notify.StatusProblem, "loss"},
		{at(0, 80), notify.StatusOK, notify.StatusProblem, "latency"},
		{at(6, 80), notify.StatusOK, notify.StatusProblem, "loss,latency"},
		{lost(at(30, 5), 4), notify.StatusProblem, notify.StatusProblem, "loss"},
		{noMedian(at(30, 5)), notify.StatusOK, notify.StatusProblem, "loss"},
		{noMedian(at(1, 5)), notify.StatusOK, notify.StatusHold, ""},
		{lost(at(60, 5), 20), notify.StatusProblem, notify.StatusUnknown, ""},
		{at(30, 5), notify.StatusUnknown, notify.StatusUnknown, ""},
		{ping.Result{}, notify.StatusOK, notify.StatusUnknown, ""},
	} {
		if s := lineQuality(v, c.r, "line", c.up); s.Status != c.want || s.Detail[notify.DetailOver] != c.over || s.Line != "line" {
			t.Errorf("%+v: %+v", c, s)
		}
	}
}
