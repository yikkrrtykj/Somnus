package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
)

// Helpers only the tests use.

// CreateService adds a business service.
func (r *Repository) CreateService(ctx context.Context, ws, name, kind, redundancy string, at time.Time) (string, error) {
	id := NewID("svc")
	err := r.store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO business_services (workspace_id, id, name, kind, redundancy, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			ws, id, name, kind, redundancy, ts(at)); err != nil {
			return err
		}
		_, err := storage.BumpState(ctx, tx, ws, at)
		return err
	})
	return id, err
}

// BindPort records a business binding; earlier bindings stay as history.
func (r *Repository) BindPort(ctx context.Context, ws, serviceID, portID, role, source string, at time.Time) error {
	switch role {
	case "primary", "standby", "member":
	default:
		return apperr.New(apperr.CodeBadRequest, "invalid binding role")
	}
	return r.store.Write(ctx, func(tx *sql.Tx) error {
		var device string
		err := tx.QueryRowContext(ctx, `SELECT device_id FROM ports WHERE workspace_id=? AND id=?`, ws, portID).Scan(&device)
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.CodeNotFound, "port not found in workspace")
		}
		if err != nil {
			return err
		}
		now := ts(at)
		if _, err := tx.ExecContext(ctx, `UPDATE port_bindings SET valid_to=? WHERE workspace_id=? AND service_id=? AND role=? AND valid_to IS NULL AND role <> 'member'`,
			now, ws, serviceID, role); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO port_bindings (workspace_id, service_id, device_id, port_id, role, source, valid_from) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			ws, serviceID, device, portID, role, source, now); err != nil {
			if strings.Contains(err.Error(), "FOREIGN KEY") {
				return apperr.New(apperr.CodeNotFound, "service not found in workspace")
			}
			return err
		}
		if err := appendEvent(ctx, tx, ws, now, "port_bound", portID, map[string]any{"service": serviceID, "role": role}); err != nil {
			return err
		}
		_, err = storage.BumpState(ctx, tx, ws, at)
		return err
	})
}

// EventsPage returns change-log entries after a sequence number.
func (r *Repository) EventsPage(ctx context.Context, ws string, page Page) ([]EventView, string, error) {
	return readPage(ctx, r, page, func(v EventView) string { return strconv.Itoa(v.Seq) }, func(tx *sql.Tx, limit int) ([]EventView, error) {
		after, err := intCursor(page)
		if err != nil {
			return nil, err
		}
		var out []EventView
		err = eachRow(ctx, tx, `SELECT seq, at, kind, subject_id, detail FROM inventory_events WHERE workspace_id=? AND seq>? ORDER BY seq LIMIT ?`, []any{ws, after, limit}, func(scan func(...any) error) error {
			var v EventView
			var detail string
			if err := scan(&v.Seq, &v.At, &v.Kind, &v.Subject, &detail); err != nil {
				return err
			}
			v.Detail = json.RawMessage(detail)
			out = append(out, v)
			return nil
		})
		return out, err
	})
}

// BindingsPage lists business bindings, current and historical, in insertion order.
func (r *Repository) BindingsPage(ctx context.Context, ws string, page Page) ([]BindingView, string, error) {
	return readPage(ctx, r, page, func(v BindingView) string { return v.Key }, func(tx *sql.Tx, limit int) ([]BindingView, error) {
		after, err := intCursor(page)
		if err != nil {
			return nil, err
		}
		var out []BindingView
		err = eachRow(ctx, tx, `SELECT b.rowid, b.service_id, s.name, s.kind, b.device_id, b.port_id, b.role, b.source, b.valid_from, b.valid_to
			FROM port_bindings b JOIN business_services s ON s.workspace_id=b.workspace_id AND s.id=b.service_id
			WHERE b.workspace_id=? AND b.rowid > ? ORDER BY b.rowid LIMIT ?`, []any{ws, after, limit}, func(scan func(...any) error) error {
			var v BindingView
			var key int64
			if err := scan(&key, &v.ServiceID, &v.ServiceName, &v.ServiceKind, &v.DeviceID, &v.PortID, &v.Role, &v.Source, &v.From, &v.To); err != nil {
				return err
			}
			v.Key = strconv.FormatInt(key, 10)
			out = append(out, v)
			return nil
		})
		return out, err
	})
}

// LinksPage lists links ordered by id; expired ones only when includeExpired.
func (r *Repository) LinksPage(ctx context.Context, ws string, includeExpired bool, page Page) ([]LinkView, string, error) {
	return readPage(ctx, r, page, func(l LinkView) string { return l.ID }, func(tx *sql.Tx, limit int) ([]LinkView, error) {
		query := `SELECT id, a_device_id, a_port_id, b_device_id, b_port_id, state, first_seen, last_seen, expires_at FROM links WHERE workspace_id=? AND id > ?`
		if !includeExpired {
			query += ` AND state='active'`
		}
		var out []LinkView
		index := map[string]int{}
		var ids []string
		err := eachRow(ctx, tx, query+` ORDER BY id LIMIT ?`, []any{ws, page.After, limit}, func(scan func(...any) error) error {
			l := LinkView{Sources: []string{}}
			if err := scan(&l.ID, &l.ADeviceID, &l.APortID, &l.BDeviceID, &l.BPortID, &l.State, &l.FirstSeen, &l.LastSeen, &l.ExpiresAt); err != nil {
				return err
			}
			index[l.ID] = len(out)
			ids = append(ids, l.ID)
			out = append(out, l)
			return nil
		})
		if err != nil || len(ids) == 0 {
			return out, err
		}
		return out, eachRow(ctx, tx, `SELECT DISTINCT link_id, source FROM link_evidence WHERE workspace_id=? AND link_id IN (`+placeholders(len(ids))+`) ORDER BY link_id, source`, idArgs(ws, ids), func(scan func(...any) error) error {
			var link, source string
			if err := scan(&link, &source); err != nil {
				return err
			}
			out[index[link]].Sources = append(out[index[link]].Sources, source)
			return nil
		})
	})
}

func fillPorts(ctx context.Context, tx *sql.Tx, ws string, ports []PortView) error {
	if len(ports) == 0 {
		return nil
	}
	index := map[string]int{}
	ids := make([]string, len(ports))
	for i := range ports {
		index[ports[i].ID] = i
		ids[i] = ports[i].ID
	}
	in := `(` + placeholders(len(ids)) + `)`
	err := eachRow(ctx, tx, `SELECT member_port_id, lag_port_id FROM lag_members WHERE workspace_id=? AND valid_to IS NULL AND member_port_id IN `+in, idArgs(ws, ids), func(scan func(...any) error) error {
		var member, lag string
		if err := scan(&member, &lag); err != nil {
			return err
		}
		ports[index[member]].LagParentID = &lag
		return nil
	})
	if err != nil {
		return err
	}
	err = eachRow(ctx, tx, `SELECT port_id, if_index, boot_epoch, valid_from, valid_to FROM port_index_map WHERE workspace_id=? AND port_id IN `+in+` ORDER BY port_id, valid_from`, idArgs(ws, ids), func(scan func(...any) error) error {
		var port string
		var v IndexView
		if err := scan(&port, &v.IfIndex, &v.BootEpoch, &v.From, &v.To); err != nil {
			return err
		}
		ports[index[port]].Indexes = append(ports[index[port]].Indexes, v)
		return nil
	})
	if err != nil {
		return err
	}
	return eachRow(ctx, tx, `SELECT port_id, name, valid_from, valid_to FROM port_names WHERE workspace_id=? AND port_id IN `+in+` ORDER BY port_id, valid_from`, idArgs(ws, ids), func(scan func(...any) error) error {
		var port string
		var v NameView
		if err := scan(&port, &v.Name, &v.From, &v.To); err != nil {
			return err
		}
		ports[index[port]].Names = append(ports[index[port]].Names, v)
		return nil
	})
}

// PortsPage lists ports of ws (optionally of one device) ordered by id, with
// LAG parent, ifIndex and name history batched per page.
func (r *Repository) PortsPage(ctx context.Context, ws, deviceID string, page Page) ([]PortView, string, error) {
	return readPage(ctx, r, page, func(p PortView) string { return p.ID }, func(tx *sql.Tx, limit int) ([]PortView, error) {
		query := `SELECT id, device_id, name_key, display_name, kind, state FROM ports WHERE workspace_id=? AND id > ?`
		args := []any{ws, page.After}
		if deviceID != "" {
			query += ` AND device_id=?`
			args = append(args, deviceID)
		}
		var out []PortView
		err := eachRow(ctx, tx, query+` ORDER BY id LIMIT ?`, append(args, limit), func(scan func(...any) error) error {
			p := PortView{Indexes: []IndexView{}, Names: []NameView{}}
			if err := scan(&p.ID, &p.DeviceID, &p.NameKey, &p.DisplayName, &p.Kind, &p.State); err != nil {
				return err
			}
			out = append(out, p)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return out, fillPorts(ctx, tx, ws, out)
	})
}

// intCursor parses a numeric page position (0 when absent).
func intCursor(page Page) (int64, error) {
	if page.After == "" {
		return 0, nil
	}
	after, err := strconv.ParseInt(page.After, 10, 64)
	if err != nil || after < 0 {
		return 0, apperr.New(apperr.CodeBadRequest, "invalid page position")
	}
	return after, nil
}

// EventView is one change-log entry.
type EventView struct {
	Seq     int             `json:"seq"`
	At      string          `json:"at"`
	Kind    string          `json:"kind"`
	Subject string          `json:"subject_id"`
	Detail  json.RawMessage `json:"detail"`
}

// BindingView is a business binding window.
type BindingView struct {
	Key         string `json:"key"`
	ServiceID   string `json:"service_id"`
	ServiceName string `json:"service_name"`
	ServiceKind string `json:"service_kind"`
	DeviceID    string `json:"device_id"`
	PortID      string `json:"port_id"`
	Role        string `json:"role"`
	Source      string `json:"source"`
	Window
}

// LinkView is a link between two stable ports.
type LinkView struct {
	ID        string   `json:"id"`
	ADeviceID string   `json:"a_device_id"`
	APortID   string   `json:"a_port_id"`
	BDeviceID string   `json:"b_device_id"`
	BPortID   string   `json:"b_port_id"`
	State     string   `json:"state"`
	FirstSeen string   `json:"first_seen"`
	LastSeen  string   `json:"last_seen"`
	ExpiresAt string   `json:"expires_at"`
	Sources   []string `json:"sources"`
}

// PortView is a port with its index and name history.
type PortView struct {
	ID          string      `json:"id"`
	DeviceID    string      `json:"device_id"`
	NameKey     string      `json:"name_key"`
	DisplayName string      `json:"display_name"`
	Kind        string      `json:"kind"`
	State       string      `json:"state"`
	LagParentID *string     `json:"lag_parent_id"`
	Indexes     []IndexView `json:"if_index_history"`
	Names       []NameView  `json:"name_history"`
}

// NameView is one display name window.
type NameView struct {
	Name string `json:"name"`
	Window
}

// IndexView is one ifIndex mapping window.
type IndexView struct {
	IfIndex   int    `json:"if_index"`
	BootEpoch string `json:"boot_epoch"`
	Window
}
