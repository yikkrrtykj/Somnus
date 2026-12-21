package snapshot_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/snapshot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

var ctx = context.Background()

type fixture struct {
	store   *storage.Store
	builder *snapshot.Builder
	now     time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
	s := testutil.Store(t)
	testutil.Workspace(t, s, "ws-a")
	f := &fixture{store: s, now: testutil.Clock(100)}
	f.builder = snapshot.NewBuilder(s, func() time.Time { return f.now })
	return f
}

// rename changes the published content of ws-a: a new Workspace name and a
// new state revision, written in one transaction.
func (f *fixture) rename(t *testing.T, name string) {
	t.Helper()
	if err := f.store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE workspaces SET name=? WHERE id='ws-a'`, name); err != nil {
			return err
		}
		_, err := storage.BumpState(ctx, tx, "ws-a", f.now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func compute(t *testing.T, f *fixture) snapshot.Body {
	t.Helper()
	b, err := f.builder.Compute(ctx, "ws-a")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The body is the Workspace's published settings at one revision.
func TestBodyCarriesTheActiveSettings(t *testing.T) {
	f := setup(t)
	b := compute(t, f)
	if b.Schema != snapshot.Schema || b.WorkspaceID != "ws-a" || b.WorkspaceName != "Workspace ws-a" || b.StageGroups == nil ||
		b.Modules.RemoteOB == "" || b.Modules.BusinessVLAN == "" {
		t.Fatalf("body: %+v", b)
	}
	f.rename(t, "Final")
	if b := compute(t, f); b.WorkspaceName != "Final" {
		t.Fatalf("renamed body: %+v", b)
	}
	if _, err := f.builder.Compute(ctx, "missing"); err == nil {
		t.Fatal("unknown workspace computed")
	}
}
