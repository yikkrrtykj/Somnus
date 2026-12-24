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

// The seat lanes read the forwarding and ARP tables every time; only the
// speed and duplex of ports that stayed up are read once a minute.
func TestSeatLanes(t *testing.T) {
	r := setup(t, time.Second)
	tbl := loadFixture(t, "synthetic-cisco-access.snmprec")
	tbl["1.3.6.1.2.1.31.1.1.1.18.10103"] = str("team 01-2")
	r.access.SetTable(tbl)
	ap := netip.MustParseAddrPort(r.access.Addr().String())
	caps, _ := snmp.ParseCapabilities([]string{snmp.CapIfMIB, snmp.CapEntity, snmp.CapFDB, snmp.CapARP})
	tg := Target{Address: ap.Addr(), Port: ap.Port(), Kind: "switch", Role: "stage",
		Credential: snmp.Credentials{Version: "2c", Community: community}, CredentialName: "c", Capabilities: caps,
		InventoryPeriod: 10 * time.Minute, FDBPeriod: 10 * time.Minute, ARPPeriod: 10 * time.Minute, SeatFDB: true, SeatARP: true}
	ctx := context.Background()
	key := "ws-a|" + tg.Address.String()
	if d := r.engine.spacing(ctx, key); d != 0 {
		t.Fatalf("a new switch is read with rests of %s", d)
	}
	r.inventoryOnce(t, tg)
	if d := r.engine.spacing(ctx, key); d != maxSpacing {
		t.Fatalf("a known switch is read with rests of %s", d)
	}
	_ = r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	for range 3 {
		if out := r.engine.runSeatARP(ctx, sched.RunInfo{}, "ws-a", tg); out.Status != sched.StatusOK && out.Status != sched.StatusPartial || out.Requests == 0 {
			t.Fatalf("the ARP table is not read: %+v", out)
		}
	}

	// Speed and duplex of a port that stayed up are read once a minute.
	tbl["1.3.6.1.2.1.2.2.1.8.10103"] = snmptest.Value{Type: gosnmp.Integer, Value: 1}
	tbl["1.3.6.1.2.1.31.1.1.1.15.10103"] = snmptest.Value{Type: gosnmp.Gauge32, Value: uint(1000)}
	r.access.SetTable(tbl)
	n := func() int64 { return r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg).Requests }
	up, steady := n(), n()
	if steady != up-1 {
		t.Fatalf("seat lane requests: port up %d, steady %d", up, steady)
	}
	sp := r.engine.seatPorts[key]
	sp.linksAt = time.Now().Add(-seatLinksEvery)
	r.engine.seatPorts[key] = sp
	if again := n(); again != up {
		t.Fatalf("a minute later: %d requests, want %d", again, up)
	}
}
