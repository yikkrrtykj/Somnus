package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 迁移 0032：两张导入用的旧表为空就删，有内容的留着；试跑模式的发送记录改名。
func TestMigration0032DropsOnlyEmptyTables(t *testing.T) {
	const ts = "'2026-12-26T08:00:00.000000000Z'"
	for name, imported := range map[string]bool{"empty": false, "with an import": true} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "v31.db")
			if err := CreateAtVersion(ctx, path, 31); err != nil {
				t.Fatal(err)
			}
			raw, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			queries := []string{
				`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', ` + ts + `)`,
				`INSERT INTO notification_deliveries (workspace_id, id, kind, channel, state, attempts, payload, created_by, created_at, updated_at)
					VALUES ('w', 'delivery-1', 'test', 'feishu', 'suppressed_shadow', 0, '{}', 'u', ` + ts + `, ` + ts + `), ('w', 'delivery-2', 'test', 'feishu', 'sent', 1, '{}', 'u', ` + ts + `, ` + ts + `)`,
			}
			if imported {
				queries = append(queries, `INSERT INTO import_runs (workspace_id, id, source, inputs, report, created_at) VALUES ('w', 'i', 'v1', '{}', '{}', `+ts+`)`)
			}
			for _, q := range queries {
				if _, err := raw.ExecContext(ctx, q); err != nil {
					t.Fatalf("%v: %s", err, q)
				}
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
			count(`SELECT count(*) FROM sqlite_master WHERE name LIKE 'v1_incidents%'`, 0)
			count(`SELECT count(*) FROM notification_deliveries WHERE state='suppressed_disabled'`, 1)
			count(`SELECT count(*) FROM notification_deliveries WHERE state='sent'`, 1)
			if imported {
				count(`SELECT count(*) FROM import_runs`, 1)
			} else {
				count(`SELECT count(*) FROM sqlite_master WHERE name='import_runs'`, 0)
			}
		})
	}
}
