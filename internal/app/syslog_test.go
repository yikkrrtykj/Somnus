package app

import (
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
