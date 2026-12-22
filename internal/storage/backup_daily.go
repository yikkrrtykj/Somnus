package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/flock"
)

// dailyReserve is left free on the disk by an automatic backup: it must
// never be what stops the live database from being written.
const dailyReserve = 1 << 30

// freeSpace is replaced in tests.
var freeSpace = diskFree

// DailyBackup writes one backup into root, which holds automatic backups
// only. The free space is checked first.
func (s *Store) DailyBackup(ctx context.Context, root string, signer Signer, now time.Time) (string, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	// What a killed backup left behind may be the very space this one needs,
	// and nothing else cleans this directory.
	if _, err := CleanupIncompleteBackups(ctx, root); err != nil && !errors.Is(err, flock.ErrBusy) {
		return "", err
	}
	st, err := s.Stats(ctx)
	if err != nil {
		return "", err
	}
	if free, ok := freeSpace(root); ok && free < uint64(st.DBBytes+st.WALBytes)+dailyReserve {
		return "", apperr.New(apperr.CodeUnavailable, "not enough free disk space for a backup")
	}
	_, dir, err := s.Backup(ctx, root, signer, now)
	return dir, err
}

// backupIDs lists the complete backups in root, oldest first.
func backupIDs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() && backupIDPattern.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	sort.Strings(ids) // an ID starts with its UTC time
	return ids, nil
}

// LatestBackup returns when the newest backup in root was made (zero: none).
func LatestBackup(root string) (time.Time, error) {
	ids, err := backupIDs(root)
	if err != nil || len(ids) == 0 {
		return time.Time{}, err
	}
	return time.Parse("20060102T150405Z", ids[len(ids)-1][:len("20060102T150405Z")])
}

// PruneBackups keeps the newest keep backups in root. Backups made by hand
// or by an upgrade live in lockRoot and are never touched; its lock is held
// because verify and restore read under it.
func (s *Store) PruneBackups(ctx context.Context, root, lockRoot string, keep int) error {
	outer, err := lockBackupRoot(ctx, lockRoot, BackupLockWait)
	if err != nil {
		return err
	}
	defer outer.Release()
	lock, err := lockBackupRoot(ctx, root, BackupLockWait)
	if err != nil {
		return err
	}
	defer lock.Release()
	ids, err := backupIDs(root)
	if err != nil || len(ids) <= keep {
		return err
	}
	for _, id := range ids[:len(ids)-keep] {
		if err := os.RemoveAll(filepath.Join(root, id)); err != nil {
			return err
		}
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM backups WHERE id=?`, id)
			return err
		}); err != nil {
			return err
		}
	}
	return syncDir(root)
}
