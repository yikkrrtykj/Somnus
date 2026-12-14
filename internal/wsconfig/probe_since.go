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
// another server) and is not this probe's. Every revision is activated
// when written (writeRevisionTx), so created_at is its activation time.
// A run also ends where the address changed owner (see probeKeysOf).
// Keys not configured by the active revision, and Workspaces without a
// managed (schema 2) revision, are absent: their start cannot be proved.
func ProbeSince(ctx context.Context, db *sql.DB, ws string) (map[string]time.Time, int, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.revision, c.schema_version, c.body, c.created_at FROM workspace_config c
		JOIN workspaces w ON w.id = c.workspace_id AND c.revision <= w.config_revision
		WHERE c.workspace_id = ? ORDER BY c.revision DESC LIMIT ?`, ws, maxProbeSinceRevisions)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	type rev struct {
		n      int
		schema int
		body   string
		at     string
	}
	var revs []rev
	for rows.Next() {
		var r rev
		if err := rows.Scan(&r.n, &r.schema, &r.body, &r.at); err != nil {
			return nil, 0, err
		}
		revs = append(revs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	out := map[string]time.Time{}
	if len(revs) == 0 {
		return out, 0, nil
	}
	active := revs[0].n
	var live map[string]string // keys still in an unbroken run → owner
	for i, r := range revs {
		if i > 0 && r.n != revs[i-1].n-1 {
			break // a gap: nothing older is provable
		}
		at, perr := timefmt.Parse(r.at)
		keys, ok := probeKeysOf(r.schema, r.body)
		if !ok || perr != nil {
			break
		}
		if live == nil {
			live = keys
		}
		for k, owner := range live {
			if o, ok := keys[k]; !ok || o != owner {
				delete(live, k) // the run of k ended at the newer revision
				continue
			}
			out[k] = at
		}
		if len(live) == 0 {
			break
		}
	}
	return out, active, nil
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
