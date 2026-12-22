package app

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
)

func TestBackupDue(t *testing.T) {
	zone := time.FixedZone("CST", 8*3600)
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 5, 0, 0, zone) }
	for _, c := range []struct {
		name         string
		latest, last time.Time
		failed       bool
		now          time.Time
		want         bool
	}{
		{"never made", time.Time{}, time.Time{}, false, at(22, 14), true},
		{"made last night, by day", at(22, 4), at(22, 4), false, at(22, 23), false},
		{"next night", at(22, 4), at(22, 4), false, at(23, 4), true},
		{"started at noon, that night", at(21, 13), at(21, 13), false, at(22, 4), true},
		{"started in the evening, that night", at(21, 20), at(21, 20), false, at(22, 4), false},
		{"off at night, morning start", at(21, 9), time.Time{}, false, at(22, 9), true},
		{"failed just now", at(21, 4), at(22, 4), true, at(22, 4).Add(50 * time.Minute), false},
		{"failed an hour ago", at(21, 4), at(22, 4), true, at(22, 5), true},
	} {
		if got := backupDue(c.latest, c.last, c.failed, c.now, zone); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestDailyBackup(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.Listen = "127.0.0.1:0"
	cfg.DailyBackupKeep = 3
	ctx := context.Background()
	a, err := Open(ctx, cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	manual, dir, err := a.Store.Backup(ctx, cfg.BackupDir(), a.Keys, time.Now().Add(-90*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	count := func() int {
		n := 0
		es, _ := os.ReadDir(cfg.DailyBackupDir())
		for _, e := range es {
			if e.IsDir() {
				n++
			}
		}
		return n
	}
	status := func() notify.Status { return a.backupSignal()[0].Status }
	if status() != notify.StatusUnknown {
		t.Fatal("a status before the first try")
	}
	start := time.Now().Truncate(time.Second)
	for i := range 6 {
		a.dailyBackupOnce(ctx, start.Add(time.Duration(i)*24*time.Hour))
		a.dailyBackupOnce(ctx, start.Add(time.Duration(i)*24*time.Hour+10*time.Minute)) // not due again
		if want := min(i+1, 3); count() != want || status() != notify.StatusOK {
			t.Fatalf("day %d: %d backups, want %d, %s", i, count(), want, status())
		}
	}
	latest, err := storage.LatestBackup(cfg.DailyBackupDir())
	if err != nil || !latest.Equal(start.Add(5*24*time.Hour)) {
		t.Fatalf("latest %s %v", latest, err)
	}
	var rows int
	if err := a.Store.Reader().QueryRow(`SELECT count(*) FROM backups`).Scan(&rows); err != nil || rows != 4 {
		t.Fatalf("%d backup records, want 3 automatic and 1 by hand: %v", rows, err)
	}
	if _, _, err := storage.VerifyBackupMode(ctx, dir, a.Keys, cfg.BackupMaxBytes, cfg.BackupDir(), "deep"); err != nil {
		t.Fatalf("the backup made by hand (%s) is gone: %v", manual.ID, err)
	}

	// Only the cleanup failed: the retry must not add a backup every hour.
	a.backup.status, a.backup.lastAttempt = notify.StatusProblem, start.Add(5*24*time.Hour)
	a.dailyBackupOnce(ctx, start.Add(5*24*time.Hour+time.Hour))
	if now, _ := storage.LatestBackup(cfg.DailyBackupDir()); !now.Equal(latest) || status() != notify.StatusOK {
		t.Fatalf("retry made another backup at %s, %s", now, status())
	}

	// It cannot be written: the group is told, and it recovers.
	if err := os.RemoveAll(cfg.DailyBackupDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.DailyBackupDir(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	later := start.Add(10 * 24 * time.Hour)
	a.dailyBackupOnce(ctx, later)
	if status() != notify.StatusProblem {
		t.Fatal("a failed backup is not reported")
	}
	if err := os.Remove(cfg.DailyBackupDir()); err != nil {
		t.Fatal(err)
	}
	a.dailyBackupOnce(ctx, later.Add(time.Hour))
	if status() != notify.StatusOK || count() != 1 {
		t.Fatalf("after the retry: %s, %d", status(), count())
	}
}
