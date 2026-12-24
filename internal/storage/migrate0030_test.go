package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 迁移 0030：已添加的 Ping 目标照样是 Ping；同一地址能另加服务检测，同一个只能一次；大屏只显示一个。
func TestMigration0030KeepsPingTargets(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v29.db")
	if err := CreateAtVersion(ctx, path, 29); err != nil {
		t.Fatal(err)
	}
	insert := func(db *sql.DB, id, columns, values string) error {
		_, err := db.ExecContext(ctx, `INSERT INTO custom_ping_targets (workspace_id, id, name, grp, kind, address, enabled, revision, endpoint_revision, created_at, updated_at`+columns+`)
			VALUES ('w', ?, 'n', 'Other', 'ipv4', '10.0.0.5', 1, 1, 1, '2026-12-24T08:00:00Z', '2026-12-24T08:00:00Z'`+values+`)`, id)
		return err
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', '2026-12-24T08:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := insert(raw, "00000000-0000-4000-8000-000000000001", "", ""); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	st, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var probe string
	if err := st.Reader().QueryRowContext(ctx, `SELECT probe || port || path FROM custom_ping_targets`).Scan(&probe); err != nil || probe != "icmp0" {
		t.Fatalf("%q %v", probe, err)
	}
	st.Close()
	if raw, err = sql.Open("sqlite", path); err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if err := insert(raw, "00000000-0000-4000-8000-000000000002", ", probe, port, on_wall", ", 'tcp', 1, 1"); err != nil {
		t.Fatal(err)
	}
	if err := insert(raw, "00000000-0000-4000-8000-000000000003", ", probe, port, on_wall", ", 'tcp', 2, 1"); err == nil {
		t.Error("two on the screen")
	}
	for i, c := range []struct {
		values string
		ok     bool
	}{{", 'icmp', 0, ''", false}, {", 'tcp', 443, ''", true}, {", 'tcp', 443, ''", false}, {", 'https', 443, '/'", true}, {", 'tcp', 0, ''", false}, {", 'tcp', 80, '/'", false}} {
		if err := insert(raw, "00000000-0000-4000-8000-00000000001"+string(rune('0'+i)), ", probe, port, path", c.values); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.values, err)
		}
	}
}
