package app

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/backupkey"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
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
	if _, err := k2.DeriveKey("k1", []byte("demo"), "somnus config secret"); err == nil {
		t.Fatal("backup paths must still refuse the revoked key")
	}
	if _, err := (keyringSealer{k: k2, log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Key("k9", "demo"); err == nil {
		t.Fatal("a missing key must not derive")
	}
}

// sealer231 seals the way releases up to 2.3.1 did.
type sealer231 struct{ keyringSealer }

func (s sealer231) Key(kid, ws string) ([]byte, error) { return s.LegacyKey(kid, ws) }

// A community typed before the names changed opens under the name its
// credential has now, and is kept by the next save.
func TestSecretsSealedUnderTheOldNamesOpen(t *testing.T) {
	a := snmpAuthApp(t)
	none := wsconfig.Aggregate{SchemaVersion: wsconfig.SchemaVersion}
	saved := func(secret string) wsconfig.Aggregate {
		return wsconfig.Aggregate{SchemaVersion: wsconfig.SchemaVersion, Collection: json.RawMessage(`{"allowed_cidrs":[],"targets":[],"credentials":{"v1-snmp":{"version":"2c","community":{"$secret":` + secret + `}}}}`)}
	}
	old, err := wsconfig.ResolveSecrets(saved(`{"value":"word"}`), none, "ev", sealer231{a.sealer()})
	if err != nil {
		t.Fatal(err)
	}
	community := func(from wsconfig.Aggregate) (string, error) {
		var c struct {
			Credentials map[string]struct{ Community json.RawMessage }
		}
		if err := json.Unmarshal(from.Collection, &c); err != nil {
			return "", err
		}
		v, _, err := wsconfig.OpenField(a.sealer(), "ev", "/collection/credentials/snmp/community", c.Credentials["snmp"].Community)
		return v, err
	}
	if v, err := community(old); v != "word" {
		t.Fatalf("%q %v", v, err)
	}
	// A page that stayed open over the upgrade still says v1-snmp.
	body, err := json.Marshal(saved(`{"keep":true}`))
	if err != nil {
		t.Fatal(err)
	}
	posted, err := wsconfig.DecodeStrict(body)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := wsconfig.ResolveSecrets(posted, old, "ev", a.sealer())
	if err != nil {
		t.Fatal(err)
	}
	if v, err := community(kept); v != "word" {
		t.Fatalf("kept: %q %v", v, err)
	}
	if v, _, err := wsconfig.OpenField(a.sealer(), "other", "/collection/credentials/snmp/community", kept.Collection); err == nil {
		t.Fatalf("opened elsewhere: %q", v)
	}
}
