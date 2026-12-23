package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// A site that had the player alert on is upgraded while players are down:
// their alerts end without a card, the cards still waiting are dropped, and
// the history still lists them.
func TestRetiredPlayerAlertsEndQuietly(t *testing.T) {
	h := burstHarness(t)
	h.svc.WorkerID = "new"
	at := timefmt.Format(t0.Add(-time.Minute))
	fp := TargetFingerprint("ws1", h.ch.Endpoint)
	card := func(id, event, kind, state string, next, lastErr any, m Message) []any {
		m.Kind, m.Workspace, m.Since, m.At = kind, "ws1", t0.Add(-time.Minute), t0
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return []any{id, event, kind, state, fp, next, lastErr, string(raw), at, at}
	}
	player := func(name string) Message {
		return Message{Category: retiredPlayerPing, Subject: name, Detail: map[string]string{DetailClass: retiredPlayerClass}}
	}
	mixed := player("T3-S1")
	mixed.Burst = &Burst{Groups: []BurstGroup{{Class: ClassDevice, Count: 1, Names: []string{"SW-1"}}, {Class: retiredPlayerClass, Count: 4, Names: []string{"T3-S1", "T3-S2"}}}}
	only := player("T4-S1")
	only.Burst = &Burst{Groups: []BurstGroup{{Class: retiredPlayerClass, Count: 5, Names: []string{"T4-S1"}}}}
	err := h.svc.Store.Write(context.Background(), func(tx *sql.Tx) error {
		for _, e := range []struct {
			id, name, phase string // phase "": resolved already
		}{{"ae-player-1", "T1-S1", "firing"}, {"ae-player-2", "T1-S2", "recovering"}, {"ae-player-3", "T3-S1", "firing"}, {"ae-player-4", "T4-S1", "firing"}, {"ae-player-5", "T5-S1", ""}} {
			var resolved, resolution any
			if e.phase == "" {
				resolved, resolution = at, "recovered"
			}
			if _, err := tx.Exec(`INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
				VALUES ('ws1', ?, ?, 'player_ping', ?, '{"class":"player"}', ?, ?, ?, ?)`, e.id, "player_ping:"+e.name, e.name, at, at, resolved, resolution); err != nil {
				return err
			}
			if e.phase == "" {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO alert_states (workspace_id, key, category, subject, phase, problem_since, ok_since, event_id, updated_at)
				VALUES ('ws1', ?, 'player_ping', ?, ?, ?, ?, ?, ?)`, "player_ping:"+e.name, e.name, e.phase, at, at, e.id, at); err != nil {
				return err
			}
		}
		for _, args := range [][]any{
			card("nd-player-1", "ae-player-1", "firing", DeliveryPending, at, nil, player("T1-S1")),
			card("nd-player-5", "ae-player-5", "resolved", DeliveryPending, at, nil, player("T5-S1")),
			card("nd-player-3", "ae-player-3", "firing", DeliveryPending, at, nil, mixed),
			card("nd-player-4", "ae-player-4", "firing", DeliveryPending, at, nil, only),
			card("nd-player-2", "ae-player-2", "firing", DeliveryPending, nil, mergedPrefix+"nd-player-3", player("T1-S2")),
		} {
			if _, err := tx.Exec(`INSERT INTO notification_deliveries (workspace_id, id, event_id, kind, channel, state, target_fingerprint, next_attempt_at, last_error, payload, created_by, created_at, updated_at)
				VALUES ('ws1', ?, ?, ?, 'feishu', ?, ?, ?, ?, ?, 'system', ?, ?)`, args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RecoverInFlight(context.Background(), t0); err != nil {
		t.Fatal(err)
	}
	// A player signal, should one ever come, is ignored; a switch still alerts.
	h.sigs = []Signal{
		{Key: "player_ping:T9-S9", Category: retiredPlayerPing, Class: retiredPlayerClass, Subject: "T9-S9", Status: StatusProblem},
		burstSig(ClassDevice, "SW-9", StatusProblem),
	}
	h.ticks(t, t0, 20)
	got := h.rec.texts()
	if len(got) != 2 {
		t.Fatalf("want the summary without players and the switch, got %q", got)
	}
	for _, c := range got {
		if strings.Contains(c, "T1-") || strings.Contains(c, "T3-") || strings.Contains(c, "T4-") || strings.Contains(c, "T5-") || strings.Contains(c, "T9-") || strings.Contains(c, "选手") {
			t.Errorf("a card names a player: %q", c)
		}
	}
	all := strings.Join(got, "\n")
	if !strings.Contains(all, "1 个目标同时离线") || !strings.Contains(all, "SW-1") || !strings.Contains(all, "SW-9") {
		t.Errorf("%q", got)
	}
	if n := h.count(t, `SELECT count(*) FROM alert_events WHERE category='player_ping' AND resolved_at IS NULL`); n != 0 {
		t.Errorf("%d player alerts still open", n)
	}
	if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state IN ('pending', 'sending')`); n != 0 {
		t.Errorf("%d cards still wait", n)
	}
	events, err := h.svc.Events(context.Background(), "ws1", 50)
	if err != nil || len(events) != 6 {
		t.Fatalf("history: %d events, %v", len(events), err)
	}
}
