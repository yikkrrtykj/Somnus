package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

func TestShiftFuture(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, filepath.Join(t.TempDir(), "m.db"), Options{})
	addWorkspace(t, s, "w")
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return timefmt.Format(now.Add(d)) }
	exec := func(q string, args ...any) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
			t.Fatal(err)
		}
	}
	window := `INSERT INTO ping_target_windows (workspace_id, target_key, address, valid_from, valid_to) VALUES ('w', ?, '192.0.2.1', ?, ?)`
	exec(window, "before", at(-20*time.Hour), at(-10*time.Hour))
	exec(window, "open", at(7*time.Hour+59*time.Minute), nil)
	exec(window, "closed", at(time.Hour), at(8*time.Hour))
	// Written while the clock ran ahead, but its beginning has been reached.
	exec(window, "across", at(-time.Hour), at(30*time.Minute))
	exec(`INSERT INTO infra_wan_inventory (workspace_id, generation, body, updated_at) VALUES ('w', 1, ?, ?)`,
		`{"lines":[{"last_success":"`+at(-time.Hour)+`","last_attempt":"`+at(8*time.Hour)+`"}]}`, at(8*time.Hour))
	device := `INSERT INTO devices (workspace_id, id, kind, role, display_name, identity_state, lifecycle, created_at, updated_at, last_seen_at) VALUES ('w', ?, 'switch', 'access', ?, 'verified', 'active', ?, ?, ?)`
	for name, seen := range map[string]string{"right": at(-time.Hour), "ahead": at(7 * time.Hour)} {
		exec(device, name, name, seen, seen, seen)
		exec(`INSERT INTO device_live_view (workspace_id, device_id, observation_seq, observed_at, received_at, source, boot_epoch, continuity, complete_interfaces, interfaces, last_success_at)
			VALUES ('w', ?, 1, ?, ?, 'snmp', 'sb-1000000-u', 'strong', 1, '[]', ?)`, name, seen, seen, seen)
	}
	ahead, err := s.Ahead(ctx, now)
	if err != nil || ahead != 7*time.Hour+59*time.Minute {
		t.Fatalf("ahead %v %v", ahead, err)
	}
	back := 8 * time.Hour
	if n, err := s.ShiftFuture(ctx, now, back, true); err != nil || n != 6 {
		t.Fatalf("dry run: %d %v", n, err)
	}
	if d, _ := s.Ahead(ctx, now); d != ahead {
		t.Fatalf("the dry run changed something: %v", d)
	}
	if n, err := s.ShiftFuture(ctx, now, back, false); err != nil || n != 6 {
		t.Fatalf("shift: %d %v", n, err)
	}
	for key, want := range map[string][2]string{
		"before": {at(-20 * time.Hour), at(-10 * time.Hour)},
		"open":   {at(-time.Minute), ""},
		"closed": {at(-7 * time.Hour), at(0)},
		"across": {at(-time.Hour), at(-time.Hour)},
	} {
		var from string
		var to sql.NullString
		if err := s.Reader().QueryRow(`SELECT valid_from, valid_to FROM ping_target_windows WHERE target_key=?`, key).Scan(&from, &to); err != nil || from != want[0] || to.String != want[1] {
			t.Errorf("%s: %s %s, want %v (%v)", key, from, to.String, want, err)
		}
	}
	var body string
	if err := s.Reader().QueryRow(`SELECT body FROM infra_wan_inventory`).Scan(&body); err != nil || body != `{"lines":[{"last_success":"`+at(-time.Hour)+`","last_attempt":"`+at(0)+`"}]}` {
		t.Errorf("lines: %s %v", body, err)
	}
	for device, want := range map[string]string{"right": "sb-1000000-u", "ahead": "sb-971200-u"} {
		var epoch string
		if err := s.Reader().QueryRow(`SELECT boot_epoch FROM device_live_view WHERE device_id=?`, device).Scan(&epoch); err != nil || epoch != want {
			t.Errorf("boot of %s: %s %v, want %s", device, epoch, err, want)
		}
	}
	if d, err := s.Ahead(ctx, now); d != 0 || err != nil {
		t.Fatalf("still ahead: %v %v", d, err)
	}
}
