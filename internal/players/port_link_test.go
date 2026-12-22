package players

import (
	"context"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
)

// The view carries what a seat port negotiated, for discovered and
// configured seat ports alike, and calls it slow only where the port can do
// more.
func TestSeatPortLinkInView(t *testing.T) {
	port := func(seat, ifx int, name string, oper, speed int, half bool) collect.DeviceSeatPort {
		return collect.DeviceSeatPort{Team: 1, Seat: seat, Address: "192.0.2.10", DeviceID: "sw-1", BootEpoch: "ep-1",
			IfIndex: ifx, PortID: name, PortName: name, OperStatus: oper, SpeedMbps: speed, HalfDuplex: half}
	}
	seats := &fakeSeatLookup{rows: []collect.DeviceSeatPort{
		port(1, 10101, "Gi1/0/1", 1, 1000, false),
		port(2, 10102, "Gi1/0/2", 1, 100, false),
		port(3, 10103, "Fa1/0/3", 1, 100, false),
		port(4, 10104, "Gi1/0/4", 1, 0, false),
		port(5, 10105, "Gi1/0/5", 2, 10, true),
	}}
	c := Config{Layout: Layout{ID: "t", TeamSize: 6, Teams: []int{1}},
		SeatPorts: map[SeatKey]SeatPort{{1, 2}: {Team: 1, Seat: 2, Device: "192.0.2.10", IfIndex: 10102}}}
	now := time.Unix(1_800_000_000, 0)
	disc := Discover(context.Background(), "ws", c, nil, seats, nil, now)
	want := map[SeatKey]PortLink{
		{1, 1}: {SpeedMbps: 1000},
		{1, 2}: {SpeedMbps: 100, Slow: true},
		{1, 3}: {SpeedMbps: 100},
	}
	if len(disc.PortLinks) != len(want) {
		t.Fatalf("got %+v", disc.PortLinks)
	}
	for k, w := range want {
		if disc.PortLinks[k] != w {
			t.Errorf("%v: got %+v, want %+v", k, disc.PortLinks[k], w)
		}
	}
	v := BuildWithDiscovery(context.Background(), "ws", c, disc, nil, nil, now)
	for _, s := range v.Teams[0].Seats {
		w, ok := want[SeatKey{s.Team, s.Seat}]
		if (s.Link != nil) != ok || (ok && *s.Link != w) {
			t.Errorf("seat %d: got %+v, want %+v", s.Seat, s.Link, w)
		}
	}
	if l, ok := portLink(port(6, 1, "Gi1/0/6", 1, 0, true)); !ok || !l.HalfDuplex || l.Slow {
		t.Fatalf("half duplex without a speed: %+v %v", l, ok)
	}
}
