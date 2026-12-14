package wsconfig_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// putRev stores revision n of ws with the given game servers (name→address,
// in order), written (and made the configured revision) at at; the
// operation that carried it is applied a minute later. putOp changes that.
func (f *fx) putRev(t *testing.T, ws string, n int, at time.Time, servers [][2]string) {
	t.Helper()
	f.putRevOp(t, ws, n, at, servers, "applied", at.Add(time.Minute))
}

// putRevOp is putRev with the operation's final state and completion
// time; state "" writes the revision without any operation.
func (f *fx) putRevOp(t *testing.T, ws string, n int, at time.Time, servers [][2]string, state string, done time.Time) {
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
	if state == "" {
		return
	}
	kind := "apply"
	if state == "recovered" {
		kind = "recovery"
	}
	id := fmt.Sprintf("op_%s_%04d", ws, n)
	if err := f.sqlExec(`INSERT INTO config_operations (workspace_id, id, request_key, request_digest, kind, from_revision, to_revision, generation, modules, state, steps, deadline_at, actor, created_at, updated_at)
		VALUES (?, ?, ?, 'd', ?, ?, ?, 1, '["infra"]', ?, '{}', ?, 'test', ?, ?)`,
		ws, id, "key_"+id, kind, n-1, n, state, timefmt.Format(at.Add(time.Hour)), timefmt.Format(at), timefmt.Format(done)); err != nil {
		t.Fatal(err)
	}
}

// RC.4 R03: an event probe's history starts when the runtime took the
// first revision of the unbroken run configuring it (the applied
// operation's completion), never when a revision was written. Reordering
// keeps the start; a new address starts when its revision was applied; an
// address handed from one server to another starts a new run; a removed
// and re-added address restarts; other Workspaces never contribute.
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
	if !got[key("198.51.100.1")].Equal(at(1)) || !got[key("198.51.100.2")].Equal(at(1)) {
		t.Fatalf("reorder moved the start (or the start is the commit, not the apply): %v", got)
	}

	f.putRev(t, "ev", 4, at(10), [][2]string{{"B", "198.51.100.2"}, {"A", "198.51.100.9"}}) // A re-addressed
	got = since()
	if !got[key("198.51.100.9")].Equal(at(11)) {
		t.Fatalf("new address must start when its revision was applied: %v", got)
	}
	if _, ok := got[key("198.51.100.1")]; ok {
		t.Fatalf("an address no longer configured is still attributed: %v", got)
	}

	f.putRev(t, "ev", 5, at(15), [][2]string{{"B", "198.51.100.9"}}) // A removed, its address given to B
	got = since()
	if !got[key("198.51.100.9")].Equal(at(16)) || len(got) != 1 {
		t.Fatalf("an address handed to another server must not carry the earlier owner's history: %v", got)
	}

	f.putRev(t, "ev", 6, at(20), [][2]string{{"B", "198.51.100.9"}, {"C", "198.51.100.1"}}) // old address re-added
	got = since()
	if !got[key("198.51.100.1")].Equal(at(21)) {
		t.Fatalf("a re-added address must not inherit its earlier run: %v", got)
	}

	// Another Workspace with the same address from earlier contributes nothing.
	if _, err := f.ws.CreateDisabled(ctx, f.auth.TrustedGuard(f.adm, auth.ActionWorkspaceCreate), workspace.CreateRequest{ID: "other", Name: "Other"}, f.now); err != nil {
		t.Fatal(err)
	}
	f.putRev(t, "other", 2, at(-60), [][2]string{{"X", "198.51.100.1"}})
	if got := since(); !got[key("198.51.100.1")].Equal(at(21)) {
		t.Fatalf("another workspace leaked into the start: %v", got)
	}
	o, _, _ := wsconfig.ProbeSince(ctx, f.st.Reader(), "other")
	if !o[key("198.51.100.1")].Equal(at(-59)) || len(o) != 1 {
		t.Fatalf("other workspace: %v", o)
	}
}

// RC.4 R03: a revision the runtime has not taken proves nothing. While an
// Apply that hands an address to another server is pending, the old
// runtime still probes it for the old owner: the new owner has no start.
// A failed Apply and its recovery (the earlier content as a new revision)
// start the run again at the recovery, so samples the failed attempt may
// have taken are never attributed. A revision written without any
// operation (no proof the runtime ever took it) starts nothing.
func TestProbeSinceRuntimeTakesEffect(t *testing.T) {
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
	a1 := "198.51.100.1"
	f.putRev(t, "ev", 2, at(0), [][2]string{{"A", a1}})

	// Pending: A's address given to B; the runtime has not taken it.
	f.putRevOp(t, "ev", 3, at(10), [][2]string{{"B", a1}}, "pending", at(10))
	if got := since(); len(got) != 0 {
		t.Fatalf("a pending revision started a run: %v", got)
	}
	// Pending with the same owner: the run that the runtime took goes on.
	f.putRevOp(t, "ev", 3, at(10), [][2]string{{"A", a1}, {"C", "198.51.100.3"}}, "", at(10))
	if err := f.sqlExec(`UPDATE config_operations SET state='pending' WHERE workspace_id='ev' AND to_revision=3`); err != nil {
		t.Fatal(err)
	}
	got := since()
	if !got[key(a1)].Equal(at(1)) {
		t.Fatalf("same owner across a pending revision: %v", got)
	}
	if _, ok := got[key("198.51.100.3")]; ok {
		t.Fatalf("a probe only in a pending revision has a start: %v", got)
	}
	if err := f.sqlExec(`UPDATE config_operations SET state='failed' WHERE workspace_id='ev' AND to_revision=3`); err != nil {
		t.Fatal(err)
	}

	// Failed Apply handing the address to B, then its recovery (A again).
	f.putRevOp(t, "ev", 4, at(20), [][2]string{{"B", a1}}, "failed", at(21))
	f.putRevOp(t, "ev", 5, at(21), [][2]string{{"A", a1}}, "recovered", at(22))
	if got := since(); !got[key(a1)].Equal(at(22)) || len(got) != 1 {
		t.Fatalf("a failed apply and its recovery must restart the run at the recovery: %v", got)
	}

	// A revision written without any operation proves nothing.
	f.putRevOp(t, "ev", 6, at(30), [][2]string{{"A", a1}, {"D", "198.51.100.4"}}, "", at(30))
	got = since()
	if _, ok := got[key("198.51.100.4")]; ok {
		t.Fatalf("a revision without an applied operation started a run: %v", got)
	}
	if !got[key(a1)].Equal(at(22)) {
		t.Fatalf("same owner across an unproven revision: %v", got)
	}
}

// RC.4 R03 through the real configuration transaction (draft, pre-flight,
// Apply, executor): the start is the applied operation's completion, not
// the revision's write; a failed Apply that hands the address to another
// server, and its automatic recovery, restart the run at the recovery.
func TestProbeSinceThroughApply(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	f.exec.Drivers["infra"] = f.drv
	f.exec.Drivers["collection"] = f.drv
	key := "infra-srv-ping|198.51.100.1"
	servers := func(name string) json.RawMessage {
		return body(t, func(m map[string]any) {
			raw, _ := json.Marshal(map[string]any{"gateways": []any{map[string]any{"name": name, "kind": "server", "address": "198.51.100.1"}}})
			m["infra"] = json.RawMessage(raw)
		})
	}
	apply := func(b json.RawMessage, rk string) wsconfig.Operation {
		t.Helper()
		d, pf := f.draftAndPreflight(t, b)
		if !pf.OK {
			t.Fatalf("pre-flight: %+v", pf.Checks)
		}
		_, rev, _ := f.svc.Active(ctx, "ev")
		op, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: rev.Revision, RequestKey: rk})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	since := func() map[string]time.Time {
		t.Helper()
		out, _, err := wsconfig.ProbeSince(ctx, f.st.Reader(), "ev")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	op := apply(servers("A"), "r03-apply-a-0001")
	written := f.now
	// Written, not yet taken by the runtime: no start.
	if got := since(); len(got) != 0 {
		t.Fatalf("an unapplied revision has a start: %v", got)
	}
	f.step(ctx, 15*time.Second, 6)
	o, err := f.svc.GetOperation(ctx, "ev", op.ID)
	if err != nil || o.State != wsconfig.OpApplied {
		t.Fatalf("apply: %+v %v", o, err)
	}
	done, _ := timefmt.Parse(o.UpdatedAt)
	got := since()
	if !got[key].Equal(done) || !done.After(written) {
		t.Fatalf("start %v, written %v, applied %v", got[key], written, done)
	}

	// The address handed to B fails in the runtime; recovery restores A.
	f.drv.loadErr = func(int) error { return errors.New("runtime rejected the plan") }
	failed := apply(servers("B"), "r03-apply-b-0001")
	f.step(ctx, time.Second, 3)
	f.drv.loadErr = nil
	f.step(ctx, 15*time.Second, 6)
	if o, _ := f.svc.GetOperation(ctx, "ev", failed.ID); o.State != wsconfig.OpFailed {
		t.Fatalf("failed apply state: %s", o.State)
	}
	rec := f.recovery(t)
	if rec.State != wsconfig.OpRecovered {
		t.Fatalf("recovery state: %s", rec.State)
	}
	recAt, _ := timefmt.Parse(rec.UpdatedAt)
	if got := since(); !got[key].Equal(recAt) {
		t.Fatalf("after a failed apply and its recovery the run must restart at the recovery (%v): %v", recAt, got)
	}
}
