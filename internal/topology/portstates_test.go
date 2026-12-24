package topology

import (
	"testing"
	"time"
)

// The collector's states make an access switch's uplinks readable and
// never replace a state another source published.
func TestCollectorPortStatesFillUplinks(t *testing.T) {
	unread := func(p InspectorPort) InspectorPort {
		p.Operational = PortOperational{Status: OperUnknown, Reason: ReasonNotPublished}
		return p
	}
	counted := physPort("a9", "Gi1/0/9", "", "up")
	counted.Operational.Reason = ReasonPortMetrics
	p := &Published{
		structNodes: []Node{{ID: "core", Kind: "switch", Role: "core", Name: "core"}, {ID: "a", Kind: "switch", Role: "access", Name: "a"}},
		Edges:       []Edge{edge("1", "a", "a1", "apo", "core", "c1"), edge("2", "a", "a2", "apo", "core", "c2")},
		meta: map[string]nodeMeta{"a": {Ports: []InspectorPort{unread(lagPort("apo", "Po1", "unknown", "a1", "a2")),
			unread(physPort("a1", "Te1/1/1", "apo", "unknown")), unread(physPort("a2", "Te2/1/1", "apo", "unknown")), counted}}},
	}
	if rows := p.UplinkAudit(); len(rows) != 1 || rows[0].State != UplinkUnknown {
		t.Fatalf("before: %+v", rows)
	}
	at := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	st := func(s string) PortState { return PortState{Status: s, At: at} }
	applyPortStates(map[string]map[string]PortState{"gone": {"x": st("up")},
		"a": {"apo": st("up"), "a1": st("up"), "a2": st("down"), "a9": st("down")}}, p.meta)
	rows := p.UplinkAudit()
	if len(rows) != 1 || rows[0].State != UplinkDegraded || len(rows[0].Active) != 1 || rows[0].Active[0] != "Te1/1/1" {
		t.Fatalf("after: %+v", rows)
	}
	ports := p.meta["a"].Ports
	if ports[3].Operational.Status != "up" || ports[1].Operational.Reason != ReasonCollector || *ports[1].Operational.SampledAt != "2026-12-22T02:00:00.000000000Z" {
		t.Fatalf("%+v %+v", ports[3].Operational, ports[1].Operational)
	}
}

// A cable is told as cut as soon as the port at either end is down, not when
// the neighbour is forgotten; a port shut down on purpose is no cut, and a cable
// that was moved to another port is not cut either.
func TestDownEdges(t *testing.T) {
	shut := physPort("c3", "Te1/1/3", "", "down")
	shut.AdminDown = true
	meta := map[string]nodeMeta{
		"core": {Ports: []InspectorPort{physPort("c1", "Te1/1/1", "", "up"), physPort("c2", "Te1/1/2", "", "down"), shut, physPort("c4", "Te1/1/4", "", "unknown")}},
		"a":    {Ports: []InspectorPort{physPort("a1", "Te1/0/1", "", "up"), physPort("a2", "Te1/0/2", "", "unknown"), physPort("a3", "Te1/0/3", "", "up")}},
	}
	edges := []Edge{edge("1", "a", "a1", "", "core", "c1"), edge("2", "a", "a2", "", "core", "c2"), edge("3", "b", "b1", "", "core", "c3"), edge("4", "b", "b2", "", "core", "c4"),
		edge("5", "a", "a3", "", "core", "c2"), edge("6", "a", "a3", "", "core", "c4")}
	if got := downEdges(edges, meta); len(got) != 1 || got[0] != "2" {
		t.Fatalf("down: %v", got)
	}
}
