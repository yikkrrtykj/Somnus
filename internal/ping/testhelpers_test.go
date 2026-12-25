package ping

import "context"

// Helpers only the tests use.

// History pages the resolution windows of one target (oldest first,
// generation > cursor, at most 200).
func (s *CustomStore) History(ctx context.Context, ws, id string, cursor int64) ([]Segment, bool, error) {
	rows, err := s.Store.Reader().QueryContext(ctx, `SELECT generation, ip, started_at, ended_at, sample_not_before FROM dns_generations
		WHERE workspace_id=? AND target_id=? AND generation > ? ORDER BY generation LIMIT 201`, ws, id, cursor)
	if err != nil {
		return nil, false, err
	}
	out, err := scanSegments(rows)
	if err != nil {
		return nil, false, err
	}
	more := len(out) > 200
	if more {
		out = out[:200]
	}
	return out, more, nil
}
