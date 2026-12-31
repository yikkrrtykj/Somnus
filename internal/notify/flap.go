package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/yikkrrtykj/somnus/internal/timefmt"
)

// An Internet line, a device or an AP that keeps dropping would send two
// cards for every drop. From the flapMin-th within flapWindow on, one card
// says that it keeps dropping, and one more tells when it has held for
// flapStable. A drop in between that does not end is told once more after
// flapStuck: a device that is gone for good must not pass for one that comes
// and goes. Every drop stays an alert of its own in the history.
const (
	flapMin    = 3
	flapWindow = 10 * time.Minute
	flapStable = 5 * time.Minute
	flapStuck  = 2 * time.Minute
)

const (
	DetailFlaps    = "flaps"     // drops in this row, this one included
	DetailFlapDown = "flap_down" // seconds without it in the drops before
)

// flappable are the classes whose drops are counted: what is pinged, and
// known to its users as one thing that comes and goes.
func flappable(class string) bool {
	return class == ClassISP || class == ClassDevice || class == ClassAP
}

// flap is the place of one drop in a row of drops.
type flap struct {
	drops int
	down  time.Duration // of the drops before this one
	// waiting is the recovery card that has not left yet: the group already
	// knows that it keeps dropping.
	waiting string
}

// flapping looks up the drops of key before the one that began now; ok is
// false while there are too few. An outage too short to be told
// (TransitionBrief) is none of them.
func flapping(ctx context.Context, tx *sql.Tx, ws, key string, now time.Time) (f flap, ok bool, err error) {
	// A recovery that is part of a summary card stays with it.
	rows, err := tx.QueryContext(ctx, `SELECT problem_since, resolved_at, detail, waiting FROM (
			SELECT e.problem_since, e.resolved_at, e.detail, e.opened_at, e.rowid AS n,
				coalesce((SELECT d.id FROM notification_deliveries d WHERE d.workspace_id=e.workspace_id AND d.event_id=e.id AND d.kind='resolved'
					AND d.state='pending' AND d.next_attempt_at IS NOT NULL AND json_extract(d.payload, '$.Burst') IS NULL), '') AS waiting
			FROM alert_events e WHERE e.workspace_id=? AND e.key=? AND e.resolution='recovered' AND e.resolved_at > ?)
		WHERE resolved_at > ? OR waiting <> '' ORDER BY opened_at DESC, n DESC`,
		ws, key, timefmt.Format(now.Add(-24*time.Hour)), timefmt.Format(now.Add(-flapWindow)))
	if err != nil {
		return f, false, err
	}
	defer rows.Close()
	f.drops = 1
	for rows.Next() {
		var since, until, detail, waiting string
		if err := rows.Scan(&since, &until, &detail, &waiting); err != nil {
			return f, false, err
		}
		d := decodeDetail(detail)
		if d[DetailBrief] != "" {
			continue
		}
		a, _ := timefmt.Parse(since)
		b, _ := timefmt.Parse(until)
		f.down += b.Sub(a)
		n, before := flapOf(d)
		if n > 0 && waiting != "" && f.drops == 1 {
			f.drops, f.down, f.waiting = n+1, f.down+before, waiting
			break
		}
		f.drops++
	}
	return f, f.drops >= flapMin, rows.Err()
}

func flapOf(d map[string]string) (drops int, down time.Duration) {
	drops, _ = strconv.Atoi(d[DetailFlaps])
	sec, _ := strconv.Atoi(d[DetailFlapDown])
	return drops, time.Duration(sec) * time.Second
}

func (f flap) detail(d map[string]string) map[string]string {
	return withDetailKey(withDetailKey(d, DetailFlaps, strconv.Itoa(f.drops)), DetailFlapDown, strconv.Itoa(int(f.down/time.Second)))
}

// foldFlap settles the cards that one row of drops needs no more: the
// recovery that did not last, and the firing card of the drop after it.
func foldFlap(ctx context.Context, tx *sql.Tx, ws, waiting, event string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='sent', last_error=?, next_attempt_at=NULL, updated_at=?
		WHERE workspace_id=? AND state='pending' AND (id=? OR event_id=? AND kind='firing')`, ErrorMerged, timefmt.Format(now), ws, waiting, event)
	return err
}

// storedFlap is the place in a row of drops that an event was stored with;
// drops is 0 when it is none of one.
func storedFlap(ctx context.Context, tx *sql.Tx, ws, event string) (flap, error) {
	var stored string
	if err := tx.QueryRowContext(ctx, `SELECT detail FROM alert_events WHERE workspace_id=? AND id=?`, ws, event).Scan(&stored); err != nil {
		return flap{}, err
	}
	n, down := flapOf(decodeDetail(stored))
	return flap{drops: n, down: down}, nil
}

// flapAgain has the recovery card that waits wait anew: an AP was away once
// more, too briefly to be told, so it has not held.
func flapAgain(ctx context.Context, tx *sql.Tx, ws, key string, now time.Time) error {
	at := timefmt.Format(now)
	_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET next_attempt_at=?, created_at=?, updated_at=?
		WHERE workspace_id=? AND kind='resolved' AND state='pending' AND next_attempt_at IS NOT NULL
			AND json_extract(payload, '$.Detail.flaps') IS NOT NULL AND json_extract(payload, '$.Burst') IS NULL
			AND event_id IN (SELECT id FROM alert_events WHERE workspace_id=? AND key=? AND resolution='recovered' AND resolved_at > ?)`,
		timefmt.Format(now.Add(flapStable)), at, at, ws, ws, key, timefmt.Format(now.Add(-24*time.Hour)))
	return err
}

// remindStuck sends one more card for every drop of a row that is still not
// over flapStuck after the group last heard of it (claimDue's transaction,
// before the summary cards are made). It takes the place of the drop's own
// card, under a new id: Feishu drops a second one of the same id.
func (s *Service) remindStuck(ctx context.Context, tx *sql.Tx, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT e.workspace_id, e.id, e.key, e.category, e.subject, e.detail, e.problem_since, d.id, d.updated_at, d.payload
		FROM alert_events e
		JOIN alert_states st ON st.workspace_id=e.workspace_id AND st.event_id=e.id AND st.phase=? AND st.unknown_since IS NULL
		JOIN notification_deliveries d ON d.workspace_id=e.workspace_id AND d.event_id=e.id AND d.kind='firing' AND d.state='sent'
		WHERE e.resolved_at IS NULL AND json_extract(e.detail, '$.flaps') IS NOT NULL AND d.updated_at <= ? AND json_extract(d.payload, '$.Still') IS NULL
		ORDER BY d.updated_at, d.rowid`, PhaseFiring, timefmt.Format(now.Add(s.BurstHold-flapStuck)))
	if err != nil {
		return err
	}
	type stuck struct {
		event, card string
		told        time.Time
		msg         Message
	}
	found := map[string][]stuck{}
	var order []string
	for rows.Next() {
		var x stuck
		var detail, since, told, payload string
		m := &x.msg
		if err := rows.Scan(&m.Workspace, &x.event, &m.key, &m.Category, &m.Subject, &detail, &since, &x.card, &told, &payload); err != nil {
			rows.Close()
			return err
		}
		var was Message
		_ = json.Unmarshal([]byte(payload), &was)
		x.told, _ = timefmt.Parse(told)
		m.Since, _ = timefmt.Parse(since)
		m.Kind, m.EventName, m.Detail, m.At, m.Still = "firing", was.EventName, decodeDetail(detail), now, true
		if found[m.Workspace] == nil {
			order = append(order, m.Workspace)
		}
		found[m.Workspace] = append(found[m.Workspace], x)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	at := timefmt.Format(now)
	for _, ws := range order {
		list := found[ws]
		// Many that failed together are told together: the first of them
		// wait for the rest.
		if len(list) >= BurstMin && now.Sub(list[0].told) < flapStuck+s.BurstHold {
			continue
		}
		for _, x := range slices.DeleteFunc(list, func(x stuck) bool { return now.Sub(x.told) < flapStuck }) {
			quiet, err := muted(ctx, tx, ws, x.event, "firing", x.msg.key, x.msg, now)
			if err != nil {
				return err
			}
			if quiet {
				continue // told when the mute ends, if it is still down
			}
			payload, err := json.Marshal(x.msg)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET id=?, state=?, attempts=0, last_error=NULL, payload=?, next_attempt_at=?, created_at=?, updated_at=?
				WHERE workspace_id=? AND id=? AND state='sent'`, newID("nd"), DeliveryPending, string(payload), at, at, at, ws, x.card); err != nil {
				return err
			}
		}
	}
	return nil
}
