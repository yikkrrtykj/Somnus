package notify

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLifecycleFenceSuppressesBeforeSend(t *testing.T) {
	h := newHarness(t, false)
	lc := LifecycleInfo{State: "active", Generation: 1}
	var lcMu sync.Mutex
	h.svc.Lifecycle = func(context.Context, string) (LifecycleInfo, error) {
		lcMu.Lock()
		defer lcMu.Unlock()
		return lc, nil
	}
	h.sigs = []Signal{sig("core", CategoryInfra, StatusProblem)}
	at := t0
	for i := 0; i < 61; i++ {
		if err := h.svc.Evaluate(context.Background(), Scope{ID: "ws1", Active: true}, at); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
	}
	// Disable & re-enable Workspace before Dispatch runs (generation bumps 1 -> 3).
	lcMu.Lock()
	lc = LifecycleInfo{State: "active", Generation: 3}
	lcMu.Unlock()

	if err := h.svc.Dispatch(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	if len(h.rec.posts) != 0 {
		t.Fatalf("stale generation delivery was sent: %d posts", len(h.rec.posts))
	}
	if h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='suppressed_lifecycle'`) != 1 {
		t.Fatal("expected suppressed_lifecycle state")
	}
	// Archived workspace also suppresses Test notifications before send.
	lcMu.Lock()
	lc = LifecycleInfo{State: "archived", Generation: 4}
	lcMu.Unlock()
	d, err := h.svc.Test(context.Background(), "ws1", "admin", at)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != DeliverySuppressedLifecycle || len(h.rec.posts) != 0 {
		t.Fatalf("archived test delivery not suppressed: %+v posts=%d", d, len(h.rec.posts))
	}
}

func TestTargetFingerprintFenceSuppressesChangedWebhook(t *testing.T) {
	h := newHarness(t, false)
	h.sigs = []Signal{sig("core", CategoryInfra, StatusProblem)}
	at := t0
	for i := 0; i < 61; i++ {
		if err := h.svc.Evaluate(context.Background(), Scope{ID: "ws1", Active: true}, at); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
	}
	// Rotate webhook before Dispatch executes.
	newEp, _ := ParseWebhook("rotated-token-9999")
	h.ch.Endpoint = newEp

	if err := h.svc.Dispatch(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	if len(h.rec.posts) != 0 {
		t.Fatalf("sent to changed webhook: %d posts", len(h.rec.posts))
	}
	if h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='suppressed_target_changed' AND last_error='target_changed'`) != 1 {
		t.Fatal("expected suppressed_target_changed state")
	}
}

func TestPostSendDBFailureAndRecoverInFlightNeverResend(t *testing.T) {
	h := newHarness(t, false)
	h.svc.WorkerID = "worker-a"
	h.svc.LeaseDuration = 30 * time.Second
	h.svc.PersistHook = func(context.Context, string, string, string) error {
		return errors.New("simulated sqlite commit error")
	}
	h.sigs = []Signal{sig("core", CategoryInfra, StatusProblem)}
	at := t0
	for i := 0; i < 61; i++ {
		if err := h.svc.Evaluate(context.Background(), Scope{ID: "ws1", Active: true}, at); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
	}
	if err := h.svc.Dispatch(context.Background(), at); err == nil || !strings.Contains(err.Error(), "simulated sqlite commit error") {
		t.Fatalf("expected persist error, got %v", err)
	}
	if len(h.rec.posts) != 1 || h.svc.Stats().PersistFailures != 1 {
		t.Fatalf("posts=%d stats=%+v", len(h.rec.posts), h.svc.Stats())
	}
	// Delivery remains claimed in 'sending' while lease holds; Dispatch before lease expiry must NOT resend.
	if h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='sending' AND claimed_by='worker-a'`) != 1 {
		t.Fatal("expected delivery to remain in sending state")
	}
	h.svc.PersistHook = nil
	if err := h.svc.Dispatch(context.Background(), at.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(h.rec.posts) != 1 {
		t.Fatalf("re-sent while lease active: %d", len(h.rec.posts))
	}

	// Simulate process restart with new WorkerID -> RecoverInFlight marks it uncertain.
	restarted := &Service{Store: h.svc.Store, Transport: h.rec, WorkerID: "worker-b", Scopes: h.svc.Scopes, Channel: h.svc.Channel}
	recovered, err := restarted.RecoverInFlight(context.Background(), at.Add(12*time.Second))
	if err != nil || recovered != 1 {
		t.Fatalf("RecoverInFlight: recovered=%d err=%v", recovered, err)
	}
	if err := restarted.Dispatch(context.Background(), at.Add(15*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(h.rec.posts) != 1 || h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='uncertain' AND last_error='interrupted_in_flight'`) != 1 {
		t.Fatalf("unexpected state after RecoverInFlight: posts=%d", len(h.rec.posts))
	}

	// Also verify lease expiry path directly on another sending row.
	if err := h.svc.Store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE notification_deliveries SET state='sending', claimed_by='worker-c', lease_until=?`,
			"2026-12-08T10:02:00.000000000Z")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Dispatch(context.Background(), at.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(h.rec.posts) != 1 || h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='uncertain'`) != 1 {
		t.Fatalf("lease expiry failed to settle uncertain without resending")
	}
}

// A delivery whose channel or lifecycle cannot be read at send time stays
// pending and is sent once the read succeeds again; it is never settled as
// "channel disabled" on a transient read failure.
func TestTransientChannelOrLifecycleReadKeepsDeliveryPending(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(h *harness, failing *bool)
	}{
		{"channel", func(h *harness, failing *bool) {
			h.svc.Channel = func(context.Context, string) (Channel, error) {
				if *failing {
					return Channel{}, errors.New("database is locked")
				}
				return h.ch, nil
			}
		}},
		{"lifecycle", func(h *harness, failing *bool) {
			h.svc.Lifecycle = func(context.Context, string) (LifecycleInfo, error) {
				if *failing {
					return LifecycleInfo{}, errors.New("database is locked")
				}
				return LifecycleInfo{State: "active", Generation: 1}, nil
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, false)
			h.sigs = []Signal{sig("core", CategoryInfra, StatusProblem)}
			failing := false
			tc.fail(h, &failing)
			at := t0
			for i := 0; i < 61; i++ {
				if err := h.svc.Evaluate(context.Background(), Scope{ID: "ws1", Active: true}, at); err != nil {
					t.Fatal(err)
				}
				at = at.Add(time.Second)
			}
			failing = true
			if err := h.svc.Dispatch(context.Background(), at); err != nil {
				t.Fatal(err)
			}
			if len(h.rec.posts) != 0 {
				t.Fatalf("sent while the read failed: %d posts", len(h.rec.posts))
			}
			if h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='pending' AND last_error IS NOT NULL AND next_attempt_at IS NOT NULL`) != 1 {
				t.Fatal("delivery should stay pending with last_error and a retry time")
			}
			failing = false
			if err := h.svc.Dispatch(context.Background(), at.Add(2*time.Second)); err != nil {
				t.Fatal(err)
			}
			if len(h.rec.posts) != 1 || h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='sent'`) != 1 {
				t.Fatalf("delivery not sent after the read recovered: posts=%d", len(h.rec.posts))
			}
		})
	}
}
