package snmp_test

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

type table = map[string]snmptest.Value

func num(n int) snmptest.Value { return snmptest.Value{Type: gosnmp.Integer, Value: n} }

func bare(oid string) table {
	return table{"1.3.6.1.2.1.1.1.0": {Type: gosnmp.OctetString, Value: []byte("switch")}, "1.3.6.1.2.1.1.2.0": {Type: gosnmp.ObjectIdentifier, Value: "." + oid},
		"1.3.6.1.2.1.1.3.0": {Type: gosnmp.TimeTicks, Value: uint32(90000)}, "1.3.6.1.2.1.1.5.0": {Type: gosnmp.OctetString, Value: []byte("sw")}, "1.3.6.1.2.1.2.1.0": num(3)}
}

// vlanTable: MAC last byte -> bridge port -> ifIndex (0: not in the table).
func vlanTable(status int, rows ...[3]int) table {
	t := table{}
	for _, r := range rows {
		t[fmt.Sprintf("1.3.6.1.2.1.17.4.3.1.2.2.0.0.0.0.%d", r[0])] = num(r[1])
		if status != 0 {
			t[fmt.Sprintf("1.3.6.1.2.1.17.4.3.1.3.2.0.0.0.0.%d", r[0])] = num(status)
		}
		if r[2] != 0 {
			t[fmt.Sprintf("1.3.6.1.2.1.17.1.4.1.2.%d", r[1])] = num(r[2])
		}
	}
	return t
}

type vlanRig struct {
	t     *testing.T
	agent *snmptest.Agent
	c     snmp.Collector
}

func (v *vlanRig) read() (string, snmp.Section, int64) {
	v.t.Helper()
	lim := snmp.DefaultLimits()
	lim.RequestTimeout, lim.Retries = 60*time.Millisecond, 0
	s, err := snmp.Dial(context.Background(), netip.MustParseAddrPort(v.agent.Addr().String()), snmp.Credentials{Version: "2c", Community: "rig"}, lim)
	if err != nil {
		v.t.Fatal(err)
	}
	defer s.Close()
	r := v.c.Collect(context.Background(), s, map[string]bool{snmp.CapSystem: true, snmp.CapFDB: true})
	var out []string
	for _, e := range r.FDB {
		out = append(out, fmt.Sprintf("%s@%d=%d", e.MAC[15:], e.FDBID, e.IfIndex))
	}
	return strings.Join(out, " "), r.Sections[snmp.CapFDB], r.Usage.Requests
}

func newVLANRig(t *testing.T, oid string) *vlanRig {
	a, err := snmptest.Listen("127.0.0.1:0", "rig", bare(oid))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return &vlanRig{t: t, agent: a, c: snmp.Collector{Memo: &snmp.Memo{}, Seats: []int{10101, 10102}, VLANs: []int{100, 101}}}
}

const ios = "1.3.6.1.4.1.9.1.1208"

// A Cisco switch that shows nothing without a VLAN is read VLAN by VLAN.
func TestFDBByVLAN(t *testing.T) {
	v := newVLANRig(t, ios)
	v.agent.SetVLAN(100, vlanTable(3, [3]int{1, 1, 10101}, [3]int{2, 2, 10102}, [3]int{9, 40, 0}))
	// VLAN 101 does not exist there: no answer. The port without an ifIndex
	// is left out and spoils nothing.
	want := "01@100=10101 02@100=10102"
	got, sec, _ := v.read()
	if got != want || sec.Status != snmp.SectionComplete {
		t.Fatalf("first read: %q %+v", got, sec)
	}
	var requests int64
	for i := 0; i < 4; i++ {
		if got, sec, requests = v.read(); got != want || sec.Status != snmp.SectionComplete {
			t.Fatalf("read %d: %q %+v", i, got, sec)
		}
	}
	// Identity, the two columns: nothing else once the switch is known.
	if requests > 3 {
		t.Errorf("a read takes %d requests", requests)
	}
	// Bridge port 2 now is another port: read the port table again.
	v.agent.SetVLAN(100, vlanTable(3, [3]int{1, 1, 10101}, [3]int{3, 7, 10102}))
	if got, sec, _ = v.read(); got != "01@100=10101 03@100=10102" || sec.Status != snmp.SectionComplete {
		t.Fatalf("a new port: %q %+v", got, sec)
	}
	// Everybody left: empty is a full answer.
	v.agent.SetVLAN(100, table{"1.3.6.1.2.1.17.1.4.1.2.1": num(10101)})
	if got, sec, _ = v.read(); got != "" || !sec.Usable() {
		t.Fatalf("empty VLAN: %q %+v", got, sec)
	}
	// A VLAN that answered before and is silent now is unknown, not empty.
	v.agent.SetVLAN(100, nil)
	for i := 0; i < 5; i++ {
		if got, sec, _ = v.read(); sec.Usable() {
			t.Fatalf("silent VLAN, read %d: %q %+v", i, got, sec)
		}
	}
}

// The switch itself says which VLAN its seat ports are in.
func TestFDBVLANOfTheSeatPorts(t *testing.T) {
	v := newVLANRig(t, ios)
	tbl := bare(ios)
	tbl["1.3.6.1.4.1.9.9.68.1.2.2.1.2.10101"], tbl["1.3.6.1.4.1.9.9.68.1.2.2.1.2.10102"] = num(30), num(30)
	v.agent.SetTable(tbl)
	v.agent.SetVLAN(30, vlanTable(0, [3]int{1, 1, 10101}))  // no status column
	v.agent.SetVLAN(100, vlanTable(3, [3]int{8, 3, 10103})) // not where the seats are
	if got, sec, _ := v.read(); got != "01@30=10101" || sec.Status != snmp.SectionComplete {
		t.Fatalf("%q %+v", got, sec)
	}
	// Nobody there: the configured player VLANs are looked at as well.
	v.agent.SetVLAN(30, table{"1.3.6.1.2.1.17.1.4.1.2.1": num(10101)})
	if got, sec, _ := v.read(); got != "08@100=10103" || sec.Status != snmp.SectionComplete {
		t.Fatalf("configured VLAN: %q %+v", got, sec)
	}
	v.agent.SetVLAN(100, nil)
	v.c.VLANs = nil
	// Port security marks the PC's address mgmt(5); self(4) is the switch.
	v.agent.SetVLAN(30, vlanTable(5, [3]int{1, 1, 10101}))
	if got, _, _ := v.read(); got != "01@30=10101" {
		t.Fatalf("secure address: %q", got)
	}
	v.agent.SetVLAN(30, vlanTable(4, [3]int{1, 1, 10101}))
	if got, _, _ := v.read(); got != "" {
		t.Fatalf("own address: %q", got)
	}
}

// VLAN 1 of a Cisco is kept beside the seats' VLAN; other makes, switches
// that place somebody on a seat, and switches without seats are read as
// before.
func TestFDBWithoutVLANsWhereNotNeeded(t *testing.T) {
	plain := func(oid string) table {
		tbl := bare(oid)
		tbl["1.3.6.1.2.1.17.1.2.0"] = num(4)
		for k, x := range vlanTable(3, [3]int{7, 4, 10103}) {
			tbl[k] = x
		}
		return tbl
	}
	v := newVLANRig(t, ios)
	v.agent.SetTable(plain(ios))
	v.agent.SetVLAN(100, vlanTable(3, [3]int{1, 1, 10101}))
	if got, sec, _ := v.read(); got != "07@0=10103 01@100=10101" || sec.Status != snmp.SectionComplete || sec.Rows != 2 {
		t.Fatalf("VLAN 1 and 100: %q %+v", got, sec)
	}
	for name, change := range map[string]func(*vlanRig){
		"other make": func(v *vlanRig) { v.agent.SetTable(plain("1.3.6.1.4.1.4881.1.1.10")) },
		"no seats":   func(v *vlanRig) { v.agent.SetTable(plain(ios)); v.c.Seats = nil },
		"Q-BRIDGE": func(v *vlanRig) {
			tbl := bare(ios)
			tbl["1.3.6.1.2.1.17.1.2.0"], tbl["1.3.6.1.2.1.17.1.4.1.2.1"] = num(4), num(10101)
			tbl["1.3.6.1.2.1.17.7.1.2.2.1.2.100.2.0.0.0.0.7"], tbl["1.3.6.1.2.1.17.7.1.2.2.1.3.100.2.0.0.0.0.7"] = num(1), num(3)
			v.agent.SetTable(tbl)
		},
	} {
		v := newVLANRig(t, ios)
		change(v)
		v.agent.SetVLAN(100, vlanTable(3, [3]int{1, 1, 10101}))
		if got, sec, _ := v.read(); !strings.HasPrefix(got, "07@") || strings.Contains(got, "01@") || sec.Status != snmp.SectionComplete || v.agent.VLANRequests() != 0 {
			t.Errorf("%s: %q %+v, %d by VLAN", name, got, sec, v.agent.VLANRequests())
		}
	}
}

// The APs are asked for by their MAC in the VLANs they may be in, with a
// few requests every five minutes, on a switch with seats and without.
func TestFDBFindsTheAPs(t *testing.T) {
	for _, seats := range [][]int{nil, {10101}} {
		v := newVLANRig(t, ios)
		v.c.Seats, v.c.VLANs = seats, []int{100}
		v.c.APs, v.c.APVLANs = []string{"02:00:00:00:00:21", "02:00:00:00:00:22", "02:00:00:00:00:23"}, []int{1, 60, 61}
		v.agent.SetVLAN(100, vlanTable(3, [3]int{1, 1, 10101}))
		v.agent.SetVLAN(60, vlanTable(3, [3]int{0x21, 5, 10105}, [3]int{0x22, 9, 10109}, [3]int{0x30, 9, 10109}))
		want := "21@60=10105 22@60=10109"
		if len(seats) > 0 {
			want = "01@100=10101 " + want
		}
		var requests int64
		for i := 0; i < 5; i++ {
			got, sec, n := v.read()
			if got != want || sec.Status != snmp.SectionComplete {
				t.Fatalf("seats %v, read %d: %q %+v, want %q", seats, i, got, sec, want)
			}
			requests = n
		}
		if requests > 5 {
			t.Errorf("seats %v: %d requests once the APs are known", seats, requests)
		}
	}
	// Not a Cisco: its table is not read by VLAN, so nothing is asked.
	v := newVLANRig(t, "1.3.6.1.4.1.41112.1.6")
	v.c.Seats, v.c.APs, v.c.APVLANs = nil, []string{"02:00:00:00:00:21"}, []int{60}
	v.agent.SetVLAN(60, vlanTable(3, [3]int{0x21, 5, 10105}))
	if got, _, _ := v.read(); got != "" {
		t.Errorf("not a Cisco: %q", got)
	}
}
