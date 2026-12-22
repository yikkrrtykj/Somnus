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

// Issue #227: a phone swapped at a seat. The seat lane refreshes the seat
// port's ifOperStatus (and the FDB) without waiting for the next
// inventory; without seat ports it sends nothing.
func TestSeatLaneRefreshesSeatPortStatus(t *testing.T) {
	r := setup(t, time.Second)
	tbl := loadFixture(t, "synthetic-cisco-access.snmprec")
	r.access.SetTable(tbl)
	ap := netip.MustParseAddrPort(r.access.Addr().String())
	caps, err := snmp.ParseCapabilities([]string{snmp.CapIfMIB, snmp.CapLAG, snmp.CapEntity, snmp.CapStackWise, snmp.CapLLDP, snmp.CapCDP, snmp.CapFDB, snmp.CapARP})
	if err != nil {
		t.Fatal(err)
	}
	tg := Target{
		Address: ap.Addr(), Port: ap.Port(), Kind: "switch", Role: "stage",
		Credential: snmp.Credentials{Version: "2c", Community: community}, CredentialName: "c",
		Capabilities: caps, InventoryPeriod: 10 * time.Minute, FDBPeriod: 10 * time.Minute, ARPPeriod: 10 * time.Minute, SeatFDB: true, SeatARP: true,
	}
	ctx := context.Background()

	// No seat ports yet: both lanes idle, no request is sent.
	r.inventoryOnce(t, tg)
	if out := r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg); out.Status != sched.StatusOK || out.Requests != 0 {
		t.Fatalf("idle seat FDB lane: %+v", out)
	}
	if out := r.engine.runSeatARP(ctx, sched.RunInfo{}, "ws-a", tg); out.Status != sched.StatusOK || out.Requests != 0 {
		t.Fatalf("idle seat ARP lane: %+v", out)
	}

	// The old phone was unplugged: seat 1-2 is down at the inventory.
	tbl["1.3.6.1.2.1.31.1.1.1.18.10103"] = str("team 01-2")
	r.access.SetTable(tbl)
	r.inventoryOnce(t, tg)
	sp, err := r.engine.LookupDeviceSeatPorts(ctx, "ws-a")
	if err != nil || len(sp) != 1 || sp[0].IfIndex != 10103 || sp[0].OperStatus != 2 {
		t.Fatalf("seat port at inventory: %+v %v", sp, err)
	}

	// The new phone is plugged in: the seat lane sees the port up.
	tbl["1.3.6.1.2.1.2.2.1.8.10103"] = snmptest.Value{Type: gosnmp.Integer, Value: 1}
	r.access.SetTable(tbl)
	out := r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	if (out.Status != sched.StatusOK && out.Status != sched.StatusPartial) || out.Requests == 0 {
		t.Fatalf("seat FDB lane: %+v", out)
	}
	sp, err = r.engine.LookupDeviceSeatPorts(ctx, "ws-a")
	if err != nil || len(sp) != 1 || sp[0].OperStatus != 1 {
		t.Fatalf("seat port after the seat lane: %+v %v", sp, err)
	}
	if sp[0].SpeedMbps != 0 || sp[0].HalfDuplex {
		t.Fatalf("a speed the switch did not give: %+v", sp)
	}
	// What the port negotiated is read with it, and kept over an inventory
	// read; it is unknown again once the port is down.
	tbl["1.3.6.1.2.1.31.1.1.1.15.10103"] = snmptest.Value{Type: gosnmp.Gauge32, Value: uint(100)}
	tbl["1.3.6.1.2.1.10.7.2.1.19.10103"] = snmptest.Value{Type: gosnmp.Integer, Value: 2}
	r.access.SetTable(tbl)
	_ = r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	for _, when := range []string{"seat lane", "inventory"} {
		if sp, _ = r.engine.LookupDeviceSeatPorts(ctx, "ws-a"); len(sp) != 1 || sp[0].SpeedMbps != 100 || !sp[0].HalfDuplex {
			t.Fatalf("after the %s: %+v", when, sp)
		}
		r.inventoryOnce(t, tg)
	}
	tbl["1.3.6.1.2.1.2.2.1.8.10103"] = snmptest.Value{Type: gosnmp.Integer, Value: 2}
	r.access.SetTable(tbl)
	_ = r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	if sp, _ = r.engine.LookupDeviceSeatPorts(ctx, "ws-a"); len(sp) != 1 || sp[0].SpeedMbps != 0 || sp[0].HalfDuplex {
		t.Fatalf("a port that is down has no speed: %+v", sp)
	}
	tbl["1.3.6.1.2.1.2.2.1.8.10103"] = snmptest.Value{Type: gosnmp.Integer, Value: 1}
	r.access.SetTable(tbl)
	_ = r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	// With seat ports the ARP lane reads the table.
	if out := r.engine.runSeatARP(ctx, sched.RunInfo{}, "ws-a", tg); out.Requests == 0 {
		t.Fatalf("seat ARP lane did not read: %+v", out)
	}

	// A port whose status the agent no longer answers keeps its last one.
	delete(tbl, "1.3.6.1.2.1.2.2.1.8.10103")
	r.access.SetTable(tbl)
	_ = r.engine.runSeatFDB(ctx, sched.RunInfo{}, "ws-a", tg)
	if sp, _ = r.engine.LookupDeviceSeatPorts(ctx, "ws-a"); len(sp) != 1 || sp[0].OperStatus != 1 {
		t.Fatalf("unanswered status changed the port: %+v", sp)
	}
}

// The seat lanes are added only where they can help and nothing set a
// period: non-core switches with FDB and IF-MIB for the FDB lane, ARP
// sources for the ARP lane.
func TestSeatLaneEligibility(t *testing.T) {
	env := Env{Getenv: func(string) string { return "public-test" }}
	mk := func(kind, role string, caps []string, fdb, arp string) Target {
		tf := TargetFile{Address: "10.0.0.5", Kind: kind, Role: role, Credential: "c", Capabilities: caps}
		if fdb != "" {
			_ = tf.FDBPeriod.UnmarshalJSON([]byte(`"` + fdb + `"`))
		}
		if arp != "" {
			_ = tf.ARPPeriod.UnmarshalJSON([]byte(`"` + arp + `"`))
		}
		w, err := ValidateWorkspace(WorkspaceFile{ID: "ws-a", AllowedCIDRs: []string{"10.0.0.0/8"},
			Credentials: map[string]CredentialRef{"c": {Version: "2c", CommunityEnv: "C_TEST"}}, Targets: []TargetFile{tf}}, env)
		if err != nil {
			t.Fatal(err)
		}
		return w.Targets[0]
	}
	all := []string{snmp.CapIfMIB, snmp.CapFDB, snmp.CapARP}
	for _, c := range []struct {
		name             string
		tg               Target
		seatFDB, seatARP bool
	}{
		{"stage switch", mk("switch", "stage", all, "", ""), true, true},
		{"access switch", mk("switch", "access", all, "", ""), true, true},
		{"core switch", mk("switch", "core", all, "", ""), false, true},
		{"firewall", mk("firewall", "firewall", []string{snmp.CapARP}, "", ""), false, true},
		{"no IF-MIB", mk("switch", "stage", []string{snmp.CapFDB}, "", ""), false, false},
		{"explicit periods", mk("switch", "stage", all, "600s", "600s"), false, false},
	} {
		if c.tg.SeatFDB != c.seatFDB || c.tg.SeatARP != c.seatARP {
			t.Errorf("%s: seat_fdb=%v seat_arp=%v", c.name, c.tg.SeatFDB, c.tg.SeatARP)
		}
		var e Engine
		classes := map[string]time.Duration{}
		for _, task := range e.tasks(Workspace{ID: "ws-a", Targets: []Target{c.tg}}) {
			classes[task.Class] = task.Period
		}
		if (classes[ClassSeatFDB] == SeatFDBPeriod) != c.seatFDB || (classes[ClassSeatARP] == SeatARPPeriod) != c.seatARP {
			t.Errorf("%s: tasks %v", c.name, classes)
		}
		if c.tg.FDBPeriod != 0 && classes[ClassFDB] != 0 && classes[ClassFDB] < MinPeriod {
			t.Errorf("%s: regular FDB period %s", c.name, classes[ClassFDB])
		}
	}
}
