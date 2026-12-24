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

// The ARP lane reads the core's table only as often as it can tell
// something new: every SeatARPPeriod while a device at a seat has no
// address, else every seatARPQuiet.
func TestSeatARPRestsWhenAddressesAreKnown(t *testing.T) {
	r := setup(t, time.Second)
	tbl := loadFixture(t, "synthetic-cisco-access.snmprec")
	tbl["1.3.6.1.2.1.31.1.1.1.18.10103"] = str("team 01-2")
	const phone, port, status = ".40.0.0.94.0.83.170", "1.3.6.1.2.1.17.7.1.2.2.1.2", "1.3.6.1.2.1.17.7.1.2.2.1.3"
	delete(tbl, port+".40.0.0.94.0.83.33") // the fixture's device at that port
	delete(tbl, status+".40.0.0.94.0.83.33")
	r.access.SetTable(tbl)
	ap := netip.MustParseAddrPort(r.access.Addr().String())
	caps, _ := snmp.ParseCapabilities([]string{snmp.CapIfMIB, snmp.CapEntity, snmp.CapFDB, snmp.CapARP})
	tg := Target{Address: ap.Addr(), Port: ap.Port(), Kind: "switch", Role: "stage",
		Credential: snmp.Credentials{Version: "2c", Community: community}, CredentialName: "c", Capabilities: caps,
		InventoryPeriod: 10 * time.Minute, FDBPeriod: 10 * time.Minute, ARPPeriod: 10 * time.Minute, SeatFDB: true, SeatARP: true}
	ctx := context.Background()
	key := "ws-a|" + tg.Address.String()
	lane := func(what string, reads bool) {
		t.Helper()
		out := r.engine.runSeatARP(ctx, sched.RunInfo{}, "ws-a", tg)
		if out.Status != sched.StatusOK && out.Status != sched.StatusPartial || (out.Requests > 0) != reads {
			t.Fatalf("%s: %+v, want a read: %v", what, out, reads)
		}
	}
	if d := r.engine.spacing(ctx, key); d != 0 {
		t.Fatalf("a new switch is read with rests of %s", d)
	}
	r.inventoryOnce(t, tg)
	if d := r.engine.spacing(ctx, key); d != maxSpacing {
		t.Fatalf("a known switch is read with rests of %s", d)
	}
	_ = r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	lane("first", true)
	lane("nobody new at a seat", false)

	// A phone is plugged in: read until its address shows up.
	tbl[port+phone], tbl[status+phone] = snmptest.Value{Type: gosnmp.Integer, Value: 3}, snmptest.Value{Type: gosnmp.Integer, Value: 3}
	r.access.SetTable(tbl)
	_ = r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	lane("new phone", true)
	lane("still no address", true)
	tbl["1.3.6.1.2.1.4.22.1.2.40.192.0.2.70"] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte{0, 0, 94, 0, 83, 170}}
	tbl["1.3.6.1.2.1.4.22.1.4.40.192.0.2.70"] = snmptest.Value{Type: gosnmp.Integer, Value: 3}
	r.access.SetTable(tbl)
	lane("its address appears", true)
	lane("address known", false)

	r.engine.mu.Lock()
	r.engine.arpRead[key] = time.Now().Add(-seatARPQuiet)
	r.engine.mu.Unlock()
	lane("a minute later", true)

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
