package wsconfig

import (
	"context"
	"database/sql"
	"encoding/json"

	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// maxProbeSinceRevisions bounds the walk back through revisions.
const maxProbeSinceRevisions = 200

// ProbeSince returns, for each event-screen probe key (job|address) of the
// infrastructure section of the active revision of ws, when the unbroken
// run of revisions configuring that probe began (RC.4 R03): history of the
// address from before that time belongs to an earlier configuration (a
// server since moved to another address, an address since given to
// another server) and is not this probe's.
//
// The start is when the runtime took the revision, not when it was
// written: a revision is written (and becomes the configured revision)
// when an Apply starts, while the old runtime keeps probing until the
// operation is applied. Only revisions with an operation that reached
// applied or recovered count, at that operation's completion time
// (config_operations.updated_at, frozen once final). A revision that is
// pending, failed (its recovery restores the earlier content as a new
// revision) or written without an operation proves nothing: it may keep a
// run going when its owner is the same, but never starts one.
//
// A run ends where the address changed owner (see probeKeysOf), where a
// revision is missing or does not decode, or at the walk's bound. Keys
// with no applied revision in their run, keys not configured by the
// active revision, and Workspaces without managed (schema 2) revisions
// are absent: their start cannot be proved, and callers leave them empty.
func ProbeSince(ctx context.Context, db *sql.DB, ws string) (map[string]time.Time, int, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.revision, c.schema_version, c.body FROM workspace_config c
		JOIN workspaces w ON w.id = c.workspace_id AND c.revision <= w.config_revision
		WHERE c.workspace_id = ? ORDER BY c.revision DESC LIMIT ?`, ws, maxProbeSinceRevisions)
	if err != nil {
		return nil, 0, err
	}
	type rev struct {
		n      int
		schema int
		body   string
	}
	var revs []rev
	for rows.Next() {
		var r rev
		if err := rows.Scan(&r.n, &r.schema, &r.body); err != nil {
			rows.Close()
			return nil, 0, err
		}
		revs = append(revs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	out := map[string]time.Time{}
	if len(revs) == 0 {
		return out, 0, nil
	}
	active, oldest := revs[0].n, revs[len(revs)-1].n
	took, err := appliedAt(ctx, db, ws, oldest, active)
	if err != nil {
		return nil, 0, err
	}
	var live map[string]string // keys still in an unbroken run → owner
	for i, r := range revs {
		if i > 0 && r.n != revs[i-1].n-1 {
			break // a gap: nothing older is provable
		}
		keys, ok := probeKeysOf(r.schema, r.body)
		if !ok {
			break
		}
		if live == nil {
			live = keys
		}
		at, applied := took[r.n]
		for k, owner := range live {
			if o, ok := keys[k]; !ok || o != owner {
				delete(live, k) // the run of k ended at the newer revision
				continue
			}
			if applied {
				out[k] = at
			}
		}
		if len(live) == 0 {
			break
		}
	}
	return out, active, nil
}

// appliedAt maps each revision in [from, to] that a configuration
// operation brought to the runtime (applied, or recovered for a recovery
// revision) to when that operation completed.
func appliedAt(ctx context.Context, db *sql.DB, ws string, from, to int) (map[int]time.Time, error) {
	rows, err := db.QueryContext(ctx, `SELECT to_revision, updated_at FROM config_operations
		WHERE workspace_id = ? AND state IN ('applied', 'recovered') AND to_revision BETWEEN ? AND ?`, ws, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]time.Time{}
	for rows.Next() {
		var n int
		var at string
		if err := rows.Scan(&n, &at); err != nil {
			return nil, err
		}
		t, err := timefmt.Parse(at)
		if err != nil {
			return nil, err
		}
		if prev, ok := out[n]; !ok || t.Before(prev) {
			out[n] = t
		}
	}
	return out, rows.Err()
}

// probeKeysOf returns the ISP gateway and game server probe keys a stored
// revision configures; ok is false when the body does not decode.
//
// Each key maps to its owner (kind and name): an address handed from one
// server or line to another starts a new run, so the earlier owner's
// samples are never drawn as the new owner's (reordering keeps owners).
func probeKeysOf(schema int, body string) (map[string]string, bool) {
	if schema != SchemaVersion {
		return nil, false
	}
	a, err := DecodeStrict([]byte(body))
	if err != nil {
		return nil, false
	}
	keys := map[string]string{}
	if len(a.Infra) == 0 || string(a.Infra) == "null" {
		return keys, true
	}
	var wf infra.WorkspaceFile
	if err := json.Unmarshal(a.Infra, &wf); err != nil {
		return nil, false
	}
	DeriveInfra(&wf, a.Collection, a.Monitor, nil)
	c, err := infra.Validate(wf)
	if err != nil {
		return nil, false
	}
	for _, g := range c.Gateways {
		if g.Kind == "server" || g.Kind == "isp_gateway" {
			keys[g.Job+"|"+g.Address] = g.Kind + "\x00" + g.Name
		}
	}
	for _, l := range c.ISP.Lines {
		if l.Gateway != "" {
			k := infra.GatewayJob("isp_gateway") + "|" + l.Gateway
			if _, dup := keys[k]; !dup {
				keys[k] = "line\x00" + l.Name
			}
		}
	}
	return keys, true
}
