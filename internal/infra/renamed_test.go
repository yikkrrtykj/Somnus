package infra

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

// renamed is a target scraped under one name until at and under another
// from then on: Prometheus keeps one series per name.
func renamed(at time.Time, series []Series) []Series {
	var out []Series
	for _, s := range series {
		for _, name := range []string{"选手", "办公"} {
			n := Series{Labels: map[string]string{"instance": name}}
			for k, v := range s.Labels {
				n.Labels[k] = v
			}
			for _, x := range s.Samples {
				if x.At.Before(at) == (name == "选手") {
					n.Samples = append(n.Samples, x)
				}
			}
			if len(n.Samples) > 0 {
				out = append(out, n)
			}
		}
	}
	return out
}

// inWindows cuts series as the requests of a refresh do.
func inWindows(series []Series, window time.Duration) []Series {
	var out []Series
	for _, s := range series {
		w := window
		if s.Labels["__name__"] == "sysUpTime" {
			w = wanUptimeWindow
		}
		var kept []Sample
		for _, p := range s.Samples {
			if p.At.After(end.Add(-w)) {
				kept = append(kept, p)
			}
		}
		if len(kept) > 0 {
			out = append(out, Series{Labels: s.Labels, Samples: kept})
		}
	}
	return out
}

// raw is series as Prometheus answers them.
func raw(series []Series) []prom.RawSeries {
	var out []prom.RawSeries
	for _, s := range series {
		r := prom.RawSeries{Labels: s.Labels}
		for _, x := range s.Samples {
			r.Samples = append(r.Samples, prom.Sample{T: float64(x.At.UnixMilli()) / 1000, V: x.V})
		}
		out = append(out, r)
	}
	return out
}

// The upgrade from 2.1 sorted the VLANs, and the core switch, called by its
// first one, got another name: no VLAN had any traffic for the 36 minutes
// both names were in the windows.
func TestTrafficGoesOnWhenATargetIsRenamed(t *testing.T) {
	const addr = "192.0.2.5"
	from := end.Add(-60 * time.Minute)
	base := append(port(DomainBusinessVLAN, addr, "Vl20", "120", 100, from, end), upSeries(DomainBusinessVLAN, addr, from, end),
		uptimeSeries(addr, from.Add(-24*time.Hour), gridTimes(from, end, 10*time.Minute)...))
	portSub := []PortSubject{{Key: "vlan-20", DeviceID: "dev-sw", PortID: "port-vl20", Address: addr, IfIndex: 120}}
	for _, ago := range []time.Duration{0, 1, 2, 5, 10, 15, 16, 17, 20, 30, 36, 40} {
		at := end.Add(-ago * time.Minute)
		s := convert(raw(inWindows(renamed(at, base), TrendWindow+time.Minute)))
		c := ComputeBC(DomainBusinessVLAN, vItems, s, "", vBind(), 30*time.Second, end, end).Items[0]
		if c.Reason != "" || c.TrafficValidity != "valid" || !near(c.RX.BPS, 100e6) || !near(c.TX.BPS, 50e6) || c.InterfaceStatus != "up" {
			t.Errorf("VLAN %d min after: %+v", ago, c)
		}
		s = convert(raw(inWindows(renamed(at, base), PortMetricsWindow)))
		if m := ComputePortMetrics(s, portSub, vBind(), end)["vlan-20"]; m.Reasons["source"] != "" || !near(m.InBPS, 100e6) {
			t.Errorf("port %d min after: %+v", ago, m)
		}
	}
	// The same switch read twice at once is still not taken for one.
	twice := append(append([]Series(nil), renamed(end.Add(time.Hour), base)...), renamed(from.Add(-time.Hour), base)...)
	if c := ComputeBC(DomainBusinessVLAN, vItems, convert(raw(twice)), "", vBind(), 30*time.Second, end, end).Items[0]; c.Reason != "duplicate_series" || c.RX.BPS != nil {
		t.Fatalf("read twice: %+v", c)
	}
	if m := ComputePortMetrics(convert(raw(twice)), portSub, vBind(), end)["vlan-20"]; m.Reasons["source"] != "duplicate_series" {
		t.Fatalf("read twice: %+v", m)
	}
	// Never read: no data.
	if c := ComputeBC(DomainBusinessVLAN, vItems, nil, "", vBind(), 30*time.Second, end, end).Items[0]; c.Reason != "no_samples" {
		t.Fatalf("never read: %+v", c)
	}
}

func gridTimes(from, to time.Time, step time.Duration) (out []time.Time) {
	for t := from; !t.After(to); t = t.Add(step) {
		out = append(out, t)
	}
	return out
}

// eventOf is series as they are stored when the events in turn publish the
// device: every one leaves its own series, told apart by workspace_id.
func eventOf(series []Series, at func(time.Time) string) []Series {
	var out []Series
	for _, s := range series {
		byEvent := map[string][]Sample{}
		for _, x := range s.Samples {
			byEvent[at(x.At)] = append(byEvent[at(x.At)], x)
		}
		for _, ev := range []string{"a", "b"} {
			if len(byEvent[ev]) == 0 {
				continue
			}
			n := Series{Labels: map[string]string{"workspace_id": ev, "display_name": "FW " + ev}, Samples: byEvent[ev]}
			for k, v := range s.Labels {
				n.Labels[k] = v
			}
			if n.Labels["target_ip"] != "" {
				n.Labels["instance"] = n.Labels["display_name"]
			}
			out = append(out, n)
		}
	}
	return out
}

// On site a second event was tried with the firewall of the first, and the
// lines on the first page showed a duplicate instead of their traffic.
func TestWANGoesOnWhenAnotherEventTakesTheFirewall(t *testing.T) {
	lines, series := wanFixture()
	for _, x := range []struct {
		target  string
		ifIndex int
	}{{"192.0.2.1", 1}, {"192.0.2.1", 2}, {"192.0.2.11", 5}} {
		series = append(series, evidenceSeries(x.target, x.ifIndex, end.Add(-20*time.Minute), end, end.Add(-24*time.Hour))...)
	}
	// up and sysUpTime of 192.0.2.1 came twice.
	seen, once := map[string]bool{}, series[:0:0]
	for _, s := range series {
		k := s.Labels["__name__"] + s.Labels["instance"] + s.Labels["target_ip"] + s.Labels["ifIndex"]
		if !seen[k] {
			seen[k] = true
			once = append(once, s)
		}
	}
	check := func(name string, at func(time.Time) string) {
		t.Helper()
		res := ComputeWAN(lines, convert(raw(eventOf(once, at))), "", wanBind(lines), 10*time.Second, end, end)
		if !res.Total.Complete || !near(res.Total.InBPS, 80e6) || !near(res.Total.OutBPS, 15e6) {
			t.Errorf("%s: %+v", name, res.Total)
		}
		for _, l := range res.Lines {
			if l.Quality != "ok" {
				t.Errorf("%s: %s %s", name, l.ID, l.Quality)
			}
		}
	}
	for _, ago := range []time.Duration{0, 1, 5, 15, 19} {
		check("the second event", func(at time.Time) string {
			if at.Before(end.Add(-ago * time.Minute)) {
				return "a"
			}
			return "b"
		})
	}
	check("there and back", func(at time.Time) string {
		if m := end.Sub(at).Minutes(); m < 9 && m > 4 {
			return "b"
		}
		return "a"
	})
	check("back and forth every two minutes", func(at time.Time) string {
		if int(end.Sub(at).Minutes())/2%2 == 1 {
			return "b"
		}
		return "a"
	})
	// Both at once is still two sources.
	both := append(eventOf(once, func(time.Time) string { return "a" }), eventOf(once, func(time.Time) string { return "b" })...)
	if l := ComputeWAN(lines, convert(raw(both)), "", wanBind(lines), 10*time.Second, end, end).Lines[0]; l.Quality != "duplicate_series" || l.In.BPS != nil {
		t.Errorf("both at once: %+v", l)
	}
}

// After the upgrade to 2.2.6 the ports of a switch were scraped without the
// names of the interfaces, and the VLANs showed a duplicate for minutes: the
// monitor had read the old series before the first scrape without names, and
// kept what it read next beside it. The same when a switch is renamed while
// the monitor runs.
func TestKeptSamplesGoOnUnderANewName(t *testing.T) {
	const addr = "192.0.2.5"
	from, to := end.Add(-60*time.Minute), end.Add(20*time.Minute)
	base := append(port(DomainBusinessVLAN, addr, "Vl20", "120", 100, from, to), upSeries(DomainBusinessVLAN, addr, from, to),
		uptimeSeries(addr, from.Add(-24*time.Hour), gridTimes(from, to, 10*time.Minute)...))
	unnamed := func(at time.Time) []Series {
		var out []Series
		for _, s := range base {
			if s.Labels["ifName"] == "" {
				out = append(out, s)
				continue
			}
			now := Series{Labels: maps.Clone(s.Labels)}
			delete(now.Labels, "ifName")
			delete(now.Labels, "ifDescr")
			old := Series{Labels: s.Labels}
			for _, x := range s.Samples {
				if x.At.Before(at) {
					old.Samples = append(old.Samples, x)
				} else {
					now.Samples = append(now.Samples, x)
				}
			}
			out = append(out, old, now)
		}
		return out
	}
	twice := append(append([]Series(nil), renamed(to.Add(time.Hour), base)...), renamed(end.Add(2*time.Minute), base)...)
	for name, c := range map[string]struct {
		series []Series
		dup    bool // read twice from two minutes on
	}{
		"upgraded":   {series: unnamed(end.Add(20 * time.Second))},
		"renamed":    {series: renamed(end.Add(20*time.Second), base)},
		"read twice": {series: twice, dup: true},
	} {
		clock := end
		rt := NewRuntime(Options{Reader: &fakeReader{series: c.series}, Store: &memStore{inv: map[string]Inventory{}}, Attributor: &autoAttributor{ifIndex: map[string]int{"vlan-20": 120}}, Now: func() time.Time { return clock }})
		rt.Apply(Plan{Workspaces: []Config{{WorkspaceID: "ws", FirewallScrapeInterval: 10 * time.Second, SwitchIfmibInterval: 30 * time.Second,
			VLANs: []VLAN{{ID: "vlan-20", Interface: "Vlan20", VLANFile: VLANFile{Name: "选手", Purpose: "player", Target: addr, VLAN: 20}}}}}})
		bad := 0
		for ; clock.Before(to.Add(-time.Minute)); clock = clock.Add(5 * time.Second) {
			if err := rt.Refresh(context.Background(), "ws"); err != nil {
				t.Fatal(err)
			}
			v, _ := rt.Get("ws", true)
			if x := v.Snapshot.VLANs.Items[0]; x.TrafficValidity != "valid" || !near(x.RX.BPS, 100e6) {
				if bad++; bad == 1 {
					t.Logf("%s: %s after: %s", name, clock.Sub(end), x.Reason)
				}
			}
		}
		if (bad > 0) != c.dup {
			t.Errorf("%s: no traffic for %s", name, time.Duration(bad)*5*time.Second)
		}
	}
}
