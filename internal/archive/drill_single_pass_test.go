package archive_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/archive"
)

// The drill now authenticates and restores in one pass, so rows are written
// before the last frame is checked. A tampered tail must still roll the rows
// back and leave no database behind.
func TestRestoreDrillTamperedTailLeavesNoTarget(t *testing.T) {
	f := newFixture(t)
	// More than one frame of rows, so the drill has written rows when it
	// reaches the tampered last frame.
	// Few, wide rows keep the seed and the drill quick under -race.
	if err := f.st.Write(context.Background(), func(tx *sql.Tx) error {
		for i := 1; i <= 300; i++ {
			if _, err := tx.Exec(`INSERT INTO inventory_events (workspace_id, seq, at, kind, subject_id, detail) VALUES ('alpha', ?, '2026-11-01T00:00:00.000000000Z', 'marker', 'sw1', ?)`,
				i, `{"pad":"`+strings.Repeat("d", 4096)+`"}`); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.disable(t, "alpha")
	m, path := f.create(t, "alpha")
	if m.Frames < 2 {
		t.Fatalf("fixture has %d frames, need at least 2", m.Frames)
	}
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
	// Re-seal SHA256SUMS so the drill gets past the file check and only the
	// frame authentication can catch the change.
	sums := filepath.Join(path, archive.SumsFile)
	raw, err := os.ReadFile(sums)
	if err != nil {
		t.Fatal(err)
	}
	oldSum, newSum := sha256.Sum256(orig), sha256.Sum256(bad)
	fixed := bytes.Replace(raw, []byte(hex.EncodeToString(oldSum[:])), []byte(hex.EncodeToString(newSum[:])), 1)
	if bytes.Equal(fixed, raw) {
		t.Fatal("data file sum not found in SHA256SUMS")
	}
	if err := os.WriteFile(sums, fixed, 0o600); err != nil {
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
