package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 迁移 0031：发送记录逐行保留，能存报告；报告和处置随工作区删除。
func TestMigration0031KeepsDeliveriesAndAddsReports(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v30.db")
	if err := CreateAtVersion(ctx, path, 30); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	const ts = "'2026-12-26T08:00:00.000000000Z'"
	var indexes int
	for _, q := range []string{
		`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', ` + ts + `)`,
		`INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at) VALUES ('w', 'event-01', 'infra:a', 'infra', 'SW-1', '{}', ` + ts + `, ` + ts + `)`,
		`INSERT INTO notification_deliveries (workspace_id, id, event_id, kind, channel, state, attempts, payload, created_by, created_at, updated_at)
			VALUES ('w', 'delivery-1', 'event-01', 'firing', 'feishu', 'sent', 2, '{"a":1}', 'system', ` + ts + `, ` + ts + `), ('w', 'delivery-2', NULL, 'test', 'feishu', 'failed', 1, '{}', 'u', ` + ts + `, ` + ts + `)`,
	} {
		if _, err := raw.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	const indexed = `SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name='notification_deliveries' AND sql IS NOT NULL`
	if err := raw.QueryRowContext(ctx, indexed).Scan(&indexes); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	count := func(q string, want int) {
		t.Helper()
		var n int
		if err := st.Reader().QueryRowContext(ctx, q).Scan(&n); err != nil || n != want {
			t.Errorf("%s = %d %v, want %d", q, n, err, want)
		}
	}
	count(`SELECT count(*) FROM notification_deliveries WHERE id='delivery-1' AND event_id='event-01' AND state='sent' AND attempts=2 AND payload='{"a":1}'`, 1)
	count(`SELECT count(*) FROM notification_deliveries WHERE id='delivery-2' AND event_id IS NULL AND kind='test' AND state='failed'`, 1)
	count(indexed, indexes)
	count(`SELECT count(*) FROM sqlite_master WHERE name LIKE '%_v31'`, 0)
	count(`SELECT count(*) FROM pragma_foreign_key_check`, 0)
	write := func(queries ...string) {
		t.Helper()
		if err := st.Write(ctx, func(tx *sql.Tx) error {
			for _, q := range queries {
				if _, err := tx.Exec(q); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	write(`INSERT INTO notification_deliveries (workspace_id, id, kind, channel, state, payload, created_by, created_at, updated_at) VALUES ('w', 'delivery-3', 'report', 'feishu', 'sent', '{}', 'u', `+ts+`, `+ts+`)`,
		`INSERT INTO incident_notes (workspace_id, event_id, rev, cause, created_by, created_at) VALUES ('w', 'event-01', 1, 'x', 'u', `+ts+`)`,
		`INSERT INTO reports (workspace_id, id, kind, ref, rev, subject, body, created_by, created_at) VALUES ('w', 'report-01', 'daily', '2026-12-26', 1, 'x', '{}', 'u', `+ts+`)`)
	write(`DELETE FROM workspaces`)
	for _, table := range []string{"incident_notes", "reports", "notification_deliveries"} {
		count(`SELECT count(*) FROM `+table, 0)
	}
}
