package collect

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect/sched"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

// A target that stays planned but loses ifmib / arp no longer serves the
// seat ports or ARP evidence it cached while it had them.
func TestCapabilityRemovalForgetsCaches(t *testing.T) {
	r := setup(t, time.Second)
	tbl := loadFixture(t, "synthetic-cisco-access.snmprec")
	tbl["1.3.6.1.2.1.31.1.1.1.18.10101"] = str("team 01-2")
	tbl["1.3.6.1.2.1.4.22.1.2.10101.10.10.1.11"] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte{0x00, 0x00, 0x5e, 0x00, 0x53, 0x1f}}
	tbl["1.3.6.1.2.1.4.22.1.4.10101.10.10.1.11"] = snmptest.Value{Type: gosnmp.Integer, Value: 3}
	r.access.SetTable(tbl)
	ap := netip.MustParseAddrPort(r.access.Addr().String())
	target := func(names ...string) Target {
		caps, err := snmp.ParseCapabilities(names)
		if err != nil {
			t.Fatal(err)
		}
		return Target{
			Address: ap.Addr(), Port: ap.Port(), Kind: "switch", Role: "stage",
			Credential: snmp.Credentials{Version: "2c", Community: community}, CredentialName: "c",
			Capabilities: caps, InventoryPeriod: time.Hour, FDBPeriod: time.Hour, ARPPeriod: time.Hour,
		}
	}
	full := target(snmp.CapIfMIB, snmp.CapLAG, snmp.CapEntity, snmp.CapFDB, snmp.CapARP)
	ctx := context.Background()
	if err := r.engine.Apply(ctx, Plan{Workspaces: []Workspace{{ID: "ws-a", Targets: []Target{full}}}}); err != nil {
		t.Fatal(err)
	}
	r.inventoryOnce(t, full)
	if out := r.engine.runARP(ctx, sched.RunInfo{}, "ws-a", full); out.Status != sched.StatusOK && out.Status != sched.StatusPartial {
		t.Fatalf("arp run: %+v", out)
	}
	if sp, err := r.engine.LookupDeviceSeatPorts(ctx, "ws-a"); err != nil || len(sp) != 1 {
		t.Fatalf("seat ports before: %+v %v", sp, err)
	}
	if rows, err := r.engine.LookupARPEvidence(ctx, "ws-a", time.Now()); err != nil || len(rows) != 1 {
		t.Fatalf("arp before: %+v %v", rows, err)
	}

	reduced := target(snmp.CapEntity, snmp.CapFDB)
	if err := r.engine.Apply(ctx, Plan{Workspaces: []Workspace{{ID: "ws-a", Targets: []Target{reduced}}}}); err != nil {
		t.Fatal(err)
	}
	if sp, err := r.engine.LookupDeviceSeatPorts(ctx, "ws-a"); err != nil || len(sp) != 0 {
		t.Fatalf("seat ports kept after ifmib was removed: %+v %v", sp, err)
	}
	if rows, err := r.engine.LookupARPEvidence(ctx, "ws-a", time.Now()); err != nil || len(rows) != 0 {
		t.Fatalf("arp evidence kept after arp was removed: %+v %v", rows, err)
	}
}
