package httpapi_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect/sched"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/discover"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

type fakeCollection struct{}

func (fakeCollection) Status() collect.Status {
	return collect.Status{Enabled: true, Workspaces: []string{"demo"}, Targets: 1,
		Scheduler: sched.Snapshot{At: time.Now(), Tasks: 1, QueueLimit: 10, Global: 4, Workspaces: map[string]sched.WorkspaceStats{"demo": {Tasks: 1, NeverSucceeded: 1}}},
		Counters:  map[string]int64{}, Gaps: map[string]int64{}, EpochVerdict: map[string]int64{}, Qualities: map[string]int64{}, Dispositions: map[string]int64{},
		RefreshStale: map[string]int64{"device_changed": 1}, FDB: snmp.NewFDBCache(snmp.DefaultFDBLimits(), time.Minute).Stats(),
		Plan: collect.PlanStatus{Generation: 1, State: "applied", AppliedAt: time.Now().UTC().Format(time.RFC3339Nano)}}
}

func (fakeCollection) Targets(ws string) []sched.TargetStatus {
	if ws != "demo" {
		return nil
	}
	return []sched.TargetStatus{{Key: sched.Key{Workspace: "demo", Source: "snmp", Target: "192.0.2.10", Class: "inventory"},
		Period: 5 * time.Minute, NextDue: time.Now()}}
}

func TestCollectionRoutes(t *testing.T) {
	e := setup(t)
	// Disabled: an explicit enabled=false, not empty numbers.
	admin := e.login("root")
	if d := data(admin.do("GET", "/api/v2/system/collection", nil, 200)); d["enabled"] != false || len(d) != 1 {
		t.Fatalf("disabled status: %v", d)
	}
	e.login("viewer").do("GET", "/api/v2/system/collection", nil, 403)

	e2 := e.serve(httpapi.Deps{Collection: fakeCollection{}})
	admin = e2.login("root")
	if d := data(admin.do("GET", "/api/v2/system/collection", nil, 200)); d["enabled"] != true || d["targets"] != float64(1) {
		t.Fatalf("status: %v", d)
	}
	// Targets are management addresses: identity value rights needed.
	e2.login("viewer").do("GET", "/api/v2/workspaces/demo/collection/targets", nil, 403)
	e2.login("stranger").do("GET", "/api/v2/workspaces/demo/collection/targets", nil, 404)
	got := data(e2.login("oper").do("GET", "/api/v2/workspaces/demo/collection/targets", nil, 200))
	if targets := got["targets"].([]any); len(targets) != 1 {
		t.Fatalf("targets: %v", got)
	}
}

type fakeDiscovery struct{}

func (fakeDiscovery) Status(ws string) (discover.Status, bool) {
	at := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	return discover.Status{Addresses: 31, LastSweep: at,
		Found: []discover.Found{{Address: netip.MustParseAddr("192.0.2.11"), Name: "SW-11", Role: "stage", FirstSeen: at.Add(-time.Hour), LastSeen: at},
			{Address: netip.MustParseAddr("192.0.2.12"), Role: "access", FirstSeen: at.Add(-time.Hour), LastSeen: at.Add(-time.Hour)}},
		Unconfirmed: []discover.Unconfirmed{{Address: netip.MustParseAddr("192.0.2.13"), Name: "L3", Verdict: discover.Unknown}}}, ws == "demo"
}

func TestCollectionDiscoveryRoute(t *testing.T) {
	const path = "/api/v2/workspaces/demo/collection/discovery"
	if d := data(setup(t).login("oper").do("GET", path, nil, 200)); d["enabled"] != false || len(d["switches"].([]any)) != 0 {
		t.Fatalf("disabled: %v", d)
	}
	e := setup(t).serve(httpapi.Deps{Discovery: fakeDiscovery{}})
	e.login("viewer").do("GET", path, nil, 403)
	d := data(e.login("oper").do("GET", path, nil, 200))
	sw := d["switches"].([]any)
	if d["enabled"] != true || d["addresses"] != float64(31) || len(sw) != 2 || len(d["unconfirmed"].([]any)) != 1 ||
		sw[0].(map[string]any)["role"] != "stage" ||
		sw[0].(map[string]any)["answering"] != true || sw[1].(map[string]any)["answering"] != false {
		t.Fatalf("%v", d)
	}
}
