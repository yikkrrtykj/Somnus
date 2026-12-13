package snmp

import (
	"strings"
	"testing"
	"time"
)

// The boot epoch is computed from the moment sysUpTime was read, not from
// the end of the run: a slow collection (timeouts, a large FDB table) must
// not turn a device that never rebooted into an undetermined "-u" epoch.
func TestBootEpochUsesSystemReadTime(t *testing.T) {
	meta := TargetMeta{Address: "192.0.2.10", Kind: "switch", Role: "access"}
	epochs := NewEpochTracker(4)
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	const upAtT0 = 360000 // 1 h in ticks

	report := func(systemAt time.Time, runLen time.Duration, ticks uint32) Report {
		return Report{Started: systemAt.Add(-50 * time.Millisecond), SystemAt: systemAt, Finished: systemAt.Add(runLen),
			SystemOK: true, System: System{SysObjectID: "1.3.6.1.4.1.9.1.1", UptimeTicks: ticks, IfNumber: -1}, Sections: map[string]Section{}}
	}
	first := Convert("ws1", "c", meta, report(t0, time.Second, upAtT0), epochs)
	// One hour later, the same boot; this run took 40 s to finish.
	t1 := t0.Add(time.Hour)
	second := Convert("ws1", "c", meta, report(t1, 40*time.Second, upAtT0+360000), epochs)
	if second.Verdict != EpochSame || second.Epoch != first.Epoch || strings.HasSuffix(second.Epoch, "-u") {
		t.Fatalf("slow run changed the boot epoch: first=%s second=%s verdict=%s", first.Epoch, second.Epoch, second.Verdict)
	}
	if !SameBoot(first.Epoch, t0, report(t1, 40*time.Second, upAtT0+360000).UptimeAt(), upAtT0+360000) {
		t.Fatal("SameBoot rejected the same boot on a slow run")
	}
	// A report without SystemAt still uses Finished.
	if r := (Report{Finished: t1}); !r.UptimeAt().Equal(t1) {
		t.Fatal("UptimeAt fallback")
	}
}
