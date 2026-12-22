package app

import (
	"context"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// The automatic backup runs at night. A machine that is switched off at
// night makes it shortly after it starts instead, so an event always has a
// backup from the last day.
const (
	backupHour       = 4 // local time of the event
	backupStartDelay = 10 * time.Minute
	backupCheckEvery = 10 * time.Minute
	backupRetry      = time.Hour
)

// dailyBackup is the state of the automatic backup.
type dailyBackup struct {
	mu          sync.Mutex
	status      notify.Status // unknown until this process tried once
	lastAttempt time.Time
}

// backupDue decides whether to back up now: at backupHour, or whenever the
// newest backup is a day old; after a failure once an hour.
func backupDue(latest, lastAttempt time.Time, failed bool, now time.Time, zone *time.Location) bool {
	if failed && now.Sub(lastAttempt) < backupRetry {
		return false
	}
	age := now.Sub(latest)
	return failed || latest.IsZero() || age >= 24*time.Hour || age >= 12*time.Hour && now.In(zone).Hour() == backupHour
}

// runDailyBackup makes the automatic backups until ctx ends.
func (a *App) runDailyBackup(ctx context.Context) {
	if a.Config.DailyBackupKeep == 0 {
		return
	}
	t := time.NewTimer(backupStartDelay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.dailyBackupOnce(ctx, time.Now())
		t.Reset(backupCheckEvery)
	}
}

func (a *App) dailyBackupOnce(ctx context.Context, now time.Time) {
	b := &a.backup
	b.mu.Lock()
	failed, last := b.status == notify.StatusProblem, b.lastAttempt
	b.mu.Unlock()
	latest, err := storage.LatestBackup(a.Config.DailyBackupDir())
	if err == nil && !backupDue(latest, last, failed, now, a.eventZone(ctx)) {
		return
	}
	if err != nil && failed && now.Sub(last) < backupRetry {
		return
	}
	dir := ""
	// A retry after only the cleanup failed must not add another backup.
	if err != nil || now.Sub(latest) >= 12*time.Hour {
		dir, err = a.Store.DailyBackup(ctx, a.Config.DailyBackupDir(), a.Keys, now)
	}
	if err == nil {
		err = a.Store.PruneBackups(ctx, a.Config.DailyBackupDir(), a.Config.BackupDir(), a.Config.DailyBackupKeep)
	}
	if ctx.Err() != nil {
		return // shutting down: the next start makes it
	}
	st := notify.StatusOK
	if err != nil {
		st = notify.StatusProblem
		a.Logger.Warn("automatic backup failed; retried in an hour", "error", err.Error())
	} else {
		a.Logger.Info("automatic backup written", "path", dir)
	}
	b.mu.Lock()
	b.status, b.lastAttempt = st, now
	b.mu.Unlock()
}

// eventZone is the time zone of the first active Workspace (the server's
// when there is none).
func (a *App) eventZone(ctx context.Context) *time.Location {
	list, err := a.Workspaces.List(ctx, nil)
	if err != nil {
		return time.Local
	}
	for _, ws := range list {
		if ws.Lifecycle != workspace.StateActive {
			continue
		}
		if agg, _, err := a.ConfigSvc.ActiveSealed(ctx, ws.ID); err == nil && agg.Basics.Timezone != "" {
			if z, err := time.LoadLocation(agg.Basics.Timezone); err == nil {
				return z
			}
		}
	}
	return time.Local
}

// backupSignal tells the event group that the automatic backup fails.
func (a *App) backupSignal() []notify.Signal {
	if a.Config.DailyBackupKeep == 0 {
		return nil
	}
	a.backup.mu.Lock()
	defer a.backup.mu.Unlock()
	st := a.backup.status
	if st == "" {
		st = notify.StatusUnknown
	}
	return []notify.Signal{{Key: "backup:daily", Category: notify.CategoryInfra, Class: notify.ClassBackup, Subject: "monitor-v2", Status: st}}
}
