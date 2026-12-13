package players

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

type toggleARP struct {
	rows []collect.ARPEvidenceEntry
	err  error
}

func (f *toggleARP) LookupARPEvidence(context.Context, string, time.Time) ([]collect.ARPEvidenceEntry, error) {
	return f.rows, f.err
}

type toggleFDB struct {
	fakeFDBEvidence
	err error
}

func (f *toggleFDB) LookupFDBEvidence(ctx context.Context, ws, mac string, p inventory.FDBEvidencePolicy, now time.Time) ([]collect.FDBEvidenceLocation, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.fakeFDBEvidence.LookupFDBEvidence(ctx, ws, mac, p, now)
}

// A failed ARP or FDB lookup is unknown, not "the player left": a player
// found by an earlier complete discovery stays in the target file (no
// probe gap) for at most ARPMaxAge. A complete discovery that no longer
// finds the player removes it at once.
func TestIncompleteDiscoveryKeepsPlayers(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	mac := "02:00:00:00:01:01"
	arpRow := func() collect.ARPEvidenceEntry {
		return collect.ARPEvidenceEntry{Address: "192.0.2.2", IP: "10.10.1.11", MAC: mac, ObservedAt: now.Add(-10 * time.Second), Confirmed: true}
	}
	arp := &toggleARP{rows: []collect.ARPEvidenceEntry{arpRow()}}
	seats := &fakeSeatLookup{rows: []collect.DeviceSeatPort{
		{Team: 1, Seat: 1, Address: "192.0.2.10", DeviceID: "sw-1", BootEpoch: "ep-1", IfIndex: 10101, PortID: "p-10101", PortName: "Gi1/0/1"},
	}}
	fdb := &toggleFDB{fakeFDBEvidence: fakeFDBEvidence{byMAC: map[string][]collect.FDBEvidenceLocation{}}}
	setFDB := func() {
		fdb.byMAC[mac] = []collect.FDBEvidenceLocation{{
			FDBLocation: snmp.FDBLocation{Address: "192.0.2.10", DeviceID: "sw-1", BootEpoch: "ep-1", IfIndex: 10101, PortID: "p-10101", PortMapped: true, ObservedAt: now.Add(-5 * time.Second)},
			Evidence:    inventory.FDBEvidence{Level: inventory.FDBConfirmed, PortRole: inventory.PortRoleEdge, IdentityEvidence: "physical_identity"},
		}}
	}
	setFDB()
	td, err := OpenTargetDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pl := &Runtime{Ping: noPing{}, ARP: arp, SeatPorts: seats, FDB: fdb, TargetDir: &td, ActiveWorkspace: activeAlways, Now: clock}
	pcfg, err := ping.Validate("ws-p", ping.WorkspaceFile{Players: json.RawMessage(`{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(pcfg.Players)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pl.Apply(map[string]Config{"ws-p": cfg})
	pl.Refresh(ctx)
	if !strings.Contains(readTargets(t, td, "ws-p"), "10.10.1.11") {
		t.Fatal("discovered player not published")
	}

	// ARP lookup fails: the player stays.
	now = now.Add(time.Minute)
	arp.err = errors.New("snmp timeout")
	pl.Refresh(ctx)
	if !strings.Contains(readTargets(t, td, "ws-p"), "10.10.1.11") {
		t.Fatal("a failed ARP lookup dropped the discovered player")
	}

	// ARP recovers but the FDB lookup fails: the player still stays.
	now = now.Add(time.Minute)
	arp.err, arp.rows = nil, []collect.ARPEvidenceEntry{arpRow()}
	fdb.err = errors.New("database is locked")
	pl.Refresh(ctx)
	if !strings.Contains(readTargets(t, td, "ws-p"), "10.10.1.11") {
		t.Fatal("a failed FDB lookup dropped the discovered player")
	}

	// Lookups keep failing past ARPMaxAge since the last time the player
	// was found: it is no longer kept.
	now = now.Add(6 * time.Minute)
	pl.Refresh(ctx)
	if strings.Contains(readTargets(t, td, "ws-p"), "10.10.1.11") {
		t.Fatal("a player was kept past ARPMaxAge on failing lookups")
	}

	// Found again, then a complete discovery without it removes it at once.
	fdb.err = nil
	arp.rows = []collect.ARPEvidenceEntry{arpRow()}
	setFDB()
	pl.Refresh(ctx)
	if !strings.Contains(readTargets(t, td, "ws-p"), "10.10.1.11") {
		t.Fatal("player not rediscovered")
	}
	now = now.Add(30 * time.Second)
	arp.rows = nil
	pl.Refresh(ctx)
	if strings.Contains(readTargets(t, td, "ws-p"), "10.10.1.11") {
		t.Fatal("a complete discovery kept a player it no longer finds")
	}
}
