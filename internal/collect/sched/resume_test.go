package sched

import (
	"context"
	"fmt"
	"sync"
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

// One switch more is read at once; a whole plan stays spread.
func TestAddedTargetRunsAtOnce(t *testing.T) {
	s, err := New(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	var ts []Task
	run := func(context.Context, RunInfo) Outcome { return Outcome{Status: StatusOK} }
	add := func(target string) {
		for _, c := range []string{"arp", "fdb", "inventory", "neighbors"} {
			ts = append(ts, task("ws", target, c, 5*time.Minute, time.Minute, run))
		}
	}
	for i := range 100 {
		add(fmt.Sprint("t", i))
	}
	start := time.Now()
	if err := s.Replace("ws", ts); err != nil {
		t.Fatal(err)
	}
	next, last := map[Key]time.Time{}, time.Duration(0)
	for k, e := range s.tasks {
		next[k] = e.next
		last = max(last, e.next.Sub(start))
	}
	if last < 20*time.Second || last > s.cfg.FirstRunWithin+time.Second {
		t.Fatalf("a plan of 100 targets is spread over %s", last)
	}
	add("new")
	start = time.Now()
	if err := s.Replace("ws", ts); err != nil {
		t.Fatal(err)
	}
	for k, e := range s.tasks {
		if was, known := next[k]; known && !was.Equal(e.next) {
			t.Fatalf("%s: a known target is read sooner", k)
		} else if !known && e.next.Sub(start) > 2*time.Second {
			t.Fatalf("%s: first run in %s", k, e.next.Sub(start))
		}
	}
}

// Switches that come back together are read at once, and then each at its own
// time again: never in the same second for good.
func TestResumeKeepsTheSpread(t *testing.T) {
	s, err := New(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	const period = 5 * time.Minute
	var ts []Task
	var runs atomic.Int64
	run := func(context.Context, RunInfo) Outcome { runs.Add(1); return Outcome{Status: StatusOK} }
	for i := range 6 {
		ts = append(ts, task("ws", fmt.Sprintf("192.0.2.%d", 11+i), "inventory", period, time.Minute, run))
	}
	if err := s.Replace("ws", ts); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	}()
	// at moves the clock and waits until everything due was read.
	at := func(d time.Duration, want int64) {
		t.Helper()
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
		s.mu.Lock()
		s.signal()
		s.mu.Unlock()
		waitFor(t, func() bool { return runs.Load() >= want })
	}
	at(time.Minute, 6)
	home := map[string]time.Duration{}
	s.mu.Lock()
	for _, e := range s.tasks {
		home[e.task.Target] = time.Duration(e.next.UnixNano() % int64(period))
	}
	s.mu.Unlock()
	was := runs.Load()
	for _, x := range ts {
		s.Resume("ws", "snmp", x.Target)
	}
	at(time.Millisecond, was+6)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.tasks {
		if got := time.Duration(e.next.UnixNano() % int64(period)); got != home[e.task.Target] {
			t.Errorf("%s: read at %s of its period after a resume, before at %s", e.task.Target, got, home[e.task.Target])
		}
		if in := e.next.Sub(now); in < period/2-time.Second || in > period+period/2 {
			t.Errorf("%s: read again in %s", e.task.Target, in)
		}
	}
}
