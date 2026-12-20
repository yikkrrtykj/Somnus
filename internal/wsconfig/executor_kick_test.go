package wsconfig_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// Kick may be called by any API request while Run is starting in its own
// goroutine; under -race this used to report a data race on the wake
// channel. A Kick before Run is kept, not lost.
func TestExecutorKickConcurrentWithRun(t *testing.T) {
	e := &wsconfig.Executor{Store: testutil.Store(t)}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); e.Run(ctx, time.Hour) }()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			e.Kick()
		}
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	wg.Wait()
}
