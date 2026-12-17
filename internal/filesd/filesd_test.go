package filesd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsHashNameNeedsPrefix(t *testing.T) {
	good := HashName("v2-player-ping-", "ws-1")
	for name, want := range map[string]bool{
		good:                                   true,
		"0123456789abcdef.json":                false,
		"v2-custom-ping-0123456789abcdef.json": false,
		"v2-player-ping-0123456789ABCDEF.json": false,
		"v2-player-ping-0123456789abcde.json":  false,
	} {
		if got := IsHashName(name, "v2-player-ping-"); got != want {
			t.Errorf("IsHashName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestRemoveOrphansKeepsOtherOwnersFiles(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir, "test dir", "test targets")
	if err != nil {
		t.Fatal(err)
	}
	orphan := HashName("v2-player-ping-", "gone")
	for _, n := range []string{orphan, "0123456789abcdef.json", HashName("v2-custom-ping-", "gone")} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("[]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	managed := func(n string) bool { return IsHashName(n, "v2-player-ping-") }
	if errs := d.RemoveOrphans(managed, nil); len(errs) != 0 {
		t.Fatal(errs)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("left %d files, want the 2 not owned by player ping", len(entries))
	}
	if _, err := os.Stat(filepath.Join(dir, orphan)); !os.IsNotExist(err) {
		t.Fatalf("player orphan not removed: %v", err)
	}
}
