package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #231：迁移 0022 放宽告警类别加入 network，已有的告警状态和事件逐行保留，
// 打开中的事件唯一索引仍然有效，未知类别仍被拒绝；syslog_messages 可写入，
// 删除 Workspace 时级联清理。
func TestMigration0022AddsNetworkCategoryAndSyslogTable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v21.db")
	if err := CreateAtVersion(ctx, path, 21); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	ts := "2026-12-18T08:00:00.000000000Z"
	for _, q := range []string{
		`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', '` + ts + `')`,
		`INSERT INTO alert_states (workspace_id, key, category, subject, phase, problem_since, ok_since, unknown_since, event_id, updated_at)
		 VALUES ('w', 'infra:sw1', 'infra', 'sw1', 'firing', '` + ts + `', NULL, NULL, 'event-0001', '` + ts + `')`,
		`INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
		 VALUES ('w', 'event-0001', 'infra:sw1', 'infra', 'sw1', '{"status":"down"}', '` + ts + `', '` + ts + `', NULL, NULL)`,
		`INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
		 VALUES ('w', 'event-0000', 'wan_data:w1', 'wan_data', 'w1', '{}', '` + ts + `', '` + ts + `', '` + ts + `', 'recovered')`,
	} {
		if _, err := raw.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	dump := func() string {
		var b strings.Builder
		for _, q := range []string{
			`SELECT workspace_id||'|'||key||'|'||category||'|'||phase||'|'||coalesce(event_id,'') FROM alert_states ORDER BY key`,
			`SELECT workspace_id||'|'||id||'|'||category||'|'||detail||'|'||coalesce(resolution,'') FROM alert_events ORDER BY id`,
		} {
			rows, err := raw.QueryContext(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var s string
				if err := rows.Scan(&s); err != nil {
					t.Fatal(err)
				}
				b.WriteString(s + "\n")
			}
			rows.Close()
		}
		return b.String()
	}
	before := dump()
	all, _ := Migrations()
	if err := applyMigrations(ctx, raw, all, time.Now); err != nil {
		t.Fatal(err)
	}
	if after := dump(); after != before {
		t.Fatalf("alert rows changed by 0022:\n%s\nwant\n%s", after, before)
	}
	for _, cat := range []string{"network"} {
		if _, err := raw.ExecContext(ctx, `INSERT INTO alert_states (workspace_id, key, category, subject, phase, problem_since, updated_at)
			VALUES ('w', ?, ?, 's', 'pending', ?, ?)`, cat+":k", cat, ts, ts); err != nil {
			t.Fatalf("alert_states %s: %v", cat, err)
		}
		if _, err := raw.ExecContext(ctx, `INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at)
			VALUES ('w', ?, ?, ?, 's', '{}', ?, ?)`, "event-"+cat, cat+":k", cat, ts, ts); err != nil {
			t.Fatalf("alert_events %s: %v", cat, err)
		}
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO alert_states (workspace_id, key, category, subject, phase, problem_since, updated_at)
		VALUES ('w', 'x', 'unknown', 's', 'pending', ?, ?)`, ts, ts); err == nil {
		t.Fatal("unknown categories must still be rejected")
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at)
		VALUES ('w', 'event-0002', 'infra:sw1', 'infra', 'sw1', '{}', ?, ?)`, ts, ts); err == nil {
		t.Fatal("a key keeps at most one open event")
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO syslog_messages (workspace_id, received_at, source, severity, text)
		VALUES ('w', ?, '192.0.2.10', 5, '%LINK-3-UPDOWN: Interface Gi1/0/1, changed state to up')`, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO syslog_messages (workspace_id, received_at, source, severity, text)
		VALUES ('w', ?, '192.0.2.10', 9, 'x')`, ts); err == nil {
		t.Fatal("severity outside -1..7 must be rejected")
	}
	if _, err := raw.ExecContext(ctx, `DELETE FROM workspaces WHERE id='w'`); err != nil {
		t.Fatal(err)
	}
	if n := count(t, raw, `SELECT count(*) FROM alert_states`) + count(t, raw, `SELECT count(*) FROM alert_events`) +
		count(t, raw, `SELECT count(*) FROM syslog_messages`); n != 0 {
		t.Fatalf("workspace delete must still cascade, %d rows left", n)
	}
	if err := integrityCheck(ctx, raw); err != nil {
		t.Fatal(err)
	}
}
