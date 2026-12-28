package infra

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const (
	serialA = "80AA00000000A"
	serialB = "80AA00000000B"
)

// firebox is what one address of a cluster tells: the role of each member, and
// since when the agent that answers has been running.
func firebox(addr string, booted time.Time, a, b int, at ...time.Time) []Series {
	var out []Series
	add := func(name string, extra map[string]string, v func(time.Time) float64) {
		l := map[string]string{"__name__": name, "job": WatchGuardJob, "target_ip": addr}
		for k, x := range extra {
			l[k] = x
		}
		s := Series{Labels: l}
		for _, t := range at {
			s.Samples = append(s.Samples, Sample{At: t, V: v(t)})
		}
		out = append(out, s)
	}
	is := func(v int) func(time.Time) float64 { return func(time.Time) float64 { return float64(v) } }
	add("wgClusterEnabled", nil, is(1))
	add("wgFirstMemberId", map[string]string{"wgFirstMemberId": serialA}, is(1))
	add("wgFirstMemberRole", nil, is(a))
	add("wgSecondMemberId", map[string]string{"wgSecondMemberId": serialB}, is(1))
	add("wgSecondMemberRole", nil, is(b))
	add("sysUpTime", nil, func(t time.Time) float64 { return float64(t.Sub(booted) / (10 * time.Millisecond)) })
	return out
}

func joined(all ...[]Series) []Series {
	var out []Series
	for _, s := range all {
		out = append(out, s...)
	}
	return out
}

func TestFireCluster(t *testing.T) {
	fw := baseConfig().Firewall // VIP .1, fw-a .11, fw-b .12
	const vip, a, b = "192.0.2.1", "192.0.2.11", "192.0.2.12"
	bootA, bootB := end.Add(-100*time.Hour), end.Add(-90*time.Hour)
	ago := func(s int) time.Time { return end.Add(-time.Duration(s) * time.Second) }
	known := HABefore{Active: "fw-a", Serials: map[string]string{a: serialA, b: serialB}, Master: serialA}
	allUp := map[string]Reachability{vip: up(end), a: up(end), b: up(end)}
	cases := []struct {
		name                       string
		series                     []Series
		before                     HABefore
		status, redundancy, active string
		roles                      string // of fw-a and fw-b
		switched                   bool
	}{
		{"the unit that has been running as long as the shared address is the master",
			joined(firebox(vip, bootA, 3, 2, ago(20)), firebox(a, bootA.Add(20*time.Millisecond), 3, 2, ago(40)), firebox(b, bootB, 3, 2, ago(50))),
			HABefore{}, "normal", "redundant", "fw-a", "master backup", false},
		{"the same with the second member in charge",
			joined(firebox(vip, bootB, 2, 3, ago(20)), firebox(a, bootA, 2, 3, ago(40)), firebox(b, bootB, 2, 3, ago(50))),
			HABefore{}, "normal", "redundant", "fw-b", "backup master", false},
		{"the member not in charge does not answer",
			joined(firebox(vip, bootA, 3, 2, ago(20)), firebox(a, bootA, 3, 2, ago(40))),
			HABefore{}, "normal", "redundant", "fw-a", "master backup", false},
		{"both got their power together: the roles are known, the units are not",
			joined(firebox(vip, bootA, 3, 2, ago(20)), firebox(a, bootA, 3, 2, ago(40)), firebox(b, bootA.Add(2*time.Second), 3, 2, ago(50))),
			HABefore{}, "normal", "redundant", "", "unknown unknown", false},
		{"nor without the shared address",
			joined(firebox(a, bootA, 3, 2, ago(40)), firebox(b, bootB, 3, 2, ago(50))),
			HABefore{}, "normal", "redundant", "", "unknown unknown", false},
		{"what was found out stays: changeover, the old master is gone",
			joined(firebox(vip, bootB, 0, 3, ago(20)), firebox(b, bootB, 0, 3, ago(10))),
			known, "standby_faulty", "degraded", "fw-b", "none master", true},
		{"changeover, one read is from before it: no two masters",
			joined(firebox(vip, bootB, 2, 3, ago(5)), firebox(a, bootA, 3, 2, ago(50)), firebox(b, bootB, 2, 3, ago(3))),
			known, "normal", "redundant", "fw-b", "backup master", true},
		{"each keeps saying it is in charge",
			joined(firebox(a, bootA, 3, 4, ago(150), ago(90), ago(30)), firebox(b, bootB, 4, 3, ago(130), ago(70), ago(10))),
			known, "dual_active_suspected", "unknown", "", "idle master", false},
		{"nobody is in charge",
			joined(firebox(vip, bootA, 4, 4, ago(20)), firebox(a, bootA, 4, 4, ago(10))),
			known, "no_active", "none", "", "idle idle", false},
		{"nothing for three minutes",
			joined(firebox(vip, bootA, 3, 2, ago(200)), firebox(a, bootA, 3, 2, ago(210))),
			known, "unknown", "unknown", "", "unknown unknown", false},
		{"another machine took a place: the old finding does not hold",
			joined(rename(firebox(a, bootA, 3, 2, ago(10)), serialB, "80AA00000000C")),
			known, "normal", "redundant", "", "unknown unknown", false},
	}
	for _, c := range cases {
		r := ComputeHA(fw, c.series, "", allUp, c.before, end)
		if got := r.Units[0].Role + " " + r.Units[1].Role; r.Status != c.status || r.Redundancy != c.redundancy || r.Active != c.active || got != c.roles || r.RoleSwitched != c.switched {
			t.Errorf("%s: status %s redundancy %s active %q roles %q switched %v", c.name, r.Status, r.Redundancy, r.Active, got, r.RoleSwitched)
		}
		if r.Vendor != "watchguard" {
			t.Errorf("%s: vendor %q", c.name, r.Vendor)
		}
		// Serial numbers are not for visitors: none of them leaves the program.
		if raw, _ := json.Marshal(r); strings.Contains(string(raw), "80AA") {
			t.Errorf("%s: a serial number in %s", c.name, raw)
		}
	}

	// Not known which unit is which: the members stand for themselves.
	r := ComputeHA(fw, firebox(vip, bootA, 3, 2, ago(20)), "", allUp, HABefore{}, end)
	if len(r.Members) != 2 || r.Members[0].Name != "FireCluster 1" || r.Members[0].Role != "master" || r.Members[0].Unit || r.Members[1].Role != "backup" || r.CollectionOK {
		t.Errorf("members: %+v", r.Members)
	}
	// Found out once, it is carried on.
	r = ComputeHA(fw, joined(firebox(vip, bootA, 3, 2, ago(20)), firebox(a, bootA, 3, 2, ago(40)), firebox(b, bootB, 3, 2, ago(50))), "", allUp, HABefore{}, end)
	if next := (HABefore{}).after(r); next.Active != "fw-a" || next.Master != serialA || next.Serials[a] != serialA || next.Serials[b] != serialB || !r.CollectionOK {
		t.Errorf("carried on: %+v", next)
	}
	// A unit that does not answer pings and did not answer itself: the role is
	// from the other member, so it is no filtered ping.
	r = ComputeHA(fw, joined(firebox(vip, bootB, 0, 3, ago(20)), firebox(b, bootB, 0, 3, ago(10))), "", map[string]Reachability{vip: up(end), a: down(end), b: up(end)}, known, end)
	if len(r.Notes) != 0 {
		t.Errorf("notes: %v", r.Notes)
	}
}

func rename(series []Series, from, to string) []Series {
	for _, s := range series {
		for k, v := range s.Labels {
			if v == from {
				s.Labels[k] = to
			}
		}
	}
	return series
}

func TestFireboxWithoutPair(t *testing.T) {
	alone := &Firewall{Name: "fw", VIP: "192.0.2.1", HAMode: "none"}
	off := []Series{{Labels: map[string]string{"__name__": "wgClusterEnabled", "job": WatchGuardJob, "target_ip": "192.0.2.1"}, Samples: []Sample{{At: end, V: 0}}}}
	if r := ComputeHA(alone, off, "", nil, HABefore{}, end); r.Status != "single_unit" || r.Redundancy != "not_applicable" || !r.CollectionOK || len(r.Members) != 0 {
		t.Errorf("a single one: %+v", r)
	}
	one := &Firewall{Name: "fw", VIP: "192.0.2.9", HAMode: "none", Units: []UnitFile{{Name: "a", Address: "192.0.2.1"}}}
	if r := ComputeHA(one, off, "", nil, HABefore{}, end); r.Status != "single_unit" {
		t.Errorf("a single one on two addresses: %+v", r)
	}
	// Filled in as a pair, and is none.
	if r := ComputeHA(baseConfig().Firewall, off, "", nil, HABefore{}, end); r.Status != "mode_mismatch" {
		t.Errorf("no cluster: %+v", r)
	}
	// Filled in as one firewall, and is a cluster: its roles are shown.
	if r := ComputeHA(alone, firebox("192.0.2.1", end.Add(-time.Hour), 2, 3, end), "", nil, HABefore{}, end); r.Status != "normal" || r.Mode != "active_standby" || !r.CollectionOK || len(r.Members) != 2 || r.Members[1].Role != "master" {
		t.Errorf("a cluster behind one address: %+v", r)
	}
	// Asked for the roles in any case, by one request.
	if q, ok := HAQuery(alone); !ok || !strings.Contains(q.PromQL, "wgFirstMemberRole") {
		t.Errorf("query %s", q.PromQL)
	}
}

func TestFireboxLoad(t *testing.T) {
	c, err := Validate(WorkspaceFile{ID: "ws", Firewall: &FirewallFile{Name: "FW", VIP: "192.0.2.254", HAMode: "none"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Resources) != 1 || !c.Resources[0].Unit || c.Resources[0].Address != "192.0.2.254" {
		t.Fatalf("a single firewall is read too: %+v", c.Resources)
	}
	tell := func(job string, values map[string]float64) []Series {
		var out []Series
		for m, v := range values {
			out = append(out, res(m, job, "192.0.2.254", nil, []Sample{{At: end.Add(-time.Minute), V: v}}))
		}
		return append(out, res("sysUpTime", WatchGuardJob, "192.0.2.254", nil, []Sample{{At: end.Add(-2 * time.Minute), V: 354000}, {At: end.Add(-time.Minute), V: 360000}}))
	}
	base := func(more map[string]float64) map[string]float64 {
		m := map[string]float64{"wgSystemCpuUtil1": 1234, "memTotalReal": 4000000, "memAvailReal": 200000}
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	for _, x := range []struct {
		name   string
		values map[string]float64
		cpu    float64
		mem    float64 // -1: not given by the device, -2: unknown
	}{
		{"what is available", base(map[string]float64{"memSysAvail": 3000000, "memBuffer": 1, "memCached": 1}), 12.34, 0.25},
		{"free, buffers and cache", base(map[string]float64{"memBuffer": 300000, "memCached": 1500000}), 12.34, 0.5},
		{"free memory alone says nothing", base(nil), 12.34, -1},
		{"no memory at all", map[string]float64{"wgSystemCpuUtil1": 0}, 0, -1},
		{"more than there is", base(map[string]float64{"memSysAvail": 5000000}), 12.34, -2},
	} {
		r := ComputeResources(c.Resources, tell(WatchGuardJob, x.values), nil, end)[0]
		if r.Vendor != "watchguard" || !near(r.CPUPercent.Value, x.cpu) {
			t.Errorf("%s: %+v", x.name, r)
		}
		switch want := map[float64]string{-1: "unsupported", -2: "unknown"}[x.mem]; {
		case want != "" && (r.MemoryUsedFraction.State != want || r.MemoryUsedFraction.Value != nil):
			t.Errorf("%s: memory %+v", x.name, r.MemoryUsedFraction)
		case want == "" && !near(r.MemoryUsedFraction.Value, x.mem):
			t.Errorf("%s: memory %+v", x.name, r.MemoryUsedFraction)
		}
	}
	// The memory objects are net-snmp's: a device with those alone is none.
	if r := ComputeResources(c.Resources, tell(WatchGuardJob, map[string]float64{"memTotalReal": 100, "memSysAvail": 50}), nil, end)[0]; r.Vendor == "watchguard" || r.CPUPercent.State != "unsupported" || r.MemoryUsedFraction.State != "unsupported" {
		t.Errorf("not a WatchGuard: %+v", r)
	}
	if r := ComputeResources(c.Resources, tell(HAJob, map[string]float64{"sysCPU": 7, "sysCurMemory": 1, "sysTotalMemory": 4}), nil, end)[0]; r.Vendor != "hillstone" || !near(r.CPUPercent.Value, 7) || !near(r.MemoryUsedFraction.Value, 0.25) {
		t.Errorf("a single Hillstone: %+v", r)
	}
	if r := ComputeResources(c.Resources, tell(WatchGuardJob, base(nil)), nil, end.Add(time.Hour))[0]; r.CPUPercent.State != "stale" || r.MemoryUsedFraction.State != "stale" {
		t.Errorf("old: %+v", r)
	}
}

// Which addresses are asked, by module: those of a Hillstone pair as before.
func TestFirewallJobs(t *testing.T) {
	pair := extractSNMPJobTargets(Config{Firewall: &Firewall{Name: "FW", VIP: "192.0.2.254", HAMode: "active_standby", Units: []UnitFile{{Name: "FW-1", Address: "192.0.2.252"}, {Name: "FW-2", Address: "192.0.2.253"}}}})
	if len(pair[HAJob]) != 2 || len(pair[WatchGuardJob]) != 3 || !pair[WatchGuardJob][0].firewall {
		t.Errorf("a pair: %+v", pair)
	}
	single := extractSNMPJobTargets(Config{Firewall: &Firewall{Name: "FW", VIP: "192.0.2.254", HAMode: "none"}})
	if len(single[HAJob]) != 1 || len(single[WatchGuardJob]) != 1 || len(single[UptimeJob]) != 1 {
		t.Errorf("a single one: %+v", single)
	}
}
