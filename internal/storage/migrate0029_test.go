package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 迁移 0028、0029：告警、投递逐行保留，能存接口流量告警、静音和确认；
// 端口记录和流量上限的表是空的，随工作区删除。
func TestMigration0029KeepsAlertsAndAddsPortTables(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v27.db")
	if err := CreateAtVersion(ctx, path, 27); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	const ts = "'2026-12-24T08:00:00.000000000Z'"
	exec := func(db *sql.DB, q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	exec(raw, `INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', `+ts+`)`)
	exec(raw, `INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
		VALUES ('w', 'event-01', 'infra:a', 'infra', 'SW-1', '{"address":"10.0.0.1"}', `+ts+`, `+ts+`, NULL, NULL), ('w', 'event-02', 'player_ping:b', 'player_ping', 'T1-S1', '{}', `+ts+`, `+ts+`, `+ts+`, 'recovered')`)
	exec(raw, `INSERT INTO alert_states (workspace_id, key, category, subject, phase, problem_since, event_id, updated_at) VALUES ('w', 'infra:a', 'infra', 'SW-1', 'firing', `+ts+`, 'event-01', `+ts+`)`)
	exec(raw, `INSERT INTO notification_deliveries (workspace_id, id, event_id, kind, channel, state, attempts, payload, created_by, created_at, updated_at)
		VALUES ('w', 'delivery-1', 'event-01', 'firing', 'feishu', 'sent', 2, '{}', 'system', `+ts+`, `+ts+`)`)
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
	count(`SELECT count(*) FROM alert_events WHERE id='event-01' AND detail='{"address":"10.0.0.1"}' AND resolved_at IS NULL AND acked_at IS NULL`, 1)
	count(`SELECT count(*) FROM alert_events WHERE id='event-02' AND category='player_ping' AND resolution='recovered'`, 1)
	count(`SELECT count(*) FROM alert_states WHERE phase='firing' AND event_id='event-01'`, 1)
	count(`SELECT count(*) FROM notification_deliveries WHERE state='sent' AND attempts=2`, 1)
	count(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name IN ('alert_events_open', 'alert_events_time', 'notification_deliveries_once',
		'notification_deliveries_due', 'notification_deliveries_sending', 'notification_deliveries_time')`, 6)
	count(`SELECT count(*) FROM sqlite_master WHERE name LIKE '%_v29'`, 0)
	count(`SELECT count(*) FROM pragma_foreign_key_check`, 0)

	if err := st.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at) VALUES ('w', 'event-03', 'port_traffic:p:in', 'port_traffic', 'x', '{}', ` + ts + `, ` + ts + `)`,
			`UPDATE notification_deliveries SET state='suppressed_muted'`,
			`INSERT INTO alert_mutes (workspace_id, id, scope, value, label, created_by, created_at, until_at) VALUES ('w', 'mute-001', 'all', '', '', 'u', ` + ts + `, ` + ts + `)`,
			`INSERT INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at) VALUES ('w', 'd', 'switch', 'access', 'verified', 'active', 'd', ` + ts + `, ` + ts + `)`,
			`INSERT INTO ports (workspace_id, device_id, id, name_key, display_name, kind, state, created_at, updated_at) VALUES ('w', 'd', 'p', 'gi1/0/1', 'Gi1/0/1', 'physical', 'present', ` + ts + `, ` + ts + `)`,
			`INSERT INTO port_traffic_limits (workspace_id, port_id, out_mbps, updated_by, updated_at) VALUES ('w', 'p', 150, 'u', ` + ts + `)`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM ports`, `DELETE FROM devices`, `DELETE FROM workspaces`} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"alert_mutes", "port_traffic_limits", "port_attachments", "address_macs", "alert_events"} {
		count(`SELECT count(*) FROM `+table, 0)
	}
}
