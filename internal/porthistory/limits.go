package porthistory

import (
	"context"
	"database/sql"
	"math"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Limit is the traffic somebody set for a port, above which it alerts; a
// direction without one never does.
type Limit struct {
	PortID    string   `json:"port_id"`
	InMbps    *float64 `json:"in_mbps"`
	OutMbps   *float64 `json:"out_mbps"`
	UpdatedAt string   `json:"updated_at"`
}

// MaxLimits bounds the ports of one Workspace with a limit.
const MaxLimits = 500

// maxMbps is above any port (1.6 Tbit/s).
const maxMbps = 1_600_000

// Limits returns the limits of ws by port. They are read once and kept:
// the alert evaluation asks every second.
func (s *Service) Limits(ctx context.Context, ws string) (map[string]Limit, error) {
	s.mu.Lock()
	l, ok := s.limits[ws]
	gen := s.limitsGen
	s.mu.Unlock()
	if ok {
		return l, nil
	}
	l = map[string]Limit{}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(r *sql.Rows) error {
			var x Limit
			if err := r.Scan(&x.PortID, &x.InMbps, &x.OutMbps, &x.UpdatedAt); err != nil {
				return err
			}
			l[x.PortID] = x
			return nil
		}, `SELECT port_id, in_mbps, out_mbps, updated_at FROM port_traffic_limits WHERE workspace_id=?`, ws)
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.limitsGen == gen {
		if s.limits == nil {
			s.limits = map[string]map[string]Limit{}
		}
		s.limits[ws] = l
	}
	s.mu.Unlock()
	return l, nil
}

// SetLimit sets the limits of a port; without any it has none.
func (s *Service) SetLimit(ctx context.Context, ws, actor, port string, in, out *float64, now time.Time) error {
	for _, v := range []*float64{in, out} {
		if v != nil && (math.IsNaN(*v) || *v <= 0 || *v > maxMbps) {
			return apperr.New(apperr.CodeBadRequest, "a limit is more than 0 and at most 1600000 Mbps")
		}
	}
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if in == nil && out == nil {
			_, err := tx.ExecContext(ctx, `DELETE FROM port_traffic_limits WHERE workspace_id=? AND port_id=?`, ws, port)
			return err
		}
		var known, others int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM ports WHERE workspace_id=? AND id=?),
			(SELECT count(*) FROM port_traffic_limits WHERE workspace_id=? AND port_id<>?)`, ws, port, ws, port).Scan(&known, &others); err != nil {
			return err
		}
		if known == 0 {
			return apperr.New(apperr.CodeNotFound, "port not found")
		}
		if others >= MaxLimits {
			return apperr.New(apperr.CodeConflict, "too many ports have a limit")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO port_traffic_limits (workspace_id, port_id, in_mbps, out_mbps, updated_by, updated_at) VALUES (?,?,?,?,?,?)
			ON CONFLICT (workspace_id, port_id) DO UPDATE SET in_mbps=excluded.in_mbps, out_mbps=excluded.out_mbps, updated_by=excluded.updated_by, updated_at=excluded.updated_at`,
			ws, port, in, out, actor, timefmt.Format(now))
		return err
	})
	s.mu.Lock()
	delete(s.limits, ws)
	s.limitsGen++
	s.mu.Unlock()
	return err
}
