package players

import (
	"context"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// Targets returns the player-ping targets of a configuration (V1 dedupe:
// static entries only, first wins).
func Targets(c Config) []ping.Target {
	return TargetsFromEntries(c.Static)
}

// Build computes the seat view. results are the Workspace's published Ping
// results (player-ping only are used); fdb may be nil (positions unknown).
func Build(ctx context.Context, ws string, c Config, results []ping.Result, fdb FDBLookup, now time.Time) View {
	return BuildWithDiscovery(ctx, ws, c, DiscoverResult{
		Static:    c.Static,
		MACs:      c.MACs,
		SeatPorts: c.SeatPorts,
		Discovery: "static_only",
		Warnings:  c.Warnings,
	}, results, fdb, now)
}
