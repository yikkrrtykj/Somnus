package snmp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

func textV(s string) snmptest.Value {
	return snmptest.Value{Type: gosnmp.OctetString, Value: []byte(s)}
}

func gaugeV(n uint) snmptest.Value { return snmptest.Value{Type: gosnmp.Gauge32, Value: n} }

// addParts gives the switch two temperatures, a fan, a supply that is not
// there, and a PoE supply with n ports of which every fourth powers a device.
func addParts(tbl map[string]snmptest.Value, n int) {
	const env, poe, ext = "1.3.6.1.4.1.9.9.13.1.", "1.3.6.1.2.1.105.1.", "1.3.6.1.4.1.9.9.402.1.2.1."
	for i, c := range []int{41, 67} {
		x := fmt.Sprintf(".%d", 1006+i)
		tbl[env+"3.1.2"+x], tbl[env+"3.1.3"+x], tbl[env+"3.1.4"+x], tbl[env+"3.1.6"+x] = textV(fmt.Sprintf("SW#1, Sensor#%d", i+1)), gaugeV(uint(c)), intV(66), intV(1+i)
	}
	tbl[env+"4.1.2.1056"], tbl[env+"4.1.3.1056"] = textV("Switch#1, Fan#1"), intV(EnvNormal)
	tbl[env+"5.1.2.1058"], tbl[env+"5.1.3.1058"] = textV("Sw1, PS2"), intV(EnvNotPresent)
	tbl[poe+"3.1.1.2.1"], tbl[poe+"3.1.1.3.1"], tbl[poe+"3.1.1.4.1"] = gaugeV(740), intV(1), gaugeV(62)
	for p := 1; p <= n; p++ {
		x := fmt.Sprintf(".1.%d", p)
		tbl[poe+"1.1.6"+x], tbl[ext+"9"+x], tbl[ext+"11"+x] = intV(PoESearching), gaugeV(0), intV(0)
		if p%4 == 0 {
			tbl[poe+"1.1.6"+x], tbl[ext+"9"+x] = intV(PoEDelivering), gaugeV(6400)
		}
	}
}

func TestHardwareIsReadNowAndThen(t *testing.T) {
	tbl := fixture(t, "synthetic-cisco-access.snmprec")
	addParts(tbl, 48)
	a := agent(t, tbl)
	var m Memo
	read := func(on bool) (Report, int64) {
		t.Helper()
		before := a.Requests()
		r := Collector{Memo: &m, Hardware: on}.Collect(context.Background(), dial(t, a, DefaultLimits()), capSet(CapIfMIB, CapEntity))
		return r, a.Requests() - before
	}
	first, _ := read(true)
	if first.Hardware != nil {
		t.Fatal("the first read of a switch waits for its parts")
	}
	_, plain := read(false)
	r, learn := read(true)
	h := r.Hardware
	if h == nil || len(h.Temperatures) != 2 || *h.Temperatures[1].Celsius != 67 || h.Temperatures[1].Limit != 66 || h.Temperatures[1].State != EnvWarning ||
		len(h.Fans) != 1 || h.Fans[0].Name != "Switch#1, Fan#1" || Worst(h.Fans) != EnvNormal || Worst(h.Supplies) != 0 || Worst(h.Temperatures) != EnvWarning {
		t.Fatalf("%+v", h)
	}
	if len(h.PoE) != 1 || h.PoE[0] != (PoEBudget{Member: 1, Watts: 740, Used: 62, OK: true}) || len(h.Ports) != 48 {
		t.Fatalf("%+v", h)
	}
	if p := h.Ports[7]; p.Number != 8 || p.Status != PoEDelivering || p.MilliWatts == nil || *p.MilliWatts != 6400 {
		t.Fatalf("%+v", p)
	}
	if p := h.Ports[0]; p.Status != PoESearching || p.MilliWatts != nil {
		t.Fatalf("%+v", p)
	}
	// Not again before its time.
	if r, n := read(true); r.Hardware != nil || n != plain {
		t.Fatalf("read again at once: %+v, %d requests instead of %d", r.Hardware, n, plain)
	}
	m.hardware.at = m.hardware.at.Add(-hardwareEvery)
	r, again := read(true)
	if r.Hardware == nil || len(r.Hardware.Ports) != 48 {
		t.Fatalf("%+v", r.Hardware)
	}
	t.Logf("requests: plain %d, with the lists %d, with the readings %d", plain, learn, again)
	if extra := again - plain; extra > 8 {
		t.Fatalf("%d more requests for one read of 48 PoE ports", extra)
	}
	// Without any of it the switch is asked for the lists once an hour.
	bare := agent(t, fixture(t, "synthetic-cisco-access.snmprec"))
	a, m = bare, Memo{}
	read(true)
	if r, _ := read(true); r.Hardware == nil || len(r.Hardware.Temperatures)+len(r.Hardware.Ports) != 0 {
		t.Fatalf("%+v", r.Hardware)
	}
	m.hardware.at = m.hardware.at.Add(-hardwareEvery)
	if _, n := read(true); n != plain {
		t.Fatalf("%d requests to a switch without parts, want %d", n, plain)
	}
}

func TestPoEPortNames(t *testing.T) {
	got := poeNames([]IfRow{{IfIndex: 10108, Name: "Gi1/0/8"}, {IfIndex: 10608, Name: "Gi2/0/8"}, {IfIndex: 5, Name: "Fa0/5"}, {IfIndex: 7, Name: "Gi1/0/1"}, {IfIndex: 8, Name: "Te1/0/1"},
		{IfIndex: 9, Name: "Te1/1/8"}, {IfIndex: 11, Name: "Vlan30"}, {IfIndex: 12, Name: "Gi1/0/8.100"}})
	want := map[[2]int]int{{1, 8}: 10108, {2, 8}: 10608, {1, 5}: 5}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func TestHardwareMemoFollowsTheBoot(t *testing.T) {
	m := Memo{}
	m.hardware = hardwareMemo{at: time.Now(), learned: time.Now(), seen: true}
	r := Report{SystemAt: time.Now(), System: System{SysObjectID: "1.2.3", UptimeTicks: 100}}
	m.settle(&r)
	if m.hardware.seen {
		t.Fatal("the parts of another boot are kept")
	}
}
