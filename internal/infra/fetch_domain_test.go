package infra

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

// failIfReader fails every request whose PromQL contains sub.
type failIfReader struct {
	fakeReader
	sub string
}

func (r *failIfReader) QueryRawSamples(ctx context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	if strings.Contains(q, r.sub) {
		r.calls.Add(1)
		return nil, &prom.QueryError{Kind: "timeout"}
	}
	return r.fakeReader.QueryRawSamples(ctx, q, at)
}

// A business_vlan request failure must not mark the resource domain's
// interface errors (same job infra-switch-ifmib) as source_error when the
// resource's own request succeeded: request errors are kept per domain.
func TestJobErrorsStayInTheirDomain(t *testing.T) {
	a := "192.0.2.6"
	from := end.Add(-10 * time.Minute)
	c := func(v float64) func(time.Time) float64 { return func(time.Time) float64 { return v } }
	series := []Series{
		res("cpmCPUTotal5minRev", ResourceJob, a, map[string]string{"cpmCPUTotalIndex": "1"}, every(2*time.Minute, from, end, c(12))),
		res("ciscoMemoryPoolUsed", ResourceJob, a, map[string]string{"ciscoMemoryPoolType": "1"}, every(2*time.Minute, from, end, c(300))),
		res("ciscoMemoryPoolFree", ResourceJob, a, map[string]string{"ciscoMemoryPoolType": "1"}, every(2*time.Minute, from, end, c(700))),
		res("sysUpTime", UptimeJob, a, nil, every(10*time.Minute, from, end, c(360000))),
		res("ifInErrors", ErrorsJob, a, map[string]string{"ifIndex": "1"}, every(30*time.Second, from, end, c(5))),
		res("ifInDiscards", ErrorsJob, a, map[string]string{"ifIndex": "1"}, every(30*time.Second, from, end, c(5))),
	}
	cfg := Config{WorkspaceID: "ws", FirewallScrapeInterval: 10 * time.Second, SwitchIfmibInterval: 30 * time.Second,
		VLANs:     []VLAN{{ID: "svi:192.0.2.5|vlan20", Interface: "Vlan20", VLANFile: VLANFile{Name: "v20", Purpose: "player", Target: "192.0.2.5", VLAN: 20}}},
		Resources: []Resource{{ID: "res:" + a, ResourceFile: ResourceFile{Name: "sw", Address: a, Vendor: "cisco"}}}}
	run := func(sub string) DeviceResources {
		rd := &failIfReader{fakeReader: fakeReader{series: series}, sub: sub}
		rt := NewRuntime(Options{Reader: rd, Store: &memStore{inv: map[string]Inventory{}}, Attributor: &autoAttributor{}, Now: func() time.Time { return end }})
		rt.Apply(Plan{Workspaces: []Config{cfg}})
		if err := rt.Refresh(context.Background(), "ws"); err != nil {
			t.Fatal(err)
		}
		v, ok := rt.Get("ws", true)
		if !ok {
			t.Fatal("nothing published")
		}
		return v.Snapshot.Resources[0]
	}
	healthy := run("never-matches")
	if healthy.ErrorPorts.State != "ok" || healthy.UptimeSeconds.State != "ok" {
		t.Fatalf("baseline: errors=%+v uptime=%+v", healthy.ErrorPorts, healthy.UptimeSeconds)
	}
	// Only the business VLAN requests (they carry an ifName matcher) fail.
	r := run("ifName")
	if r.ErrorPorts.Reason == "source_error" {
		t.Errorf("resource error_ports = source_error after a business_vlan failure: %+v", r.ErrorPorts)
	}
}

// A budget_exceeded domain waits its cadence like any other domain rather
// than being requested in full on every refresh.
func TestBudgetExceededDomainWaitsItsCadence(t *testing.T) {
	from := end.Add(-5 * time.Minute)
	series := icmp("infra-core-ping", "192.0.2.51", from, end, 2*time.Second, always(1), nil, 3)
	rd := &fakeReader{series: series}
	clock := end
	rt := NewRuntime(Options{Reader: rd, Store: &memStore{inv: map[string]Inventory{}}, Attributor: &autoAttributor{},
		MaxRetainedSamples: 10, MaxGlobalRetainedSamples: 10, Now: func() time.Time { return clock }})
	cfg := Config{WorkspaceID: "ws", ICMP: ICMPConfig{Quality: testQuality},
		Gateways: []Gateway{{ID: "gw", Job: "infra-core-ping", Key: true, GatewayFile: GatewayFile{Name: "gw", Kind: "core", Address: "192.0.2.51"}}}}
	rt.Apply(Plan{Workspaces: []Config{cfg}})
	calls := []int64{}
	for i := 0; i < 4; i++ {
		clock = end.Add(time.Duration(i) * 500 * time.Millisecond) // well inside the 5 s gateway cadence
		if err := rt.Refresh(context.Background(), "ws"); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, rd.calls.Load())
	}
	if v, _ := rt.Get("ws", true); v.Snapshot.Sources["gateway"].Error != "budget_exceeded" {
		t.Fatalf("fixture did not exceed the budget: %+v", v.Snapshot.Sources["gateway"])
	}
	if calls[3] > calls[0] {
		t.Errorf("budget_exceeded domain re-requested every refresh within its cadence: cumulative requests %v", calls)
	}
}
