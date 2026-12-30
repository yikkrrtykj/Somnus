package app

import (
	"maps"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

func devSig(key, device string, st notify.Status) notify.Signal {
	return notify.Signal{Key: key, Category: notify.CategoryInfra, Class: notify.ClassDevice, Subject: key, Status: st,
		Detail: map[string]string{"device_id": device}}
}

// V1 root cause suppression: core - dist - acc - ap. With dist, acc and
// the AP down, only dist alerts and its card counts the two folded below.
func TestSuppressDownstream(t *testing.T) {
	edge := func(a, b, validity string) topology.Edge {
		return topology.Edge{ID: a + b, A: topology.End{Device: a}, B: topology.End{Device: b}, Validity: validity}
	}
	pub := &topology.Published{
		Nodes: []topology.NodeView{{Node: topology.Node{ID: "core", Role: "core"}}, {Node: topology.Node{ID: "dist"}},
			{Node: topology.Node{ID: "acc"}}, {Node: topology.Node{ID: "ap"}}, {Node: topology.Node{ID: "lone"}}},
		Edges: []topology.Edge{edge("core", "dist", topology.EvidenceValid), edge("dist", "acc", topology.EvidenceValid),
			edge("acc", "ap", topology.EvidenceValid), edge("acc", "lone", topology.EvidenceExpired)},
	}
	ap := devSig("ap", "ap", notify.StatusProblem)
	ap.Class, ap.Category = notify.ClassAP, notify.CategoryAPICMP
	sigs := []notify.Signal{devSig("core", "core", notify.StatusOK), devSig("dist", "dist", notify.StatusProblem),
		devSig("acc", "acc", notify.StatusProblem), ap, devSig("lone", "lone", notify.StatusProblem)}
	orig := sigs[1].Detail
	suppressDownstream(sigs, pub)
	by := map[string]notify.Signal{}
	for _, s := range sigs {
		by[s.Key] = s
	}
	if by["dist"].Suppressed || by["dist"].Detail[notify.DetailDownstream] != "2" {
		t.Fatalf("dist is the root cause with 2 folded: %+v", by["dist"])
	}
	if !by["acc"].Suppressed || !by["ap"].Suppressed {
		t.Fatalf("acc and ap must be suppressed: %+v %+v", by["acc"], by["ap"])
	}
	if by["lone"].Suppressed || by["core"].Suppressed {
		t.Fatal("a device reached only over an expired link, or the core, was suppressed")
	}
	if orig[notify.DetailDownstream] != "" {
		t.Fatal("the input detail map was mutated")
	}
	// Without a core device nothing is suppressed.
	pub.Nodes[0].Role = "access"
	sigs = []notify.Signal{devSig("dist", "dist", notify.StatusProblem), devSig("acc", "acc", notify.StatusProblem)}
	suppressDownstream(sigs, pub)
	if sigs[0].Suppressed || sigs[1].Suppressed {
		t.Fatal("suppressed without a core")
	}
}

func fp(v float64) *float64 { return &v }

func TestInfraSignalsV1Thresholds(t *testing.T) {
	line := func(id, quality string, in, out *float64) infra.WANLine {
		return infra.WANLine{Line: infra.Line{ID: id, Name: id, State: infra.LineCurrent, Observation: infra.ObservationLogical},
			Quality: quality, InUtilization: in, OutUtilization: out}
	}
	member := line("m", "stale", fp(0.99), nil)
	member.Observation = infra.ObservationMember
	res := func(id string, cpu, mem *float64) infra.DeviceResources {
		return infra.DeviceResources{ID: id, Name: id, CPUPercent: infra.Value{Value: cpu, State: "ok"}, MemoryUsedFraction: infra.Value{Value: mem, State: "ok"}}
	}
	v := infra.View{Snapshot: &infra.Snapshot{
		WAN:       infra.WANResult{Lines: []infra.WANLine{line("ct", "ok", fp(0.95), fp(0.2)), line("cu", "stale", nil, nil), line("bogus", "ok", fp(6), nil), member}},
		Resources: []infra.DeviceResources{res("a", fp(75), fp(0.85)), res("b", fp(65), fp(0.75)), res("c", fp(50), fp(0.5))},
	}}
	ct := &v.Snapshot.WAN.Lines[0]
	ct.Gateway, ct.In.BPS, ct.Out.BPS = "203.0.113.1", fp(95_000_000), fp(99_000_000)
	// The mean of the minute counts: a burst of seconds (out) is no full line.
	ct.Capacity = infra.Capacity{DownBps: fp(100_000_000), UpBps: fp(100_000_000), State: "configured"}
	ct.In.MeanBPS, ct.Out.MeanBPS = fp(95_000_000), fp(800)
	ct.OutUtilization = fp(0.99)
	links := map[string]string{}
	got := map[string]notify.Status{}
	for _, s := range infraSignals(v, map[string]string{"203.0.113.1": "infra:gw", "cu": "infra:named"}) {
		if s.Category == notify.CategoryISPBandwidth {
			links[s.Key] = s.Line + " " + s.Detail[notify.DetailRate]
		}
		got[s.Key] = s.Status
	}
	want := map[string]notify.Status{
		"isp_bandwidth:ct:in": notify.StatusProblem, "isp_bandwidth:ct:out": notify.StatusOK, "isp_bandwidth:cu:in": notify.StatusUnknown,
		"isp_bandwidth:bogus:in": notify.StatusUnknown, "wan_data:ct": notify.StatusOK, "wan_data:cu": notify.StatusProblem,
		"device_resource:cpu:a": notify.StatusProblem, "device_resource:cpu:b": notify.StatusHold, "device_resource:cpu:c": notify.StatusOK,
		"device_resource:memory:a": notify.StatusProblem, "device_resource:memory:b": notify.StatusHold, "device_resource:memory:c": notify.StatusOK,
	}
	for k, w := range want {
		if got[k] != w {
			t.Fatalf("%s: got %q want %q (all %v)", k, got[k], w, got)
		}
	}
	if links["isp_bandwidth:ct:in"] != "infra:gw 95.0 Mbps" || links["isp_bandwidth:ct:out"] != "infra:gw 800 bps" || links["isp_bandwidth:cu:in"] != "infra:named " {
		t.Fatalf("lines and rates: %q", links)
	}
	if _, ok := got["wan_data:m"]; ok {
		t.Fatal("an HA member view must not alert")
	}
	// An expired domain never alerts or recovers.
	v.ExpiredDomains = []string{"wan", "resource"}
	for _, s := range infraSignals(v, nil) {
		if s.Status != notify.StatusUnknown {
			t.Fatalf("expired domain produced %s for %s", s.Status, s.Key)
		}
	}
}

// A line no gateway tells of alerts on its interface and recovers with it;
// one with a gateway that answered goes by the ping alone.
func TestLinePortSignals(t *testing.T) {
	line := func(id, gw, port string) infra.WANLine {
		return infra.WANLine{Line: infra.Line{ID: id, Name: id, Gateway: gw, State: infra.LineCurrent, Observation: infra.ObservationLogical}, Port: port}
	}
	unbound := line("typed", "", "down")
	unbound.State = infra.LineUnbound
	v := infra.View{Snapshot: &infra.Snapshot{
		WAN: infra.WANResult{Lines: []infra.WANLine{line("pppoe", "", "down"), line("silent", "192.0.2.1", "down"), line("pinged", "192.0.2.5", "down"),
			line("back", "192.0.2.5", "up"), line("unread", "", ""), unbound}},
		Gateways: []infra.GatewayResult{
			{GatewayTarget: infra.GatewayTarget{Kind: "isp_gateway", Address: "192.0.2.1"}, State: infra.Unknown, Reason: infra.ReasonNeverAnswered},
			{GatewayTarget: infra.GatewayTarget{Kind: "isp_gateway", Address: "192.0.2.5"}, State: infra.Down}},
	}}
	lines := map[string]string{"silent": "infra:ping", "192.0.2.1": "infra:ping", "pinged": "infra:gw", "192.0.2.5": "infra:gw"}
	got := map[string]notify.Status{}
	for _, s := range linePortSignals(v, lines) {
		if s.Class != notify.ClassISP || s.Category != notify.CategoryInfra {
			t.Errorf("%+v", s)
		}
		got[s.Subject] = s.Status
	}
	want := map[string]notify.Status{"pppoe": notify.StatusProblem, "silent": notify.StatusProblem, "pinged": notify.StatusUnknown, "back": notify.StatusOK, "unread": notify.StatusUnknown}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// The bandwidth of a line follows the signal that tells of it.
	if lines["pppoe"] != "infra:isp_port:pppoe" || lines["silent"] != "infra:isp_port:silent" || lines["192.0.2.1"] != "infra:isp_port:silent" || lines["pinged"] != "infra:gw" {
		t.Errorf("lines %v", lines)
	}
	v.ExpiredDomains = []string{"wan"}
	if s := linePortSignals(v, lines); len(s) != 0 {
		t.Errorf("expired: %v", s)
	}
}

func TestChannelV1TimingAndOverride(t *testing.T) {
	agg := wsconfig.Default()
	ch, _ := channelOf(agg, "ws", nil)
	for _, c := range []string{notify.CategoryISPBandwidth, notify.CategoryWANData, notify.CategoryResource} {
		if !ch.Rules.Enabled[c] {
			t.Fatalf("%s must be on by default", c)
		}
	}
	if d := ch.Rules.Classes[notify.ClassDevice]; d.Sustain.Seconds() != 10 || d.Recover != 0 || !d.RequireSeenOK {
		t.Fatalf("device timing must be V1's: %+v", d)
	}
	agg.Notifications.Feishu.SustainSeconds, agg.Basics.Timezone = 30, "Asia/Tbilisi"
	ch, _ = channelOf(agg, "ws", nil)
	if c := ch.Rules.Classes[notify.ClassAPController]; c.Sustain != 2*time.Minute || c.Recover != 10*time.Second {
		t.Fatalf("the controller waits two minutes whatever the page says: %+v", c)
	}
	if ch.Rules.Classes[notify.ClassDevice].Sustain.Seconds() != 30 || ch.Rules.Classes[notify.ClassCPU].Sustain.Seconds() != 300 || ch.Timezone != "Asia/Tbilisi" {
		t.Fatalf("override must apply to Ping classes only: %+v", ch.Rules.Classes)
	}
}
