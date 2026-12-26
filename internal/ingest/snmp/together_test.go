package snmp

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

func strV(s string) snmptest.Value {
	return snmptest.Value{Type: gosnmp.OctetString, Value: []byte(s)}
}

// content is a report without its times and usage.
func content(r Report) Report {
	return Report{System: System{SysName: r.System.SysName, IfNumber: r.System.IfNumber}, Interfaces: r.Interfaces, Entities: r.Entities, EntityAliases: r.EntityAliases,
		Optics: r.Optics, LLDP: r.LLDP, CDP: r.CDP, FDB: r.FDB, ARP: r.ARP, Sections: r.Sections}
}

var everyCap = []string{CapIfMIB, CapLAG, CapEntity, CapStackWise, CapOptics, CapLLDP, CapCDP, CapFDB, CapARP}

// Columns read with shared requests say the same as columns read one by
// one, on every recorded switch, and take fewer requests.
func TestTogetherReadsTheSame(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "..", "fixtures", "v2", "b1-snmp", "*.snmprec"))
	if len(files) < 3 {
		t.Fatalf("fixtures: %v", files)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			a := agent(t, fixture(t, filepath.Base(f)))
			apart, n0 := readWith(t, a, nil, everyCap...)
			var m Memo
			readWith(t, a, &m, everyCap...)
			for i := range 2 {
				r, n := readWith(t, a, &m, everyCap...)
				if !reflect.DeepEqual(content(r), content(apart)) {
					t.Fatalf("read %d differs:\n%+v\n%+v", i, content(r), content(apart))
				}
				if n >= n0 || m.apart {
					t.Fatalf("%d requests, one by one %d (apart %v)", n, n0, m.apart)
				}
			}
		})
	}
}

func bigTable() map[string]snmptest.Value {
	tbl := map[string]snmptest.Value{"1.3.6.1.2.1.1.1.0": strV("switch"), "1.3.6.1.2.1.1.2.0": {Type: gosnmp.ObjectIdentifier, Value: "1.3.6.1.4.1.9.1.2134"},
		"1.3.6.1.2.1.1.3.0": ticksV(100000), "1.3.6.1.2.1.1.5.0": strV("sw"), "1.3.6.1.2.1.2.1.0": intV(3)}
	for i := 1; i <= 3; i++ {
		addInterface(tbl, i, fmt.Sprintf("Gi1/0/%d", i))
	}
	return tbl
}

func addInterface(tbl map[string]snmptest.Value, i int, name string) {
	x := fmt.Sprintf(".%d", i)
	tbl["1.3.6.1.2.1.2.2.1.2"+x], tbl["1.3.6.1.2.1.31.1.1.1.1"+x], tbl["1.3.6.1.2.1.31.1.1.1.18"+x] = strV(name), strV(name), strV("")
	tbl["1.3.6.1.2.1.2.2.1.3"+x], tbl["1.3.6.1.2.1.2.2.1.7"+x], tbl["1.3.6.1.2.1.2.2.1.8"+x] = intV(6), intV(1), intV(2)
}

// Interface names are kept, what changes on an interface is not, and an
// interface that takes the place of another has its own name at once even
// when their number stays.
func TestInterfaceNamesAreKept(t *testing.T) {
	tbl := bigTable()
	a := agent(t, tbl)
	var m Memo
	readWith(t, a, &m, CapIfMIB)
	tbl["1.3.6.1.2.1.31.1.1.1.18.2"], tbl["1.3.6.1.2.1.2.2.1.8.2"] = strV("team 1-2"), intV(1)
	a.SetTable(tbl)
	r, n := readWith(t, a, &m, CapIfMIB)
	if itf := r.Interfaces[1]; itf.Name != "Gi1/0/2" || itf.Alias != "team 1-2" || itf.OperStatus != 1 || itf.Type != 6 {
		t.Fatalf("%+v", itf)
	}
	if n != 2 { // the identity, and the three columns that change
		t.Fatalf("%d requests", n)
	}
	for k := range tbl {
		if o := mustOID(k); o[len(o)-1] == 3 && len(o) > 9 {
			delete(tbl, k)
		}
	}
	addInterface(tbl, 200, "Vlan200")
	a.SetTable(tbl)
	if r, _ = readWith(t, a, &m, CapIfMIB); len(r.Interfaces) != 3 || r.Interfaces[2].Name != "Vlan200" || r.Sections[CapIfMIB].Status != SectionComplete {
		t.Fatalf("%+v %+v", r.Interfaces, r.Sections)
	}
}

// A table that grew by far is read in full, in a handful of requests.
func TestTogetherAfterATableGrew(t *testing.T) {
	tbl := bigTable()
	a := agent(t, tbl)
	var m Memo
	readWith(t, a, &m, CapIfMIB)
	for i := 100; i < 300; i++ {
		addInterface(tbl, i, fmt.Sprintf("Vlan%d", i))
	}
	a.SetTable(tbl)
	r, n := readWith(t, a, &m, CapIfMIB)
	if len(r.Interfaces) != 203 || n > 60 {
		t.Fatalf("%d interfaces in %d requests", len(r.Interfaces), n)
	}
}

// An agent that does not answer shared requests in order is read column by
// column, now and from then on.
func TestTogetherWithABrokenAgent(t *testing.T) {
	for _, mode := range []snmptest.Mode{snmptest.Columnwise, snmptest.TooBigOver} {
		tbl := fixture(t, "synthetic-cisco-access.snmprec")
		apart, _ := readWith(t, agent(t, tbl), nil, everyCap...)
		a := agent(t, tbl)
		a.TooBigLimit = 1
		a.SetMode(mode)
		var m Memo
		readWith(t, a, &m, everyCap...)
		for range 2 {
			if r, _ := readWith(t, a, &m, everyCap...); !reflect.DeepEqual(content(r), content(apart)) {
				t.Fatalf("mode %d differs:\n%+v\n%+v", mode, content(r), content(apart))
			}
		}
		if mode == snmptest.Columnwise && !m.apart {
			t.Fatal("still asked together")
		}
	}
}
