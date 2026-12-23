package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/backupkey"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// typedCollection seals communities the way a saved draft does.
func typedCollection(t *testing.T, a *App, ws, body string) json.RawMessage {
	t.Helper()
	cand := wsconfig.Aggregate{SchemaVersion: wsconfig.SchemaVersion, Collection: json.RawMessage(body)}
	if err := wsconfig.RequireSecretInputs(cand); err != nil {
		t.Fatal(err)
	}
	out, err := wsconfig.ResolveSecrets(cand, wsconfig.Aggregate{SchemaVersion: wsconfig.SchemaVersion}, ws, a.sealer())
	if err != nil {
		t.Fatal(err)
	}
	return out.Collection
}

func snmpAuthApp(t *testing.T) *App {
	t.Helper()
	keys, err := backupkey.Open(filepath.Join(t.TempDir(), "keys"), "k1", nil)
	if err != nil {
		t.Fatal(err)
	}
	return &App{Keys: keys, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestTypedCommunityServesCollectorAndExporter(t *testing.T) {
	a := snmpAuthApp(t)
	raw := typedCollection(t, a, "ev", `{"allowed_cidrs":["192.0.2.0/24"],
		"credentials":{
			"sw/1":{"version":"2c","community_env":"UNSET_IN_THIS_TEST","community":{"$secret":{"value":"switch-word"}}},
			"fw":{"version":"2c","community":{"$secret":{"value":"wall-word"}}}},
		"targets":[
			{"address":"192.0.2.1","kind":"switch","role":"core","credential":"sw/1","capabilities":["ifmib"]},
			{"address":"192.0.2.2","kind":"firewall","role":"firewall","credential":"fw","capabilities":["ifmib"]}]}`)
	if strings.Contains(string(raw), "word") {
		t.Fatalf("stored in clear: %s", raw)
	}

	var wf collect.WorkspaceFile
	if err := wsconfig.StrictInto(raw, &wf); err != nil {
		t.Fatal(err)
	}
	wf.ID = "ev"
	w, err := collect.ValidateWorkspace(wf, a.collectEnv())
	if err != nil {
		t.Fatal(err)
	}
	if w.Targets[0].Credential.Community != "switch-word" || w.Targets[1].Credential.Community != "wall-word" {
		t.Fatal("the collector must read with the typed communities")
	}
	// Sealed for this Workspace only, and never taken from a file.
	wf.ID = "other"
	if _, err := collect.ValidateWorkspace(wf, a.collectEnv()); err == nil || strings.Contains(err.Error(), "word") {
		t.Fatalf("a copied secret must not open: %v", err)
	}
	if _, err := collect.ValidateWorkspace(wf, collect.OSEnv()); err == nil {
		t.Fatal("a file cannot hold a community")
	}

	auths, byWS := a.exporterAuths(map[string]wsconfig.Managed{"ev": {Collection: raw}})
	if len(auths) != 2 || auths["ev/sw/1"].Community != "switch-word" || auths["ev/fw"].Community != "wall-word" || auths["ev/fw"].Version != 2 {
		t.Fatal("exporter auths")
	}
	for _, c := range []struct {
		address  string
		firewall bool
		want     string
	}{
		{"192.0.2.1", false, "ev/sw/1"},
		{"192.0.2.2", true, "ev/fw"},
		{"192.0.2.12", true, "ev/fw"},    // an HA unit, in the infra section only
		{"192.0.2.31", false, "ev/sw/1"}, // a found switch
	} {
		if got := byWS["ev"].forAddress(c.address, c.firewall); got != c.want {
			t.Errorf("%s: auth %q, want %q", c.address, got, c.want)
		}
	}
	if got := byWS["none"].forAddress("192.0.2.1", false); got != "" {
		t.Errorf("no typed community: %q", got)
	}
}

// A firewall of members only has no polled device: its own community comes
// from the name the firewall page writes.
func TestFirewallMembersUseTheFirewallsCommunity(t *testing.T) {
	a := snmpAuthApp(t)
	raw := typedCollection(t, a, "ev", `{"allowed_cidrs":["192.0.2.0/24"],
		"credentials":{"v1-snmp":{"version":"2c","community":{"$secret":{"value":"switch-word"}}},
			"v1-snmp-firewall":{"version":"2c","community":{"$secret":{"value":"wall-word"}}}},
		"targets":[{"address":"192.0.2.1","kind":"switch","role":"core","credential":"v1-snmp","capabilities":["ifmib"]}]}`)
	_, byWS := a.exporterAuths(map[string]wsconfig.Managed{"ev": {Collection: raw}})
	if fw, sw := byWS["ev"].forAddress("192.0.2.12", true), byWS["ev"].forAddress("192.0.2.31", false); fw != "ev/v1-snmp-firewall" || sw != "ev/v1-snmp" {
		t.Fatalf("firewall %q, switch %q", fw, sw)
	}
}

// Only the switches' community is typed: a firewall whose own one is in the
// environment stays on the exporter's own auth.
func TestEnvironmentCommunityKeepsTheExportersAuth(t *testing.T) {
	a := snmpAuthApp(t)
	raw := typedCollection(t, a, "ev", `{"allowed_cidrs":["192.0.2.0/24"],
		"credentials":{"sw":{"version":"2c","community":{"$secret":{"value":"switch-word"}}},"fw":{"version":"2c","community_env":"X"}},
		"targets":[{"address":"192.0.2.2","kind":"firewall","role":"firewall","credential":"fw","capabilities":["ifmib"]}],
		"discovery":{"ranges":["192.0.2.31-34"],"credential":"sw"}}`)
	_, byWS := a.exporterAuths(map[string]wsconfig.Managed{"ev": {Collection: raw}})
	if s := byWS["ev"]; s.forAddress("192.0.2.2", true) != "" || s.forAddress("192.0.2.12", true) != "" || s.forAddress("192.0.2.31", false) != "ev/sw" {
		t.Fatalf("%+v", s)
	}
}

func TestExporterAuthFile(t *testing.T) {
	reloads, status := 0, http.StatusInternalServerError
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/-/reload" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		reloads++
		w.WriteHeader(status)
	}))
	defer srv.Close()
	dir := t.TempDir()
	f := newExporterAuthFile(dir, strings.TrimPrefix(srv.URL, "http://"))
	ctx := context.Background()

	// Nothing typed: no file, and the exporter is left alone.
	if err := f.apply(ctx, map[string]exporterAuth{}); err != nil || reloads != 0 {
		t.Fatalf("err=%v reloads=%d", err, reloads)
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Fatalf("no file expected: %v", err)
	}
	auths := map[string]exporterAuth{"ev/sw": {Community: `a"b: c`, Version: 2}}
	if err := f.apply(ctx, auths); err == nil || strings.Contains(err.Error(), "a\"b") {
		t.Fatalf("a refused reload is reported, without the community: %v", err)
	}
	if f.known["ev/sw"] {
		t.Fatal("no target may name an auth the exporter refused")
	}
	// Only this service restarted: the exporter still has the old ones.
	if g := newExporterAuthFile(dir, f.exporter); g.apply(ctx, auths) == nil || g.known["ev/sw"] || g.holds(auths) {
		t.Fatal("a file the exporter never confirmed is not trusted after a restart")
	}
	reloads = 1
	status = http.StatusOK
	for range 3 { // tried again until it took, then left alone
		if err := f.apply(ctx, auths); err != nil {
			t.Fatal(err)
		}
	}
	if reloads != 2 || !f.known["ev/sw"] {
		t.Fatalf("reloads = %d, want 2; known %v", reloads, f.known)
	}
	// Restarted with a confirmed file, the exporter has it by itself.
	status = http.StatusInternalServerError
	if g := newExporterAuthFile(dir, f.exporter); g.apply(ctx, auths) == nil || !g.known["ev/sw"] || !g.holds(auths) {
		t.Fatal("the auths of a confirmed file are known after a restart")
	}
	reloads, status = 2, http.StatusOK
	st, err := os.Stat(f.path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	raw, _ := os.ReadFile(f.path)
	var got struct {
		Auths map[string]exporterAuth `json:"auths"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Auths["ev/sw"].Community != `a"b: c` {
		t.Fatalf("%v", err)
	}
	// A change that failed and is undone is written and loaded again.
	status = http.StatusInternalServerError
	if err := f.apply(ctx, map[string]exporterAuth{"ev/sw": {Community: "other", Version: 2}}); err == nil {
		t.Fatal("refused reload not reported")
	}
	status = http.StatusOK
	if err := f.apply(ctx, auths); err != nil || !f.holds(auths) {
		t.Fatalf("undone change: %v", err)
	}
	if back, _ := os.ReadFile(f.path); !bytes.Equal(back, raw) || reloads != 4 {
		t.Fatalf("reloads=%d %s", reloads, back)
	}
	// Taken back: the file stays, empty, so the exporter forgets it.
	if err := f.apply(ctx, map[string]exporterAuth{}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(f.path); strings.Contains(string(raw), "ev/sw") || reloads != 5 {
		t.Fatalf("reloads=%d %s", reloads, raw)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "snmp", "*"))
	hidden, _ := filepath.Glob(filepath.Join(dir, "snmp", ".auth-*"))
	if len(left) != 1 || len(hidden) != 0 {
		t.Fatalf("left behind: %v %v", left, hidden)
	}
}
