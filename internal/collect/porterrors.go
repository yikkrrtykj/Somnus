package collect

import (
	"context"

	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// PortErrors reads the error counters of a few ports of a planned target.
func (e *Engine) PortErrors(ctx context.Context, ws, address string, ports []int) (map[int]snmp.PortErrors, error) {
	e.mu.Lock()
	var target *Target
	for _, t := range e.active[ws].Targets {
		if t.Address.String() == address {
			target = &t
			break
		}
	}
	e.mu.Unlock()
	if target == nil {
		return nil, nil
	}
	s, err := e.seatSession(ctx, *target)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return snmp.ReadPortErrors(ctx, s, ports)
}
