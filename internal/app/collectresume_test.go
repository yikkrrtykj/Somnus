package app

import (
	"slices"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

func TestResumeWatchReportsOnlyDownToUp(t *testing.T) {
	now := time.Now()
	view := func(states map[string]string) *ping.View {
		var rs []ping.Result
		until := now.Add(time.Minute).UTC().Format(time.RFC3339Nano)
		for addr, st := range states {
			rs = append(rs, ping.Result{Target: ping.Target{Address: addr, Scope: "ok"}, State: st, ValidUntil: &until})
		}
		v := ping.NewView("ws", 1, 1, now.Add(time.Minute), rs)
		v.ValidUntil = until
		return v
	}
	w := resumeWatch{}
	const a, b = "10.20.0.10", "172.16.4.11"
	for i, step := range []struct {
		states map[string]string
		want   []string
	}{
		{map[string]string{a: "up", b: "down"}, nil}, // first view: nothing recovered
		{map[string]string{a: "down", b: "down"}, nil},
		{map[string]string{a: "unknown", b: "down"}, nil}, // unknown proves nothing
		{map[string]string{a: "degraded", b: "down"}, []string{a}},
		{map[string]string{a: "up", b: "down"}, nil}, // reported once
		{map[string]string{a: "up"}, nil},            // b left the plan
		{map[string]string{a: "up", b: "up"}, nil},
	} {
		if got := w.step("ws", view(step.states), now); !slices.Equal(got, step.want) {
			t.Fatalf("step %d: got %v, want %v", i, got, step.want)
		}
	}
	// A stale view changes nothing.
	w.step("ws", view(map[string]string{a: "down"}), now)
	if got := w.step("ws", view(map[string]string{a: "up"}), now.Add(2*time.Minute)); got != nil {
		t.Fatalf("stale view resumed %v", got)
	}
	if got := w.step("ws", nil, now); got != nil {
		t.Fatalf("no view resumed %v", got)
	}
	if got := w.step("ws", view(map[string]string{a: "up"}), now); !slices.Equal(got, []string{a}) {
		t.Fatalf("recovery after a stale view: %v", got)
	}
}
