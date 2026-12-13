package wsconfig_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// An operation left unconfirmed after every recheck no longer blocks the
// Workspace: the next Apply supersedes it (Failed, superseded_unconfirmed,
// no recovery revision). While rechecks are still running it keeps
// blocking.
func TestApplySupersedesUnconfirmedOperation(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	f.drv.verify = func(int) wsconfig.Verification {
		return wsconfig.Verification{Loaded: wsconfig.StepDone, Published: wsconfig.StepDone, Sampled: wsconfig.StepPending}
	}
	d, pf := f.draftAndPreflight(t, body(t, func(m map[string]any) { m["monitor"] = json.RawMessage(monitorV1) }))
	op, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: 1, RequestKey: "req-unconf-1"})
	if err != nil {
		t.Fatal(err)
	}
	f.exec.RunDue(ctx)
	f.now = f.now.Add(wsconfig.VerifyWindow + time.Second)
	f.exec.RunDue(ctx)

	next := func(key string) (wsconfig.Operation, error) {
		d2, pf2 := f.draftAndPreflight(t, body(t, func(m map[string]any) {
			m["monitor"] = json.RawMessage(monitorV1)
			m["basics"] = map[string]any{"event_name": "fix-" + key}
		}))
		o, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d2.ID, PreflightID: pf2.ID, ExpectedRevision: 2, RequestKey: key})
		return o, err
	}
	// Still rechecking (verification_timeout, backoff scheduled): blocks.
	if _, err := next("req-unconf-2"); apperr.ReasonOf(err) != wsconfig.ReasonOperationInFlight {
		t.Fatalf("apply during rechecks: %v", err)
	}
	for i := 0; i < 5; i++ {
		f.now = f.now.Add(10 * time.Minute)
		f.exec.RunDue(ctx)
	}
	if cur, _ := f.svc.GetOperation(ctx, "ev", op.ID); cur.ErrorReason != wsconfig.ReasonVerificationUnconfirmed {
		t.Fatalf("not unconfirmed: %+v", cur)
	}

	op2, err := next("req-unconf-3")
	if err != nil {
		t.Fatalf("apply after unconfirmed operation: %v", err)
	}
	old, _ := f.svc.GetOperation(ctx, "ev", op.ID)
	if old.State != wsconfig.OpFailed || old.ErrorReason != wsconfig.ReasonSupersededUnconfirmed || old.NextCheckAt != "" {
		t.Fatalf("superseded operation: %+v", old)
	}
	if op2.State != wsconfig.OpPending || op2.ToRevision != 3 {
		t.Fatalf("new operation: %+v", op2)
	}
	if n := countRows(t, f.st, `SELECT count(*) FROM workspace_config WHERE workspace_id='ev' AND source='recovery'`); n != 0 {
		t.Fatal("superseding started a recovery")
	}
}
