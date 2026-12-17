package collect

import (
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// An unchanged device has its identity confirmed only by the full read that
// follows the unchanged-refresh period, at the next inventory run. The FDB
// continuity window must outlast that gap, or FDB evidence of a healthy
// switch keeps dropping to Suspected.
func TestFDBContinuityOutlastsFullReadGap(t *testing.T) {
	e := NewEngine(Deps{})
	gap := e.d.UnchangedRefresh + DefaultInventoryPeriod
	if inventory.DefaultContinuityMax <= gap {
		t.Fatalf("continuity window %v is not longer than the full read gap %v", inventory.DefaultContinuityMax, gap)
	}
}
