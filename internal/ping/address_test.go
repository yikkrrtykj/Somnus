package ping

import (
	"context"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// A switch whose device record moved to another address (two switches taken
// for one did that every five minutes) is still pinged and judged at its
// address: up, and down when it stops answering, which is what the alert is
// made of. Its curve has no gap for the time nobody held the address.
func TestAddressWithoutItsDeviceIsStillJudged(t *testing.T) {
	const addr = "192.0.2.33"
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	start, lost := now.Add(-20*time.Minute), now.Add(-2*time.Minute)
	for _, down := range []bool{false, true} {
		st := testutil.Store(t)
		testutil.Workspace(t, st, "ws-a")
		seedDeviceB0(t, st, "ws-a", "dev-x", "switch", "access", "verified", "active", addr, start, &lost)
		seedDeviceB0(t, st, "ws-a", "dev-y", "switch", "access", "verified", "active", "192.0.2.25", lost, nil)
		cfg, err := Validate("ws-a", WorkspaceFile{Targets: []TargetFile{{Job: "infra-core-ping", Address: addr, Name: "office-2"}}})
		if err != nil {
			t.Fatal(err)
		}
		l := map[string]string{"job": "infra-core-ping", "target_ip": addr, "instance": addr}
		series := probes(l, start, now, time.Second, func(at time.Time) float64 {
			if down && at.After(now.Add(-20*time.Second)) {
				return 0
			}
			return 1
		}, nil, 4)
		attr := infra.StoreAttributor{Store: st}
		rt := NewRuntime(Options{Reader: &promqlFake{series: series}, Store: st, Attributor: attr, ActiveWorkspace: activeWSCheck(st), Now: func() time.Time { return now }})
		rt.Apply([]Config{cfg})
		if err := SyncTargetWindows(context.Background(), st, []Config{cfg}, start); err != nil {
			t.Fatal(err)
		}
		rt.Refresh(context.Background(), "ws-a")
		v, ok := rt.Get("ws-a")
		if !ok || len(v.Targets) != 1 {
			t.Fatalf("view = %+v", v)
		}
		want := "up"
		if down {
			want = "down"
		}
		if r := v.Targets[0]; r.State != want || r.Scope != "ok" || r.DeviceID != "" {
			t.Fatalf("down %v: state %q scope %q reason %q", down, r.State, r.Scope, r.Reason)
		}

		h := &Historian{Reader: &rangeFake{series: series}, Attributor: attr, Store: st, Retention: MaxHistorySpan, Timeout: 5 * time.Second, Now: func() time.Time { return now }}
		h.Init()
		res, err := h.Read(context.Background(), "ws-a", v, HistoryRequest{Keys: []string{v.Targets[0].Key}, Start: start, End: now},
			func(string) time.Duration { return time.Second })
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Series[0]; len(got.Segments) != 1 || got.Segments[0].Stats.Probes < 1190 {
			t.Fatalf("history has gaps: %+v", got)
		}
	}
}
