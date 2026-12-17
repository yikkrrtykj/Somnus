package ping

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

type slowFake struct {
	*rangeFake
	inner    *rangeFake
	inFlight atomic.Int64
	peak     atomic.Int64
	mu       sync.Mutex
	delay    time.Duration
}

func (f *slowFake) QueryRawSamples(ctx context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	f.mu.Lock()
	if n > f.peak.Load() {
		f.peak.Store(n)
	}
	f.mu.Unlock()
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return f.inner.QueryRawSamples(ctx, q, at)
}

// A 7-day aggregate is about 21 chunks; read one after another they do not
// fit the request budget. They are read a few at a time and the buckets are
// the same as a serial read.
func TestAggregateReadsChunksInParallel(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	from := now.Add(-7 * 24 * time.Hour)
	lbl := map[string]string{"job": "infra-srv-ping", "target_ip": "192.0.2.41", "instance": "192.0.2.41"}
	inner := &rangeFake{series: probes(lbl, from, now, time.Minute, always(1), nil, 3)}
	w := Window{From: from, To: now}
	m := `job="infra-srv-ping",target_ip="192.0.2.41"`

	serial := &Historian{Reader: inner}
	want, err := serial.aggregateRaw(context.Background(), m, w, 42*time.Minute, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	f := &slowFake{rangeFake: inner, inner: inner, delay: 30 * time.Millisecond}
	h := &Historian{Reader: f}
	got, err := h.aggregateRaw(context.Background(), m, w, 42*time.Minute, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if p := f.peak.Load(); p < 2 || p > aggChunkParallel {
		t.Fatalf("peak chunks in flight = %d, want 2..%d", p, aggChunkParallel)
	}
	if len(got) != len(want) {
		t.Fatalf("buckets %d vs %d", len(got), len(want))
	}
	probesTotal := 0
	for i := range got {
		if got[i].Probes != want[i].Probes || got[i].Failures != want[i].Failures || got[i].RTTSamples != want[i].RTTSamples {
			t.Fatalf("bucket %d differs: %+v vs %+v", i, got[i], want[i])
		}
		probesTotal += got[i].Probes
	}
	if probesTotal == 0 {
		t.Fatal("no probes aggregated")
	}
	// A failed chunk fails the read without leaking the other fetches.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.aggregateRaw(ctx, m, w, 42*time.Minute, 2*time.Second); err == nil {
		t.Fatal("cancelled read succeeded")
	}
}
