package app

import (
	"context"
	"database/sql"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
)

// alertDevices lists the switches and firewalls that were read over SNMP
// and the APs of the controller, for the new device cards. A device that is
// only configured, or whose identity is in doubt, is not listed: it has not
// arrived yet.
func (a *App) alertDevices(ctx context.Context, ws string) ([]notify.Device, error) {
	var out []notify.Device
	err := a.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT d.id, d.display_name,
				coalesce((SELECT min(m.address) FROM management_addresses m WHERE m.workspace_id=d.workspace_id AND m.device_id=d.id AND m.valid_to IS NULL), ''),
				coalesce((SELECT c.model FROM device_components c WHERE c.workspace_id=d.workspace_id AND c.device_id=d.id AND c.valid_to IS NULL
					AND c.class='stack_member' AND c.model <> '' ORDER BY c.slot LIMIT 1), '')
			FROM devices d WHERE d.workspace_id=? AND d.lifecycle='active' AND d.identity_state <> 'conflict'
				AND d.kind IN ('switch', 'router', 'firewall') AND d.role <> 'ap' ORDER BY d.id`, ws)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d notify.Device
			if err := rows.Scan(&d.ID, &d.Name, &d.Address, &d.Model); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if a.Infra == nil {
		return out, nil
	}
	v, ok := a.Infra.Get(ws, true)
	if !ok || v.Snapshot == nil || v.Freshness != "fresh" || v.Snapshot.Wireless.Targets.State != "current" {
		return out, nil
	}
	for _, ap := range v.Snapshot.Wireless.Targets.Targets {
		if ap.MAC == "" || ap.Online != nil && !*ap.Online {
			continue
		}
		out = append(out, notify.Device{ID: "ap:" + ap.MAC, Name: ap.Name, Address: ap.IP, Model: ap.Model, AP: true})
	}
	return out, nil
}
