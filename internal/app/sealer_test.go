package app

import (
	"bytes"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/backupkey"
)

// Revoking a backup key (for example after it leaked) must not make the
// device passwords already stored in configuration unreadable: they still
// open, a warning names the key once, new secrets seal under the active
// key, and backups signed with the revoked key stay refused.
func TestConfigSecretsOpenAfterBackupKeyRevoked(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	k1, err := backupkey.Open(dir, "k1", nil)
	if err != nil {
		t.Fatal(err)
	}
	before, err := keyringSealer{k: k1}.Key("k1", "demo")
	if err != nil {
		t.Fatal(err)
	}

	k2, err := backupkey.Open(dir, "k2", []string{"k1"})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s := keyringSealer{k: k2, log: slog.New(slog.NewTextHandler(&logs, nil))}
	for range 3 {
		after, err := s.Key("k1", "demo")
		if err != nil || !bytes.Equal(after, before) {
			t.Fatalf("secret sealed under the revoked key no longer opens: %v", err)
		}
	}
	if n := strings.Count(logs.String(), "revoked backup key"); n != 1 {
		t.Fatalf("want one warning naming the revoked key, got %d: %s", n, logs.String())
	}
	if s.KeyID() != "k2" {
		t.Fatalf("new secrets must seal under the active key, got %s", s.KeyID())
	}
	if _, err := k2.DeriveKey("k1", []byte("demo"), "monitor-v2 config secret"); err == nil {
		t.Fatal("backup paths must still refuse the revoked key")
	}
	if _, err := (keyringSealer{k: k2, log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Key("k9", "demo"); err == nil {
		t.Fatal("a missing key must not derive")
	}
}
