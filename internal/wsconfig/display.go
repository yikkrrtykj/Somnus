package wsconfig

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// RC.4 H: the display fast path. Team names, the screens' team order and
// the screen language are display metadata (Level display, see LevelOf).
// They are applied through the same transaction as every other change —
// authorisation, expected revision, draft, pre-flight, idempotent Apply,
// revision, audit and operation — composed on the server so an operator
// does not run the multi-step flow by hand. The candidate is built here
// from the active revision with only these fields replaced, and the
// server's own diff classification must say "display": a client can never
// reach a collection, identity, alert or security field through it.

// DisplayChange is a display-only change. A nil field is unchanged;
// TeamNames replaces the whole map (the client sends the merged map, so a
// bulk import that names some teams keeps the others).
type DisplayChange struct {
	ExpectedRevision int                `json:"expected_revision"`
	RequestKey       string             `json:"request_key"`
	TeamNames        *map[string]string `json:"team_names,omitempty"`
	StageGroups      *[][]int           `json:"stage_groups,omitempty"`
	// TeamSize: players per team (0: the layout's default; Issue #224).
	TeamSize *int    `json:"team_size,omitempty"`
	Language *string `json:"language,omitempty"`
}

// DisplayResult is the outcome: the operation (nil when nothing changed),
// whether it repeats an earlier request, and the pre-flight it passed.
type DisplayResult struct {
	Level     string           `json:"level"`
	Changes   int              `json:"changes"`
	Operation *Operation       `json:"operation"`
	Repeated  bool             `json:"repeated"`
	Preflight *PreflightRecord `json:"preflight,omitempty"`
}

// ReasonNotDisplayChange: the change touches more than display fields.
const ReasonNotDisplayChange = "not_display_change"

// ApplyDisplay applies a display-only change (RC.4 H2/H3).
func (s *Service) ApplyDisplay(ctx context.Context, g Guard, ws string, req DisplayChange) (DisplayResult, error) {
	if len(req.RequestKey) < 8 || len(req.RequestKey) > 128 {
		return DisplayResult{}, apperr.New(apperr.CodeBadRequest, "request_key must be 8-128 characters")
	}
	if req.TeamNames == nil && req.StageGroups == nil && req.Language == nil && req.TeamSize == nil {
		return DisplayResult{}, apperr.New(apperr.CodeBadRequest, "nothing to change")
	}
	// A repeated request returns its recorded operation (authorised).
	if op, ok, err := s.opByKey(ctx, g, ws, req.RequestKey); err != nil || ok {
		if err != nil {
			return DisplayResult{}, err
		}
		return DisplayResult{Level: LevelDisplay, Operation: &op, Repeated: true}, nil
	}
	base, rev, err := s.Active(ctx, ws)
	if err != nil {
		return DisplayResult{}, err
	}
	if rev.Revision != req.ExpectedRevision {
		return DisplayResult{}, apperr.Reasoned(apperr.CodeConflict, ReasonRevisionConflict, "configuration revision changed",
			map[string]any{"expected": req.ExpectedRevision, "current": rev.Revision})
	}
	cand, err := cloneAggregate(base)
	if err != nil {
		return DisplayResult{}, err
	}
	if req.TeamNames != nil {
		cand.Bigscreen.TeamNames = nil
		if len(*req.TeamNames) > 0 {
			cand.Bigscreen.TeamNames = *req.TeamNames
		}
	}
	if req.Language != nil {
		cand.Bigscreen.Language = *req.Language
	}
	if req.StageGroups != nil {
		cand.Bigscreen.StageGroups = *req.StageGroups
		// D-R03: the seat runtime draws the same stage order.
		order := []int{}
		for _, r := range *req.StageGroups {
			order = append(order, r...)
		}
		o, _ := json.Marshal(order)
		if cand.Monitor, err = withPlayersField(cand.Monitor, "team_order", o); err != nil {
			return DisplayResult{}, err
		}
	}
	if req.TeamSize != nil {
		cand.Bigscreen.TeamSize = *req.TeamSize
		// D-R03: the seat runtime groups the same players per team.
		var v json.RawMessage
		if *req.TeamSize != 0 {
			v, _ = json.Marshal(*req.TeamSize)
		}
		if cand.Monitor, err = withPlayersField(cand.Monitor, "team_size", v); err != nil {
			return DisplayResult{}, err
		}
	}
	diff, err := Compute(base, cand)
	if err != nil {
		return DisplayResult{}, err
	}
	res := DisplayResult{Level: LevelOf(diff), Changes: diff.Total}
	if diff.Total == 0 {
		return res, nil
	}
	if res.Level != LevelDisplay {
		return DisplayResult{}, apperr.Reasoned(apperr.CodeBadRequest, ReasonNotDisplayChange, "the change is not display-only", map[string]any{"sections": diff.Sections})
	}
	op, repeated, pf, err := s.composeApply(ctx, g, ws, cand, rev.Revision, req.RequestKey)
	if err != nil {
		return DisplayResult{}, err
	}
	res.Operation, res.Repeated, res.Preflight = &op, repeated, &pf
	return res, nil
}

// composeApply saves cand as a draft on baseRevision, runs the pre-flight
// and applies it; the draft is deleted when the pre-flight or the apply
// fails, so a composed change leaves nothing behind.
func (s *Service) composeApply(ctx context.Context, g Guard, ws string, cand Aggregate, baseRevision int, requestKey string) (Operation, bool, PreflightRecord, error) {
	body, err := Encode(cand)
	if err != nil {
		return Operation{}, false, PreflightRecord{}, err
	}
	d, err := s.SaveDraft(ctx, g, ws, SaveDraftRequest{BaseRevision: baseRevision, Body: body})
	if err != nil {
		return Operation{}, false, PreflightRecord{}, err
	}
	pf, err := s.RunPreflight(ctx, g, ws, d.ID)
	if err != nil || !pf.OK {
		_ = s.DeleteDraft(ctx, g, ws, d.ID)
		if err != nil {
			return Operation{}, false, PreflightRecord{}, err
		}
		return Operation{}, false, PreflightRecord{}, apperr.Reasoned(apperr.CodeConflict, ReasonPreflightFailed, "the pre-flight did not pass", map[string]any{"checks": failedChecks(pf)})
	}
	op, repeated, err := s.Apply(ctx, g, ws, ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: baseRevision, RequestKey: requestKey})
	if err != nil {
		_ = s.DeleteDraft(ctx, g, ws, d.ID)
		return Operation{}, false, PreflightRecord{}, err
	}
	return op, repeated, pf, nil
}

func failedChecks(pf PreflightRecord) []map[string]any {
	out := []map[string]any{}
	for _, c := range pf.Checks {
		if c.Status == CheckFail {
			out = append(out, map[string]any{"id": c.ID, "reason": c.Reason, "params": c.Params})
		}
	}
	return out
}

// opByKey returns the operation recorded under request key (authorised in
// a write transaction like Apply).
func (s *Service) opByKey(ctx context.Context, g Guard, ws, key string) (Operation, bool, error) {
	var op Operation
	found := false
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := g.Authorize(ctx, tx, ws); err != nil {
			return err
		}
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM config_operations WHERE workspace_id=? AND request_key=?`, ws, key).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		op, err = loadOpTx(ctx, tx, ws, id)
		return err
	})
	return op, found, err
}

func cloneAggregate(a Aggregate) (Aggregate, error) {
	raw, err := Encode(a)
	if err != nil {
		return Aggregate{}, err
	}
	return DecodeStrict(raw)
}

// withPlayersField sets monitor.players.<key> to v (nil removes it) when
// the Workspace manages a players section (absent: nothing to keep in
// step).
func withPlayersField(monitor json.RawMessage, key string, v json.RawMessage) (json.RawMessage, error) {
	if len(monitor) == 0 {
		return monitor, nil
	}
	var m map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(monitor))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return nil, apperr.Wrap(apperr.CodeIntegrity, "stored monitor section is invalid", err)
	}
	praw, ok := m["players"]
	if !ok || len(praw) == 0 || string(praw) == "null" {
		return monitor, nil
	}
	var p map[string]json.RawMessage
	if err := json.Unmarshal(praw, &p); err != nil {
		return nil, apperr.Wrap(apperr.CodeIntegrity, "stored players section is invalid", err)
	}
	if v == nil {
		delete(p, key)
	} else {
		p[key] = v
	}
	pb, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	m["players"] = pb
	return json.Marshal(m)
}
