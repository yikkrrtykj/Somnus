package players

import (
	"context"
	"time"
)

// Helpers only the tests use.

// Discover merges static configuration with confirmed IF-MIB seat ports,
// bounded SNMP ARP+FDB wired discovery, and ARP-MAC wireless discovery.
// Static golden behaviour is unchanged when arp == nil && seats == nil.
func Discover(ctx context.Context, ws string, c Config, arp ARPLookup, seats SeatPortLookup, fdb FDBLookup, now time.Time) DiscoverResult {
	return discover(ctx, ws, c, arp, seats, fdb, nil, now)
}
