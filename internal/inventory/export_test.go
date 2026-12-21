package inventory

import (
	"context"
	"database/sql"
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
