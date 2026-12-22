package inventory_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Weeks of neighbour evidence shrink to the last day; the newest row of
// every link stays however old it is, and so does recent history.
func TestPruneHistoryKeepsTheNewestEvidence(t *testing.T) {
	ctx := context.Background()
	s := testutil.Store(t)
	testutil.Workspace(t, s, "ws-a")
	testutil.Workspace(t, s, "ws-b")
	now := time.Now().UTC().Truncate(time.Second)
	exec := func(q string, a ...any) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, a...); return err }); err != nil {
			t.Fatal(q, err)
		}
	}
	at := func(d time.Duration) string { return timefmt.Format(now.Add(d)) }
	for _, ws := range []string{"ws-a", "ws-b"} {
		for _, d := range []string{"d1", "d2"} {
			exec(`INSERT INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at) VALUES (?, ?, 'switch', 'access', 'verified', 'active', ?, ?, ?)`, ws, d, d, at(0), at(0))
			for _, p := range []string{"1", "2"} {
				exec(`INSERT INTO ports (workspace_id, device_id, id, name_key, display_name, kind, state, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'physical', 'present', ?, ?)`, ws, d, d+p, p, p, at(0), at(0))
			}
		}
		for _, l := range []string{"1", "2"} {
			exec(`INSERT INTO links (workspace_id, id, a_device_id, a_port_id, b_device_id, b_port_id, state, first_seen, last_seen, expires_at) VALUES (?, ?, 'd1', ?, 'd2', ?, 'active', ?, ?, ?)`, ws, "L"+l, "d1"+l, "d2"+l, at(0), at(0), at(0))
		}
		// L1: 12000 rows, one every 100 s back in time (14 days).
		stamp := now.Format("2006-01-02T15:04:05")
		for from := 0; from < 12000; from += 2000 {
			exec(`WITH RECURSIVE c(i) AS (SELECT ? UNION ALL SELECT i+1 FROM c WHERE i < ?)
				INSERT INTO link_evidence SELECT ?, 'L1', 'lldp', strftime('%Y-%m-%dT%H:%M:%S', ?, printf('%+d seconds', -i*100)) || '.000000000Z', strftime('%Y-%m-%dT%H:%M:%S', ?, printf('%+d seconds', 900-i*100)) || '.000000000Z' FROM c`,
				from, from+1999, ws, stamp, stamp)
		}
		for _, age := range []int{20, 21, 22} {
			d := -time.Duration(age) * 24 * time.Hour
			exec(`INSERT INTO link_evidence VALUES (?, 'L2', 'lldp', ?, ?)`, ws, at(d), at(d+15*time.Minute))
		}
		exec(`INSERT INTO inventory_events (workspace_id, seq, at, kind, subject_id, detail) VALUES (?, 1, ?, 'x', 's', '{}'), (?, 2, ?, 'x', 's', '{}'), (?, 3, ?, 'x', 's', '{}')`,
			ws, at(-100*24*time.Hour), ws, at(-80*24*time.Hour), ws, at(-95*24*time.Hour))
	}
	repo := inventory.New(s)
	if _, err := repo.PruneHistory(ctx, "ws-a"); err != nil {
		t.Fatal(err)
	}
	count := func(q string, a ...any) (n int) {
		t.Helper()
		if err := s.Reader().QueryRow(q, a...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// 24 h of rows every 100 s plus those not yet expired for a day.
	if n := count(`SELECT count(*) FROM link_evidence WHERE workspace_id='ws-a' AND link_id='L1'`); n < 864 || n > 880 {
		t.Fatalf("L1 keeps %d rows, want about 873", n)
	}
	if n := count(`SELECT count(*) FROM link_evidence WHERE workspace_id='ws-a' AND link_id='L2' AND observed_at=?`, at(-20*24*time.Hour)); n != 1 {
		t.Fatal("the last evidence of a quiet link was removed")
	}
	if n := count(`SELECT count(*) FROM link_evidence WHERE workspace_id='ws-a' AND link_id='L2'`); n != 1 {
		t.Fatalf("L2 keeps %d rows", n)
	}
	// Event 1 is too old; 3 is older than the bound but the newest.
	if n := count(`SELECT group_concat(seq, '') FROM (SELECT seq FROM inventory_events WHERE workspace_id='ws-a' ORDER BY seq)`); n != 23 {
		t.Fatalf("events left: %d", n)
	}
	if n := count(`SELECT count(*) FROM link_evidence WHERE workspace_id='ws-b'`); n != 12003 {
		t.Fatalf("another Workspace was pruned: %d", n)
	}
}
