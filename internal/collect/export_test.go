package collect

import (
	"context"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// Production serves FDB evidence through LookupFDBEvidence; LookupFDB is
// the plain verified lookup the attribution tests read.

// LookupFDB returns where mac was learned in ws, checked against the
// database at lookup time. The cache holds what each read proved; this
// re-checks, in one read transaction, that the Workspace is active and that
// every confirmed attribution is still current (same holder, verified, not
// retired, same live boot epoch, ifIndex still mapped to the same stable
// port). An inactive Workspace serves nothing (and its entries are
// dropped). A confirmed location whose identity changed is served as
// unconfirmed, one whose port mapping changed without a port; in both the
// earlier attribution is kept under Historical only.
func (e *Engine) LookupFDB(ctx context.Context, ws, mac string, now time.Time) ([]snmp.FDBLocation, error) {
	locs := e.d.FDB.Lookup(ws, mac, now)
	var claims []inventory.FDBClaim
	var index []int
	for i, l := range locs {
		if l.Attribution == snmp.FDBConfirmed {
			claims = append(claims, inventory.FDBClaim{Address: l.Address, DeviceID: l.DeviceID, Epoch: l.BootEpoch, IfIndex: l.IfIndex, PortID: l.PortID})
			index = append(index, i)
		}
	}
	active, verdicts, err := e.d.Inventory.VerifyFDBClaims(ctx, ws, snmp.ObservationSource, claims)
	if err != nil {
		return nil, err
	}
	if !active {
		e.d.FDB.ForgetWorkspace(ws)
		e.count(e.counters, "fdb_lookup_inactive", 1)
		return nil, nil
	}
	for n, verdict := range verdicts {
		if verdict == inventory.FDBClaimCurrent {
			continue
		}
		l := &locs[index[n]]
		l.Historical = &snmp.FDBHistory{Reason: verdict, DeviceID: l.DeviceID, BootEpoch: l.BootEpoch, PortID: l.PortID}
		l.PortID, l.PortMapped = "", false
		if verdict == inventory.FDBClaimIdentityChanged {
			l.Attribution, l.Evidence, l.DeviceID, l.BootEpoch = snmp.FDBUnconfirmed, "", "", ""
		}
		e.count(e.counters, "fdb_lookup_"+verdict, 1)
	}
	return locs, nil
}
