package collect

import (
	"fmt"
	"testing"
	"time"

	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// BenchmarkTrackFDBMovesCoreSwitch compares a complete 50,000-entry
// forwarding table of a core with its previous read (nothing moved), as
// publishFDB does after every core read, under the engine's lock.
func BenchmarkTrackFDBMovesCoreSwitch(b *testing.B) {
	e := &Engine{fdbLast: map[string]*fdbPorts{}, fdbStreaks: map[string]map[fdbMacKey]*fdbStreak{}, ifNames: map[string]map[int]string{}}
	e.SetMACFlapSink(func(string, string, MACFlap, time.Time) {})
	fe := make([]snmp.FDBEntry, 50000)
	for i := range fe {
		fe[i] = snmp.FDBEntry{MAC: fmt.Sprintf("02:00:00:%02x:%02x:%02x", i>>16, (i>>8)&0xff, i&0xff), FDBID: 40 + i%2, IfIndex: 1 + i%48}
	}
	attr := snmp.FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true}
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	e.trackFDBMoves("ws", "10.0.0.1", attr, t0, fe, true, DefaultFDBPeriod)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		e.trackFDBMoves("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Minute), fe, true, DefaultFDBPeriod)
	}
}
