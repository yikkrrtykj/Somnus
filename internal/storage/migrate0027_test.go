package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 迁移 0027 删掉免登录链接：凭据、它们的会话、授权和身份都没了，
// 人的账号、会话和审计记录原样保留。
func TestMigration0027DropsKioskCredentialsOnly(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v26.db")
	if err := CreateAtVersion(ctx, path, 26); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	const ts = "'2026-12-23T08:00:00.000000000Z'"
	for _, q := range []string{
		`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', ` + ts + `)`,
		`INSERT INTO principals (id, kind, username, password_hash, created_at) VALUES ('u1', 'user', 'admin', 'x', ` + ts + `)`,
		`INSERT INTO principals (id, kind, created_at) VALUES ('k1', 'kiosk', ` + ts + `)`,
		`INSERT INTO role_bindings (principal_id, role, workspace_id, created_at) VALUES ('u1', 'operator', 'w', ` + ts + `), ('k1', 'kiosk', 'w', ` + ts + `)`,
		`INSERT INTO kiosk_tokens (id, principal_id, token_hash, workspace_id, projection, issued_by, issued_at, expires_at, screens, name, code)
		 VALUES ('t1', 'k1', 'h1', 'w', 'bigscreen', 'u1', ` + ts + `, ` + ts + `, 'tournament,ping', 'hall', '482613')`,
		`INSERT INTO sessions (id_hash, principal_id, csrf_hash, created_at, last_seen_at, idle_expires_at, expires_at)
		 VALUES ('s1', 'u1', 'c1', ` + ts + `, ` + ts + `, ` + ts + `, ` + ts + `), ('s2', 'k1', 'c2', ` + ts + `, ` + ts + `, ` + ts + `, ` + ts + `)`,
	} {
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
	for q, want := range map[string]int{
		`SELECT count(*) FROM principals WHERE id = 'u1'`:             1,
		`SELECT count(*) FROM principals`:                             1,
		`SELECT count(*) FROM role_bindings`:                          1,
		`SELECT count(*) FROM sessions WHERE id_hash = 's1'`:          1,
		`SELECT count(*) FROM sessions`:                               1,
		`SELECT count(*) FROM sqlite_master WHERE name LIKE 'kiosk%'`: 0,
		`SELECT count(*) FROM pragma_foreign_key_check`:               0,
	} {
		var n int
		if err := st.Reader().QueryRowContext(ctx, q).Scan(&n); err != nil || n != want {
			t.Errorf("%s = %d %v, want %d", q, n, err, want)
		}
	}
}
