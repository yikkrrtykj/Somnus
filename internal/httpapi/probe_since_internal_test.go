package httpapi

import (
	"context"
	"testing"
	"time"
)

// RC.4 R03: without a provable configuration start (no managed revision),
// a probe's history begins when this process first served it; the memory
// is per Workspace and holds only the current keys, so a removed and
// re-added probe starts again and nothing grows without bound.
func TestProbeSinceFallback(t *testing.T) {
	s := &Server{}
	ctx := context.Background()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	a, b := "infra-srv-ping|198.51.100.1", "infra-srv-ping|198.51.100.2"

	got := s.probeSince(ctx, "ev", []string{a, b}, t0)
	if !got[a].Equal(t0) || !got[b].Equal(t0) {
		t.Fatalf("first read: %v", got)
	}
	got = s.probeSince(ctx, "ev", []string{b, a}, t0.Add(time.Minute)) // reordered
	if !got[a].Equal(t0) || !got[b].Equal(t0) {
		t.Fatalf("reorder moved the start: %v", got)
	}
	s.probeSince(ctx, "ev", []string{b}, t0.Add(2*time.Minute)) // a removed
	got = s.probeSince(ctx, "ev", []string{a, b}, t0.Add(3*time.Minute))
	if !got[a].Equal(t0.Add(3*time.Minute)) || !got[b].Equal(t0) {
		t.Fatalf("a re-added probe must not inherit its earlier history: %v", got)
	}
	// Another Workspace serving the same address starts on its own.
	other := s.probeSince(ctx, "other", []string{a}, t0.Add(4*time.Minute))
	if !other[a].Equal(t0.Add(4 * time.Minute)) {
		t.Fatalf("workspace isolation: %v", other)
	}
	if n := len(s.trend.seen["ev"]); n != 2 {
		t.Fatalf("remembered keys: %d", n)
	}
}
