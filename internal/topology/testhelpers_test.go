package topology

import (
	"context"
	"database/sql"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Helpers only the tests use.

// MaxChangesPage bounds one page of the change log.
const MaxChangesPage = 500

// Changes pages the change log after seq.
func (r *Recorder) Changes(ctx context.Context, ws string, after int64) ([]Change, bool, error) {
	var out []Change
	err := r.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT seq, at, op, object_id, body FROM topology_changes WHERE workspace_id=? AND seq > ? ORDER BY seq LIMIT ?`,
			ws, after, MaxChangesPage+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Change
			var b string
			if err := rows.Scan(&c.Seq, &c.At, &c.Op, &c.Object, &b); err != nil {
				return err
			}
			c.Body = []byte(b)
			out = append(out, c)
		}
		return rows.Err()
	})
	more := len(out) > MaxChangesPage
	if more {
		out = out[:MaxChangesPage]
	}
	return out, more, err
}

// At replays the graph of ws at t (bounded by retention).
func (r *Recorder) At(ctx context.Context, ws string, t time.Time) (Graph, int64, error) {
	var g Graph
	var seq int64
	err := r.Store.Read(ctx, func(tx *sql.Tx) error {
		var err error
		g, seq, _, _, err = replay(ctx, tx, ws, timefmt.Format(t))
		return err
	})
	return g, seq, err
}

// Record logs the difference between the last recorded graph and g. The
// sequence is fenced against the database: if another writer moved it
// (never expected: one instance owns the database) the state is reloaded
// and the call is retried once. Nothing is written for an inactive
// Workspace.
func (r *Recorder) Record(ctx context.Context, ws string, g Graph, now time.Time) (Result, error) {
	return r.RecordFenced(ctx, ws, g, now, nil)
}

// Overlays counts overlay-only republications.
func (r *Runtime) Overlays() int64 { return r.overlays.Load() }
