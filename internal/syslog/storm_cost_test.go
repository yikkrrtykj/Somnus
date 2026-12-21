package syslog

import (
	"fmt"
	"testing"
	"time"
)

// stormSite is a site in a log storm: stormHosts switches, each with
// stormPortsPerHost open port events (storm control, err-disable, loopback,
// native VLAN), so the tracker holds a realistic number of actives when the
// lines arrive.
const (
	stormHosts        = 250
	stormPortsPerHost = 8
)

func stormHost(i int) string { return fmt.Sprintf("10.20.%d.%d", i/250, 1+i%250) }

func stormTracker(now time.Time) *Tracker {
	tr := NewTracker()
	tr.Configure("ws", Config{Kinds: []string{"all"}})
	kinds := []string{KindStorm, KindErrDisable, KindLoopback, KindNativeVLAN}
	for h := range stormHosts {
		host := stormHost(h)
		for p := range stormPortsPerHost {
			ev := Event{Kind: kinds[p%len(kinds)], Port: fmt.Sprintf("GigabitEthernet1/0/%d", p+1)}
			tr.fireLocked("ws", host, ev, now, nil)
		}
	}
	return tr
}

// stormLines is a storm mix of what a site's switches send: link and line
// protocol flaps, storm control, MAC flaps and ordinary noise.
func stormLines() []string {
	var out []string
	for p := range 48 {
		out = append(out,
			fmt.Sprintf("%%LINK-3-UPDOWN: Interface GigabitEthernet1/0/%d, changed state to down", p+1),
			fmt.Sprintf("%%LINEPROTO-5-UPDOWN: Line protocol on Interface GigabitEthernet1/0/%d, changed state to up", p+1),
			fmt.Sprintf("%%STORM_CONTROL-3-FILTERED: A packet storm was detected on Gi1/0/%d. A packet filter action has been applied on the interface.", p+1),
			fmt.Sprintf("%%SW_MATM-4-MACFLAP_NOTIF: Host 0011.2233.%04x in vlan 10 is flapping between port Gi1/0/%d and port Gi1/0/48", p, p+1),
			"%SYS-5-CONFIG_I: Configured from console by admin on vty0 (192.0.2.10)",
			fmt.Sprintf("%%DOT1X-5-FAIL: Authentication failed for client (0011.2233.%04x) on Interface Gi1/0/%d AuditSessionID 0A0A0A0A", p, p+1),
		)
	}
	return out
}

func BenchmarkObserveStormMix(b *testing.B) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	tr := stormTracker(now)
	lines := stormLines()
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		// One second of the storm spread over the site's switches: the
		// sweep runs at most once per second, as in production.
		tr.Observe("ws", stormHost(i%stormHosts), lines[i%len(lines)], now.Add(time.Duration(i)*100*time.Microsecond))
		i++
	}
}

// Ordinary lines (no event, no link state) are most of a busy site's log.
func BenchmarkObserveNoise(b *testing.B) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	tr := stormTracker(now)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		tr.Observe("ws", stormHost(i%stormHosts), "%SYS-5-CONFIG_I: Configured from console by admin on vty0 (192.0.2.10)", now.Add(time.Duration(i)*100*time.Microsecond))
		i++
	}
}

func BenchmarkParseFrameStorm(b *testing.B) {
	raw := []byte("<189>1234: Dec 18 10:00:00.000: %LINK-3-UPDOWN: Interface GigabitEthernet1/0/17, changed state to down")
	b.ReportAllocs()
	for b.Loop() {
		_ = ParseFrame(raw)
	}
}
