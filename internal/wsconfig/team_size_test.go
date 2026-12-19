package wsconfig_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// Issue #224: the players per team are set per event (3 or 4 on the
// tournament layouts). The screens and the seat runtime must agree, like
// the team order (D-R03).
func TestPreflightTeamSize(t *testing.T) {
	f := newFx(t)
	mk := func(bsSize any, plSize any) json.RawMessage {
		return body(t, func(m map[string]any) {
			bsm := map[string]any{"layout": "tournament-6", "language": "zh-CN", "stage_groups": [][]int{}}
			if bsSize != nil {
				bsm["team_size"] = bsSize
			}
			m["bigscreen"] = bsm
			pl := map[string]any{"enabled": true, "layout": "tournament-6"}
			if plSize != nil {
				pl["team_size"] = plSize
			}
			mon := map[string]any{"targets": []any{map[string]any{"job": "infra-core-ping", "address": "192.0.2.1", "name": "core"}}, "custom": map[string]any{},
				"players": pl}
			raw, _ := json.Marshal(mon)
			m["monitor"] = json.RawMessage(raw)
		})
	}
	failed := func(pf wsconfig.PreflightRecord, reason string) bool {
		for _, c := range pf.Checks {
			if c.Status == wsconfig.CheckFail && c.Reason == reason {
				return true
			}
		}
		return false
	}
	for name, b := range map[string]json.RawMessage{
		"both default": mk(nil, nil),
		"both 4":       mk(4, 4),
		"explicit 3":   mk(3, nil),
		"3 vs default": mk(nil, 3),
	} {
		if _, pf := f.draftAndPreflight(t, b); !pf.OK {
			t.Errorf("%s: refused %+v", name, pf.Checks)
		}
	}
	for name, c := range map[string]struct {
		b      json.RawMessage
		reason string
	}{
		"screen 4, seats 3": {mk(4, nil), "players_team_size_mismatch"},
		"screen 3, seats 4": {mk(nil, 4), "players_team_size_mismatch"},
		"size not offered":  {mk(5, 5), "team_size_invalid"},
	} {
		if _, pf := f.draftAndPreflight(t, c.b); pf.OK || !failed(pf, c.reason) {
			t.Errorf("%s: want %s, got ok=%v %+v", name, c.reason, pf.OK, pf.Checks)
		}
	}
}

// The team size goes through the display fast path: bigscreen and the
// seat runtime in one revision, display level, 0 removes it again.
func TestApplyDisplayTeamSize(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	b := body(t, func(m map[string]any) {
		m["bigscreen"] = map[string]any{"layout": "tournament-6", "language": "zh-CN", "stage_groups": [][]int{}}
		mon := map[string]any{"targets": []any{map[string]any{"job": "infra-core-ping", "address": "192.0.2.1", "name": "core"}}, "custom": map[string]any{},
			"players": map[string]any{"enabled": true, "layout": "tournament-6"}}
		raw, _ := json.Marshal(mon)
		m["monitor"] = json.RawMessage(raw)
	})
	d, pf := f.draftAndPreflight(t, b)
	if !pf.OK {
		t.Fatalf("base pre-flight: %+v", pf.Checks)
	}
	if _, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: 1, RequestKey: "req-base-ts"}); err != nil {
		t.Fatal(err)
	}
	f.step(ctx, time.Second, 3)
	playersSize := func(a wsconfig.Aggregate) (int, bool) {
		var mon struct {
			Players map[string]json.RawMessage `json:"players"`
		}
		_ = json.Unmarshal(a.Monitor, &mon)
		raw, ok := mon.Players["team_size"]
		var n int
		_ = json.Unmarshal(raw, &n)
		return n, ok
	}
	_, rev, _ := f.svc.Active(ctx, "ev")
	four := 4
	res, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev.Revision, RequestKey: "req-size-4", TeamSize: &four})
	if err != nil {
		t.Fatal(err)
	}
	if res.Level != wsconfig.LevelDisplay || res.Operation == nil {
		t.Fatalf("team size: %+v", res)
	}
	a, rev2, _ := f.svc.ActiveSealed(ctx, "ev")
	if n, ok := playersSize(a); a.Bigscreen.TeamSize != 4 || !ok || n != 4 {
		t.Fatalf("not in step: bigscreen %d players %d (%v)", a.Bigscreen.TeamSize, n, ok)
	}
	f.step(ctx, time.Second, 3)
	// A size the layout does not offer is refused, nothing is written.
	five := 5
	if _, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev2.Revision, RequestKey: "req-size-5", TeamSize: &five}); apperr.ReasonOf(err) != wsconfig.ReasonPreflightFailed {
		t.Fatalf("size 5: %v", err)
	}
	// 0 goes back to the layout's default and removes the field.
	zero := 0
	if _, err := f.svc.ApplyDisplay(ctx, f.g(), "ev", wsconfig.DisplayChange{ExpectedRevision: rev2.Revision, RequestKey: "req-size-0", TeamSize: &zero}); err != nil {
		t.Fatal(err)
	}
	a, _, _ = f.svc.ActiveSealed(ctx, "ev")
	if _, ok := playersSize(a); a.Bigscreen.TeamSize != 0 || ok {
		t.Fatalf("default not restored: bigscreen %d, players field kept=%v", a.Bigscreen.TeamSize, ok)
	}
}
