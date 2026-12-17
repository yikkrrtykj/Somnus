package snmp

import (
	"strings"
	"testing"
	"time"
)

// An undetermined epoch becomes a determined one after a few consistent
// reads, so boot continuity (and confirmed evidence) comes back without a
// reboot.
func TestUndeterminedEpochConfirmedByConsistentReads(t *testing.T) {
	tr := NewEpochTracker(10)
	tick := func(d time.Duration) uint32 { return uint32(d / (10 * time.Millisecond)) }
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	tr.Resolve("k", t0, tick(time.Hour))
	// Uptime 10 s short of what the earlier read implies: undetermined.
	t1 := t0.Add(5 * time.Minute)
	up := time.Hour + 5*time.Minute - 10*time.Second
	e, v := tr.Resolve("k", t1, tick(up))
	if v != EpochUndetermined || !strings.HasSuffix(e, "-u") {
		t.Fatalf("want undetermined -u epoch, got %s %s", e, v)
	}
	for i := 1; i <= undeterminedConfirmReads; i++ {
		ti := t1.Add(time.Duration(i) * 5 * time.Minute)
		e, v = tr.Resolve("k", ti, tick(up+time.Duration(i)*5*time.Minute))
		if v != EpochSame {
			t.Fatalf("read %d: verdict %s", i, v)
		}
		if got := strings.HasSuffix(e, "-u"); got != (i < undeterminedConfirmReads) {
			t.Fatalf("read %d: epoch %s", i, e)
		}
	}
	tn := t1.Add(time.Duration(undeterminedConfirmReads+1) * 5 * time.Minute)
	if !SameBoot(e, tn.Add(-5*time.Minute), tn, tick(up+time.Duration(undeterminedConfirmReads+1)*5*time.Minute)) {
		t.Fatalf("confirmed epoch %s does not prove continuity", e)
	}
	// A further inconsistent read starts over.
	e, v = tr.Resolve("k", tn, tick(up))
	if v != EpochUndetermined || !strings.HasSuffix(e, "-u") {
		t.Fatalf("want undetermined again, got %s %s", e, v)
	}
}
