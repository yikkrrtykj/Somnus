package app

import (
	"context"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/live"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/snapshot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// An inventory snapshot re-checked without a content change keeps its
// version but moves ExpiresAt; the live inventory state must carry the new
// validity, not the one cached at the first publication.
func TestLiveInventoryCarriesRecheckedValidity(t *testing.T) {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-a")
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	hub := snapshot.NewHub(snapshot.NewBuilder(st, time.Minute, clock), st, 30*time.Second, clock)
	ctx := context.Background()
	if _, err := hub.Refresh(ctx, "ws-a"); err != nil {
		t.Fatal(err)
	}
	a := &App{Snapshots: hub}
	src := a.liveSources()[live.DomainInventory]
	first, ok := src("ws-a")
	if !ok {
		t.Fatal("no inventory state")
	}

	now = now.Add(25 * time.Second)
	if _, err := hub.Refresh(ctx, "ws-a"); err != nil {
		t.Fatal(err)
	}
	snap, err := hub.Get("ws-a")
	if err != nil || int64(snap.Version) != first.Version {
		t.Fatalf("expected an in-place recheck: %+v %v", snap, err)
	}
	second, ok := src("ws-a")
	if !ok || second.Version != first.Version || !second.ValidUntil.After(first.ValidUntil) {
		t.Fatalf("live inventory kept the first validity: first=%v second=%v", first.ValidUntil, second.ValidUntil)
	}
}
