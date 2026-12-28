package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// An Internet line that keeps dropping would send two cards for every drop.
// From the flapMin-th within flapWindow on, one card says that it keeps
// dropping, and one more tells when it has held for flapStable. Every drop
// stays an alert of its own in the history.
const (
	flapMin    = 3
	flapWindow = 10 * time.Minute
	flapStable = 5 * time.Minute
)

const (
	DetailFlaps    = "flaps"     // drops in this row, this one included
	DetailFlapDown = "flap_down" // seconds without the line in the drops before
)

// flap is the place of one drop in a row of drops.
type flap struct {
	drops int
	down  time.Duration // of the drops before this one
	// waiting is the recovery card that has not left yet: the group already
	// knows that the line keeps dropping.
	waiting string
}

// flapping looks up the drops of the line key before the one that began
// now; ok is false while there are too few.
func flapping(ctx context.Context, tx *sql.Tx, ws, key string, now time.Time) (f flap, ok bool, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT e.problem_since, e.resolved_at, e.detail,
			coalesce((SELECT d.id FROM notification_deliveries d WHERE d.workspace_id=e.workspace_id AND d.event_id=e.id AND d.kind='resolved' AND d.state='pending'), '')
		FROM alert_events e WHERE e.workspace_id=? AND e.key=? AND e.resolution='recovered' AND e.resolved_at > ? ORDER BY e.opened_at DESC, e.rowid DESC`,
		ws, key, timefmt.Format(now.Add(-flapWindow)))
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
		a, _ := timefmt.Parse(since)
		b, _ := timefmt.Parse(until)
		f.down += b.Sub(a)
		n, before := flapOf(decodeDetail(detail))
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

// flapEnd is the detail of the card that says that a line holds again, when
// the event was one of a row of drops.
func flapEnd(ctx context.Context, tx *sql.Tx, ws, event string, d map[string]string, last time.Duration) (map[string]string, bool, error) {
	var stored string
	if err := tx.QueryRowContext(ctx, `SELECT detail FROM alert_events WHERE workspace_id=? AND id=?`, ws, event).Scan(&stored); err != nil {
		return d, false, err
	}
	var was map[string]string
	_ = json.Unmarshal([]byte(stored), &was)
	n, down := flapOf(was)
	if n == 0 {
		return d, false, nil
	}
	return flap{drops: n, down: down + last}.detail(d), true, nil
}
