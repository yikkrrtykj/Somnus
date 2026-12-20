package archive_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/archive"
)

// The drill now authenticates and restores in one pass, so rows are written
// before the last frame is checked. A tampered tail must still roll the rows
// back and leave no database behind.
func TestRestoreDrillTamperedTailLeavesNoTarget(t *testing.T) {
	f := newFixture(t)
	f.disable(t, "alpha")
	_, path := f.create(t, "alpha")
	data := filepath.Join(path, archive.DataFile)
	orig, err := os.ReadFile(data)
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte{}, orig...)
	bad[len(bad)-1] ^= 1
	if err := os.WriteFile(data, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "drill.db")
	if _, err := archive.RestoreDrillWithOptions(context.Background(), path, f.keys, target, archive.DrillOptions{}); !errors.Is(err, archive.ErrIntegrity) {
		t.Fatalf("tampered drill: %v", err)
	}
	for _, p := range []string{target, target + "-wal", target + "-shm"} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left behind: %v", p, err)
		}
	}
}
