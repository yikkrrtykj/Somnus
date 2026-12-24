package app

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// A deleted event is emptied in the background while the others go on, and
// nothing that runs writes to it again.
func TestDeletedEventIsPurgedWhileOthersRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := config.Default()
	cfg.DataDir, cfg.Listen = t.TempDir(), "127.0.0.1:0"
	testutil.Database(t, cfg.DatabasePath())
	a, err := Open(ctx, cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	const rows = 20_000
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, ws := range []string{"old", "new"} {
			if _, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, config_revision, created_at) VALUES (?, 'Finals', 'live', 'inactive', 1, '2026-11-30T00:00:00Z')`, ws); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO workspace_config (workspace_id, revision, schema_version, body, source, actor, created_at) VALUES (?, 1, 1, '{}', 'test', 'test', '2026-11-30T00:00:00Z')`, ws); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// In parts: one write may take five seconds only, also under -race.
	const part = 5_000
	for from := 0; from < rows; from += part {
		if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			for _, ws := range []string{"old", "new"} {
				if _, err := tx.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
					INSERT INTO inventory_events (workspace_id, seq, at, kind, subject_id, detail) SELECT ?, i+?, '2026-11-30T00:00:00Z', 'port_state', 'p', '{}' FROM n`, part, ws, from); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(ws string) (n int) {
		if err := a.Store.Reader().QueryRow(`SELECT (SELECT count(*) FROM inventory_events WHERE workspace_id=?1) + (SELECT count(*) FROM snapshots WHERE workspace_id=?1)`, ws).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	admin, err := a.Auth.CreateUser(ctx, "test", "admin", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Auth.Grant(ctx, "test", admin, auth.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	a.Workspaces.OnLifecycle(func(_ context.Context, lc workspace.Lifecycle) { a.withdrawLifecycle(ctx, lc) })
	done := make(chan struct{})
	go func() { defer close(done); a.runPurge(ctx) }()
	if _, err := a.Workspaces.Transition(ctx, a.Auth.TrustedGuard(admin, auth.ActionWorkspaceManage), "old", workspace.TransitionRequest{To: workspace.StateDeleted, ExpectedGeneration: 1, ConfirmName: "Finals"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var writes int
	var slowest time.Duration
	start := time.Now()
	for count("old") > 0 {
		if time.Since(start) > time.Minute {
			t.Fatalf("still %d rows", count("old"))
		}
		at := time.Now()
		if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE workspaces SET name=name WHERE id='new'`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		writes++
		slowest = max(slowest, time.Since(at))
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("%d rows gone in %s; %d writes of the other event meanwhile, the slowest %s", rows, time.Since(start).Round(time.Millisecond), writes, slowest.Round(time.Millisecond))
	if writes < 20 || slowest > 2*time.Second {
		t.Errorf("the other event had to wait: %d writes, slowest %s", writes, slowest)
	}
	if n := count("new"); n < rows {
		t.Errorf("the other event lost rows: %d", n)
	}
	if err := a.Snapshots.RefreshAll(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count("old"); n != 0 {
		t.Errorf("%d rows were written for the deleted event", n)
	}
	cancel()
	<-done
}
