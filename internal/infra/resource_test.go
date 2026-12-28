package infra

import (
	"strings"
	"testing"
	"time"
)

func res(metric, job, addr string, extra map[string]string, samples []Sample) Series {
	l := map[string]string{"__name__": metric, "job": job, "target_ip": addr}
	for k, v := range extra {
		l[k] = v
	}
	return Series{Labels: l, Samples: samples}
}

func every(step time.Duration, from, to time.Time, f func(time.Time) float64) []Sample {
	return gen(from, to, step, func(at time.Time) (float64, bool) { return f(at), true })
}

func TestResources(t *testing.T) {
	a := "192.0.2.60"
	rs := []Resource{{ID: "res:" + a, ResourceFile: ResourceFile{Name: "core", Address: a, Vendor: "cisco"}},
		{ID: "res:192.0.2.61", ResourceFile: ResourceFile{Name: "hs", Address: "192.0.2.61", Vendor: "hillstone"}}}
	from := end.Add(-10 * time.Minute)
	c := func(v float64) func(time.Time) float64 { return func(time.Time) float64 { return v } }
	series := []Series{
		res("cpmCPUTotal5minRev", ResourceJob, a, map[string]string{"cpmCPUTotalIndex": "1"}, every(2*time.Minute, from, end, c(12))),
		res("cpmCPUTotal5minRev", ResourceJob, a, map[string]string{"cpmCPUTotalIndex": "2"}, every(2*time.Minute, from, end, c(40))),
		res("ciscoMemoryPoolUsed", ResourceJob, a, map[string]string{"ciscoMemoryPoolType": "1"}, every(2*time.Minute, from, end, c(300))),
		res("ciscoMemoryPoolFree", ResourceJob, a, map[string]string{"ciscoMemoryPoolType": "1"}, every(2*time.Minute, from, end, c(700))),
		// The I/O pool is not mixed into the processor fraction.
		res("ciscoMemoryPoolUsed", ResourceJob, a, map[string]string{"ciscoMemoryPoolType": "2"}, every(2*time.Minute, from, end, c(999))),
		res("sysUpTime", UptimeJob, a, nil, every(10*time.Minute, from, end, c(360000))),
		res("ifInErrors", ErrorsJob, a, map[string]string{"ifIndex": "1"}, every(30*time.Second, from, end, func(at time.Time) float64 { return float64(at.Unix() / 60) })),
		res("ifInErrors", ErrorsJob, a, map[string]string{"ifIndex": "2"}, every(30*time.Second, from, end, c(5))),
		// A counter reset is not an increase.
		res("ifInDiscards", ErrorsJob, a, map[string]string{"ifIndex": "2"}, every(30*time.Second, from, end, func(at time.Time) float64 {
			if at.After(end.Add(-time.Minute)) {
				return 0
			}
			return 100
		})),
	}
	out := ComputeResources(rs, series, nil, end)
	d := out[0]
	if !near(d.CPUPercent.Value, 40) || d.CPUCount != 2 || !near(d.MemoryUsedFraction.Value, 0.3) || !near(d.UptimeSeconds.Value, 3600) {
		t.Fatalf("cisco: %+v", d)
	}
	if !near(d.ErrorPorts.Value, 1) || !near(d.DiscardPorts.Value, 0) || d.Stack.State != "unsupported" {
		t.Fatalf("errors: %+v / %+v", d.ErrorPorts, d.DiscardPorts)
	}
	if h := out[1]; h.CPUPercent.State != "unsupported" || h.CPUPercent.Value != nil || h.MemoryUsedFraction.State != "unsupported" {
		t.Fatalf("non-cisco: %+v", h)
	}
	// Stale CPU, missing processor pool, source error: never a value.
	late := end.Add(10 * time.Minute)
	if d := ComputeResources(rs[:1], series, nil, late)[0]; d.CPUPercent.Value != nil || d.CPUPercent.State != "stale" || d.MemoryUsedFraction.Value != nil {
		t.Fatalf("stale: %+v", d)
	}
	if d := ComputeResources(rs[:1], series[:2], nil, end)[0]; d.MemoryUsedFraction.Reason != "processor_pool_missing" || d.UptimeSeconds.State != "unknown" || d.ErrorPorts.State != "unknown" {
		t.Fatalf("missing: %+v", d)
	}
	if d := ComputeResources(rs[:1], nil, map[string]string{ResourceJob: "timeout"}, end)[0]; d.CPUPercent.Reason != "source_error" {
		t.Fatalf("source error: %+v", d)
	}
	qs := ResourceQueries(rs)
	if len(qs) != 3 || strings.Contains(strings.Join([]string{qs[0].PromQL, qs[1].PromQL, qs[2].PromQL}, " "), "192.0.2.61") {
		t.Fatalf("queries %+v", qs)
	}
}

// Nobody types who made a switch: the ones without the Cisco values answer
// SNMP all the same, and then have no such data instead of a fault.
func TestResourcesOfUnnamedVendor(t *testing.T) {
	rs := []Resource{FoundResource("core", "192.0.2.60"), FoundResource("other", "192.0.2.61"), FoundResource("off", "192.0.2.62")}
	from := end.Add(-10 * time.Minute)
	c := func(v float64) func(time.Time) float64 { return func(time.Time) float64 { return v } }
	series := []Series{
		res("cpmCPUTotal5minRev", ResourceJob, "192.0.2.60", map[string]string{"cpmCPUTotalIndex": "1"}, every(2*time.Minute, from, end, c(95))),
		res("sysUpTime", UptimeJob, "192.0.2.60", nil, every(10*time.Minute, from, end, c(360000))),
		res("sysUpTime", UptimeJob, "192.0.2.61", nil, every(10*time.Minute, from, end, c(360000))),
	}
	out := ComputeResources(rs, series, nil, end)
	if !near(out[0].CPUPercent.Value, 95) || out[0].MemoryUsedFraction.State != "unsupported" {
		t.Fatalf("answers CPU only: %+v", out[0])
	}
	if o := out[1]; o.CPUPercent.State != "unsupported" || o.CPUPercent.Reason != "not_reported_by_device" || !near(o.UptimeSeconds.Value, 3600) {
		t.Fatalf("no Cisco values: %+v", o)
	}
	if o := out[2]; o.CPUPercent.State != "unknown" || o.MemoryUsedFraction.State != "unknown" {
		t.Fatalf("no answer at all is unknown: %+v", o)
	}
	if len(ResourceQueries(rs)) != 3 {
		t.Fatal("an unnamed vendor is asked too")
	}
}

// Each unit of a pair tells its own CPU and memory, with the HA state.
func TestUnitResources(t *testing.T) {
	c, err := Validate(WorkspaceFile{ID: "ws", Firewall: &FirewallFile{Name: "FW", VIP: "192.0.2.254", HAMode: "active_standby",
		Units: []UnitFile{{Name: "FW-1", Address: "192.0.2.252"}, {Name: "FW-2", Address: "192.0.2.253"}}}})
	if err != nil {
		t.Fatal(err)
	}
	jobs := extractSNMPJobTargets(c)
	for job, want := range map[string]int{HAJob: 2, PortJob: 3, UptimeJob: 3, ResourceJob: 0} {
		if len(jobs[job]) != want {
			t.Errorf("%s: %+v, want %d", job, jobs[job], want)
		}
	}
	from := end.Add(-10 * time.Minute)
	tell := func(metric, addr string, v float64) Series {
		return res(metric, HAJob, addr, nil, every(time.Minute, from, end, func(time.Time) float64 { return v }))
	}
	up := func(addr string) Series {
		return res("sysUpTime", UptimeJob, addr, nil, every(10*time.Minute, from, end, func(time.Time) float64 { return 360000 }))
	}
	series := []Series{tell("sysCPU", "192.0.2.252", 12), tell("sysCurMemory", "192.0.2.252", 4000), tell("sysTotalMemory", "192.0.2.252", 16000), up("192.0.2.252"),
		tell("sysCPU", "192.0.2.253", 1), tell("sysCurMemory", "192.0.2.253", 3200), tell("sysTotalMemory", "192.0.2.253", 16000), up("192.0.2.253")}
	out := ComputeResources(c.Resources, series, nil, end)
	if len(out) != 2 || !out[0].Unit || out[0].Name != "FW-1" || !near(out[0].CPUPercent.Value, 12) || !near(out[0].MemoryUsedFraction.Value, 0.25) || !near(out[0].UptimeSeconds.Value, 3600) ||
		out[1].Name != "FW-2" || !near(out[1].CPUPercent.Value, 1) || !near(out[1].MemoryUsedFraction.Value, 0.2) {
		t.Fatalf("%+v", out)
	}
	// Another make has no such object; one that is away, or that has only just
	// been asked, is not known, however recent its uptime.
	asked := func(from time.Time) Series {
		return res("sysUpTime", WatchGuardJob, "192.0.2.252", nil, every(time.Minute, from, end, func(time.Time) float64 { return 360000 }))
	}
	for _, s := range [][]Series{{up("192.0.2.252")}, {up("192.0.2.252"), asked(end.Add(-30 * time.Second))}} {
		if o := ComputeResources(c.Resources, s, nil, end)[0]; o.CPUPercent.State != "unknown" || o.MemoryUsedFraction.State != "unknown" || !near(o.UptimeSeconds.Value, 3600) {
			t.Fatalf("not known yet: %+v", o)
		}
	}
	out = ComputeResources(c.Resources, []Series{asked(from)}, nil, end)
	if out[0].CPUPercent.State != "unsupported" || out[0].MemoryUsedFraction.State != "unsupported" || out[1].CPUPercent.State != "unknown" {
		t.Fatalf("nothing told: %+v", out)
	}
	if out = ComputeResources(c.Resources, series, nil, end.Add(time.Hour)); out[0].CPUPercent.State != "stale" || out[0].MemoryUsedFraction.State != "stale" {
		t.Fatalf("old: %+v", out)
	}
}
