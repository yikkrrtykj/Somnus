package topology

import "testing"

// The end of a cable that leads to the core is the uplink, also when its
// members are bundled; the core's end is not.
func TestPortLoadsKnowTheUplink(t *testing.T) {
	node := func(id, role string) NodeView {
		return NodeView{Node: Node{ID: id, Kind: "switch", Role: role, Name: "SW-" + id}}
	}
	p := &Published{Nodes: []NodeView{node("core", "core"), node("dist", "distribution"), node("acc", "access")},
		FirewallPorts: []GatewayPort{{Gateway: "fw-a", DeviceID: "core", PortID: "c3"}},
		Edges: []Edge{
			{A: End{Device: "core", Port: "c1", PortName: "Te1/1/1"}, B: End{Device: "dist", Port: "d1", PortName: "Te1/1/1", LAG: "dpo"}, Validity: EvidenceValid},
			{A: End{Device: "acc", Port: "a49", PortName: "Gi1/0/49"}, B: End{Device: "dist", Port: "d2", PortName: "Gi1/0/2"}, Validity: EvidenceValid},
			{A: End{Device: "acc", Port: "a50"}, B: End{Device: "core", Port: "c2"}, Validity: EvidenceExpired},
		},
		byNode: map[string]int{"core": 0, "dist": 1, "acc": 2},
		meta: map[string]nodeMeta{
			"core": {Ports: []InspectorPort{{ID: "c1", Name: "Te1/1/1"}, {ID: "c2", Name: "Te1/1/2"}, {ID: "c3", Name: "Te1/1/3"}}},
			"dist": {Ports: []InspectorPort{{ID: "d1", Name: "Te1/1/1", LAG: "dpo"}, {ID: "dpo", Name: "Po1", Kind: "lag"}, {ID: "d2", Name: "Gi1/0/2"}}},
			"acc":  {Ports: []InspectorPort{{ID: "a49", Name: "Gi1/0/49"}, {ID: "a50", Name: "Gi1/0/50"}, {ID: "a1", Name: "Gi1/0/1"}}},
		}}
	want := map[string]string{"c1": "SW-dist", "d1": "SW-core up", "dpo": "SW-core up", "d2": "SW-acc", "a49": "SW-dist up", "a50": "", "a1": "", "c2": "", "c3": ""}
	link := map[string]bool{"c1": true, "d1": true, "dpo": true, "d2": true, "a49": true, "a50": true, "c2": true, "c3": true}
	got := p.PortLoads()
	if len(got) != len(want) {
		t.Fatalf("%d ports", len(got))
	}
	for _, l := range got {
		s := l.Peer
		if l.Uplink {
			s += " up"
		}
		if s != want[l.PortID] {
			t.Errorf("%s: %q, want %q", l.PortID, s, want[l.PortID])
		}
		// Also where the neighbour is no longer heard, and the firewall's port.
		if l.Link != link[l.PortID] {
			t.Errorf("%s: link %v", l.PortID, l.Link)
		}
	}
}
