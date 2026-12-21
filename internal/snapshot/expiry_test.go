package snapshot_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/snapshot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// R-05: expiry and refresh failure are judged at read time with a
// controllable clock; GET never writes.
func TestExpiredSnapshotIsStale(t *testing.T) {
	f, hub, c := hubFixture(t)
	f.rename(t, "name-14")
	mustRefresh(t, hub, "ws-a")
	fresh, _ := hub.Get("ws-a")
	if fresh.Freshness != "fresh" || fresh.WorkspaceName != "name-14" {
		t.Fatalf("normal publication: %+v", fresh)
	}
	// The source keeps failing: the refresh fails, the snapshot is still
	// within its TTL (fresh, flagged).
	breakSnapshots(t, f)
	f.rename(t, "name-15")
	c.advance(10 * time.Second)
	hub.Refresh(ctx, "ws-a")
	mid, _ := hub.Get("ws-a")
	if mid.Freshness != "fresh" || !mid.RefreshFailed || mid.WorkspaceName != "name-14" {
		t.Fatalf("failing but not expired: %+v", mid)
	}
	// Failure persists past ExpiresAt: stale, last published content kept.
	writesBefore := writes(f.store)
	c.advance(30 * time.Second)
	for i := 0; i < 50; i++ {
		stale, _ := hub.Get("ws-a")
		if stale.Freshness != "stale" || stale.WorkspaceName != "name-14" ||
			!stale.RefreshFailed || stale.Version != fresh.Version {
			t.Fatalf("expired snapshot must be stale: %+v", stale)
		}
	}
	if writes(f.store) != writesBefore {
		t.Fatal("GET of a stale snapshot wrote to the database")
	}
	// The published object itself is never mutated by reads.
	if fresh.Freshness != "fresh" || fresh.WorkspaceName != "name-14" {
		t.Fatal("read mutated the published snapshot")
	}
	// Recovery: the next refresh publishes current state, fresh again.
	unbreakSnapshots(t, f)
	mustRefresh(t, hub, "ws-a")
	back, _ := hub.Get("ws-a")
	if back.Freshness != "fresh" || back.RefreshFailed || back.WorkspaceName != "name-15" {
		t.Fatalf("after recovery: %+v", back)
	}
}

// A re-check without content change also restores freshness; Workspaces
// expire independently.
func TestExpiryIsPerWorkspaceAndRecheckRenewsIt(t *testing.T) {
	f, hub, c := hubFixture(t)
	testutil.Workspace(t, f.store, "ws-b")
	f.rename(t, "name-16")
	mustRefresh(t, hub, "ws-a")
	c.advance(20 * time.Second)
	mustRefresh(t, hub, "ws-b")
	c.advance(15 * time.Second) // ws-a at 35s (expired), ws-b at 15s
	a, _ := hub.Get("ws-a")
	b, _ := hub.Get("ws-b")
	if a.Freshness != "stale" || b.Freshness != "fresh" {
		t.Fatalf("independent expiry: a=%s b=%s", a.Freshness, b.Freshness)
	}
	hub.Refresh(ctx, "ws-a") // same content: re-check only
	if a2, _ := hub.Get("ws-a"); a2.Freshness != "fresh" || a2.Version != a.Version {
		t.Fatalf("re-check must renew freshness without a new version: %+v", a2)
	}
}

// A snapshot restored after a restart obeys the same expiry rule.
func TestRestoredExpiredSnapshotIsStale(t *testing.T) {
	f, hub, c := hubFixture(t)
	f.rename(t, "name-17")
	mustRefresh(t, hub, "ws-a")
	c.advance(time.Hour)
	restarted := snapshot.NewHub(snapshot.NewBuilder(f.store, c.now), f.store, 30*time.Second, c.now)
	if err := restarted.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	snap, _ := restarted.Get("ws-a")
	if !snap.Restored || snap.Freshness != "stale" || snap.WorkspaceName != "name-17" {
		t.Fatalf("restored expired snapshot: %+v", snap)
	}
}

func breakSnapshots(t *testing.T, f *fixture) {
	t.Helper()
	if err := f.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER block_snapshots BEFORE INSERT ON snapshots BEGIN SELECT RAISE(ABORT, 'disk unavailable'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func unbreakSnapshots(t *testing.T, f *fixture) {
	t.Helper()
	f.store.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(`DROP TRIGGER block_snapshots`); return err })
}
