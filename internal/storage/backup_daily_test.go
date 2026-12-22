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
	if es, _ := os.ReadDir(root); len(es) != 0 {
		t.Fatalf("left behind: %v", es)
	}
}
