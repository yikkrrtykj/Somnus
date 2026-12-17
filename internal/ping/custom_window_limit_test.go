package ping

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// More resolution windows than the limit must be refused explicitly, not
// silently cut so that the newest generations disappear from the chart.
func TestCustomWindowsOverLimitRefused(t *testing.T) {
	s, c := newCustomStore(t)
	ctx := context.Background()
	start := c.t.Add(-7 * 24 * time.Hour)
	n := customWindowLimit + 1
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO dns_targets (workspace_id, id, address, current_generation) VALUES ('w1','t1','x.example',?)`, n); err != nil {
			return err
		}
		for g := 1; g <= n; g++ {
			from := start.Add(time.Duration(g-1) * time.Minute)
			var end any
			if g < n {
				end = epoch(from.Add(time.Minute))
			}
			if _, err := tx.Exec(`INSERT INTO dns_generations (workspace_id, target_id, generation, ip, started_at, ended_at) VALUES ('w1','t1',?,?,?,?)`,
				g, "192.0.2.1", epoch(from), end); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := s.Windows(ctx, "w1", "t1", start, c.t)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Reason != "history_window_budget_exceeded" {
		t.Fatalf("err = %v, want history_window_budget_exceeded", err)
	}
	// A range inside the limit still reads normally.
	segs, err := s.Windows(ctx, "w1", "t1", start, start.Add(10*time.Minute))
	if err != nil || len(segs) == 0 {
		t.Fatalf("small range: %d segments, err %v", len(segs), err)
	}
}
