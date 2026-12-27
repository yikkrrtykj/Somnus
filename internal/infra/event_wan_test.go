package infra

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestEventWANProjection: the event screen gets the current logical lines
// (an unbound one by name only, state unknown), with name, role, rates,
// state and trend; no key, address, device,
// port, capacity or diagnostics, and an address in a name is redacted.
func TestEventWANProjection(t *testing.T) {
	r50, r10 := 50e6, 10e6
	pts := []Point{{T: "2026-12-07T10:00:00.000000000Z", BPS: &r50}}
	mk := func(name, obs, state, quality string) WANLine {
		return WANLine{Line: Line{ID: "wan:192.0.2.1#1", Name: name, MetricTarget: "192.0.2.1", MetricIfIndex: 1, DeviceID: "fw", PortID: "fw-p1",
			WANIP: "203.0.113.7", Gateway: "203.0.113.1", Observation: obs, State: state, Role: "primary"},
			In: Direction{BPS: &r50, Points: pts}, Out: Direction{BPS: &r10, Points: pts}, Quality: quality, Binding: BindingBound}
	}
	total := r50
	s := &Snapshot{BuiltAt: "2026-12-07T10:00:01.000000000Z",
		Summary: Summary{Domains: []DomainHealth{{Domain: "wan", ValidUntil: "2026-12-07T10:00:31.000000000Z"}}},
		WAN: WANResult{Lines: []WANLine{
			mk("电信", ObservationLogical, LineCurrent, "ok"),
			mk("member view", ObservationMember, LineCurrent, "ok"),
			mk("old", ObservationLogical, LineHistorical, "historical"),
			mk("联通 via 198.51.100.9", ObservationLogical, LineCurrent, "source_error"),
			mk("移动", ObservationLogical, LineUnbound, "ok"),
		}, Total: WANTotal{Complete: true, InBPS: &total, OutBPS: &r10}}}
	k := EventWANOf(s, nil)
	if len(k.Lines) != 3 || k.Lines[0].Name != "电信" || k.Lines[0].State != "ok" || *k.Lines[0].RXBPS != 50e6 || *k.Lines[0].TXBPS != 10e6 ||
		len(k.Lines[0].RXTrend) != 1 || k.ValidUntil != "2026-12-07T10:00:31.000000000Z" || !k.Complete || *k.TotalRXBPS != 50e6 {
		t.Fatalf("projection: %+v", k)
	}
	if k.Lines[1].State != "unknown" || k.Lines[1].RXBPS != nil {
		t.Fatalf("an untrusted rate is shown: %+v", k.Lines[1])
	}
	if u := k.Lines[2]; u.Name != "移动" || u.State != "unknown" || u.RXBPS != nil || u.TXBPS != nil || len(u.RXTrend) != 0 || len(u.TXTrend) != 0 {
		t.Fatalf("an unbound line carries data: %+v", u)
	}
	k.hideAddresses([]byte("k"))
	raw, _ := json.Marshal(k)
	red, err := Redact(raw, []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"192.0.2.1", "203.0.113", "198.51.100.9", "wan:", "fw-p1", "device", "port", "capacity", "metric", "gateway", "binding"} {
		if strings.Contains(string(red), leak) {
			t.Fatalf("screen body carries %q: %s", leak, red)
		}
	}
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(red, &keys)
	var lines []map[string]json.RawMessage
	_ = json.Unmarshal(keys["lines"], &lines)
	for k := range lines[0] {
		switch k {
		case "name", "role", "state", "probe", "rx_bps", "tx_bps", "sample_at", "rx_trend", "tx_trend",
			"probe_rtt_ms", "probe_rtt_mean_ms", "probe_loss", "rx_utilization", "tx_utilization", "has_probe", "probe_newest":
		default:
			t.Fatalf("unexpected line field %s", k)
		}
	}
}

// TestEventWANInfraHealthAndSource (UX-02, UX-03): the event screen reads
// the infrastructure counts and the Prometheus source state of the same
// snapshot as the infrastructure view; a failed domain read is "error",
// a partly failed one "partial", never a constant healthy state.
func TestEventWANInfraHealthAndSource(t *testing.T) {
	mk := func(src map[string]SourceStatus) *Snapshot {
		return &Snapshot{BuiltAt: "2026-12-07T10:00:01.000000000Z", Sources: src,
			Summary: Summary{InfraTotal: 4, InfraUp: 3, InfraDown: 1, InfraUnknown: 0,
				Domains: []DomainHealth{{Domain: "wan", ValidUntil: "2026-12-07T10:00:31.000000000Z"}, {Domain: "gateway", ValidUntil: "2026-12-07T10:00:21.000000000Z"}}}}
	}
	k := EventWANOf(mk(map[string]SourceStatus{"wan": {State: "ok"}, "gateway": {State: "ok"}, "ha": {State: "unconfigured"}}), nil)
	if k.Infra != (EventInfra{Total: 4, Normal: 3, Down: 1, Unknown: 0, ValidUntil: "2026-12-07T10:00:21.000000000Z"}) || k.Source != "ok" {
		t.Fatalf("healthy snapshot: %+v %s", k.Infra, k.Source)
	}
	cases := []struct {
		src  map[string]SourceStatus
		want string
	}{
		{map[string]SourceStatus{"wan": {State: "error", Error: "unavailable"}, "gateway": {State: "partial"}}, "error"},
		{map[string]SourceStatus{"wan": {State: "ok"}, "gateway": {State: "partial", Error: "timeout"}}, "partial"},
		{map[string]SourceStatus{"wan": {State: "unconfigured"}}, "unconfigured"},
		{map[string]SourceStatus{}, "unconfigured"},
	}
	for _, c := range cases {
		if got := EventWANOf(mk(c.src), nil).Source; got != c.want {
			t.Fatalf("sources %+v: source %q, want %q", c.src, got, c.want)
		}
	}
	// Counts only: the redacted body names no target.
	raw, _ := json.Marshal(k)
	var top map[string]json.RawMessage
	_ = json.Unmarshal(raw, &top)
	var ih map[string]json.RawMessage
	_ = json.Unmarshal(top["infra_health"], &ih)
	for f := range ih {
		switch f {
		case "total", "normal", "down", "unknown", "valid_until":
		default:
			t.Fatalf("unexpected infra_health field %s", f)
		}
	}
}

// TestLineProbeState (VB-03): an ISP failure shows on its own line, on the
// infrastructure view and the event screen, not only in the header count:
// each line carries the state of its gateway probe (state only, never the
// gateway address on the screen body).
func TestLineProbeState(t *testing.T) {
	r := 1e6
	line := func(id, gw string) WANLine {
		return WANLine{Line: Line{ID: id, Name: id, Gateway: gw, Observation: ObservationLogical, State: LineCurrent},
			In: Direction{BPS: &r}, Out: Direction{BPS: &r}, Quality: "ok"}
	}
	s := &Snapshot{
		Gateways: []GatewayResult{
			{GatewayTarget: GatewayTarget{Kind: "isp_gateway", Address: "203.0.113.1"}, State: Down},
			{GatewayTarget: GatewayTarget{Kind: "isp_gateway", Address: "203.0.113.2"}, State: "up"},
			{GatewayTarget: GatewayTarget{Kind: "core", Address: "203.0.113.3"}, State: Down},
		},
		WAN: WANResult{Lines: []WANLine{line("a", "203.0.113.1"), line("b", "203.0.113.2"), line("c", ""), line("d", "203.0.113.3")}},
	}
	annotateLineProbes(s)
	want := []string{Down, "up", "none", "none"}
	for i, w := range want {
		if got := s.WAN.Lines[i].Probe; got != w {
			t.Fatalf("line %s probe %q, want %q", s.WAN.Lines[i].ID, got, w)
		}
	}
	k := EventWANOf(s, nil)
	if k.Lines[0].Probe != Down || k.Lines[1].Probe != "up" {
		t.Fatalf("screen lines: %+v", k.Lines)
	}
	raw, _ := json.Marshal(k)
	if strings.Contains(string(raw), "203.0.113") {
		t.Fatalf("screen body carries the gateway: %s", raw)
	}
}

// TestEventWANProbesAndServers (RC.4 E1/E3/E4): a line carries its gateway
// Ping (the isp_gateway probe on its gateway address) and its utilization
// only from the trusted capacity; the game servers come in configuration
// order with their name only; the history keys stay on the server.
func TestEventWANProbesAndServers(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	bound := Line{Name: "电信", State: LineCurrent, Observation: ObservationLogical, Gateway: "192.0.2.1"}
	noGW := Line{Name: "联通", State: LineCurrent, Observation: ObservationLogical}
	s := &Snapshot{BuiltAt: "2026-12-07T10:00:01.000000000Z",
		Gateways: []GatewayResult{
			{GatewayTarget: GatewayTarget{Name: "gw", Kind: "isp_gateway", Address: "192.0.2.1", Job: "infra-isp-ping"}, State: "down", RTTms: nil, Loss: f(1)},
			{GatewayTarget: GatewayTarget{Name: "游戏服 A", Kind: "server", Address: "198.51.100.10", Job: "infra-srv-ping"}, State: "up", RTTms: f(3.2), RTTMeanMs: f(3.0), Loss: f(0)},
			{GatewayTarget: GatewayTarget{Name: "游戏服 B", Kind: "server", Address: "198.51.100.11", Job: "infra-srv-ping"}, State: "down", Loss: f(1)},
			{GatewayTarget: GatewayTarget{Name: "core", Kind: "core", Address: "198.51.100.12", Job: "infra-core-ping"}, State: "up"},
		},
		WAN: WANResult{Lines: []WANLine{
			{Line: bound, Quality: "ok", In: Direction{BPS: f(50e6)}, Out: Direction{BPS: f(10e6)}, Binding: BindingBound, InUtilization: f(0.5), OutUtilization: f(0.1)},
			{Line: noGW, Quality: "ok", In: Direction{BPS: f(1e6)}, Out: Direction{BPS: f(1e6)}, Binding: BindingBound, UtilizationReason: "capacity_unknown"},
		}}}
	k := EventWANOf(s, nil)
	l0, l1 := k.Lines[0], k.Lines[1]
	if !l0.HasProbe || l0.ProbeLoss == nil || *l0.ProbeLoss != 1 || l0.ProbeRTTms != nil || *l0.RXUtilization != 0.5 {
		t.Fatalf("line probe / utilization: %+v", l0)
	}
	if l1.HasProbe || l1.ProbeLoss != nil || l1.RXUtilization != nil || l1.TXUtilization != nil {
		t.Fatalf("a line without gateway or capacity shows a value: %+v", l1)
	}
	if len(k.Servers) != 2 || k.Servers[0].Name != "游戏服 A" || *k.Servers[0].RTTMeanMs != 3.0 || k.Servers[1].State != "down" {
		t.Fatalf("servers: %+v", k.Servers)
	}
	k.hideAddresses([]byte("k"))
	raw, _ := json.Marshal(k)
	red, err := Redact(raw, []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"192.0.2.1", "198.51.100", "infra-srv-ping", "infra-isp-ping", "core"} {
		if strings.Contains(string(red), leak) {
			t.Fatalf("screen body carries %q: %s", leak, red)
		}
	}
	lines, servers := EventProbeKeys(s, nil)
	if len(lines) != 2 || lines[0] != "infra-isp-ping|192.0.2.1" || lines[1] != "" || len(servers) != 2 || servers[1] != "infra-srv-ping|198.51.100.11" {
		t.Fatalf("probe keys: %v %v", lines, servers)
	}
}

// RC.4 R03: the slot ID changes with the probe of any slot (reorder,
// re-address, add, remove) and with the configuration generation (a
// rename, an address handed to another server); it carries no address.
func TestEventProbeSlotsID(t *testing.T) {
	srv := func(name, addr string) GatewayResult {
		return GatewayResult{GatewayTarget: GatewayTarget{Name: name, Kind: "server", Address: addr, Job: "infra-srv-ping"}}
	}
	snap := func(gen int64, g ...GatewayResult) *Snapshot { return &Snapshot{ConfigGeneration: gen, Gateways: g} }
	base := EventProbeSlotsID(snap(3, srv("A", "198.51.100.1"), srv("B", "198.51.100.2")), nil)
	if again := EventProbeSlotsID(snap(3, srv("A", "198.51.100.1"), srv("B", "198.51.100.2")), nil); again != base {
		t.Fatalf("same slots, same generation: %s != %s", again, base)
	}
	for name, s := range map[string]*Snapshot{
		"reorder":    snap(3, srv("B", "198.51.100.2"), srv("A", "198.51.100.1")),
		"re-address": snap(3, srv("A", "198.51.100.9"), srv("B", "198.51.100.2")),
		"removed":    snap(3, srv("A", "198.51.100.1")),
		"added":      snap(3, srv("A", "198.51.100.1"), srv("B", "198.51.100.2"), srv("C", "198.51.100.3")),
		"generation": snap(4, srv("A", "198.51.100.1"), srv("B", "198.51.100.2")),
	} {
		id := EventProbeSlotsID(s, nil)
		if id == base {
			t.Errorf("%s kept the slot ID", name)
		}
		if strings.Contains(id, "198.51") || strings.Contains(id, "srv") {
			t.Errorf("%s: ID carries an identity value: %s", name, id)
		}
	}
}

// The curve beside a gateway's number ends with the probe the number is from:
// the newest probes come with it, a lost one as lost, a failed scrape not.
func TestEventNewestProbes(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	lost := now.Add(-3 * time.Second)
	hole := now.Add(-5 * time.Second)
	series := icmp("infra-isp-ping", "203.0.113.1", now.Add(-2*time.Minute), now, time.Second,
		func(at time.Time) float64 {
			if at.Equal(lost) {
				return 0
			}
			return 1
		}, func(at time.Time) bool { return !at.Equal(hole) }, 4)
	g := ComputeGateways([]GatewayTarget{{Kind: "isp_gateway", Address: "203.0.113.1", Job: "infra-isp-ping"}}, series, nil, ICMPQuality{LossPct: f64(20), RTTMs: f64(100)}, nil, now)[0]
	pts := EventProbePoints(g.Newest)
	if len(pts) < 38 || len(pts) > 41 {
		t.Fatalf("%d points", len(pts))
	}
	last := pts[len(pts)-1]
	if *last[0] != float64(now.Unix()) || *last[1] != *g.RTTms || g.Newest[len(pts)-1].At.Format(time.RFC3339) != now.Format(time.RFC3339) {
		t.Fatalf("the curve ends with %v at %v, the number is %v", *last[1], *last[0], *g.RTTms)
	}
	for _, p := range pts {
		switch int64(*p[0]) {
		case lost.Unix():
			if p[1] != nil || *p[2] != 1 {
				t.Fatalf("lost probe: %v %v", p[1], *p[2])
			}
		case hole.Unix():
			t.Fatal("a failed scrape is drawn as a probe")
		}
	}
	// Other targets are not on that screen.
	if g := ComputeGateways([]GatewayTarget{{Kind: "core", Address: "203.0.113.1", Job: "infra-isp-ping"}}, series, nil, ICMPQuality{LossPct: f64(20), RTTMs: f64(100)}, nil, now)[0]; g.Newest != nil {
		t.Fatal("newest probes kept for a target no screen draws")
	}
}

// The target chosen on the Ping page is a row after the game servers, with
// its own slot in the trend; one that is a game server already is not told
// twice, and its address stays here.
func TestEventScreenShowsTheChosenPing(t *testing.T) {
	rtt := 31.5
	s := &Snapshot{Gateways: []GatewayResult{{GatewayTarget: GatewayTarget{Name: "游戏服 A", Kind: "server", Address: "198.51.100.10", Job: "infra-srv-ping"}, State: "up"}}}
	chosen := &EventPing{Key: "custom:c1:1", Server: EventServer{Name: "阿里 DNS", State: "up", RTTms: &rtt}}
	k := EventWANOf(s, chosen)
	if len(k.Servers) != 2 || k.Servers[1].Name != "阿里 DNS" || *k.Servers[1].RTTms != rtt {
		t.Fatalf("%+v", k.Servers)
	}
	if _, keys := EventProbeKeys(s, chosen); len(keys) != 2 || keys[1] != chosen.Key {
		t.Fatalf("%v", keys)
	}
	if k.ProbeSlotsID != EventProbeSlotsID(s, chosen) || k.ProbeSlotsID == EventProbeSlotsID(s, nil) {
		t.Error("another choice must be another set of slots")
	}
	if none := EventWANOf(&Snapshot{}, chosen); len(none.Servers) != 1 {
		t.Errorf("without a game server: %+v", none.Servers)
	}
	if same := EventWANOf(s, &EventPing{Key: "infra-srv-ping|198.51.100.10", Server: chosen.Server}); len(same.Servers) != 1 {
		t.Errorf("told twice: %+v", same.Servers)
	}
	for name, want := range map[string]string{"阿里 DNS": "阿里 DNS", "223.5.5.5": "", "阿里 DNS (223.5.5.5)": "阿里 DNS", "DNS 8.8.8.8:53": "DNS", "2400:3200::1": "", "Google（备）": "Google（备）"} {
		if got := NameWithoutAddress(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
