package sched

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A device that was off for hours is read again as soon as Resume says it
// answers, not after its backoff.
func TestResumeRunsBackedOffTasksNow(t *testing.T) {
	c := DefaultConfig()
	c.MinPeriod, c.FirstRunWithin = time.Millisecond, time.Millisecond
	s := newSched(t, c)
	var up atomic.Bool
	runs := map[string]*atomic.Int64{}
	mk := func(name string) RunFunc {
		n := &atomic.Int64{}
		runs[name] = n
		return func(context.Context, RunInfo) Outcome {
			if !up.Load() {
				return Outcome{Status: StatusTimeout}
			}
			n.Add(1)
			return Outcome{Status: StatusOK}
		}
	}
	if err := s.Replace("ws", []Task{
		task("ws", "a", "seat_fdb", 50*time.Millisecond, time.Second, mk("a/seat_fdb")),
		task("ws", "a", "inventory", 5*time.Minute, time.Second, mk("a/inventory")),
		task("ws", "b", "inventory", 5*time.Minute, time.Second, mk("b/inventory")),
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	for _, e := range s.tasks {
		e.next = time.Now().Add(time.Hour)
	}
	s.mu.Unlock()
	up.Store(true)
	if n := s.Resume("ws", "snmp", "a"); n != 2 {
		t.Fatalf("resumed %d tasks, want 2", n)
	}
	waitFor(t, func() bool { return runs["a/seat_fdb"].Load() > 0 && runs["a/inventory"].Load() > 0 })
	if runs["b/inventory"].Load() != 0 {
		t.Fatal("another target was resumed")
	}
	// A flapping device cannot force reads: once a minute at most.
	if n := s.Resume("ws", "snmp", "a"); n != 0 {
		t.Fatalf("second resume at once moved %d tasks", n)
	}
	if n := s.Resume("ws", "snmp", "nobody"); n != 0 {
		t.Fatalf("unknown target resumed %d", n)
	}
}

// The SNMP agent may start after Ping answers: failures right after Resume
// are retried soon and the backoff starts over only when the window ends.
func TestResumeRetriesSoonUntilSuccess(t *testing.T) {
	c := testConfig()
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	ran := func(context.Context, RunInfo) Outcome { return Outcome{} }
	if err := s.Replace("ws", []Task{task("ws", "a", "inventory", 5*time.Minute, time.Second, ran)}); err != nil {
		t.Fatal(err)
	}
	var e *entry
	for _, e = range s.tasks {
	}
	fail := func() time.Duration {
		e.running, e.pool = true, 0
		s.inflight++
		s.perTarget[targetKey(e.task.Key)]++
		e.next = now.Add(e.task.Period)
		s.finish(e, Outcome{Status: StatusTimeout}, time.Second)
		return e.next.Sub(now)
	}
	if got := fail(); got != 5*time.Minute {
		t.Fatalf("without resume the next run is in %s", got)
	}
	s.Resume("ws", "snmp", "a")
	for i := range 3 {
		if got := fail(); got != resumeRetry {
			t.Fatalf("retry %d after resume in %s", i, got)
		}
		now = now.Add(resumeRetry)
	}
	now = now.Add(resumeWindow)
	if got := fail(); got != 5*time.Minute {
		t.Fatalf("after the window the next run is in %s", got)
	}
}

// New tasks run within FirstRunWithin, then keep their own phase, so they
// do not run in one burst every period.
func TestFirstRunIsPromptThenSpread(t *testing.T) {
	s, err := New(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	const period = 5 * time.Minute
	var ts []Task
	run := func(context.Context, RunInfo) Outcome { return Outcome{Status: StatusOK} }
	for _, c := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		ts = append(ts, task("ws", c, "inventory", period, time.Minute, run))
	}
	start := time.Now()
	if err := s.Replace("ws", ts); err != nil {
		t.Fatal(err)
	}
	for _, e := range s.tasks {
		if d := e.next.Sub(start); d > s.cfg.FirstRunWithin+time.Second {
			t.Fatalf("%s: first run in %s", e.task.Target, d)
		}
		e.next = start // due now
	}
	s.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	}()
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, e := range s.tasks {
			if e.first {
				return false
			}
		}
		return true
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	lo, hi := period, time.Duration(0)
	for _, e := range s.tasks {
		d := e.next.Sub(start)
		if d < s.cfg.FirstRunWithin || d > period {
			t.Fatalf("%s: second run in %s", e.task.Target, d)
		}
		lo, hi = min(lo, d), max(hi, d)
	}
	if hi-lo < time.Minute {
		t.Fatalf("second runs are bunched: %s to %s", lo, hi)
	}
}
