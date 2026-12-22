package inventory

import (
	"context"
	"database/sql"
	"time"
)

// Retention of the rows that only grow with running time.
const (
	// linkEvidenceKeep: expired neighbour evidence is kept this long; the
	// newest of each link and source always stays.
	linkEvidenceKeep = 24 * time.Hour
	// EventMaxAge / EventRetention bound the inventory change log.
	EventMaxAge    = 90 * 24 * time.Hour
	EventRetention = 200_000
	// A prune deletes in small transactions, so collection writes get in
	// between; what is left (a database that grew for months) follows at
	// the next prune.
	pruneBatch   = 10_000
	pruneBatches = 100
)

// PruneHistory removes neighbour evidence that expired and was replaced by
// newer evidence, and change log entries past their bounds.
func (r *Repository) PruneHistory(ctx context.Context, ws string) (int64, error) {
	now := r.now()
	evidence, err := r.pruneBatched(ctx, `DELETE FROM link_evidence WHERE rowid IN (
		SELECT e.rowid FROM link_evidence e WHERE e.workspace_id=? AND e.expires_at < ? AND EXISTS (
			SELECT 1 FROM link_evidence n WHERE n.workspace_id=e.workspace_id AND n.link_id=e.link_id AND n.source=e.source AND n.observed_at > e.observed_at)
		LIMIT ?)`, ws, ts(now.Add(-linkEvidenceKeep)))
	if err != nil {
		return evidence, err
	}
	// The newest entry stays: the next sequence number follows it.
	aged, err := r.pruneBatched(ctx, `DELETE FROM inventory_events WHERE rowid IN (
		SELECT e.rowid FROM inventory_events e, (SELECT max(seq) AS last FROM inventory_events WHERE workspace_id=?1) m
		WHERE e.workspace_id=?1 AND e.seq < m.last AND e.at < ?2 ORDER BY e.seq LIMIT ?3)`, ws, ts(now.Add(-EventMaxAge)))
	if err != nil {
		return evidence + aged, err
	}
	excess, err := r.pruneBatched(ctx, `DELETE FROM inventory_events WHERE rowid IN (
		SELECT rowid FROM inventory_events WHERE workspace_id=?1 AND seq <= (SELECT max(seq) FROM inventory_events WHERE workspace_id=?1) - ?2 ORDER BY seq LIMIT ?3)`,
		ws, EventRetention)
	return evidence + aged + excess, err
}

func (r *Repository) pruneBatched(ctx context.Context, q, ws string, bound any) (int64, error) {
	var total int64
	for range pruneBatches {
		var n int64
		err := r.store.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, q, ws, bound, pruneBatch)
			if err != nil {
				return err
			}
			n, err = res.RowsAffected()
			return err
		})
		total += n
		if err != nil || n < pruneBatch {
			return total, err
		}
	}
	return total, nil
}
