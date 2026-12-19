package topology

import "testing"

func lagPort(id, name, status string, members ...string) InspectorPort {
	return InspectorPort{ID: id, Name: name, Kind: "lag", Members: members, Operational: PortOperational{Status: status}}
}

func physPort(id, name, lag, status string) InspectorPort {
	return InspectorPort{ID: id, Name: name, Kind: "ethernet", LAG: lag, Operational: PortOperational{Status: status}}
}

func edge(id, aDev, aPort, aLAG, bDev, bPort string) Edge {
	return Edge{ID: id, A: End{Device: aDev, Port: aPort, LAG: aLAG}, B: End{Device: bDev, Port: bPort}, Validity: EvidenceValid}
}

func TestUplinkAudit(t *testing.T) {
	p := &Published{
		structNodes: []Node{
			{ID: "core", Kind: "switch", Role: "core", Name: "core"},
			{ID: "a", Kind: "switch", Role: "access", Name: "a-ok"},
			{ID: "b", Kind: "switch", Role: "access", Name: "b-one-down"},
			{ID: "c", Kind: "switch", Role: "access", Name: "c-single"},
			{ID: "d", Kind: "switch", Role: "access", Name: "d-unread"},
			{ID: "e", Kind: "switch", Role: "access", Name: "e-behind-a"},
			{ID: "f", Kind: "switch", Role: "access", Name: "f-island"},
			{ID: "fw", Kind: "firewall", Role: "firewall", Name: "fw"},
		},
		Edges: []Edge{
			edge("1", "a", "a1", "apo", "core", "c1"), edge("2", "a", "a2", "apo", "core", "c2"),
			edge("3", "b", "b1", "", "core", "c3"),
			edge("4", "c", "c1", "", "core", "c4"),
			edge("5", "d", "dpo", "", "core", "c5"),
			// e hangs off a over a LAG; a's downlink to e must not count as a's uplink.
			edge("6", "e", "e1", "epo", "a", "a9"),
			edge("7", "f", "f1", "fpo", "x", "x1"),
			{ID: "8", A: End{Device: "fw", Port: "w1"}, B: End{Device: "core", Port: "c9"}, Validity: EvidenceExpired},
		},
		meta: map[string]nodeMeta{
			"a": {ManagementAddresses: []string{"10.0.0.2"}, Ports: []InspectorPort{
				lagPort("apo", "Po1", "up", "a1", "a2"), physPort("a1", "Te1/1/1", "apo", "up"), physPort("a2", "Te2/1/1", "apo", "up"),
				lagPort("apo2", "Po9", "up", "a9"), physPort("a9", "Gi1/0/9", "apo2", "up"),
			}},
			"b": {Ports: []InspectorPort{
				lagPort("bpo", "Po1", "up", "b1", "b2"), physPort("b1", "Te1/1/1", "bpo", "up"), physPort("b2", "Te2/1/1", "bpo", "down"),
			}},
			"c": {Ports: []InspectorPort{physPort("c1", "Gi1/0/1", "", "up")}},
			"d": {Ports: []InspectorPort{lagPort("dpo", "Po1", "unknown")}},
			"e": {Ports: []InspectorPort{
				lagPort("epo", "Po2", "up", "e1", "e2"), physPort("e1", "Te1/1/1", "epo", "up"), physPort("e2", "Te1/1/2", "epo", "unknown"),
			}},
			"f": {Ports: []InspectorPort{lagPort("fpo", "Po1", "down", "f1"), physPort("f1", "Gi1/0/1", "fpo", "down")}},
		},
	}
	rows := p.UplinkAudit()
	got := map[string]UplinkRow{}
	for _, r := range rows {
		got[r.Name] = r
	}
	if len(rows) != 4 || rows[0].Name != "a-ok" {
		t.Fatalf("rows: %+v", rows)
	}
	if r := got["a-ok"]; r.State != UplinkHealthy || r.Aggregate != "Po1" || r.Address != "10.0.0.2" || len(r.Active) != 2 {
		t.Errorf("a: %+v", r)
	}
	if r := got["b-one-down"]; r.State != UplinkDegraded || len(r.Members) != 2 || len(r.Active) != 1 || r.Active[0] != "Te1/1/1" {
		t.Errorf("b: %+v", r)
	}
	if r := got["d-unread"]; r.State != UplinkUnknown || len(r.Members) != 0 {
		t.Errorf("d: %+v", r)
	}
	// One member up and one unread: redundancy cannot be confirmed.
	if r := got["e-behind-a"]; r.State != UplinkUnknown || len(r.Active) != 1 {
		t.Errorf("e: %+v", r)
	}
	for _, name := range []string{"c-single", "f-island", "core", "fw"} {
		if _, ok := got[name]; ok {
			t.Errorf("%s listed", name)
		}
	}
}
