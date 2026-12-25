package collect

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect/sched"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

// The ARP seat lane reads the entries of the player VLANs, and of any other
// VLAN a device on a seat is in; the rest of the table stays from the read
// of the whole of it. It reads everything while it cannot tell.
func TestSeatARPReadsThePlayerVLANs(t *testing.T) {
	r := setup(t, time.Second)
	tbl := loadFixture(t, "synthetic-cisco-access.snmprec")
	num := func(n int) snmptest.Value { return snmptest.Value{Type: gosnmp.Integer, Value: n} }
	tbl["1.3.6.1.2.1.31.1.1.1.18.10103"] = str("team 01-2")
	for _, v := range []int{100, 200, 300} {
		x := fmt.Sprintf(".%d", 5000+v)
		tbl["1.3.6.1.2.1.2.2.1.2"+x], tbl["1.3.6.1.2.1.31.1.1.1.1"+x], tbl["1.3.6.1.2.1.31.1.1.1.18"+x] = str(fmt.Sprintf("Vlan%d", v)), str(fmt.Sprintf("Vl%d", v)), str("")
		tbl["1.3.6.1.2.1.2.2.1.3"+x], tbl["1.3.6.1.2.1.2.2.1.7"+x], tbl["1.3.6.1.2.1.2.2.1.8"+x] = num(53), num(1), num(1)
	}
	delete(tbl, "1.3.6.1.2.1.17.7.1.2.2.1.2.40.0.0.94.0.83.33") // on the seat, in a VLAN without an interface
	arp := func(vlan, host, last int) {
		x := fmt.Sprintf(".%d.10.0.%d.%d", 5000+vlan, vlan/100, host)
		tbl["1.3.6.1.2.1.4.22.1.2"+x] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte{0, 0x50, 0x56, byte(vlan / 100), 0, byte(last)}}
		tbl["1.3.6.1.2.1.4.22.1.4"+x] = num(3)
	}
	for h := 1; h <= 40; h++ {
		arp(300, h, h)
	}
	arp(100, 1, 1)
	arp(200, 1, 1)
	r.access.SetTable(tbl)
	ap := netip.MustParseAddrPort(r.access.Addr().String())
	caps, _ := snmp.ParseCapabilities([]string{snmp.CapIfMIB, snmp.CapEntity, snmp.CapFDB, snmp.CapARP})
	tg := Target{Address: ap.Addr(), Port: ap.Port(), Kind: "switch", Role: "stage",
		Credential: snmp.Credentials{Version: "2c", Community: community}, CredentialName: "c", Capabilities: caps,
		InventoryPeriod: 10 * time.Minute, FDBPeriod: 10 * time.Minute, ARPPeriod: 10 * time.Minute, SeatFDB: true, SeatARP: true,
		PlayerVLANs: []int{100}, SeatsByPort: true}
	ctx := context.Background()
	addresses := func() (out []string) {
		rows, err := r.engine.LookupARPEvidence(ctx, "ws-a", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range rows {
			if e.Incomplete || !e.Confirmed {
				t.Fatalf("%+v", e)
			}
			out = append(out, e.IP)
		}
		return out
	}
	lane := func() int64 {
		out := r.engine.runSeatARP(ctx, sched.RunInfo{}, "ws-a", tg)
		if out.Status != sched.StatusOK && out.Status != sched.StatusPartial {
			t.Fatalf("%+v", out)
		}
		return out.Bytes
	}
	r.inventoryOnce(t, tg)
	r.inventoryOnce(t, tg)
	whole := lane() // nothing is cached yet
	base := len(addresses())
	if base < 42 {
		t.Fatalf("%d addresses", base)
	}

	// A new phone on the player VLAN, one that left, and what moved on
	// another VLAN meanwhile.
	arp(100, 2, 2)
	delete(tbl, "1.3.6.1.2.1.4.22.1.2.5100.10.0.1.1")
	delete(tbl, "1.3.6.1.2.1.4.22.1.4.5100.10.0.1.1")
	arp(300, 77, 77)
	arp(200, 2, 2)
	r.access.SetTable(tbl)
	lane()
	part, got := lane(), addresses()
	if part*2 > whole || len(got) != base || !slices.Contains(got, "10.0.1.2") || slices.Contains(got, "10.0.1.1") || slices.Contains(got, "10.0.3.77") || !slices.Contains(got, "10.0.3.40") {
		t.Fatalf("bytes %d of %d: %v", part, whole, got)
	}

	// Somebody on a seat is in VLAN 200: that is read too.
	seat := func(vlan int) {
		x := fmt.Sprintf(".%d.0.80.86.9.9.9", vlan)
		tbl["1.3.6.1.2.1.17.7.1.2.2.1.2"+x], tbl["1.3.6.1.2.1.17.7.1.2.2.1.3"+x] = num(3), num(3)
		r.access.SetTable(tbl)
		_ = r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	}
	seat(200)
	if vlans := r.engine.seatVLANs("ws-a", tg, time.Now()); !slices.Contains(vlans, 200) || !slices.Contains(vlans, 100) {
		t.Fatalf("VLANs %v", vlans)
	}
	lane()
	if got = addresses(); !slices.Contains(got, "10.0.2.2") || slices.Contains(got, "10.0.3.77") {
		t.Fatalf("%v", got)
	}

	// A VLAN the switch has no interface in, or players known by address:
	// the whole table.
	other := tg
	other.PlayerVLANs = []int{100, 999}
	tg, other = other, tg
	lane()
	if got = addresses(); !slices.Contains(got, "10.0.3.77") {
		t.Fatalf("%v", got)
	}
	tg = other
	tg.SeatsByPort = false
	if vlans := r.engine.seatVLANs("ws-a", tg, time.Now()); vlans != nil {
		t.Fatalf("VLANs %v", vlans)
	}
}
