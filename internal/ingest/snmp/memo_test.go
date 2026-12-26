package snmp

import (
	"context"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

func readWith(t *testing.T, a *snmptest.Agent, m *Memo, caps ...string) (Report, int64) {
	t.Helper()
	before := a.Requests()
	r := Collector{Memo: m}.Collect(context.Background(), dial(t, a, DefaultLimits()), capSet(caps...))
	if !r.SystemOK {
		t.Fatalf("read failed: %+v", r)
	}
	return r, a.Requests() - before
}

func capSet(caps ...string) map[string]bool {
	out := map[string]bool{CapSystem: true}
	for _, c := range caps {
		out[c] = true
	}
	return out
}

// sameContent compares what two reads say, not when they said it.
func sameContent(t *testing.T, what string, a, b Report) {
	t.Helper()
	if !reflect.DeepEqual(a.Entities, b.Entities) || !reflect.DeepEqual(a.EntityAliases, b.EntityAliases) || a.EntityAliasStatus != b.EntityAliasStatus ||
		!reflect.DeepEqual(a.Optics, b.Optics) || !reflect.DeepEqual(a.FDB, b.FDB) || !reflect.DeepEqual(a.ARP, b.ARP) || !reflect.DeepEqual(a.Sections, b.Sections) {
		t.Fatalf("%s: a repeated read differs:\n%+v\n%+v", what, a, b)
	}
}

func intV(n int) snmptest.Value { return snmptest.Value{Type: gosnmp.Integer, Value: n} }
func ticksV(n uint32) snmptest.Value {
	return snmptest.Value{Type: gosnmp.TimeTicks, Value: n}
}

// addSensors gives the fixture's switch one dBm sensor (entity 5001) among
// n others.
func addSensors(tbl map[string]snmptest.Value, n int) {
	const col, ent = "1.3.6.1.4.1.9.9.91.1.1.1.1.", "1.3.6.1.2.1.47.1.1.1.1."
	tbl[ent+"4.5001"], tbl[ent+"5.5001"] = intV(1), intV(8)
	tbl[ent+"7.5001"] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte("Te1/1/1 Receive Power Sensor")}
	for i := 0; i <= n; i++ {
		x, typ := "."+strconv.Itoa(5001+i), 8
		if i == 0 {
			typ = 14
		}
		tbl[col+"1"+x], tbl[col+"2"+x], tbl[col+"3"+x], tbl[col+"4"+x], tbl[col+"5"+x] = intV(typ), intV(9), intV(1), intV(-25), intV(1)
	}
}

func TestMemoSkipsUnchangedHardware(t *testing.T) {
	tbl := fixture(t, "synthetic-cisco-stack.snmprec")
	addSensors(tbl, 60)
	a := agent(t, tbl)
	caps := []string{CapIfMIB, CapEntity, CapOptics}
	var m Memo
	full, _ := readWith(t, a, nil, CapIfMIB)
	var alone Memo
	_, unknown := readWith(t, a, &alone, CapIfMIB)
	_, base := readWith(t, a, &alone, CapIfMIB)
	first, n1 := readWith(t, a, &m, caps...)
	again, n2 := readWith(t, a, &m, caps...)
	sameContent(t, "hardware", first, again)
	if len(first.Entities) == 0 || len(first.Optics) != 1 || first.Optics[0].DBm != -2.5 || len(full.Interfaces) == 0 {
		t.Fatalf("first read: %+v", first)
	}
	// One GET confirms the hardware, one reads the optical power.
	if n2 != base+2 || n1 < n2+10 {
		t.Fatalf("requests: first %d, again %d, IF-MIB alone %d", n1, n2, base)
	}

	// The optical power itself is read every time.
	tbl["1.3.6.1.4.1.9.9.91.1.1.1.1.4.5001"] = intV(-140)
	a.SetTable(tbl)
	if r, _ := readWith(t, a, &m, caps...); len(r.Optics) != 1 || r.Optics[0].DBm != -14 {
		t.Fatalf("optical power is not current: %+v", r.Optics)
	}

	// Each of these makes the next read a full one, of the hardware at least.
	hardware := n1 - (unknown - base) - 5
	serial := ""
	for _, e := range first.Entities {
		if e.Class == entClassChassis {
			serial = "1.3.6.1.2.1.47.1.1.1.1.11." + strconv.Itoa(e.Index)
		}
	}
	for _, c := range []struct {
		name   string
		change func()
	}{
		{"entLastChangeTime moved", func() { tbl["1.3.6.1.2.1.47.1.4.1.0"] = ticksV(987654) }},
		{"another chassis serial", func() { tbl[serial] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte("SWAPPED1")} }},
		{"another interface count", func() { tbl["1.3.6.1.2.1.2.1.0"] = intV(4321) }},
		{"reboot", func() { tbl["1.3.6.1.2.1.1.3.0"] = ticksV(100) }},
	} {
		c.change()
		a.SetTable(tbl)
		if _, n := readWith(t, a, &m, caps...); n < hardware {
			t.Fatalf("%s: %d requests, want a full read (%d)", c.name, n, hardware)
		}
		if _, n := readWith(t, a, &m, caps...); n != n2 {
			t.Fatalf("after %s: %d requests, want %d", c.name, n, n2)
		}
	}
	// And so does its age.
	m.entity.at = m.entity.at.Add(-memoHold)
	if _, n := readWith(t, a, &m, caps...); n < hardware {
		t.Fatalf("an old walk was used: %d requests", n)
	}

	// A sensor that went away without a change notice is not kept.
	delete(tbl, "1.3.6.1.4.1.9.9.91.1.1.1.1.1.5001")
	delete(tbl, "1.3.6.1.4.1.9.9.91.1.1.1.1.4.5001")
	a.SetTable(tbl)
	if r, _ := readWith(t, a, &m, caps...); len(r.Optics) != 0 || r.Sections[CapOptics].ParseErrors != 1 {
		t.Fatalf("a sensor that is gone: %+v %+v", r.Optics, r.Sections[CapOptics])
	}
	if r, _ := readWith(t, a, &m, caps...); len(r.Optics) != 0 || r.Sections[CapOptics].ParseErrors != 0 {
		t.Fatalf("the sensor list was not read again: %+v %+v", r.Optics, r.Sections[CapOptics])
	}
}

// A table that was not fully read is never remembered.
func TestMemoKeepsOnlyFullReads(t *testing.T) {
	a := agent(t, fixture(t, "synthetic-cisco-stack.snmprec"))
	lim := DefaultLimits()
	lim.MaxRowsPerWalk = 2
	var m Memo
	r := Collector{Memo: &m}.Collect(context.Background(), dial(t, a, lim), capSet(CapEntity))
	if r.Sections[CapEntity].Status != SectionTruncated || !m.entity.at.IsZero() {
		t.Fatalf("truncated read remembered: %+v", r.Sections[CapEntity])
	}
	if r, _ := readWith(t, a, &m, CapEntity); r.Sections[CapEntity].Status != SectionComplete {
		t.Fatalf("next read: %+v", r.Sections[CapEntity])
	}
}

func TestMemoForwardingTable(t *testing.T) {
	tbl := fixture(t, "synthetic-cisco-access.snmprec")
	// An IOS switch answers BRIDGE-MIB only.
	for k := range tbl {
		if len(k) > 21 && k[:21] == "1.3.6.1.2.1.17.7.1.2." {
			delete(tbl, k)
		}
	}
	const row = ".0.0.94.0.83.200"
	tbl["1.3.6.1.2.1.17.4.3.1.2"+row], tbl["1.3.6.1.2.1.17.4.3.1.3"+row] = intV(1), intV(3)
	a := agent(t, tbl)
	var m Memo
	first, n1 := readWith(t, a, &m, CapFDB)
	again, n2 := readWith(t, a, &m, CapFDB)
	sameContent(t, "forwarding table", first, again)
	if len(first.FDB) == 0 || n2 > n1-3 {
		t.Fatalf("entries %d, requests %d then %d", len(first.FDB), n1, n2)
	}
	// A device on a port the bridge port table did not list yet: Cisco
	// lists only the ports that are up in the VLAN.
	const late = ".0.0.94.0.83.201"
	tbl["1.3.6.1.2.1.17.1.4.1.2.77"] = intV(10103)
	tbl["1.3.6.1.2.1.17.4.3.1.2"+late], tbl["1.3.6.1.2.1.17.4.3.1.3"+late] = intV(77), intV(3)
	a.SetTable(tbl)
	r, _ := readWith(t, a, &m, CapFDB)
	found := 0
	for _, e := range r.FDB {
		if e.MAC == "00:00:5e:00:53:c9" && e.IfIndex == 10103 {
			found++
		}
	}
	if found != 1 || len(r.FDB) != len(first.FDB)+1 || r.Sections[CapFDB].ParseErrors != first.Sections[CapFDB].ParseErrors {
		t.Fatalf("late port: %+v %+v", r.FDB, r.Sections[CapFDB])
	}
	if _, n := readWith(t, a, &m, CapFDB); n != n2 {
		t.Fatalf("after the late port: %d requests, want %d", n, n2)
	}
}

func TestMemoARPTable(t *testing.T) {
	tbl := fixture(t, "synthetic-cisco-access.snmprec")
	for k := range tbl {
		if len(k) > 18 && (k[:18] == "1.3.6.1.2.1.4.35.1" || k[:18] == "1.3.6.1.2.1.4.22.1") {
			delete(tbl, k)
		}
	}
	tbl["1.3.6.1.2.1.4.22.1.2.10.192.0.2.9"] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte{0, 0, 94, 0, 83, 9}}
	tbl["1.3.6.1.2.1.4.22.1.4.10.192.0.2.9"] = intV(3)
	a := agent(t, tbl)
	var m Memo
	first, n1 := readWith(t, a, &m, CapARP)
	again, n2 := readWith(t, a, &m, CapARP)
	sameContent(t, "ARP table", first, again)
	// Not the table of ipNetToPhysical again, and both columns at once.
	if len(first.ARP) != 1 || n2 != n1-3 {
		t.Fatalf("entries %d, requests %d then %d", len(first.ARP), n1, n2)
	}
}

// The rests between requests follow the switch's answers and never pass
// their total.
func TestSessionSpacing(t *testing.T) {
	a := agent(t, fixture(t, "synthetic-cisco-stack.snmprec"))
	a.SetDelay(20 * time.Millisecond)
	run := func(total time.Duration) time.Duration {
		s := dial(t, a, DefaultLimits())
		s.Space(total)
		start := time.Now()
		for range 10 {
			if _, err := s.Get(context.Background(), []OID{oidSysUpTime}); err != nil {
				t.Fatal(err)
			}
		}
		if s.spare < 0 {
			t.Fatalf("rested %s too long", -s.spare)
		}
		return time.Since(start)
	}
	plain, spaced, short := run(0), run(10*time.Second), run(80*time.Millisecond)
	if spaced < plain+150*time.Millisecond {
		t.Fatalf("10 requests took %s, spaced %s", plain, spaced)
	}
	if short > spaced {
		t.Fatalf("a spent allowance still rests: %s, %s", short, spaced)
	}
}

// Once the size of a table is known, a walk does not read into the table
// behind it; a table that grew is still read in full.
func TestMemoStopsAtTheEndOfATable(t *testing.T) {
	tbl := fixture(t, "synthetic-cisco-stack.snmprec")
	addSensors(tbl, 60) // the MIB behind CISCO-CDP-MIB
	const col = "1.3.6.1.4.1.9.9.23.1.2.1.1."
	add := func(i int) {
		x := ".10101." + strconv.Itoa(i)
		tbl[col+"4"+x] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte{192, 0, 2, byte(i)}}
		tbl[col+"6"+x] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte("neighbour-" + strconv.Itoa(i))}
		tbl[col+"7"+x] = snmptest.Value{Type: gosnmp.OctetString, Value: []byte("Gi1/0/1")}
	}
	for i := 100; i < 103; i++ {
		add(i)
	}
	a := agent(t, tbl)
	var m Memo
	first, n1 := readWith(t, a, &m, CapCDP)
	again, n2 := readWith(t, a, &m, CapCDP)
	if !reflect.DeepEqual(first.CDP, again.CDP) || len(first.CDP) < 3 || n1 != n2+2 || again.Usage.BytesReceived*2 > first.Usage.BytesReceived {
		t.Fatalf("%d neighbours, requests %d then %d, bytes %d then %d", len(first.CDP), n1, n2, first.Usage.BytesReceived, again.Usage.BytesReceived)
	}
	for i := 103; i < 160; i++ {
		add(i)
	}
	a.SetTable(tbl)
	if r, _ := readWith(t, a, &m, CapCDP); len(r.CDP) != len(first.CDP)+57 || r.Sections[CapCDP].Status != SectionComplete {
		t.Fatalf("a table that grew: %d neighbours, %+v", len(r.CDP), r.Sections[CapCDP])
	}
}
