package topology

import (
	"errors"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// A transient ARP lookup failure keeps the attached server edges: no
// removal and re-add is written into the change log.
func TestARPErrorKeepsAttachedServers(t *testing.T) {
	s := testutil.Store(t)
	testutil.Workspace(t, s, "w")
	now := testutil.Clock(100)
	ts := timefmt.Format(now)
	device(t, s, "sw1", "switch", "access")
	device(t, s, "srv-ok", "server", "server")
	exec(t, s, `INSERT INTO management_addresses (workspace_id, device_id, address, source, valid_from) VALUES ('w','sw1','10.0.1.1','config',?),('w','srv-ok','10.0.2.10','config',?)`, ts, ts)
	exec(t, s, `INSERT INTO port_index_map (workspace_id, device_id, port_id, if_index, boot_epoch, valid_from) VALUES ('w', 'sw1', 'sw1-p3', 103, 'ep1', ?)`, ts)
	link(t, s, "L1", "sw1-p1", "sw1-p2", testutil.Clock(300), "lldp")
	arp := &fakeTopologyARP{rows: []collect.ARPEvidenceEntry{{Address: "10.0.1.1", IP: "10.0.2.10", MAC: "02:00:00:00:00:10", Confirmed: true}}}
	fdb := fakeTopologyFDB{byMAC: map[string][]collect.FDBEvidenceLocation{"02:00:00:00:00:10": {{
		FDBLocation: snmp.FDBLocation{Address: "10.0.1.1", IfIndex: 103},
		Evidence:    inventory.FDBEvidence{Level: inventory.FDBConfirmed, PortRole: inventory.PortRoleEdge}}}}}
	rec := &Recorder{Store: s}
	rt := &Runtime{Store: s, Recorder: rec, ARP: arp, FDB: fdb, Now: func() time.Time { return now }, RedactKey: []byte("0123456789abcdef0123456789abcdef")}
	rt.Apply(map[string]Config{"w": {Enabled: true, RefreshSeconds: 15}})
	attached := func() bool {
		p, _ := rt.Get("w")
		for _, e := range p.Edges {
			if e.ID == "attach:srv-ok:sw1:sw1-p3" {
				return true
			}
		}
		return false
	}
	if err := rt.RefreshOne(ctx, "w"); err != nil || !attached() {
		t.Fatalf("baseline: %v attached=%v", err, attached())
	}
	seq0, _ := rt.Get("w")
	arp.err = errors.New("db busy")
	now = now.Add(15 * time.Second)
	_ = rt.RefreshOne(ctx, "w")
	p1, _ := rt.Get("w")
	if !attached() {
		t.Errorf("an ARP lookup error detached the server")
	}
	arp.err = nil
	now = now.Add(15 * time.Second)
	_ = rt.RefreshOne(ctx, "w")
	p2, _ := rt.Get("w")
	if p1.Seq != seq0.Seq || p2.Seq != seq0.Seq {
		t.Errorf("an ARP lookup error was recorded as structural change: seq %d -> %d (ARP error) -> %d (recovered)", seq0.Seq, p1.Seq, p2.Seq)
	}
	if !attached() {
		t.Errorf("server edge missing after recovery")
	}
}

// An ARP lookup failure does not keep an attach edge on a switch port that
// is no longer mapped: the removal is a real change.
func TestARPErrorDropsAttachOnRemovedPort(t *testing.T) {
	s := testutil.Store(t)
	testutil.Workspace(t, s, "w")
	now := testutil.Clock(100)
	ts := timefmt.Format(now)
	device(t, s, "sw1", "switch", "access")
	device(t, s, "srv-ok", "server", "server")
	exec(t, s, `INSERT INTO management_addresses (workspace_id, device_id, address, source, valid_from) VALUES ('w','sw1','10.0.1.1','config',?),('w','srv-ok','10.0.2.10','config',?)`, ts, ts)
	exec(t, s, `INSERT INTO port_index_map (workspace_id, device_id, port_id, if_index, boot_epoch, valid_from) VALUES ('w', 'sw1', 'sw1-p3', 103, 'ep1', ?)`, ts)
	link(t, s, "L1", "sw1-p1", "sw1-p2", testutil.Clock(300), "lldp")
	arp := &fakeTopologyARP{rows: []collect.ARPEvidenceEntry{{Address: "10.0.1.1", IP: "10.0.2.10", MAC: "02:00:00:00:00:10", Confirmed: true}}}
	fdb := fakeTopologyFDB{byMAC: map[string][]collect.FDBEvidenceLocation{"02:00:00:00:00:10": {{
		FDBLocation: snmp.FDBLocation{Address: "10.0.1.1", IfIndex: 103},
		Evidence:    inventory.FDBEvidence{Level: inventory.FDBConfirmed, PortRole: inventory.PortRoleEdge}}}}}
	rec := &Recorder{Store: s}
	rt := &Runtime{Store: s, Recorder: rec, ARP: arp, FDB: fdb, Now: func() time.Time { return now }, RedactKey: []byte("0123456789abcdef0123456789abcdef")}
	rt.Apply(map[string]Config{"w": {Enabled: true, RefreshSeconds: 15}})
	attached := func() bool {
		p, _ := rt.Get("w")
		for _, e := range p.Edges {
			if e.ID == "attach:srv-ok:sw1:sw1-p3" {
				return true
			}
		}
		return false
	}
	if err := rt.RefreshOne(ctx, "w"); err != nil || !attached() {
		t.Fatalf("baseline: %v attached=%v", err, attached())
	}
	exec(t, s, `UPDATE port_index_map SET valid_to=? WHERE workspace_id='w' AND port_id='sw1-p3'`, timefmt.Format(now))
	arp.err = errors.New("db busy")
	now = now.Add(15 * time.Second)
	_ = rt.RefreshOne(ctx, "w")
	if attached() {
		t.Errorf("an ARP lookup error kept the server on an unmapped port")
	}
}
