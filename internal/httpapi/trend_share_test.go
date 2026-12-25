package httpapi

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Many screens ask at once: one computes, all get it. One that fails, even by
// a panic, answers everybody and does not block the next.
func TestTrendShared(t *testing.T) {
	var c trendCache
	now := time.Now()
	var runs atomic.Int32
	hold := make(chan struct{})
	compute := func(context.Context) (json.RawMessage, time.Duration, error) {
		runs.Add(1)
		<-hold
		return json.RawMessage(`1`), time.Second, nil
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if b, err := c.share(context.Background(), "k", now, compute); err != nil || string(b) != "1" {
				t.Errorf("%s %v", b, err)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(hold)
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatalf("computed %d times", runs.Load())
	}
	if _, err := c.share(context.Background(), "p", now, func(context.Context) (json.RawMessage, time.Duration, error) { panic("x") }); err == nil {
		t.Fatal("a panic is an error")
	}
	if b, err := c.share(context.Background(), "p", now, func(context.Context) (json.RawMessage, time.Duration, error) {
		return json.RawMessage(`2`), time.Second, nil
	}); err != nil || string(b) != "2" {
		t.Fatalf("after a panic: %s %v", b, err)
	}
}
