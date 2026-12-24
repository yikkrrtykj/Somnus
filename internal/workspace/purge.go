package workspace

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// purgeTables are the tables emptied of a deleted Workspace: first what
// holds logins (the configuration), then every row before the row it names.
// A new table with a workspace_id belongs here or in purgeKeeps
// (TestEveryTableIsPurgedOrKept).
var purgeTables = []string{
	"config_drafts", "config_preflights", "config_operations", "config_runtime_state", "workspace_config", "role_bindings",
	"alert_mutes", "notification_deliveries", "alert_states", "alert_events", "v1_incidents", "syslog_messages",
	"port_traffic_limits", "port_attachments", "address_macs", "known_devices", "discovered_switches",
	"player_seat_bindings", "ping_target_windows", "custom_ping_dns_state", "custom_ping_endpoint_windows", "custom_ping_meta", "custom_ping_targets",
	"dns_generations", "dns_targets", "topology_changes", "topology_checkpoints", "topology_meta", "infra_wan_inventory",
	"snapshots", "inventory_events", "source_watermarks", "target_status",
	"link_evidence", "links", "port_bindings", "business_services", "port_components", "device_components", "device_live_view",
	"device_observations", "device_evidence", "management_addresses", "lag_members", "port_index_map", "port_names", "ports", "devices",
	"identity_reviews", "import_runs",
}

// purgeKeeps are the tables a deleted Workspace stays in, and why. Its ID is
// never used again, so none of it reaches another event.
var purgeKeeps = map[string]string{
	"workspace_lifecycle":        "the ID stays taken",
	"workspace_lifecycle_events": "who deleted it, and when",
	"workspace_state":            "revision counter",
	"audit_log":                  "append-only",
	"identity_decisions":         "append-only, with the reviews they decided",
	"workspace_archives":         "archives are files an Admin made by hand",
}

// purgeBatch and purgePause keep a purge out of the way: the collection and
// the alerts of the other events write between two batches.
const (
	purgeBatch = 500
	purgePause = 20 * time.Millisecond
)

// Purge removes the rows of a deleted Workspace, in small transactions, and
// returns how many. It can be cut off at any time and called again.
func (s *Service) Purge(ctx context.Context, ws string) (int64, error) {
	var total int64
	for _, table := range purgeTables {
		where := "workspace_id=?"
		if table == "identity_reviews" {
			where += " AND NOT EXISTS (SELECT 1 FROM identity_decisions d WHERE d.workspace_id=identity_reviews.workspace_id AND d.review_id=identity_reviews.id)"
		}
		for {
			var left bool
			if err := s.store.Reader().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE `+where+`)`, ws).Scan(&left); err != nil {
				return total, err
			}
			if !left {
				break
			}
			start := time.Now()
			var n int64
			err := s.store.Write(ctx, func(tx *sql.Tx) error {
				lc, err := LoadLifecycleTx(ctx, tx, ws)
				if err != nil {
					return err
				}
				if lc.State != StateDeleted {
					return apperr.Reasoned(apperr.CodeConflict, ReasonTransitionRejected, "only a deleted workspace is purged", map[string]any{"state": lc.State})
				}
				res, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE rowid IN (SELECT rowid FROM `+table+` WHERE `+where+` LIMIT ?)`, ws, purgeBatch)
				if err != nil {
					return fmt.Errorf("purge %s: %w", table, err)
				}
				n, err = res.RowsAffected()
				return err
			})
			if err != nil {
				return total, err
			}
			total += n
			select {
			case <-ctx.Done():
				return total, ctx.Err()
			case <-time.After(max(purgePause, time.Since(start))):
			}
		}
	}
	return total, nil
}

// Deleted lists the deleted Workspaces.
func (s *Service) Deleted(ctx context.Context) ([]string, error) {
	all, err := s.ListAll(ctx, nil, true)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, w := range all {
		if w.Lifecycle == StateDeleted {
			out = append(out, w.ID)
		}
	}
	return out, nil
}
