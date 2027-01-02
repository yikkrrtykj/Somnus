package app

import (
	"context"
	"time"

	"github.com/yikkrrtykj/somnus/internal/workspace"
)

// withdrawLifecycle runs after every committed Workspace lifecycle change
// (2.0-C C1), before the next change can commit: each runtime re-applies
// its plan for the currently active Workspaces at once instead of at the
// next reload tick. A Workspace that left active is dropped from the
// collection, infrastructure and monitoring runtimes (which fence their
// in-flight work by their own config generation), its caches are pruned,
// its live snapshot and SSE subscribers are dropped, and its inventory
// snapshot is recomputed. The authorization windows were already closed in
// the lifecycle transaction; a re-enabled Workspace opens new ones at the
// re-enable time, so no sample of the previous generation is trusted.
func (a *App) withdrawLifecycle(ctx context.Context, lc workspace.Lifecycle) {
	if a.Collection != nil {
		a.applyCollectionFile(ctx)
	}
	if a.Infra != nil {
		a.applyInfraFile(ctx)
	}
	if a.Ping != nil {
		a.applyPingFile(ctx)
	}
	a.forgetDHCP(lc.WorkspaceID)
	if a.Syslog != nil && lc.State != workspace.StateActive {
		a.Syslog.Tracker.Forget(lc.WorkspaceID)
	}
	if a.Snapshots != nil && lc.State == workspace.StateDeleted {
		a.Snapshots.Forget(lc.WorkspaceID)
	} else if a.Snapshots != nil {
		a.Snapshots.Notify(lc.WorkspaceID)
	}
	if lc.State == workspace.StateDeleted {
		a.Answered.Forget(lc.WorkspaceID)
		a.LAGUp.Forget(lc.WorkspaceID)
		if a.Ports != nil {
			if err := a.Ports.Errors.Forget(lc.WorkspaceID); err != nil {
				a.Logger.Warn("port errors of a deleted event not removed", "workspace", lc.WorkspaceID, "error", err.Error())
			}
		}
		if a.UniFi != nil {
			if err := a.UniFi.Journal.Forget(lc.WorkspaceID); err != nil {
				a.Logger.Warn("events of the APs of a deleted event not removed", "workspace", lc.WorkspaceID, "error", err.Error())
			}
		}
		if a.Routes != nil {
			if err := a.Routes.Book.Forget(lc.WorkspaceID); err != nil {
				a.Logger.Warn("routes of a deleted event not removed", "workspace", lc.WorkspaceID, "error", err.Error())
			}
		}
		select {
		case a.purge <- struct{}{}:
		default:
		}
	}
	a.Logger.Info("workspace lifecycle applied to runtimes", "workspace", lc.WorkspaceID, "state", lc.State, "generation", lc.Generation)
}

// purgeEvery is how often deleted Workspaces are looked at again: what was
// cut off by a restart, and rows still written while one was being deleted.
const purgeEvery = 10 * time.Minute

// runPurge removes the data of deleted Workspaces in the background.
func (a *App) runPurge(ctx context.Context) {
	tick := time.NewTicker(purgeEvery)
	defer tick.Stop()
	for {
		ids, err := a.Workspaces.Deleted(ctx)
		if err != nil && ctx.Err() == nil {
			a.Logger.Warn("deleted workspaces unreadable", "error", err.Error())
		}
		for _, ws := range ids {
			n, err := a.Workspaces.Purge(ctx, ws)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				a.Logger.Warn("workspace purge failed; it is tried again", "workspace", ws, "rows", n, "error", err.Error())
			case n > 0:
				a.Logger.Info("deleted workspace purged", "workspace", ws, "rows", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-a.purge:
		case <-tick.C:
		}
	}
}
