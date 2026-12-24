package collect

import (
	"context"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// FDBTables returns the cached forwarding tables of ws that still belong
// to the device and boot epoch they were read from, without the entries
// whose port mapping has changed since. It reads no switch.
func (e *Engine) FDBTables(ctx context.Context, ws string, now time.Time) ([]snmp.FDBSnapshotDevice, error) {
	tables := e.d.FDB.SnapshotWorkspace(ws, now)
	type key struct {
		address string
		ifIndex int
		port    string
	}
	var claims []inventory.FDBClaim
	at := map[key]int{}
	for _, t := range tables {
		// One claim for the device itself, so an empty table is checked too.
		claims = append(claims, inventory.FDBClaim{Address: t.Address, DeviceID: t.DeviceID, Epoch: t.BootEpoch})
		at[key{address: t.Address}] = len(claims) - 1
		for _, x := range t.Entries {
			k := key{t.Address, x.IfIndex, x.PortID}
			if _, ok := at[k]; !ok {
				claims = append(claims, inventory.FDBClaim{Address: t.Address, DeviceID: t.DeviceID, Epoch: t.BootEpoch, IfIndex: x.IfIndex, PortID: x.PortID})
				at[k] = len(claims) - 1
			}
		}
	}
	active, verdicts, err := e.d.Inventory.VerifyFDBClaims(ctx, ws, snmp.ObservationSource, claims)
	if err != nil || !active {
		return nil, err
	}
	out := tables[:0]
	for _, t := range tables {
		if verdicts[at[key{address: t.Address}]] != inventory.FDBClaimCurrent {
			continue
		}
		kept := t.Entries[:0]
		for _, x := range t.Entries {
			if verdicts[at[key{t.Address, x.IfIndex, x.PortID}]] == inventory.FDBClaimCurrent {
				kept = append(kept, x)
			}
		}
		t.Entries = kept
		out = append(out, t)
	}
	return out, nil
}

// PortAliases returns the port descriptions (ifAlias) the last inventory
// read of each switch showed, by port ID.
func (e *Engine) PortAliases(ws string) map[string]string {
	out := map[string]string{}
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, d := range e.portOper {
		if strings.HasPrefix(key, ws+"|") {
			for id, a := range d.alias {
				out[id] = a
			}
		}
	}
	return out
}

// ParseSeatAlias returns the team and seat a port description names
// ("team X-Y").
func ParseSeatAlias(alias string) (team, seat int, ok bool) { return parseSeatAlias(alias) }
