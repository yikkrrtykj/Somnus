package snmp

import (
	"testing"
	"time"
)

// The clock of the server was set: the devices have not restarted.
func TestEpochClockSet(t *testing.T) {
	start := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	for _, step := range []time.Duration{8 * time.Hour, -8 * time.Hour} {
		tr := NewEpochTracker(10)
		up := 72 * time.Hour
		read := func(at time.Time, up time.Duration) (string, string) {
			return tr.Resolve("sw", at, uint32(up/(10*time.Millisecond)))
		}
		read(start, up)
		tr.ClockSet(step)
		at := start.Add(step + 5*time.Minute)
		epoch, verdict := read(at, up+5*time.Minute)
		if want := epochName(start.Add(step-up), false); epoch != want || verdict != EpochFirst {
			t.Errorf("step %s: %s %s, want %s", step, epoch, verdict, want)
		}
		if next, verdict := read(at.Add(time.Minute), up+6*time.Minute); next != epoch || verdict != EpochSame {
			t.Errorf("step %s: then %s %s", step, next, verdict)
		}
		// A jump by anything else stays in doubt.
		if _, verdict := read(at.Add(2*time.Minute), 30*time.Hour*3); verdict != EpochUndetermined {
			t.Errorf("step %s: %s", step, verdict)
		}
	}
}
