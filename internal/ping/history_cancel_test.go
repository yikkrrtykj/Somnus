package ping

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A request whose client is already gone must not start a Prometheus read.
func TestHistoryReadSkipsCancelledCaller(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cid := "6f1c2a3b-1111-4222-8333-444455556666"
	f := &rangeFake{}
	w := winFake{{Generation: 1, IP: "9.9.9.9", start: now.Add(-time.Hour)}}
	h := NewHistorian(f, w)
	tgt := Result{Target: Target{Key: "custom:" + cid + ":1", Job: "custom-ping", CustomID: cid, Generation: 1, Address: "9.9.9.9", Scope: "ok", Name: "=cmd"}}
	req, _ := ParseHistory([]string{tgt.Key}, "30m", "", "", now)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := h.Read(ctx, "w1", viewOf(tgt), req, func(string) time.Duration { return 2 * time.Second })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(f.ranges) != 0 {
		t.Fatalf("cancelled caller still issued %d queries", len(f.ranges))
	}
}
