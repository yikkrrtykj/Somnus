package topology

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// An AP hangs under the switch whose own port learns its MAC, also when
// that port carries wireless clients; the uplinks above it do not count,
// and the place is remembered once the switch and its tables are gone.
func TestLocateAPsRemembersTheSwitch(t *testing.T) {
	now := time.Now()
	const ap, mac = "10.20.9.1", "02:00:00:00:09:01"
	pv := ping.NewView("w", 1, 1, now.Add(time.Hour), []ping.Result{
		{Target: ping.Target{Key: "ap", Group: ping.GroupAP, Address: ap}},
		{Target: ping.Target{Key: "sw", Group: ping.GroupStage, Address: "10.20.0.11"}},
	})
	loc := func(addr string, ifIndex int, role, level string) collect.FDBEvidenceLocation {
		return collect.FDBEvidenceLocation{FDBLocation: snmp.FDBLocation{Address: addr, IfIndex: ifIndex}, Evidence: inventory.FDBEvidence{Level: level, PortRole: role}}
	}
	ports := map[string]SwitchPortRef{"10.20.0.11|3": {DeviceID: "stage-1", PortID: "p3"}, "10.20.0.2|1": {DeviceID: "dist", PortID: "p1"}, "10.20.0.12|5": {DeviceID: "stage-2", PortID: "p5"}}
	arp := fakeTopologyARP{rows: []collect.ARPEvidenceEntry{{IP: ap, MAC: mac, Confirmed: true}}}
	at := func(locs ...collect.FDBEvidenceLocation) fakeTopologyFDB {
		return fakeTopologyFDB{byMAC: map[string][]collect.FDBEvidenceLocation{mac: locs}}
	}
	ctx := context.Background()
	got := locateAPs(ctx, "w", nil, pv, ports, arp, at(loc("10.20.0.2", 1, inventory.PortRoleUplink, inventory.FDBSuspected), loc("10.20.0.11", 3, inventory.PortRoleShared, inventory.FDBSuspected)), now)
	if len(got) != 1 || got[ap].device != "stage-1" {
		t.Fatalf("placed %+v, want stage-1", got)
	}
	// The switch is dead: no ARP, no FDB, for hours.
	now = now.Add(3 * time.Hour)
	got = locateAPs(ctx, "w", got, pv, ports, fakeTopologyARP{}, at(), now)
	if got[ap].device != "stage-1" {
		t.Fatalf("the place was forgotten: %+v", got)
	}
	// Two switches claim it (an unknown switch in between): not moved.
	got = locateAPs(ctx, "w", got, pv, ports, arp, at(loc("10.20.0.11", 3, inventory.PortRoleShared, inventory.FDBSuspected), loc("10.20.0.12", 5, inventory.PortRoleShared, inventory.FDBSuspected)), now)
	if got[ap].device != "stage-1" {
		t.Fatalf("an ambiguous location moved it: %+v", got)
	}
	// Moved to another switch.
	got = locateAPs(ctx, "w", got, pv, ports, arp, at(loc("10.20.0.12", 5, inventory.PortRoleEdge, inventory.FDBConfirmed)), now)
	if got[ap].device != "stage-2" {
		t.Fatalf("the move was missed: %+v", got)
	}
	// Forgotten after a week, and with its target.
	if got := locateAPs(ctx, "w", got, pv, ports, fakeTopologyARP{}, at(), now.Add(foldMemory+time.Minute)); got[ap].device != "" {
		t.Fatalf("kept past its memory: %+v", got)
	}
	if got := locateAPs(ctx, "w", got, ping.NewView("w", 2, 1, now, nil), ports, arp, at(), now); len(got) != 0 {
		t.Fatalf("kept without a target: %+v", got)
	}
}

// More APs than one refresh looks up, and the first of them cannot be
// located at all: the others still get their turn.
func TestLocateAPsGivesEveryAPItsTurn(t *testing.T) {
	now := time.Now()
	var targets []ping.Result
	arp := fakeTopologyARP{}
	fdb := fakeTopologyFDB{byMAC: map[string][]collect.FDBEvidenceLocation{}}
	last := ""
	for i := range foldLookups + 40 {
		ip, mac := fmt.Sprintf("10.20.%d.%d", 10+i/200, 1+i%200), fmt.Sprintf("02:00:00:00:%02x:%02x", i/256, i%256)
		targets = append(targets, ping.Result{Target: ping.Target{Key: ip, Group: ping.GroupAP, Address: ip}})
		arp.rows = append(arp.rows, collect.ARPEvidenceEntry{IP: ip, MAC: mac, Confirmed: true})
		if i == foldLookups+39 {
			last = ip
			fdb.byMAC[mac] = []collect.FDBEvidenceLocation{{FDBLocation: snmp.FDBLocation{Address: "10.20.0.11", IfIndex: 3},
				Evidence: inventory.FDBEvidence{Level: inventory.FDBConfirmed, PortRole: inventory.PortRoleEdge}}}
		}
	}
	pv := ping.NewView("w", 1, 1, now.Add(time.Hour), targets)
	ports := map[string]SwitchPortRef{"10.20.0.11|3": {DeviceID: "stage-1", PortID: "p3"}}
	var got map[string]apPlace
	for i := range 2 {
		got = locateAPs(context.Background(), "w", got, pv, ports, arp, fdb, now.Add(time.Duration(i)*30*time.Second))
	}
	if got[last].device != "stage-1" {
		t.Fatalf("%s was never looked up", last)
	}
}
