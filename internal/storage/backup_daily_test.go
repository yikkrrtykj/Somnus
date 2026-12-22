package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDailyBackupLeavesSpaceForTheDatabase(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, filepath.Join(dir, "m.db"), Options{})
	old := freeSpace
	defer func() { freeSpace = old }()
	freeSpace = func(string) (uint64, bool) { return dailyReserve, true }
	root := filepath.Join(dir, "daily")
	if _, err := s.DailyBackup(context.Background(), root, nil, time.Now()); err == nil {
		t.Fatal("a backup was written on a nearly full disk")
	}
	es, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.IsDir() {
			t.Fatalf("left behind: %v", es)
		}
	}
}

// A backup killed while writing leaves its staging directory. When that is
// what fills the disk, the next backup must clear it before it looks at the
// free space, or no automatic backup is ever made again.
func TestDailyBackupClearsAKilledBackupFirst(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, filepath.Join(dir, "m.db"), Options{})
	root := filepath.Join(dir, "daily")
	left := filepath.Join(root, ".staging-20261221T020000Z-0011223344556677")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	old := freeSpace
	defer func() { freeSpace = old }()
	freeSpace = func(string) (uint64, bool) {
		if _, err := os.Stat(left); err == nil {
			return dailyReserve, true
		}
		return 4 * dailyReserve, true
	}
	if _, err := s.DailyBackup(context.Background(), root, keyring(t, filepath.Join(dir, "keys")), time.Now()); err != nil {
		t.Fatal(err)
	}
}
