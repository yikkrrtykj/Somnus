package dhcp

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// "show running-config" costs a switch far more than the pool commands, so
// the background reads use its last answer for configHold. A refresh asked
// for, a changed pool or another scope reads it at once.
func TestRunningConfigIsNotReadEveryTime(t *testing.T) {
	var mu sync.Mutex
	now, asked := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC), 0
	f := &fakeCisco{password: "pw", enable: "en", outputs: ciscoOutputs(t)}
	f.seen = func(cmd string) {
		mu.Lock()
		defer mu.Unlock()
		if cmd == CiscoConfigCommand {
			asked++
		}
	}
	fp := "x"
	s := &Service{Provider: provider(ciscoCfg(startCisco(t, f)), &fp), Step: time.Second, Total: 5 * time.Second,
		Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }}
	excluded := -1
	read := func(what string, after time.Duration, force bool, want int) {
		t.Helper()
		mu.Lock()
		now = now.Add(after)
		mu.Unlock()
		v, err := s.Dashboard(context.Background(), "ws", force)
		if err != nil || v.State != "valid" || len(v.Dashboard.Warnings) != 0 {
			t.Fatalf("%s: %+v %v", what, v, err)
		}
		if excluded < 0 {
			excluded = v.Dashboard.Summary.Excluded
		}
		if v.Dashboard.Summary.Excluded != excluded || excluded == 0 {
			t.Fatalf("%s: %d excluded, want %d", what, v.Dashboard.Summary.Excluded, excluded)
		}
		mu.Lock()
		defer mu.Unlock()
		if asked != want {
			t.Fatalf("%s: configuration read %d times, want %d", what, asked, want)
		}
	}
	read("first", 0, false, 1)
	read("5 minutes later", 5*time.Minute, false, 1)
	read("25 minutes later", 20*time.Minute, false, 1)
	read("30 minutes later", 5*time.Minute, false, 2)
	read("refresh", 5*time.Minute, true, 3)
	f.mu.Lock()
	f.outputs["show ip dhcp pool"] = strings.Replace(f.outputs["show ip dhcp pool"], "Pool ", "Pool NEW-", 1)
	f.mu.Unlock()
	read("changed pool", 5*time.Minute, false, 4)
	read("after the changed pool", 5*time.Minute, false, 4)
	fp = "y"
	read("another configuration", 5*time.Minute, false, 5)
}
