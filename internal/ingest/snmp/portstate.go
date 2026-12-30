package snmp

import (
	"context"
	"errors"
)

// ErrPortStateIncomplete means ifName / ifOperStatus could not be read in
// full, so no port may be judged recovered from it.
var ErrPortStateIncomplete = errors.New("port state read incomplete")

// MaxPortStateRows bounds one port-state read (two IF-MIB columns).
const MaxPortStateRows = 1024

// PortOperStates reads ifName and ifOperStatus and returns the operational
// status (1 up, 2 down, 7 lowerLayerDown, ...) by interface name (ifName,
// else ifDescr). It is the confirmation a switch-log alert waits on: a
// port shut by err-disable, BPDU guard or loop detection is down until it
// comes back. Only a complete read is returned.
func PortOperStates(ctx context.Context, s *Session) (map[string]int, error) {
	t := walkColumns(ctx, s, MaxPortStateRows, oidIfOperStatus, oidIfName, oidIfDescr)
	if t.status != SectionComplete {
		if t.err != nil {
			return nil, t.err
		}
		return nil, ErrPortStateIncomplete
	}
	out := make(map[string]int, len(t.rows))
	for _, idx := range sortedIndexes(t.rows) { // of two of a name always the same one
		row := t.rows[idx]
		if _, ok := singleIndex(idx); !ok {
			continue
		}
		name := strOf(row[1])
		if name == "" {
			name = strOf(row[2])
		}
		st, ok := intOf(row[0])
		if name == "" || len(name) > 128 || !ok {
			continue
		}
		out[name] = st
	}
	return out, nil
}
