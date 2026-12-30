package app

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/porthistory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

func load(id string, in, out float64, until time.Time) topology.PortLoad {
	v := until.Format(time.RFC3339Nano)
	return topology.PortLoad{DeviceID: "d1", Device: "OB-01", Address: "10.0.0.24", PortID: id, Port: "Gi1/0/" + id, Kind: "physical", Status: "up",
		Live: &infra.PortMetrics{InBPS: &in, OutBPS: &out, InMeanBPS: &in, OutMeanBPS: &out, ValidUntil: &v}}
}

func TestTrafficSignals(t *testing.T) {
	now := time.Now()
	v := func(x float64) *float64 { return &x }
	limits := map[string]porthistory.Limit{
		"1": {OutMbps: v(150)}, "2": {InMbps: v(100), OutMbps: v(100)}, "3": {InMbps: v(10)}, "4": {InMbps: v(10)},
	}
	loads := map[string]topology.PortLoad{
		"1": load("1", 900e6, 186.44e6, now.Add(time.Minute)), // receiving has no limit
		"2": load("2", 100e6, 100.1e6, now.Add(time.Minute)),  // exactly at the limit is not over it
		"3": load("3", 900e6, 0, now.Add(-time.Second)),       // the reading is too old
		"9": load("9", 900e6, 900e6, now.Add(time.Minute)),    // no limit
	}
	// A burst of seconds, in the last read alone, is not over a limit.
	loads["2"].Live.InBPS = v(900e6)
	open := []string{"port_traffic:1:out", "port_traffic:1:in", "port_traffic:4:in", "port_traffic:8:in"}
	got := []string{}
	for _, s := range trafficSignals(limits, loads, map[string]string{"1": "直播推流"}, open, now) {
		got = append(got, fmt.Sprintf("%s %v %s/%s %s", s.Key, s.Status, s.Detail[notify.DetailValue], s.Detail[notify.DetailThreshold], s.Detail[notify.DetailPortDesc]))
	}
	sort.Strings(got)
	want := []string{
		fmt.Sprintf("port_traffic:1:in %v / ", notify.StatusVoid), // the limit of this direction was taken away
		fmt.Sprintf("port_traffic:1:out %v 186.4/150 直播推流", notify.StatusProblem),
		fmt.Sprintf("port_traffic:2:in %v 100/100 ", notify.StatusOK),
		fmt.Sprintf("port_traffic:2:out %v 100.1/100 ", notify.StatusProblem),
		fmt.Sprintf("port_traffic:3:in %v /10 ", notify.StatusUnknown),
		// 4 has a limit and no reading: its alert waits.
		fmt.Sprintf("port_traffic:8:in %v / ", notify.StatusVoid),
	}
	sort.Strings(want)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
}

func TestPortState(t *testing.T) {
	now := time.Now()
	l := load("1", 400e6, 100e6, now.Add(time.Minute))
	capacity, a, b := 1e9, 0.4, 0.1
	l.Live.CapacityBPS, l.Live.InUtilization, l.Live.OutUtilization = &capacity, &a, &b
	st := stateOf(porthistory.Port{PortID: "1"}, l, now)
	if st.Status != "up" || *st.SpeedMbps != 1000 || *st.Utilization != 0.4 || busiest(st) != 400e6 {
		t.Fatalf("%+v", st)
	}
	l.AdminDown = true
	if st = stateOf(porthistory.Port{}, l, now.Add(time.Hour)); st.Status != "shut" || st.InBPS != nil || busiest(st) != 0 {
		t.Fatalf("%+v", st)
	}
	if st = stateOf(porthistory.Port{}, topology.PortLoad{}, now); st.Status != "unknown" {
		t.Fatalf("%+v", st)
	}
}

func TestHardware(t *testing.T) {
	c, w := 41, 6400
	h := snmp.Hardware{At: time.Unix(0, 0), Temperatures: []snmp.EnvPart{{Name: "SW#1", State: snmp.EnvWarning, Celsius: &c, Limit: 56}},
		Supplies: []snmp.EnvPart{{Name: "PS1", State: snmp.EnvNormal}, {Name: "PS2", State: snmp.EnvNotPresent}, {Name: "PS3", State: snmp.EnvNotFunctioning}},
		PoE:      []snmp.PoEBudget{{Member: 1, Watts: 370, Used: 120, OK: true}}}
	got := hardwareOf(h)
	if got == nil || got.Temperatures[0].State != "warning" || *got.Temperatures[0].Celsius != 41 || len(got.Fans) != 0 || got.PoE[0].Watts != 370 {
		t.Fatalf("%+v", got)
	}
	if len(got.Supplies) != 2 || got.Supplies[0].State != "ok" || got.Supplies[1].State != "failed" {
		t.Fatalf("an empty slot is no failure: %+v", got.Supplies)
	}
	if hardwareOf(snmp.Hardware{}) != nil {
		t.Fatal("nothing read is not a healthy switch")
	}
	poe := poePorts([]snmp.PoEPort{{IfIndex: 1, Status: snmp.PoEDelivering, MilliWatts: &w}, {IfIndex: 2, Status: snmp.PoEFault}, {IfIndex: 3, Status: snmp.PoESearching}, {IfIndex: 4, Status: snmp.PoEDisabled}, {Status: snmp.PoEFault}})
	if len(poe) != 4 || poe[1].State != "on" || *poe[1].Watts != 6.4 || poe[2].State != "fault" || poe[3].State != "idle" || poe[4].State != "off" {
		t.Fatalf("%+v", poe)
	}
}
