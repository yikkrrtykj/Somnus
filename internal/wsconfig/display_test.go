package wsconfig_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// RC.4 H: the display fast path goes through the whole transaction
// (revision, pre-flight, idempotent apply, audit) and reloads no runtime
// for team names; an order change reloads the seat runtime only; anything
// that is not display is refused; secrets and other sections are kept.
func TestApplyDisplay(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	// Base: a players section on tournament-6 with a secret elsewhere.
	b := body(t, func(m map[string]any) {
		m["bigscreen"] = map[string]any{"layout": "tournament-6", "language": "zh-CN", "stage_groups": [][]int{}}
		mon := map[string]any{"targets": []any{map[string]any{"job": "infra-core-ping", "address": "192.0.2.1", "name": "core"}}, "custom": map[string]any{},
			"players": map[string]any{"enabled": true, "layout": "tournament-6"}}
		raw, _ := json.Marshal(mon)
		m["monitor"] = json.RawMessage(raw)
		m["integrations"].(map[string]any)["librenms"] = map[string]any{"enabled": true, "url": "https://nms.example", "token": map[string]any{"$secret": map[string]any{"value": "tok-PLAINTEXT-9"}}}
	})
	d, pf := f.draftAndPreflight(t, b)
	if !pf.OK {
		t.Fatalf("base pre-flight: %+v", pf.Checks)
	}
	if _, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: 1, RequestKey: "req-base-1"}); err != nil {
		t.Fatal(err)
	}
	f.step(ctx, time.Second, 3)
	_, rev, _ := f.svc.Active(ctx, "ev")
	sealedBefore := func() string {
		var s string
		_ = f.st.Reader().QueryRow(`SELECT body FROM workspace_config WHERE workspace_id='ev' AND revision=?`, rev.Revision).Scan(&s)
		return s
	}()

	names := map[string]string{"1": "雷霆", "4": "Ωmega"}
	res, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev.Revision, RequestKey: "req-names-1", TeamNames: &names})
	if err != nil {
		t.Fatal(err)
	}
	if res.Level != wsconfig.LevelDisplay || res.Operation == nil || len(res.Operation.Modules) != 1 || res.Operation.Modules[0] != "projection" || res.Preflight == nil || res.Preflight.Impact.Level != wsconfig.LevelDisplay {
		t.Fatalf("team names: %+v", res)
	}
	a, rev2, _ := f.svc.ActiveSealed(ctx, "ev")
	if rev2.Revision != rev.Revision+1 || a.Bigscreen.TeamNames["4"] != "Ωmega" {
		t.Fatalf("not applied: rev %d %v", rev2.Revision, a.Bigscreen.TeamNames)
	}
	// Everything else, the sealed secret included, is unchanged.
	var after string
	_ = f.st.Reader().QueryRow(`SELECT body FROM workspace_config WHERE workspace_id='ev' AND revision=?`, rev2.Revision).Scan(&after)
	if strings.Contains(after, "PLAINTEXT") || !strings.Contains(after, `"kid":"k1"`) || !strings.Contains(sealedBefore, `"kid":"k1"`) {
		t.Fatalf("secret not kept sealed: %s", after)
	}
	var bm, am map[string]json.RawMessage
	_ = json.Unmarshal([]byte(sealedBefore), &bm)
	_ = json.Unmarshal([]byte(after), &am)
	for k := range bm {
		if k != "bigscreen" && string(bm[k]) != string(am[k]) {
			t.Fatalf("section %s changed by a display change", k)
		}
	}
	// The same request again returns the recorded operation.
	again, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev.Revision, RequestKey: "req-names-1", TeamNames: &names})
	if err != nil || !again.Repeated || again.Operation.ID != res.Operation.ID {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	f.step(ctx, time.Second, 3)
	// A stale base revision is a conflict; nothing is written.
	if _, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev.Revision, RequestKey: "req-names-2", TeamNames: &names}); apperr.ReasonOf(err) != wsconfig.ReasonRevisionConflict {
		t.Fatalf("stale revision: %v", err)
	}
	// An invalid name fails the pre-flight: no revision, no draft left.
	bad := map[string]string{"2": "=cmd|' /C calc'!A0"}
	if _, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev2.Revision, RequestKey: "req-names-3", TeamNames: &bad}); apperr.ReasonOf(err) != wsconfig.ReasonPreflightFailed {
		t.Fatalf("formula name: %v", err)
	}
	if _, r, _ := f.svc.Active(ctx, "ev"); r.Revision != rev2.Revision || countRows(t, f.st, `SELECT count(*) FROM config_drafts WHERE workspace_id='ev'`) != 0 {
		t.Fatalf("a refused change wrote: rev %d", r.Revision)
	}
	// The stage order: bigscreen and the seat runtime in one revision; the
	// seat runtime is the only module reloaded.
	rows := [][]int{{6, 5, 4}, {3, 2, 1}}
	res, err = f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev2.Revision, RequestKey: "req-order-1", StageGroups: &rows})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Operation.Modules, []string{"players", "projection"}) || res.Level != wsconfig.LevelDisplay {
		t.Fatalf("order modules: %+v", res.Operation.Modules)
	}
	a, _, _ = f.svc.ActiveSealed(ctx, "ev")
	var mon struct {
		Players struct {
			TeamOrder []int `json:"team_order"`
		} `json:"players"`
	}
	_ = json.Unmarshal(a.Monitor, &mon)
	if !slices.Equal(mon.Players.TeamOrder, []int{6, 5, 4, 3, 2, 1}) || a.Bigscreen.TeamNames["1"] != "雷霆" {
		t.Fatalf("order not in step: %v names %v", mon.Players.TeamOrder, a.Bigscreen.TeamNames)
	}
	f.step(ctx, time.Second, 3)
	// Rows of another layout are refused by the pre-flight (D-R03).
	wrong := [][]int{{1, 2}}
	_, rev3, _ := f.svc.Active(ctx, "ev")
	if _, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev3.Revision, RequestKey: "req-order-2", StageGroups: &wrong}); apperr.ReasonOf(err) != wsconfig.ReasonPreflightFailed {
		t.Fatalf("wrong rows: %v", err)
	}
	// Nothing to change: no operation.
	if r, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev3.Revision, RequestKey: "req-order-3", StageGroups: &rows}); err != nil || r.Operation != nil || r.Changes != 0 {
		t.Fatalf("no-op: %+v %v", r, err)
	}
}

// TestLevelOf (RC.4 H2): the server classifies the field diff; a runtime
// field next to a display field makes the whole change runtime.
func TestLevelOf(t *testing.T) {
	base := wsconfig.Default()
	mk := func(f func(a *wsconfig.Aggregate)) wsconfig.Diff {
		c := wsconfig.Default()
		f(&c)
		d, err := wsconfig.Compute(base, c)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if l := wsconfig.LevelOf(mk(func(a *wsconfig.Aggregate) {
		a.Bigscreen.TeamNames = map[string]string{"1": "A"}
		a.Basics.EventName = "x"
	})); l != wsconfig.LevelDisplay {
		t.Fatalf("names: %s", l)
	}
	if l := wsconfig.LevelOf(mk(func(a *wsconfig.Aggregate) {
		a.Monitor = json.RawMessage(`{"players":{"team_order":[2,1]}}`)
	})); l != wsconfig.LevelRuntime {
		// Adding a monitor section is not an order change of an existing one.
		t.Fatalf("added players section: %s", l)
	}
	for name, f := range map[string]func(a *wsconfig.Aggregate){
		"basics+infra": func(a *wsconfig.Aggregate) { a.Basics.EventName = "x"; a.Infra = json.RawMessage(`{"gateways":[]}`) },
		"remote_ob":    func(a *wsconfig.Aggregate) { a.RemoteOB.Enabled = true },
		"monitor":      func(a *wsconfig.Aggregate) { a.Monitor = json.RawMessage(`{"targets":[]}`) },
	} {
		if l := wsconfig.LevelOf(mk(f)); l != wsconfig.LevelRuntime {
			t.Fatalf("%s classified %s", name, l)
		}
	}
}
