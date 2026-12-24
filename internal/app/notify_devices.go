package app

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/discover"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// alertDevices lists the switches and firewalls that were read over SNMP
// and the APs of the controller, for the new device cards. A device that is
// only configured, or whose identity is in doubt, is not listed: it has not
// arrived yet. One that is configured, answers Ping and waits for its first
// SNMP read is listed as such.
func (a *App) alertDevices(ctx context.Context, ws string) ([]notify.Device, error) {
	var out []notify.Device
	polled := map[string][]string{} // device ID to its addresses
	known := map[string]bool{}      // every address of the inventory
	err := a.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT d.id, d.display_name,
				coalesce((SELECT min(m.address) FROM management_addresses m WHERE m.workspace_id=d.workspace_id AND m.device_id=d.id AND m.valid_to IS NULL), ''),
				coalesce((SELECT c.model FROM device_components c WHERE c.workspace_id=d.workspace_id AND c.device_id=d.id AND c.valid_to IS NULL
					AND c.class='stack_member' AND c.model <> '' ORDER BY c.slot LIMIT 1), ''), d.kind='firewall'
			FROM devices d WHERE d.workspace_id=? AND d.lifecycle='active' AND d.identity_state <> 'conflict'
				AND d.kind IN ('switch', 'router', 'firewall') AND d.role <> 'ap' ORDER BY d.id`, ws)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d notify.Device
			if err := rows.Scan(&d.ID, &d.Name, &d.Address, &d.Model, &d.Firewall); err != nil {
				return err
			}
			out = append(out, d)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		addrs, err := tx.QueryContext(ctx, `SELECT address, device_id FROM management_addresses WHERE workspace_id=? AND valid_to IS NULL`, ws)
		if err != nil {
			return err
		}
		defer addrs.Close()
		for addrs.Next() {
			var x, id string
			if err := addrs.Scan(&x, &id); err != nil {
				return err
			}
			known[x] = true
			polled[id] = append(polled[id], x)
		}
		return addrs.Err()
	})
	if err != nil {
		return nil, err
	}
	if a.Collection != nil {
		for i := range out {
			for _, addr := range polled[out[i].ID] {
				if model := a.Collection.Model(ws, addr); model != "" {
					out[i].Model = model
				}
			}
		}
		// The pair arrives as one firewall, at its shared address.
		out = slices.DeleteFunc(out, func(d notify.Device) bool {
			return slices.ContainsFunc(polled[d.ID], func(addr string) bool { return a.Collection.Unit(ws, addr) })
		})
	}
	if a.Ping != nil {
		if v, ok := a.Ping.Get(ws); ok {
			out = append(out, unreadDevices(v, known, time.Now())...)
		}
	}
	if a.Finder != nil {
		out = append(out, justFound(a.Finder.Found(ws), known, out, time.Now())...)
	}
	if a.Infra == nil {
		return out, nil
	}
	v, ok := a.Infra.Get(ws, true)
	if !ok || v.Snapshot == nil || v.Freshness != "fresh" || v.Snapshot.Wireless.Targets.State != "current" {
		return out, nil
	}
	for _, ap := range v.Snapshot.Wireless.Targets.Targets {
		if ap.MAC == "" {
			continue
		}
		out = append(out, notify.Device{ID: notify.APID(ap.MAC), Name: ap.Name, Address: ap.IP, Model: ap.Model, AP: true,
			Offline: ap.Online != nil && !*ap.Online})
	}
	return out, nil
}

// unreadGroups are the Ping groups of switches and firewalls. The units of
// a firewall pair do not arrive on their own.
var unreadGroups = map[string]bool{ping.GroupCore: true, ping.GroupDistribution: true, ping.GroupStage: true, ping.GroupFirewallVIP: true}

// unreadDevices are the configured switches and firewalls that answer Ping
// but are not in the inventory: a switch that was just plugged in is read
// over SNMP up to five minutes later.
func unreadDevices(v *ping.View, known map[string]bool, now time.Time) []notify.Device {
	valid := validAt(v.ValidUntil, now)
	var out []notify.Device
	for _, r := range v.Targets {
		if !unreadGroups[r.Group] || r.Origin == ping.OriginCustom || r.DeviceID != "" || known[r.Address] || targetPingState(valid, r, now) != pingUpNow {
			continue
		}
		out = append(out, notify.Device{ID: notify.UnreadID(r.Address), Name: r.Name, Address: r.Address, Unread: true})
	}
	return out
}

// justFound are the switches a range was just found to hold: they answered
// SNMP, and Ping has not said so yet.
func justFound(found []discover.Found, known map[string]bool, listed []notify.Device, now time.Time) []notify.Device {
	var out []notify.Device
	for _, f := range found {
		addr := f.Address.String()
		if known[addr] || now.Sub(f.LastSeen) > time.Minute || slices.ContainsFunc(listed, func(d notify.Device) bool { return d.Address == addr }) {
			continue
		}
		name := f.Name
		if name == "" {
			name = addr
		}
		out = append(out, notify.Device{ID: notify.UnreadID(addr), Name: name, Address: addr, Unread: true})
	}
	return out
}
