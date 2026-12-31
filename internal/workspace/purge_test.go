package workspace_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// scoped lists the tables with rows of a Workspace.
func scoped(t *testing.T, st *storage.Store) []string {
	t.Helper()
	return query(t, st, `SELECT m.name FROM sqlite_master m WHERE m.type='table' AND EXISTS (SELECT 1 FROM pragma_table_info(m.name) WHERE name='workspace_id') ORDER BY m.name`)
}

// query returns every row as one text.
func query(t *testing.T, st *storage.Store, q string, args ...any) []string {
	t.Helper()
	rows, err := st.Reader().Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for i, v := range vals {
			if i > 0 {
				b.WriteByte('|')
			}
			b.WriteString(v.String)
		}
		out = append(out, b.String())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// fill writes one row of ws into every scoped table, parents first: each
// value is made of the name of the Workspace, so every reference holds. The checks on
// words are off for it.
func fill(t *testing.T, st *storage.Store, tables []string, ws string) {
	t.Helper()
	pending := slices.Clone(tables)
	pending = slices.DeleteFunc(pending, func(n string) bool {
		return n == "workspace_lifecycle" || n == "workspace_lifecycle_events" || n == "workspace_state" || n == "audit_log" || n == "workspace_config"
	})
	if err := st.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`PRAGMA ignore_check_constraints=ON`); err != nil {
			return err
		}
		defer tx.Exec(`PRAGMA ignore_check_constraints=OFF`)
		if _, err := tx.Exec(`INSERT OR IGNORE INTO principals (id, kind, username, created_at) VALUES (?1, 'user', ?1, 'k')`, ws); err != nil {
			return err
		}
		for len(pending) > 0 {
			var later []string
			var last error
			for _, table := range pending {
				rows, err := tx.Query(`SELECT i.name, i.type, i."notnull" OR i.pk>0 OR f."from" IS NOT NULL FROM pragma_table_info(?) i LEFT JOIN pragma_foreign_key_list(?) f ON f."from"=i.name GROUP BY i.name`, table, table)
				if err != nil {
					return err
				}
				var cols, vals []string
				for rows.Next() {
					var name, typ string
					var needed bool
					if err := rows.Scan(&name, &typ, &needed); err != nil {
						return err
					}
					if !needed {
						continue
					}
					v := strconv.Itoa(len(ws))
					switch {
					case strings.Contains(strings.ToUpper(typ), "TEXT"):
						v = "'" + ws + "'"
					case strings.Contains(strings.ToUpper(typ), "BLOB"):
						v = "x'00'"
					}
					cols, vals = append(cols, `"`+name+`"`), append(vals, v)
				}
				rows.Close()
				if _, err := tx.Exec(`INSERT INTO ` + table + ` (` + strings.Join(cols, ",") + `) VALUES (` + strings.Join(vals, ",") + `)`); err != nil {
					later, last = append(later, table), fmt.Errorf("%s: %w", table, err)
				}
			}
			if len(later) == len(pending) {
				return last
			}
			pending = later
		}
		// More than one batch.
		_, err := tx.Exec(`WITH RECURSIVE n(i) AS (SELECT 10 UNION ALL SELECT i+1 FROM n WHERE i<1400)
			INSERT INTO inventory_events (workspace_id, seq, at, kind, subject_id, detail) SELECT ?, i, 'k', 'k', 'k', '{}' FROM n`, ws)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// Deleting an event leaves nothing of it but who deleted it, and does not
// touch a single row of another one; its ID is not used again.
func TestPurgeRemovesOneEventOnly(t *testing.T) {
	ctx := context.Background()
	f := newLC(t)
	for _, id := range []string{"gone", "stays"} {
		if _, err := f.svc.CreateDisabled(ctx, f.auth.TrustedGuard(f.admin, auth.ActionWorkspaceCreate), workspace.CreateRequest{ID: id, Name: "Finals"}, f.now); err != nil {
			t.Fatal(err)
		}
	}
	// What was imported before Somnus 2 and stayed (migration 32) goes too.
	if err := f.st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE import_runs (workspace_id TEXT NOT NULL REFERENCES workspaces (id), id TEXT NOT NULL, PRIMARY KEY (workspace_id, id)) STRICT`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	tables := scoped(t, f.st)
	fill(t, f.st, tables, "gone")
	fill(t, f.st, tables, "stays")
	for _, table := range tables {
		for _, ws := range []string{"gone", "stays"} {
			if len(query(t, f.st, `SELECT workspace_id FROM `+table+` WHERE workspace_id=?`, ws)) == 0 {
				t.Fatalf("no row of %s in %s to test with", ws, table)
			}
		}
	}
	all := func(table string) string {
		return strings.Join(query(t, f.st, `SELECT * FROM `+table+` WHERE workspace_id='stays'`), "\n")
	}
	before := map[string]string{}
	for _, table := range tables {
		before[table] = all(table)
	}
	// Not deleted: nothing is taken away.
	if n, err := f.svc.Purge(ctx, "gone"); n != 0 || apperr.ReasonOf(err) != workspace.ReasonTransitionRejected {
		t.Fatalf("purged a workspace that is not deleted: %d %v", n, err)
	}
	if _, err := f.svc.Transition(ctx, f.mg(), "gone", workspace.TransitionRequest{To: workspace.StateDeleted, ExpectedGeneration: 1, ConfirmName: "Finals"}, f.now); err != nil {
		t.Fatal(err)
	}
	if ids, err := f.svc.Deleted(ctx); err != nil || !slices.Equal(ids, []string{"gone"}) {
		t.Fatalf("deleted: %v %v", ids, err)
	}
	// Cut off half way, and started again.
	cut, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.svc.Purge(cut, "gone"); err == nil {
		t.Fatal("a cancelled purge went on")
	}
	n, err := f.svc.Purge(ctx, "gone")
	if err != nil || n < 1300 {
		t.Fatalf("purge: %d %v", n, err)
	}
	for _, table := range tables {
		left := len(query(t, f.st, `SELECT workspace_id FROM `+table+` WHERE workspace_id='gone'`))
		if keeps := workspace.PurgeKeeps[table] != "" || table == "identity_reviews"; left > 0 && !keeps {
			t.Errorf("%s: %d rows left", table, left)
		}
		if all(table) != before[table] {
			t.Errorf("%s: rows of the other event changed", table)
		}
	}
	if n, err := f.svc.Purge(ctx, "gone"); n != 0 || err != nil {
		t.Fatalf("second purge: %d %v", n, err)
	}
	if _, err := f.svc.CreateDisabled(ctx, f.auth.TrustedGuard(f.admin, auth.ActionWorkspaceCreate), workspace.CreateRequest{ID: "gone", Name: "Finals"}, f.now); !apperr.Is(err, apperr.CodeConflict) {
		t.Fatalf("the ID came back: %v", err)
	}
	// The last event stays.
	if _, err := f.svc.Transition(ctx, f.mg(), "stays", workspace.TransitionRequest{To: workspace.StateDeleted, ExpectedGeneration: 1, ConfirmName: "Finals"}, f.now); apperr.ReasonOf(err) != workspace.ReasonLastWorkspace {
		t.Fatalf("the last event: %v", err)
	}
}

func TestEveryTableIsPurgedOrKept(t *testing.T) {
	for _, table := range scoped(t, newLC(t).st) {
		if slices.Contains(workspace.PurgeTables, table) == (workspace.PurgeKeeps[table] != "") {
			t.Errorf("%s: a table with rows of a workspace belongs in purgeTables or in purgeKeeps", table)
		}
	}
}
