package app

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/porthistory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

func load(id string, in, out float64, until time.Time) topology.PortLoad {
	v := until.Format(time.RFC3339Nano)
	return topology.PortLoad{DeviceID: "d1", Device: "OB-01", Address: "10.0.0.24", PortID: id, Port: "Gi1/0/" + id, Kind: "physical", Status: "up",
		Live: &infra.PortMetrics{InBPS: &in, OutBPS: &out, ValidUntil: &v}}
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
