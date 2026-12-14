package wsconfig_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// putRev stores revision n of ws with the given game servers (name→address,
// in order) and activates it at at.
func (f *fx) putRev(t *testing.T, ws string, n int, at time.Time, servers [][2]string) {
	t.Helper()
	gws := []any{}
	for _, s := range servers {
		gws = append(gws, map[string]any{"name": s[0], "kind": "server", "address": s[1]})
	}
	b := body(t, func(m map[string]any) {
		raw, _ := json.Marshal(map[string]any{"gateways": gws})
		m["infra"] = json.RawMessage(raw)
	})
	if err := f.sqlExec(`INSERT OR REPLACE INTO workspace_config (workspace_id, revision, schema_version, body, source, actor, created_at) VALUES (?, ?, ?, ?, 'test', 'test', ?)`,
		ws, n, wsconfig.SchemaVersion, string(b), timefmt.Format(at)); err != nil {
		t.Fatal(err)
	}
	if err := f.sqlExec(`UPDATE workspaces SET config_revision = ? WHERE id = ?`, n, ws); err != nil {
		t.Fatal(err)
	}
}

// RC.4 R03: an event probe's history starts when the unbroken run of
// revisions configuring it began. Reordering keeps the start; a new
// address starts at its revision; an address handed from one server to
// another starts a new run (the earlier owner's samples are not the new
// owner's); a removed and re-added address restarts; other
// Workspaces never contribute.
func TestProbeSince(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	t0 := f.now
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	key := func(a string) string { return "infra-srv-ping|" + a }
	since := func() map[string]time.Time {
		t.Helper()
		out, _, err := wsconfig.ProbeSince(ctx, f.st.Reader(), "ev")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	f.putRev(t, "ev", 2, at(0), [][2]string{{"A", "198.51.100.1"}, {"B", "198.51.100.2"}})
	f.putRev(t, "ev", 3, at(5), [][2]string{{"B", "198.51.100.2"}, {"A", "198.51.100.1"}}) // reorder
	got := since()
	if !got[key("198.51.100.1")].Equal(at(0)) || !got[key("198.51.100.2")].Equal(at(0)) {
		t.Fatalf("reorder moved the start: %v", got)
	}

	f.putRev(t, "ev", 4, at(10), [][2]string{{"B", "198.51.100.2"}, {"A", "198.51.100.9"}}) // A re-addressed
	got = since()
	if !got[key("198.51.100.9")].Equal(at(10)) {
		t.Fatalf("new address must start at its revision: %v", got)
	}
	if _, ok := got[key("198.51.100.1")]; ok {
		t.Fatalf("an address no longer configured is still attributed: %v", got)
	}

	f.putRev(t, "ev", 5, at(15), [][2]string{{"B", "198.51.100.9"}}) // A removed, its address given to B
	got = since()
	if !got[key("198.51.100.9")].Equal(at(15)) || len(got) != 1 {
		t.Fatalf("an address handed to another server must not carry the earlier owner's history: %v", got)
	}

	f.putRev(t, "ev", 6, at(20), [][2]string{{"B", "198.51.100.9"}, {"C", "198.51.100.1"}}) // old address re-added
	got = since()
	if !got[key("198.51.100.1")].Equal(at(20)) {
		t.Fatalf("a re-added address must not inherit its earlier run: %v", got)
	}

	// Another Workspace with the same address from earlier contributes nothing.
	if _, err := f.ws.CreateDisabled(ctx, f.auth.TrustedGuard(f.adm, auth.ActionWorkspaceCreate), workspace.CreateRequest{ID: "other", Name: "Other"}, f.now); err != nil {
		t.Fatal(err)
	}
	f.putRev(t, "other", 2, at(-60), [][2]string{{"X", "198.51.100.1"}})
	if got := since(); !got[key("198.51.100.1")].Equal(at(20)) {
		t.Fatalf("another workspace leaked into the start: %v", got)
	}
	o, _, _ := wsconfig.ProbeSince(ctx, f.st.Reader(), "other")
	if !o[key("198.51.100.1")].Equal(at(-60)) || len(o) != 1 {
		t.Fatalf("other workspace: %v", o)
	}
}
