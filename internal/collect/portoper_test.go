package collect

import (
	"net/netip"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// A switch without seat ports is read every 300 s although it could get
// the seat lane: a flap there must not recover between two reads.
func TestFDBReadPeriodFollowsTheSeatLane(t *testing.T) {
	e := &Engine{seatPorts: map[string]seatDevicePorts{}}
	sw := Target{Address: netip.MustParseAddr("192.0.2.1"), FDBPeriod: DefaultFDBPeriod, SeatFDB: true}
	if got := e.fdbReadPeriod("w", sw); got != DefaultFDBPeriod {
		t.Fatalf("without seat ports: %s", got)
	}
	e.seatPorts["w|192.0.2.1"] = seatDevicePorts{ws: "w", address: "192.0.2.1", ports: []DeviceSeatPort{{IfIndex: 7}}}
	if got := e.fdbReadPeriod("w", sw); got != SeatFDBPeriod {
		t.Fatalf("with seat ports: %s", got)
	}
	sw.SeatFDB = false
	if got := e.fdbReadPeriod("w", sw); got != DefaultFDBPeriod {
		t.Fatalf("period set in the file: %s", got)
	}
}

func TestDevicePortStates(t *testing.T) {
	e := &Engine{portOper: map[string]devicePortOper{}}
	now := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	attr := snmp.FDBAttribution{DeviceID: "sw", Confirmed: true, Ports: map[int]string{1: "p1", 2: "p2", 3: "p3"}}
	read := func(ws, addr string, at time.Time, st ...int) {
		r := snmp.Report{Finished: at}
		for i, s := range st {
			r.Interfaces = append(r.Interfaces, snmp.IfRow{IfIndex: i + 1, OperStatus: s})
		}
		e.rememberPortOper(ws, addr, attr, r)
	}
	// Up, down, not present; a port without a known identity is left out.
	read("w", "192.0.2.1", now.Add(-5*time.Minute), 1, 2, 6, 1)
	read("other", "192.0.2.9", now, 2, 2, 2)
	got := e.DevicePortStates("w", now)["sw"]
	if len(got) != 2 || got["p1"].Status != "up" || got["p2"].Status != "down" || !got["p1"].At.Equal(now.Add(-5*time.Minute)) {
		t.Fatalf("%+v", got)
	}
	if got := e.DevicePortStates("w", now.Add(PortOperMaxAge)); len(got) != 0 {
		t.Fatalf("old states served: %+v", got)
	}
}
