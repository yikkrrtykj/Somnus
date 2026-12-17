package v1import

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
)

// ScrubbedRun is one stored import run whose retained values held
// credential-looking data that was removed.
type ScrubbedRun struct {
	Workspace string
	Run       string
	Removed   int // credential-looking keys and URL user:password parts removed
}

// ScrubStored removes credential-looking data from the retained values
// (deferred_values) and the converted controller URL (conversion.
// unpoller_url, its user:password part) of every stored import report. Runs imported before
// BuildPlan scrubbed retained lists and opaque maps (#184) may still carry
// a secret nested in isp.links[] or event.team_orders; new runs are already
// clean, so a second call changes nothing. Only those two values are
// rewritten; the rest of each report (review links, conversion) stays as
// stored.
//
// The rewrite runs with secure_delete on and is followed by a TRUNCATE
// checkpoint, so the old row content does not stay behind in free pages or
// the WAL. audit, when set, is called inside the same transaction for every
// changed run. Backups and archives written earlier are not touched.
func ScrubStored(ctx context.Context, store *storage.Store, audit func(ctx context.Context, tx *sql.Tx, r ScrubbedRun) error) ([]ScrubbedRun, error) {
	var out []ScrubbedRun
	err := store.Write(ctx, func(tx *sql.Tx) (err error) {
		out = nil
		var prior int
		if err := tx.QueryRowContext(ctx, `PRAGMA secure_delete`).Scan(&prior); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA secure_delete=1`); err != nil {
			return err
		}
		defer func() {
			if _, rerr := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA secure_delete=%d`, prior)); err == nil {
				err = rerr
			}
		}()
		if out, err = scrubStoredTx(ctx, tx); err != nil {
			return err
		}
		if audit != nil {
			for _, r := range out {
				if err := audit(ctx, tx, r); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil || len(out) == 0 {
		return out, err
	}
	res, err := store.Checkpoint(ctx, "TRUNCATE")
	if err == nil && res.Busy {
		err = fmt.Errorf("import secret scrub: WAL checkpoint busy; old content stays in the WAL until the next checkpoint")
	}
	return out, err
}

func scrubStoredTx(ctx context.Context, tx *sql.Tx) ([]ScrubbedRun, error) {
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id, id,
		CASE json_type(report, '$.deferred_values') WHEN 'object' THEN json_extract(report, '$.deferred_values') END,
		CASE json_type(report, '$.conversion.unpoller_url') WHEN 'text' THEN json_extract(report, '$.conversion.unpoller_url') END
		FROM import_runs ORDER BY workspace_id, id`)
	if err != nil {
		return nil, err
	}
	type update struct {
		run      ScrubbedRun
		deferred []byte // nil: unchanged
		url      *string
	}
	var updates []update
	for rows.Next() {
		var ws, id string
		var rawDeferred, rawURL sql.NullString
		if err := rows.Scan(&ws, &id, &rawDeferred, &rawURL); err != nil {
			rows.Close()
			return nil, err
		}
		u := update{run: ScrubbedRun{Workspace: ws, Run: id}}
		if rawDeferred.Valid {
			dec := json.NewDecoder(strings.NewReader(rawDeferred.String))
			dec.UseNumber()
			var deferred any
			if err := dec.Decode(&deferred); err != nil {
				rows.Close()
				return nil, fmt.Errorf("import run %s/%s: stored deferred values are invalid: %w", ws, id, err)
			}
			if clean, removed := scrubCount(deferred); removed > 0 {
				if u.deferred, err = json.Marshal(clean); err != nil {
					rows.Close()
					return nil, err
				}
				u.run.Removed += removed
			}
		}
		if rawURL.Valid {
			if clean := stripUserinfo(rawURL.String); clean != rawURL.String {
				u.url = &clean
				u.run.Removed++
			}
		}
		if u.run.Removed > 0 {
			updates = append(updates, u)
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ScrubbedRun, 0, len(updates))
	for _, u := range updates {
		if u.deferred != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE import_runs SET report=json_set(report, '$.deferred_values', json(?)) WHERE workspace_id=? AND id=?`,
				string(u.deferred), u.run.Workspace, u.run.Run); err != nil {
				return nil, err
			}
		}
		if u.url != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE import_runs SET report=json_set(report, '$.conversion.unpoller_url', ?) WHERE workspace_id=? AND id=?`,
				*u.url, u.run.Workspace, u.run.Run); err != nil {
				return nil, err
			}
		}
		out = append(out, u.run)
	}
	return out, nil
}

// scrubCount is scrubSensitive that also counts what it removed.
func scrubCount(v any) (any, int) {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		n := 0
		for k, child := range t {
			if logging.IsSensitiveKey(k) {
				n++
				continue
			}
			c, m := scrubCount(child)
			out[k] = c
			n += m
		}
		return out, n
	case []any:
		out := make([]any, len(t))
		n := 0
		for i, child := range t {
			c, m := scrubCount(child)
			out[i] = c
			n += m
		}
		return out, n
	case string:
		if s := stripUserinfo(t); s != t {
			return s, 1
		}
		return t, 0
	default:
		return v, 0
	}
}
