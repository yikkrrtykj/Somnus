package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// A server whose clock ran ahead (one that ran Windows keeps local time in
// its hardware clock) stamps everything hours into the future. Once the clock
// is right again all that is new looks older than what is stored, and is
// refused as late until the clock has caught up. ShiftFuture takes the stamps
// back by as much as the clock went back.

// stamped lists the columns to take back. from and to are a validity period,
// which must not end before it begins. A row counts when one of its columns
// lies ahead; expires is only moved along with such a row. Append-only
// records (the audit log, decisions) stay as written.
var stamped = []struct {
	table, cols, expires string
	period               bool // cols are "from to"
}{
	{table: "devices", cols: "created_at updated_at last_seen_at"},
	{table: "device_live_view", cols: "observed_at received_at last_success_at content_changed_at identity_confirmed_at"},
	{table: "device_observations", cols: "observed_at received_at"},
	{table: "source_watermarks", cols: "collected_at"},
	{table: "target_status", cols: "sampled_at"},
	{table: "device_evidence", cols: "valid_from valid_to", period: true},
	{table: "management_addresses", cols: "valid_from valid_to", period: true},
	{table: "port_index_map", cols: "valid_from valid_to", period: true},
	{table: "port_names", cols: "valid_from valid_to", period: true},
	{table: "lag_members", cols: "valid_from valid_to", period: true},
	{table: "port_bindings", cols: "valid_from valid_to", period: true},
	{table: "device_components", cols: "valid_from valid_to", period: true},
	{table: "port_components", cols: "valid_from valid_to", period: true},
	{table: "player_seat_bindings", cols: "valid_from valid_to", period: true},
	{table: "ping_target_windows", cols: "valid_from valid_to", period: true},
	{table: "port_attachments", cols: "first_seen last_seen", period: true},
	{table: "address_macs", cols: "first_seen last_seen", period: true},
	{table: "links", cols: "first_seen last_seen", expires: "expires_at", period: true},
	{table: "link_evidence", cols: "observed_at", expires: "expires_at"},
	{table: "discovered_switches", cols: "first_seen_at last_seen_at", period: true},
	{table: "known_devices", cols: "known_at"},
	{table: "inventory_events", cols: "at"},
	{table: "topology_changes", cols: "at"},
	{table: "topology_checkpoints", cols: "at"},
	{table: "workspace_state", cols: "updated_at"},
	{table: "custom_ping_dns_state", cols: "resolved_at activated_at", expires: "expires_at next_refresh_at"},
	{table: "config_operations", cols: "created_at updated_at", expires: "next_check_at deadline_at"},
	{table: "alert_states", cols: "problem_since ok_since unknown_since updated_at"},
	{table: "alert_events", cols: "problem_since opened_at resolved_at acked_at"},
	{table: "alert_mutes", cols: "created_at", expires: "until_at"},
	{table: "notification_deliveries", cols: "claimed_at created_at updated_at", expires: "lease_until next_attempt_at"},
	{table: "syslog_messages", cols: "received_at"},
	{table: "infra_wan_inventory", cols: "updated_at"},
}

// newest are columns that are never ahead of a right clock and are written
// all the time while the monitor works.
const newestStamp = `SELECT max(coalesce((SELECT max(last_seen_at) FROM devices), ''), coalesce((SELECT max(received_at) FROM device_live_view), ''),
	coalesce((SELECT max(valid_from) FROM ping_target_windows), ''), coalesce((SELECT max(updated_at) FROM notification_deliveries), ''))`

// Ahead returns how far the newest stored stamp lies ahead of now (0: it does
// not).
func (s *Store) Ahead(ctx context.Context, now time.Time) (time.Duration, error) {
	var newest string
	if err := s.Read(ctx, func(tx *sql.Tx) error { return tx.QueryRowContext(ctx, newestStamp).Scan(&newest) }); err != nil || newest == "" {
		return 0, err
	}
	at, err := timefmt.Parse(newest)
	if err != nil {
		return 0, fmt.Errorf("newest stamp: %w", err)
	}
	return max(0, at.Sub(now)), nil
}

var stampText = regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z"`)

// shiftLines does the same for the Internet lines, whose times are inside a
// JSON document.
func shiftLines(ctx context.Context, tx *sql.Tx, now time.Time, d time.Duration) error {
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id, body FROM infra_wan_inventory`)
	if err != nil {
		return err
	}
	bodies := map[string]string{}
	for rows.Next() {
		var ws, body string
		if err := rows.Scan(&ws, &body); err != nil {
			rows.Close()
			return err
		}
		bodies[ws] = body
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for ws, body := range bodies {
		moved := stampText.ReplaceAllStringFunc(body, func(s string) string {
			at, err := timefmt.Parse(strings.Trim(s, `"`))
			if err != nil || !at.After(now) {
				return s
			}
			return `"` + timefmt.Format(at.Add(-d)) + `"`
		})
		if moved == body {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE infra_wan_inventory SET body=? WHERE workspace_id=?`, moved, ws); err != nil {
			return err
		}
	}
	return nil
}

var errDryRun = errors.New("dry run")

// epochs are the tables that name a device's boot by its time ("sb-<unix
// seconds>", ingest/snmp): seen with the wrong clock, that time is wrong too,
// and without this no switch would continue its boot for a quarter of an hour,
// which leaves the seats empty.
var epochs = []string{"device_live_view", "device_observations", "port_index_map", "player_seat_bindings"}

// ShiftFuture takes every stamp after now back by d (whole seconds, rounded
// up) in one transaction and returns the number of rows changed. The boot
// times moved are those of devices that were read by the clock that ran
// ahead. dry only tries whether it would work.
func (s *Store) ShiftFuture(ctx context.Context, now time.Time, d time.Duration, dry bool) (int64, error) {
	seconds := int64((d + time.Second - 1) / time.Second)
	back := fmt.Sprintf("-%d seconds", seconds)
	at := timefmt.Format(now)
	var rows int64
	err := s.Write(ctx, func(tx *sql.Tx) error {
		read := `SELECT device_id FROM device_live_view WHERE workspace_id = t.workspace_id AND max(received_at, coalesce(last_success_at, '')) > :now`
		// The live view last: the others are chosen by it.
		for i := len(epochs) - 1; i >= 0; i-- {
			if _, err := tx.ExecContext(ctx, "UPDATE "+epochs[i]+` AS t SET boot_epoch = 'sb-' || (CAST(substr(boot_epoch, 4) AS INTEGER) - :seconds) || CASE WHEN boot_epoch LIKE '%-u' THEN '-u' ELSE '' END
				WHERE boot_epoch LIKE 'sb-%' AND device_id IN (`+read+`)`, sql.Named("seconds", seconds), sql.Named("now", at)); err != nil {
				return fmt.Errorf("%s: %w", epochs[i], err)
			}
		}
		for _, t := range stamped {
			cols, along := strings.Fields(t.cols), strings.Fields(t.expires)
			moved := func(c string) string {
				return "strftime('%Y-%m-%dT%H:%M:%S', " + c + ", :back) || substr(" + c + ", 20)"
			}
			var set, ahead []string
			for i, c := range cols {
				ahead = append(ahead, c+" > :now")
				v := "CASE WHEN " + c + " > :now THEN " + moved(c) + " ELSE " + c + " END"
				if t.period && i == 1 {
					v = "CASE WHEN " + c + " IS NULL THEN NULL ELSE max(" + v + ", CASE WHEN " + cols[0] + " > :now THEN " + moved(cols[0]) + " ELSE " + cols[0] + " END) END"
				}
				set = append(set, c+" = "+v)
			}
			for _, c := range along {
				set = append(set, c+" = CASE WHEN "+c+" IS NULL THEN NULL ELSE "+moved(c)+" END")
			}
			res, err := tx.ExecContext(ctx, "UPDATE "+t.table+" SET "+strings.Join(set, ", ")+" WHERE "+strings.Join(ahead, " OR "),
				sql.Named("now", at), sql.Named("back", back))
			if err != nil {
				return fmt.Errorf("%s: %w", t.table, err)
			}
			n, _ := res.RowsAffected()
			rows += n
		}
		if err := shiftLines(ctx, tx, now, d); err != nil {
			return fmt.Errorf("infra_wan_inventory: %w", err)
		}
		if dry {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		err = nil
	}
	return rows, err
}
