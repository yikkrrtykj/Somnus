package inventory

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
)

// ObservationStats summarises the observation log (no raw evidence).
type ObservationStats struct {
	Total        int64            `json:"total"`
	Dispositions map[string]int64 `json:"dispositions"`
}

// ObservationsFor counts observations of one device by disposition.
func (r *Repository) ObservationsFor(ctx context.Context, ws, deviceID string) (ObservationStats, error) {
	stats := ObservationStats{Dispositions: map[string]int64{}}
	err := r.read(ctx, func(tx *sql.Tx) error {
		return eachRow(ctx, tx, `SELECT disposition, count(*) FROM device_observations WHERE workspace_id=? AND device_id=? GROUP BY disposition`, []any{ws, deviceID}, func(scan func(...any) error) error {
			var disposition string
			var n int64
			if err := scan(&disposition, &n); err != nil {
				return err
			}
			stats.Dispositions[disposition] = n
			stats.Total += n
			return nil
		})
	})
	return stats, err
}

// Business service bindings have no production writer yet (no page or API
// creates a service); the readers (topology inspector, inventory query,
// configuration export) are tested against rows these helpers write.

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
