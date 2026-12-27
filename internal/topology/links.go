package topology

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// LinkChange is a link that came, went, or ran out of evidence, as the change
// log has it: At is when the monitor found out.
type LinkChange struct {
	At    string
	Op    string // added, removed or expired
	A, B  End
	AName string
	BName string
}

// Operations of a LinkChange.
const (
	LinkAdded   = "added"
	LinkRemoved = "removed"
	LinkExpired = "expired"
)

// LinkChanges reads the links that changed in [from, to], the newest first and
// at most limit; more tells that there were others.
func LinkChanges(ctx context.Context, db *storage.Store, ws string, from, to time.Time, limit int) (out []LinkChange, more bool, err error) {
	err = db.Read(ctx, func(tx *sql.Tx) error {
		out, more = nil, false
		start := timefmt.Format(from)
		g, seq, _, _, err := replay(ctx, tx, ws, start)
		if apperr.Is(err, apperr.CodeNotFound) {
			// The log begins later: its first checkpoint is no change.
			var first string
			err := tx.QueryRowContext(ctx, `SELECT at FROM topology_checkpoints WHERE workspace_id=? AND at <= ? ORDER BY seq LIMIT 1`, ws, timefmt.Format(to)).Scan(&first)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			g, seq, _, _, err = replay(ctx, tx, ws, first)
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT seq, at, op, object_id, body FROM topology_changes WHERE workspace_id=? AND seq > ? AND at <= ? ORDER BY seq`, ws, seq, timefmt.Format(to))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Change
			var body string
			if err := rows.Scan(&c.Seq, &c.At, &c.Op, &c.Object, &body); err != nil {
				return err
			}
			c.Body = []byte(body)
			old, had := g.Edges[c.Object]
			add := func(op string, e Edge) {
				out = append(out, LinkChange{At: c.At, Op: op, A: e.A, B: e.B, AName: g.Nodes[e.A.Device].Name, BName: g.Nodes[e.B.Device].Name})
			}
			if c.Op == OpEdgeRemove && had {
				add(LinkRemoved, old)
			}
			if c.Op == OpEdgeUpsert {
				var e Edge
				if err := json.Unmarshal(c.Body, &e); err != nil {
					return err
				}
				switch {
				case !had || had && old.Validity == EvidenceExpired && e.Validity == EvidenceValid:
					add(LinkAdded, e)
				case old.Validity == EvidenceValid && e.Validity == EvidenceExpired:
					add(LinkExpired, e)
				}
			}
			if err := Apply(g, c); err != nil {
				return err
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, false, err
	}
	slices.Reverse(out)
	if more = len(out) > limit; more {
		out = out[:limit]
	}
	return out, more, nil
}
