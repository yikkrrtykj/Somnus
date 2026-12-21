package syslog

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// One full batch of a storm (batchRows lines from a site's switches) is
// written in one transaction.
func BenchmarkStoreFlushFullBatch(b *testing.B) {
	db := testutil.Store(b)
	testutil.Workspace(b, db, "ws1")
	s := NewStore(db, 24*time.Hour, 1<<30)
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	frames := make([]Frame, 64)
	for i := range frames {
		frames[i] = ParseFrame([]byte(fmt.Sprintf("<189>%d: Dec 18 10:00:00.000: %%LINK-3-UPDOWN: Interface GigabitEthernet1/0/%d, changed state to down", i, i%48+1)))
	}
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		for i := range batchRows {
			s.Enqueue("ws1", stormHost(i%stormHosts), frames[i%len(frames)], at)
		}
		b.StartTimer()
		if n, err := s.flush(ctx); err != nil || n != batchRows {
			b.Fatal(n, err)
		}
	}
}
