package snmp

import (
	"testing"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

func sensorRows(m map[string]snmptest.Value, base string, idx string, typ, scale, prec, val, status int) {
	for col, v := range []int{typ, scale, prec, val, status} {
		m[base+"."+string(rune('1'+col))+"."+idx] = snmptest.Value{Type: gosnmp.Integer, Value: v}
	}
}

func TestOpticsCiscoSensors(t *testing.T) {
	table := fixture(t, "synthetic-cisco-stack.snmprec")
	const cisco = "1.3.6.1.4.1.9.9.91.1.1.1.1"
	sensorRows(table, cisco, "5001", 14, 9, 1, -32, 1)    // -3.2 dBm, named by the ENTITY walk below
	sensorRows(table, cisco, "5002", 14, 8, 0, -18450, 1) // milli: -18.45 dBm
	sensorRows(table, cisco, "5003", 8, 9, 0, 41, 1)      // a temperature, not dBm
	sensorRows(table, cisco, "5004", 14, 9, 1, -400, 2)   // unavailable
	table["1.3.6.1.2.1.47.1.1.1.1.7.5001"] = snmptest.Value{Type: gosnmp.OctetString, Value: "Te1/1/1 Receive Power Sensor"}
	table["1.3.6.1.2.1.47.1.1.1.1.7.5002"] = snmptest.Value{Type: gosnmp.OctetString, Value: "Te1/1/2 Receive Power Sensor"}
	a := agent(t, table)
	caps, _ := ParseCapabilities([]string{CapOptics})
	r := collect(t, dial(t, a, fastLimits()), caps)
	if r.Sections[CapOptics].Status != SectionComplete || len(r.Optics) != 3 {
		t.Fatalf("section %+v optics %+v", r.Sections[CapOptics], r.Optics)
	}
	want := []OpticReading{{5001, "Te1/1/1 Receive Power Sensor", -3.2, true}, {5002, "Te1/1/2 Receive Power Sensor", -18.45, true}, {5004, "entPhysicalIndex 5004", -40, false}}
	for i, w := range want {
		if r.Optics[i] != w {
			t.Fatalf("optic %d = %+v, want %+v", i, r.Optics[i], w)
		}
	}
	// With the ENTITY section in the same run the names come from it.
	caps, _ = ParseCapabilities([]string{CapEntity, CapOptics})
	r = collect(t, dial(t, a, fastLimits()), caps)
	if len(r.Optics) != 3 || r.Optics[0].Name != "Te1/1/1 Receive Power Sensor" {
		t.Fatalf("with entity: %+v", r.Optics)
	}
}

func TestOpticsStandardFallbackAndUnsupported(t *testing.T) {
	table := fixture(t, "synthetic-cisco-stack.snmprec")
	sensorRows(table, "1.3.6.1.2.1.99.1.1.1", "1101", 14, 9, 2, -1234, 1)
	a := agent(t, table)
	caps, _ := ParseCapabilities([]string{CapOptics})
	r := collect(t, dial(t, a, fastLimits()), caps)
	if len(r.Optics) != 1 || r.Optics[0].DBm != -12.34 || r.Optics[0].Name != "GigabitEthernet1/0/1" {
		t.Fatalf("standard MIB: %+v", r.Optics)
	}
	a2 := agent(t, fixture(t, "synthetic-cisco-stack.snmprec"))
	r = collect(t, dial(t, a2, fastLimits()), caps)
	if r.Sections[CapOptics].Status != SectionUnsupported || len(r.Optics) != 0 {
		t.Fatalf("no sensors: %+v", r.Sections[CapOptics])
	}
}

func TestSensorValueScales(t *testing.T) {
	for _, c := range []struct {
		v, scale, prec int
		want           float64
		ok             bool
	}{{-32, 9, 1, -3.2, true}, {-18450, 8, 0, -18.45, true}, {-2, 9, 0, -2, true}, {5, 0, 0, 0, false}, {1, 18, 0, 0, false}, {1, 9, 12, 0, false}, {-40000, 9, 0, 0, false}} {
		got, ok := sensorValue(c.v, c.scale, c.prec)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("sensorValue(%d,%d,%d) = %v %v", c.v, c.scale, c.prec, got, ok)
		}
	}
}
