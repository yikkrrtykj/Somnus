package infra

import (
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
