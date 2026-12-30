package infra

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

// fakeRange answers range queries from a function of (promql, t).
type fakeRange struct {
	mu      sync.Mutex
	queries []string
	value   func(q string, t time.Time) (float64, bool)
	err     error
	dup     bool
}

func (f *fakeRange) QueryRange(_ context.Context, q string, start, end time.Time, step time.Duration) ([]prom.RawSeries, error) {
	f.mu.Lock()
	f.queries = append(f.queries, q)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	s := prom.RawSeries{Labels: map[string]string{"job": WANJob}}
	for t := start; !t.After(end); t = t.Add(step) {
		if v, ok := f.value(q, t); ok {
			s.Samples = append(s.Samples, prom.Sample{T: float64(t.Unix()), V: v})
		}
	}
	if f.dup {
		return []prom.RawSeries{s, s}, nil
	}
	return []prom.RawSeries{s}, nil
}

type fakeAttr struct{ by map[string]Binding }

func (f fakeAttr) Resolve(_ context.Context, _ string, subjects []Subject, _ []string, _, _ time.Time) (Bindings, error) {
	out := Bindings{Active: true, By: map[string]Binding{}}
	for _, s := range subjects {
		if b, ok := f.by[s.Key]; ok {
			out.By[s.Key] = b
		}
	}
	return out, nil
}

type memInventory struct{ inv Inventory }

func (m memInventory) Load(context.Context, string) (Inventory, error) { return m.inv, nil }
func (m memInventory) Save(context.Context, string, Inventory, time.Time) (int64, bool, error) {
	return 1, false, nil
}

func TestParseWANHistory(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	r, err := ParseWANHistory([]string{"a"}, "6h", "", "", now)
	if err != nil || r.End.Sub(r.Start) != 6*time.Hour {
		t.Fatalf("%+v %v", r, err)
	}
	for _, c := range []struct {
		ids                []string
		preset, start, end string
	}{
		{nil, "1h", "", ""},
		{[]string{"a", "b", "c", "d", "e"}, "1h", "", ""},
		{[]string{"a", "a"}, "1h", "", ""},
		{[]string{"a"}, "2d", "", ""},
		{[]string{"a"}, "1h", "2026-12-01T10:00:00Z", ""},
		{[]string{"a"}, "", "2026-12-01T11:00:00Z", "2026-12-01T10:00:00Z"},
		{[]string{"a"}, "", "2026-11-20T10:00:00Z", "2026-12-01T10:00:00Z"},
		{[]string{"a"}, "", "2026-12-01T11:00:00Z", "2026-12-01T13:00:00Z"},
	} {
		if _, err := ParseWANHistory(c.ids, c.preset, c.start, c.end, now); !apperr.Is(err, apperr.CodeBadRequest) {
			t.Fatalf("accepted %+v: %v", c, err)
		}
	}
	if step, w := wanHistoryStep(5 * time.Minute); step != 10*time.Second || w != 0 {
		t.Fatalf("5m: %v %v", step, w)
	}
	if step, w := wanHistoryStep(24 * time.Hour); step != 6*time.Minute || w != step {
		t.Fatalf("24h: %v %v", step, w)
	}
}

// historyFixture: line wan:192.0.2.1#1, generation 1 on fw-a/p1 until
// 11:00 (device replaced), generation 2 on fw-b/p1 since. The address
// carries 100 Mbps on fw-a and 200 Mbps on fw-b.
func historyFixture(t *testing.T) (*Runtime, *fakeRange, time.Time) {
	t.Helper()
	cut := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	id := "wan:192.0.2.1#1"
	g1 := Line{ID: id, Generation: 1, Name: "电信", MetricTarget: "192.0.2.1", MetricIfIndex: 1, DeviceID: "fw-a", PortID: "fw-a-p1",
		Observation: ObservationLogical, Role: "primary", State: LineHistorical, StateReason: "device_replaced",
		ValidFrom: stamp(cut.Add(-48 * time.Hour)), ValidTo: stamp(cut)}
	g2 := g1
	g2.Generation, g2.DeviceID, g2.PortID, g2.State, g2.StateReason, g2.ValidFrom, g2.ValidTo = 2, "fw-b", "fw-b-p1", LineCurrent, "", stamp(cut), ""
	other := Line{ID: "wan:192.0.2.1#2", Generation: 1, Name: "联通", MetricTarget: "192.0.2.1", MetricIfIndex: 2, DeviceID: "fw-b", PortID: "fw-b-p2",
		Observation: ObservationLogical, State: LineCurrent, ValidFrom: stamp(cut.Add(-time.Hour))}
	inv := Inventory{Lines: []Line{g2, other}, History: []Line{g1}}
	attr := fakeAttr{by: map[string]Binding{
		id: {State: BindingBound, Segments: []Seg{
			{From: cut.Add(-48 * time.Hour), To: cut, DeviceID: "fw-a", PortID: "fw-a-p1", IfIndex: 1, Epoch: "e1"},
			{From: cut, DeviceID: "fw-b", PortID: "fw-b-p1", IfIndex: 1, Epoch: "e2"}}},
		// The other key's address/ifIndex points at another port of the
		// device than its generation names: never served.
		"wan:192.0.2.1#2": {State: BindingBound, Segments: []Seg{{From: cut.Add(-48 * time.Hour), DeviceID: "fw-b", PortID: "fw-b-p9", IfIndex: 2, Epoch: "e2"}}},
	}}
	fr := &fakeRange{value: func(q string, at time.Time) (float64, bool) {
		if at.Before(cut) {
			return 100e6, true
		}
		return 200e6, true
	}}
	rt := NewRuntime(Options{Store: memInventory{inv}, Attributor: attr, History: fr})
	return rt, fr, cut
}

func decodeHistory(t *testing.T, raw json.RawMessage) WANHistoryResult {
	t.Helper()
	var r WANHistoryResult
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWANHistoryGenerationsAndAttribution(t *testing.T) {
	rt, fr, cut := historyFixture(t)
	req := WANHistoryRequest{LineIDs: []string{"wan:192.0.2.1#1", "wan:192.0.2.1#2"}, Start: cut.Add(-30 * time.Minute), End: cut.Add(30 * time.Minute)}
	raw, err := rt.WANHistory(context.Background(), "ws", req, true)
	if err != nil {
		t.Fatal(err)
	}
	res := decodeHistory(t, raw)
	if res.StepSeconds != 15 || res.RateWindowSeconds != 10 || res.PeakWindowSeconds != 10 || len(res.Lines) != 2 || res.Partial {
		t.Fatalf("result: %+v", res)
	}
	l := res.Lines[0]
	if len(l.Generations) != 2 || l.Generations[0].EndReason != "device_replaced" || l.Generations[1].DeviceID != "fw-b" {
		t.Fatalf("generations: %+v", l.Generations)
	}
	for _, p := range l.Points {
		at := parseStamp(p.T)
		switch {
		case !at.After(cut.Add(-time.Second)) && at.Before(cut):
			if p.InBPS == nil || *p.InBPS != 100e6 {
				t.Fatalf("gen 1 point %s: %v", p.T, p.InBPS)
			}
		case at.Equal(cut) || at.After(cut) && at.Before(cut.Add(75*time.Second)):
			// The rate window straddles the replacement: no point.
			if p.InBPS != nil {
				t.Fatalf("straddling point %s served: %v", p.T, *p.InBPS)
			}
		case !at.Before(cut.Add(75 * time.Second)):
			if p.InBPS == nil || *p.InBPS != 200e6 || p.OutBPS == nil {
				t.Fatalf("gen 2 point %s: %v", p.T, p.InBPS)
			}
		}
	}
	if l.Gaps["not_attributed"] == 0 || l.InPoints == 0 || l.InPoints+l.Gaps["not_attributed"] != len(l.Points) {
		t.Fatalf("coverage: in=%d gaps=%v of %d", l.InPoints, l.Gaps, len(l.Points))
	}
	// The other key: its address and ifIndex now name another port; the
	// current ifIndex never borrows that port's traffic.
	o := res.Lines[1]
	if o.InPoints != 0 || o.OutPoints != 0 || o.Gaps["not_attributed"] == 0 {
		t.Fatalf("port mismatch served: %+v", o)
	}
	// Strict rate: windows with a counter reset or a discontinuity change
	// are removed by the query itself, label-exact.
	q := fr.queries[0]
	for _, want := range []string{`max_over_time(((irate({__name__=~"ifHCInOctets",job="firewall-snmp",instance="192.0.2.1",ifIndex="1"}[60s]) * 8)`, `)[15s:5s])`,
		`unless on(instance,ifIndex) (resets(`, `unless on(instance,ifIndex) (changes({__name__=~"ifCounterDiscontinuityTime"`} {
		if !strings.Contains(q, want) {
			t.Fatalf("query %s lacks %s", q, want)
		}
	}
	if len(fr.queries) != 4 { // two directions of the two generations of line 1; line 2 never attributed
		t.Fatalf("queries: %d", len(fr.queries))
	}
}

// Over a long range a point is the mean of its step, and the highest read in
// it stands beside it, so a burst is not lost.
func TestWANHistoryKeepsThePeaksOfALongRange(t *testing.T) {
	rt, fr, cut := historyFixture(t)
	fr.value = func(q string, _ time.Time) (float64, bool) {
		if strings.HasPrefix(q, "max_over_time(") {
			return 950e6, true
		}
		return 40e6, true
	}
	req := WANHistoryRequest{LineIDs: []string{"wan:192.0.2.1#1"}, Start: cut.Add(time.Hour), End: cut.Add(7 * time.Hour)}
	res := decodeHistory(t, must(rt.WANHistory(context.Background(), "ws", req, true)))
	if res.StepSeconds != 90 || res.RateWindowSeconds != 90 || res.PeakWindowSeconds != 10 || len(fr.queries) != 4 {
		t.Fatalf("%+v, %d queries", res, len(fr.queries))
	}
	for _, p := range res.Lines[0].Points {
		if p.InBPS == nil || *p.InBPS != 40e6 || p.InPeakBPS == nil || *p.InPeakBPS != 950e6 {
			t.Fatalf("%+v", p)
		}
		if in, out := p.Peak(); *in != 950e6 || *out != 950e6 {
			t.Fatalf("peak %v %v", *in, *out)
		}
	}
	// A short one has the reads themselves.
	req.End = req.Start.Add(time.Hour)
	for _, p := range decodeHistory(t, must(rt.WANHistory(context.Background(), "ws", req, true))).Lines[0].Points {
		if in, _ := p.Peak(); p.InPeakBPS != nil || in == nil || *in != 950e6 {
			t.Fatalf("%+v", p)
		}
	}
	// A firewall that renews its counters slowly: the highest minute.
	if q, err := wanPeakQuery("ifHCInOctets", "192.0.2.1", 1, 90*time.Second, time.Minute, true); err != nil || !strings.HasPrefix(q, "max_over_time(((rate(") {
		t.Fatal(q, err)
	}
}

func TestWANHistoryFailuresAndRedaction(t *testing.T) {
	rt, fr, cut := historyFixture(t)
	req := WANHistoryRequest{LineIDs: []string{"wan:192.0.2.1#1"}, Start: cut.Add(time.Hour), End: cut.Add(2 * time.Hour)}
	// A failed query: the line is partial, never zeros.
	fr.err = &prom.QueryError{Kind: "timeout"}
	res := decodeHistory(t, must(rt.WANHistory(context.Background(), "ws", req, true)))
	l := res.Lines[0]
	if !res.Partial || l.Error != "timeout" || l.InPoints != 0 || l.Gaps["source_error"] == 0 {
		t.Fatalf("source error: %+v", l)
	}
	// Two series for one interface are not summed.
	fr.err, fr.dup = nil, true
	res = decodeHistory(t, must(rt.WANHistory(context.Background(), "ws", req, true)))
	if res.Lines[0].Error != "duplicate_series" || res.Lines[0].InPoints != 0 {
		t.Fatalf("duplicate: %+v", res.Lines[0])
	}
	// Missing samples are gaps.
	fr.dup = false
	fr.value = func(_ string, at time.Time) (float64, bool) { return 5e6, at.Minute()%2 == 0 }
	res = decodeHistory(t, must(rt.WANHistory(context.Background(), "ws", req, true)))
	if l := res.Lines[0]; l.Gaps["no_rate"] == 0 || l.InPoints == 0 || l.Error != "" {
		t.Fatalf("missing samples: %+v", l)
	}
	// A reader without identity values names a line the same way: its key
	// holds an address, which everybody sees.
	raw, err := rt.WANHistory(context.Background(), "ws", WANHistoryRequest{LineIDs: []string{"wan:192.0.2.1#1"}, Start: req.Start, End: req.End}, false)
	if err != nil || !strings.Contains(string(raw), `"wan:192.0.2.1#1"`) {
		t.Fatalf("read without identity values: %v %s", err, raw)
	}
	if _, err := rt.WANHistory(context.Background(), "ws", WANHistoryRequest{LineIDs: []string{"wan:203.0.113.9#1"}, Start: req.Start, End: req.End}, true); !apperr.Is(err, apperr.CodeNotFound) {
		t.Fatalf("unknown line: %v", err)
	}
	// Disabled: no fake data.
	off := NewRuntime(Options{Store: memInventory{}})
	if _, err := off.WANHistory(context.Background(), "ws", req, true); !apperr.Is(err, apperr.CodeUnavailable) {
		t.Fatalf("disabled: %v", err)
	}
}

func must(raw json.RawMessage, err error) json.RawMessage {
	if err != nil {
		panic(err)
	}
	return raw
}

func (r *Runtime) mustRedacted(id string) string { return redactString(id, r.redactKey, true) }

// After a failover the other member may number the interface differently, so
// the line gets another key. Its history is that of the port: what was
// recorded under the other number stays on the curve.
func TestWANHistoryFollowsThePortThroughAFailover(t *testing.T) {
	cut := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	before := Line{ID: "wan:192.0.2.254#34", Generation: 1, Name: "unicom", MetricTarget: "192.0.2.254", MetricIfIndex: 34, DeviceID: "fw", PortID: "p1",
		Observation: ObservationLogical, State: LineHistorical, StateReason: "removed", ValidFrom: stamp(cut.Add(-48 * time.Hour)), ValidTo: stamp(cut)}
	now := before
	now.ID, now.MetricIfIndex, now.State, now.StateReason, now.ValidFrom, now.ValidTo = "wan:192.0.2.254#21", 21, LineCurrent, "", stamp(cut), ""
	// Another port that had this number before is not this line.
	other := before
	other.ID, other.MetricIfIndex, other.PortID = "wan:192.0.2.254#32", 32, "p2"
	attr := fakeAttr{by: map[string]Binding{now.ID: {State: BindingBound, Segments: []Seg{
		{From: cut.Add(-48 * time.Hour), To: cut, DeviceID: "fw", PortID: "p1", IfIndex: 34, Epoch: "a1"},
		{From: cut, DeviceID: "fw", PortID: "p1", IfIndex: 21, Epoch: "b1"}}}}}
	fr := &fakeRange{value: func(q string, _ time.Time) (float64, bool) {
		switch {
		case strings.Contains(q, `"34"`):
			return 34e6, true
		case strings.Contains(q, `"21"`):
			return 21e6, true
		}
		return 0, false
	}}
	rt := NewRuntime(Options{Store: memInventory{Inventory{Lines: []Line{now}, History: []Line{before, other}}}, Attributor: attr, History: fr})
	raw, err := rt.WANHistory(context.Background(), "ws", WANHistoryRequest{LineIDs: []string{now.ID}, Start: cut.Add(-30 * time.Minute), End: cut.Add(30 * time.Minute)}, true)
	if err != nil {
		t.Fatal(err)
	}
	l := decodeHistory(t, raw).Lines[0]
	if len(l.Generations) != 2 {
		t.Fatalf("generations %+v", l.Generations)
	}
	gap := 0
	for _, p := range l.Points {
		at, _ := time.Parse(time.RFC3339Nano, p.T)
		switch {
		case p.InBPS == nil:
			gap++
		case at.Before(cut) && *p.InBPS != 34e6, !at.Before(cut) && *p.InBPS != 21e6:
			t.Fatalf("%s: %v", p.T, *p.InBPS)
		}
	}
	// Only the minute whose rate would mix the two members is left out.
	if gap == 0 || gap > 5 {
		t.Fatalf("%d of %d points missing", gap, len(l.Points))
	}
}
