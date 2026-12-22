package ping

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

func TestPruneWindowsKeepsOpenAndReachableOnes(t *testing.T) {
	ctx := context.Background()
	st := testutil.Store(t)
	testutil.Workspace(t, st, "w")
	now := time.Now()
	add := func(key string, from, to time.Duration) {
		t.Helper()
		var end any
		if to != 0 {
			end = timefmt.Format(now.Add(-to))
		}
		if err := st.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT INTO ping_target_windows (workspace_id, target_key, address, valid_from, valid_to) VALUES ('w', ?, '10.20.1.1', ?, ?)`, key, timefmt.Format(now.Add(-from)), end)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	const day = 24 * time.Hour
	add("open", 90*day, 0)
	add("history", 30*day, 6*day)
	add("old", 40*day, 15*day)
	if n, err := PruneWindows(ctx, st, now); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	for key, want := range map[string]bool{"open": true, "history": true, "old": false} {
		if _, ok, err := hasTargetWindow(ctx, st, "w", key); err != nil || ok != want {
			t.Fatalf("%s kept=%v err=%v", key, ok, err)
		}
	}
}
