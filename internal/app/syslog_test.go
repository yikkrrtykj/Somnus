package app

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// A switch log reaches the alert signals of its Workspace only, under the
// Workspace's own rules, and leaves when the Workspace is forgotten.
func TestSyslogRuntimeFeedsNetworkSignals(t *testing.T) {
	rt := &syslogRuntime{Tracker: syslog.NewTracker(), Store: syslog.NewStore(nil, time.Hour, 1000)}
	a := &App{Syslog: rt}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	src := netip.MustParseAddr("192.0.2.20")
	line := "%CDP-4-NATIVE_VLAN_MISMATCH: Native VLAN mismatch discovered on GigabitEthernet1/0/5 (100), with SW-B GigabitEthernet1/0/7 (200)."
	rt.handle("ws-a", src, syslog.Frame{Severity: 4, Text: line}, now)

	sigs := a.syslogSignals("ws-a", now.Add(time.Second))
	if len(sigs) != 1 || sigs[0].Category != notify.CategoryNetwork || sigs[0].Status != notify.StatusProblem ||
		sigs[0].Subject != "192.0.2.20" || sigs[0].Detail[notify.DetailAddress] != "192.0.2.20" {
		t.Fatalf("signals = %+v", sigs)
	}
	if got := a.syslogSignals("ws-b", now); len(got) != 0 {
		t.Fatalf("another workspace sees %+v", got)
	}
	if rt.Store.Stats().Queued != 1 {
		t.Fatalf("store stats = %+v", rt.Store.Stats())
	}

	// A Workspace that turned native-VLAN alerts off raises nothing new.
	rt.configure("ws-c", wsconfig.Notification{NetworkEventKinds: &[]string{syslog.KindMACFlap}})
	rt.handle("ws-c", src, syslog.Frame{Severity: 4, Text: line}, now)
	if got := a.syslogSignals("ws-c", now.Add(time.Second)); len(got) != 0 {
		t.Fatalf("disabled kind raised %+v", got)
	}

	rt.Tracker.Forget("ws-a")
	if got := a.syslogSignals("ws-a", now.Add(2*time.Second)); len(got) != 0 {
		t.Fatalf("forgotten workspace keeps %+v", got)
	}
	var none *syslogRuntime
	none.configure("ws-a", wsconfig.Notification{}) // nil runtime is a no-op
	if (&App{}).syslogSignals("ws-a", now) != nil {
		t.Fatal("no runtime, no signals")
	}
}

// The port check reads only devices with open port-shutting events, one
// read per device, and a failed read changes nothing.
func TestSyslogPortCheckConfirmsRecovery(t *testing.T) {
	rt := &syslogRuntime{Tracker: syslog.NewTracker(), Store: syslog.NewStore(nil, time.Hour, 1000)}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	loop := func(port string) string {
		return "%ETHCNTR-3-LOOP_BACK_DETECTED: Keepalive packet loop-back detected on " + port + "."
	}
	good, bad := netip.MustParseAddr("192.0.2.20"), netip.MustParseAddr("192.0.2.21")
	rt.handle("ws-a", good, syslog.Frame{Text: loop("Gi1/0/3")}, now)
	rt.handle("ws-a", good, syslog.Frame{Text: loop("Gi1/0/4")}, now)
	rt.handle("ws-b", bad, syslog.Frame{Text: loop("Gi1/0/3")}, now)
	rt.handle("ws-a", good, syslog.Frame{Text: "%CDP-4-NATIVE_VLAN_MISMATCH: Native VLAN mismatch discovered on Gi1/0/9 (1), with SW-B Gi1/0/2 (2)."}, now)
	now = now.Add(syslog.Correlation)
	rt.Tracker.Tick(now)

	var reads []string
	rt.readPorts = func(_ context.Context, ws string, addr netip.Addr) (map[string]int, error) {
		reads = append(reads, ws+"|"+addr.String())
		if addr == bad {
			return nil, errors.New("timeout")
		}
		return map[string]int{"GigabitEthernet1/0/3": 1, "GigabitEthernet1/0/4": 1}, nil
	}
	var failures []string
	rt.checkPorts(context.Background(), func() time.Time { return now }, func(ws, host string, _ error) {
		failures = append(failures, ws+"|"+host)
	})
	if len(reads) != 2 || reads[0] != "ws-a|192.0.2.20" || reads[1] != "ws-b|192.0.2.21" {
		t.Fatalf("reads = %v", reads)
	}
	if len(failures) != 1 || failures[0] != "ws-b|192.0.2.21" {
		t.Fatalf("failures = %v", failures)
	}

	later := now.Add(syslog.RecoverStable + time.Second)
	for _, s := range rt.Tracker.Signals("ws-a", later, nil) {
		if s.Class == notify.ClassNetLoopback && s.Status != notify.StatusOK {
			t.Fatalf("up port did not recover %+v", s)
		}
	}
	for _, s := range rt.Tracker.Signals("ws-b", later, nil) {
		if s.Status != notify.StatusProblem {
			t.Fatal("a failed read recovered an event")
		}
	}

	// Once nothing is open in ws-a, only ws-b is read.
	reads = nil
	rt.checkPorts(context.Background(), func() time.Time { return later }, nil)
	if len(reads) != 1 || reads[0] != "ws-b|192.0.2.21" {
		t.Fatalf("reads after recovery = %v", reads)
	}
}

// With more devices than one round reads, the next round goes on where the
// last stopped, so a device late in the order is still checked even when
// the first ones stay down.
func TestSyslogPortCheckRotatesAcrossRounds(t *testing.T) {
	rt := &syslogRuntime{Tracker: syslog.NewTracker(), Store: syslog.NewStore(nil, time.Hour, 1000)}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	total := portCheckMaxHosts + 4
	for i := 0; i < total; i++ {
		src := netip.AddrFrom4([4]byte{192, 0, 2, byte(10 + i)})
		rt.handle("ws-a", src, syslog.Frame{Text: "%ETHCNTR-3-LOOP_BACK_DETECTED: Keepalive packet loop-back detected on Gi1/0/1."}, now)
	}
	rt.Tracker.Tick(now.Add(syslog.Correlation))
	seen := map[string]int{}
	rt.readPorts = func(_ context.Context, _ string, addr netip.Addr) (map[string]int, error) {
		seen[addr.String()]++
		return map[string]int{"Gi1/0/1": 2}, nil
	}
	rt.checkPorts(context.Background(), time.Now, nil)
	if len(seen) != portCheckMaxHosts {
		t.Fatalf("first round read %d devices", len(seen))
	}
	rt.checkPorts(context.Background(), time.Now, nil)
	if len(seen) != total {
		t.Fatalf("after two rounds %d of %d devices were read", len(seen), total)
	}
}
