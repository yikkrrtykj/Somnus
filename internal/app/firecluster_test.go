package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

type rangeOf func(q string) []prom.RawSeries

func (f rangeOf) QueryRange(_ context.Context, q string, _, _ time.Time, _ time.Duration) ([]prom.RawSeries, error) {
	return f(q), nil
}

// The addresses of a FireCluster are read at different seconds, and each tells
// the roles of both members: one changeover is one entry all the same.
func TestChangeoverOfAFireCluster(t *testing.T) {
	const vip, a, b = "192.0.2.1", "192.0.2.11", "192.0.2.12"
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// Member A is in charge until the address has read the change.
	tells := func(addr string, change, until int) []prom.RawSeries {
		out := []prom.RawSeries{
			{Labels: map[string]string{"job": infra.WatchGuardJob, "target_ip": addr, "wgFirstMemberId": "SYN-A"}},
			{Labels: map[string]string{"job": infra.WatchGuardJob, "target_ip": addr, "wgSecondMemberId": "SYN-B"}},
		}
		for s := 0; s < until; s += 15 {
			at := float64(t0.Unix() + int64(s))
			first := 1.0
			if s >= change {
				first = 0
			}
			out[0].Samples = append(out[0].Samples, prom.Sample{T: at, V: first})
			out[1].Samples = append(out[1].Samples, prom.Sample{T: at, V: 1 - first})
		}
		return out
	}
	units := []infra.HAUnit{{Name: "fw-a", Address: a}, {Name: "fw-b", Address: b}}
	known := []infra.HAMember{{Name: "fw-a", Serial: "SYN-A"}, {Name: "fw-b", Serial: "SYN-B"}}
	for _, c := range []struct {
		name   string
		ha     infra.HAResult
		series [][]prom.RawSeries
		want   string
	}{
		{"one entry though the units are read later", infra.HAResult{VIP: vip, Units: units, Members: known},
			[][]prom.RawSeries{tells(a, 360, 600), tells(vip, 300, 600), tells(b, 330, 600)}, "300 fw-a fw-b"},
		{"the units alone, without a shared address", infra.HAResult{Units: units, Members: known},
			[][]prom.RawSeries{tells(b, 330, 600), tells(a, 360, 600)}, "360 fw-a fw-b"},
		{"the first unit falls silent at the changeover", infra.HAResult{Units: units, Members: known},
			[][]prom.RawSeries{tells(a, 900, 300), tells(b, 330, 600)}, "330 fw-a fw-b"},
		{"which unit is which is not known", infra.HAResult{VIP: vip, Units: units},
			[][]prom.RawSeries{tells(vip, 300, 600)}, "300 FireCluster 1 FireCluster 2"},
		{"no changeover", infra.HAResult{VIP: vip, Units: units, Members: known},
			[][]prom.RawSeries{tells(vip, 900, 600), tells(a, 900, 600)}, ""},
		{"not a cluster", infra.HAResult{VIP: vip, Units: units}, nil, ""},
	} {
		asked := ""
		x := &incidents{Reader: rangeOf(func(q string) []prom.RawSeries {
			asked = q
			var out []prom.RawSeries
			for _, s := range c.series {
				out = append(out, s...)
			}
			return out
		})}
		roles, err := x.clusterRoles(context.Background(), c.ha, t0, t0.Add(10*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range incident.Changeovers(roles, time.Minute) {
			at, _ := time.Parse(time.RFC3339, e.At)
			got = append(got, strings.Join([]string{strings.TrimSuffix(at.Sub(t0).String(), "0s"), e.From, e.To}, " "))
		}
		want := c.want
		if s, rest, ok := strings.Cut(want, " "); ok {
			d, _ := time.ParseDuration(s + "s")
			want = strings.TrimSuffix(d.String(), "0s") + " " + rest
		}
		if strings.Join(got, "; ") != want {
			t.Errorf("%s: %q, want %q", c.name, got, want)
		}
		if !strings.Contains(asked, `job="infra-fw-watchguard-snmp"`) || strings.Contains(asked, "SYN-") {
			t.Errorf("asked %s", asked)
		}
		for _, r := range roles {
			if strings.Contains(r.Unit, "SYN-") {
				t.Errorf("%s: serial number shown: %q", c.name, r.Unit)
			}
		}
	}
}
