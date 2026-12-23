package topology

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// RC.4 I (V1 parity): a configured game server sits under the switch port
// its MAC is learned on; without unique confirmed edge evidence it has no
// location (never an invented link).
func TestLocateGatewaysByARPAndEdgeFDB(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	g := NewGraph()
	g.Nodes["sw1"] = Node{ID: "sw1", Kind: "switch"}
	g.Nodes["sw2"] = Node{ID: "sw2", Kind: "switch"}
	ports := map[string]SwitchPortRef{
		"10.0.0.2|5":  {DeviceID: "sw1", PortID: "p5", PortName: "Gi1/0/5"},
		"10.0.0.2|48": {DeviceID: "sw1", PortID: "p48", PortName: "Te1/1/1"},
		"10.0.0.3|7":  {DeviceID: "sw2", PortID: "p7", PortName: "Gi1/0/7"},
	}
	loc := func(addr string, ifIndex int, level, role string) collect.FDBEvidenceLocation {
		return collect.FDBEvidenceLocation{FDBLocation: snmp.FDBLocation{Address: addr, IfIndex: ifIndex}, Evidence: inventory.FDBEvidence{Level: level, PortRole: role}}
	}
	arp := fakeTopologyARP{rows: []collect.ARPEvidenceEntry{
		{IP: "198.51.100.10", MAC: "aa:aa:aa:aa:aa:01", Confirmed: true},
		{IP: "198.51.100.11", MAC: "aa:aa:aa:aa:aa:02", Confirmed: true},
		{IP: "198.51.100.12", MAC: "aa:aa:aa:aa:aa:03", Confirmed: true},
		{IP: "198.51.100.13", MAC: "aa:aa:aa:aa:aa:04", Confirmed: true},
		{IP: "198.51.100.13", MAC: "aa:aa:aa:aa:aa:05", Confirmed: true},
		{IP: "198.51.100.15", MAC: "aa:aa:aa:aa:aa:06", Confirmed: false},
	}}
	fdb := fakeTopologyFDB{byMAC: map[string][]collect.FDBEvidenceLocation{
		// Edge port on sw1 (also seen on the uplink: the uplink does not count).
		"aa:aa:aa:aa:aa:01": {loc("10.0.0.2", 5, inventory.FDBConfirmed, inventory.PortRoleEdge), loc("10.0.0.2", 48, inventory.FDBConfirmed, inventory.PortRoleUplink)},
		// Only ever seen through an uplink: not a location.
		"aa:aa:aa:aa:aa:02": {loc("10.0.0.2", 48, inventory.FDBConfirmed, inventory.PortRoleUplink)},
		// Edge ports on two switches: ambiguous.
		"aa:aa:aa:aa:aa:03": {loc("10.0.0.2", 5, inventory.FDBConfirmed, inventory.PortRoleEdge), loc("10.0.0.3", 7, inventory.FDBConfirmed, inventory.PortRoleEdge)},
		"aa:aa:aa:aa:aa:04": {loc("10.0.0.3", 7, inventory.FDBConfirmed, inventory.PortRoleEdge)},
		"aa:aa:aa:aa:aa:06": {loc("10.0.0.3", 7, inventory.FDBConfirmed, inventory.PortRoleEdge)},
	}}
	addrs := map[string]string{
		"srv-a": "198.51.100.10", // located
		"srv-b": "198.51.100.11", // uplink only
		"srv-c": "198.51.100.12", // two edge ports
		"srv-d": "198.51.100.13", // IP on two MACs
		"srv-e": "203.0.113.9",   // cloud: no ARP
		"srv-f": "198.51.100.15", // unconfirmed ARP
	}
	got, err := LocateGateways(context.Background(), "w1", g, addrs, ports, arp, fdb, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []GatewayPort{{Gateway: "srv-a", DeviceID: "sw1", PortID: "p5", PortName: "Gi1/0/5"}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	// Negative control: a suspected (not confirmed) edge location is no evidence.
	fdb.byMAC["aa:aa:aa:aa:aa:01"] = []collect.FDBEvidenceLocation{loc("10.0.0.2", 5, inventory.FDBSuspected, inventory.PortRoleEdge)}
	got, _ = LocateGateways(context.Background(), "w1", g, addrs, ports, arp, fdb, now)
	if len(got) != 0 {
		t.Fatalf("suspected evidence located a server: %+v", got)
	}
}

// A firewall is drawn on the core port its MAC is learned on, also when the
// port carries the shared MAC of the pair too or is an aggregate; never on a
// port that leads to a switch, nor on another switch.
func TestLocateFirewallsOnTheCore(t *testing.T) {
	g := NewGraph()
	g.Nodes["core"] = Node{ID: "core", Kind: "switch", Role: "core"}
	g.Nodes["sw"] = Node{ID: "sw", Kind: "switch", Role: "access"}
	g.Edges["l"] = Edge{ID: "l", A: End{Device: "core", Port: "p47", LAG: "po1"}, B: End{Device: "sw", Port: "s1"}}
	ports := map[string]SwitchPortRef{
		"10.0.0.1|1":  {DeviceID: "core", PortID: "p1", PortName: "Gi1/0/1"},
		"10.0.0.1|10": {DeviceID: "core", PortID: "po10", PortName: "Po10"},
		"10.0.0.1|91": {DeviceID: "core", PortID: "po1", PortName: "Po1"},
		"10.0.0.2|7":  {DeviceID: "sw", PortID: "s7", PortName: "Gi1/0/7"},
	}
	loc := func(addr string, ifIndex int, role string, reasons ...string) collect.FDBEvidenceLocation {
		level := inventory.FDBSuspected
		if len(reasons) == 0 {
			level = inventory.FDBConfirmed
		}
		return collect.FDBEvidenceLocation{FDBLocation: snmp.FDBLocation{Address: addr, IfIndex: ifIndex}, Evidence: inventory.FDBEvidence{Level: level, PortRole: role, Reasons: reasons}}
	}
	arp, addrs := fakeTopologyARP{}, map[string]string{}
	fdb := fakeTopologyFDB{byMAC: map[string][]collect.FDBEvidenceLocation{}}
	for i, c := range []struct {
		name string
		locs []collect.FDBEvidenceLocation
	}{
		{"shared", []collect.FDBEvidenceLocation{loc("10.0.0.1", 1, inventory.PortRoleShared, "port_not_edge"), loc("10.0.0.2", 7, inventory.PortRoleEdge)}},
		{"aggregate", []collect.FDBEvidenceLocation{loc("10.0.0.1", 10, inventory.PortRoleLAG, "port_not_edge")}},
		{"behind a switch", []collect.FDBEvidenceLocation{loc("10.0.0.1", 91, inventory.PortRoleLAG, "port_not_edge")}},
		{"not certain", []collect.FDBEvidenceLocation{loc("10.0.0.1", 1, inventory.PortRoleShared, "port_not_edge", "continuity_only")}},
		{"on two ports", []collect.FDBEvidenceLocation{loc("10.0.0.1", 1, inventory.PortRoleEdge), loc("10.0.0.1", 10, inventory.PortRoleLAG, "port_not_edge")}},
	} {
		ip, mac := fmt.Sprintf("192.0.2.%d", i+1), fmt.Sprintf("aa:aa:aa:aa:aa:0%d", i+1)
		addrs[c.name], fdb.byMAC[mac] = ip, c.locs
		arp.rows = append(arp.rows, collect.ARPEvidenceEntry{IP: ip, MAC: mac, Confirmed: true})
	}
	got, err := LocateFirewalls(context.Background(), "w1", g, addrs, ports, arp, fdb, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	want := []GatewayPort{{Gateway: "aggregate", DeviceID: "core", PortID: "po10", PortName: "Po10"}, {Gateway: "shared", DeviceID: "core", PortID: "p1", PortName: "Gi1/0/1"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
