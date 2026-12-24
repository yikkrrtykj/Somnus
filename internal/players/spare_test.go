package players

import (
	"context"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

const (
	mainSw, spareSw = "192.0.2.10", "192.0.2.11"
	pcA, pcB        = "02:00:00:00:02:01", "02:00:00:00:02:02"
	ipA, ipB        = "10.10.1.21", "10.10.1.22"
)

// spareStage is a seat described on two switches.
type spareStage struct {
	t     *testing.T
	st    *storage.Store
	now   time.Time
	seats *fakeSeatLookup
	arp   *fakeARPLookup
	fdb   fakeFDBEvidence
	pl    *Runtime
	ping  *ping.Runtime
}

func newSpareStage(t *testing.T) *spareStage {
	s := &spareStage{t: t, st: testutil.Store(t), now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		seats: &fakeSeatLookup{}, arp: &fakeARPLookup{}, fdb: fakeFDBEvidence{byMAC: map[string][]collect.FDBEvidenceLocation{}}}
	testutil.Workspace(t, s.st, "ws-p")
	s.link(1, 2)
	s.start()
	return s
}

// start is the monitor started (again).
func (s *spareStage) start() {
	s.pl, s.ping, _, _ = seatRuntime(s.t, s.st, &s.now, s.seats, s.arp, s.fdb, `{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"]}`)
}

func sparePort(sw string, oper int) collect.DeviceSeatPort {
	return collect.DeviceSeatPort{Team: 1, Seat: 1, Address: sw, DeviceID: "dev-" + sw, BootEpoch: "ep-1", IfIndex: 10101, PortID: "p-" + sw, PortName: "Gi0/1", OperStatus: oper}
}

func (s *spareStage) link(main, spare int) {
	s.seats.rows = []collect.DeviceSeatPort{sparePort(mainSw, main), sparePort(spareSw, spare)}
}

// pcs is where the switches see the PCs now ("": nowhere).
func (s *spareStage) pcs(a, b string) {
	s.arp.rows = nil
	for _, pc := range [][3]string{{pcA, ipA, a}, {pcB, ipB, b}} {
		if pc[2] == "" {
			delete(s.fdb.byMAC, pc[0])
			continue
		}
		s.arp.rows = append(s.arp.rows, collect.ARPEvidenceEntry{Address: "192.0.2.2", IP: pc[1], MAC: pc[0], ObservedAt: s.now.Add(-5 * time.Second), Confirmed: true})
		s.fdb.byMAC[pc[0]] = []collect.FDBEvidenceLocation{s.at(pc[2], s.now.Add(-5*time.Second))}
	}
}

func (s *spareStage) at(sw string, seen time.Time) collect.FDBEvidenceLocation {
	return collect.FDBEvidenceLocation{
		FDBLocation: snmp.FDBLocation{Address: sw, DeviceID: "dev-" + sw, BootEpoch: "ep-1", IfIndex: 10101, PortID: "p-" + sw, PortMapped: true, ObservedAt: seen},
		Evidence:    inventory.FDBEvidence{Level: inventory.FDBConfirmed, PortRole: inventory.PortRoleEdge, IdentityEvidence: "physical_identity"},
	}
}

func (s *spareStage) want(when, sw, ip string, conflict bool) {
	s.t.Helper()
	cycle(context.Background(), s.pl, s.ping)
	pub, ok := s.pl.Get("ws-p")
	if !ok {
		s.t.Fatalf("%s: no view", when)
	}
	seat := pub.Teams[0].Seats[0]
	if seat.Port == nil || seat.Port.Device != sw {
		s.t.Errorf("%s: seat on %+v, want %s", when, seat.Port, sw)
	}
	if (seat.Other != nil) != conflict || pub.projection().Teams[0].Seats[0].SecondPC != conflict {
		s.t.Errorf("%s: conflict %+v, want %v", when, seat.Other, conflict)
	}
	if ip == "" {
		if len(seat.Entries) != 0 && seat.Entries[0].Position == PositionConfirmed {
			s.t.Errorf("%s: entries %+v, want none", when, seat.Entries)
		}
		return
	}
	if len(seat.Entries) != 1 || seat.Entries[0].Address != ip || seat.Entries[0].Position != PositionConfirmed {
		s.t.Errorf("%s: entries %+v, want %s confirmed", when, seat.Entries, ip)
	}
}

func (s *spareStage) after(d time.Duration) { s.now = s.now.Add(d) }

func TestSpareSwitchTakesOverAndBack(t *testing.T) {
	s := newSpareStage(t)
	s.pcs(mainSw, "")
	s.want("main in use", mainSw, ipA, false)
	for i := 0; i < 2; i++ {
		s.after(time.Minute)
		s.link(2, 1)
		s.pcs(spareSw, "")
		s.want("moved to the spare", spareSw, ipA, false)
		s.after(time.Minute)
		s.link(1, 2)
		s.pcs(mainSw, "")
		s.want("moved back", mainSw, ipA, false)
	}
	// Another PC on the spare, the first one gone.
	s.after(time.Minute)
	s.link(2, 1)
	s.pcs("", spareSw)
	s.want("another PC on the spare", spareSw, ipB, false)
}

// The main switch is taken away: its ports stay as last read (up), and the
// PC's old place is still remembered.
func TestSpareSwitchReplacesOneThatIsGone(t *testing.T) {
	s := newSpareStage(t)
	s.pcs(mainSw, "")
	s.want("main in use", mainSw, ipA, false)
	old := s.fdb.byMAC[pcA][0]
	s.after(time.Minute)
	s.link(1, 1)
	s.pcs(spareSw, "")
	s.fdb.byMAC[pcA] = append(s.fdb.byMAC[pcA], old)
	s.want("main gone", spareSw, ipA, false)
}

func TestSpareSwitchPortWithoutPC(t *testing.T) {
	s := newSpareStage(t)
	s.link(1, 1)
	s.pcs(mainSw, "")
	s.want("both lit, PC on main", mainSw, ipA, false)
	s.after(time.Minute)
	s.pcs(spareSw, "")
	s.want("both lit, PC on the spare", spareSw, ipA, false)
	s.after(time.Minute)
	s.link(2, 2)
	s.pcs("", "")
	s.after(10 * time.Minute)
	s.want("nothing plugged in", spareSw, "", false)
}

func TestSpareSwitchWithASecondPC(t *testing.T) {
	for _, first := range []string{mainSw, spareSw} {
		s := newSpareStage(t)
		s.link(1, 1)
		s.pcs(first, "")
		s.want("one PC", first, ipA, false)
		second := mainSw
		if first == mainSw {
			second = spareSw
		}
		for i := 0; i < 3; i++ {
			s.after(30 * time.Second)
			s.pcs(first, second)
			s.want("a second PC", first, ipA, true)
		}
		// The monitor is started again meanwhile.
		s.start()
		s.want("started again", first, ipA, true)
		s.after(30 * time.Second)
		s.pcs(first, "")
		if first == mainSw {
			s.link(1, 2)
		} else {
			s.link(2, 1)
		}
		s.want("second unplugged", first, ipA, false)
	}
}

// Both have a PC when the seat is first seen: the lower address, every time.
func TestSpareSwitchBothFromTheStart(t *testing.T) {
	s := newSpareStage(t)
	s.link(1, 1)
	for i := 0; i < 3; i++ {
		s.pcs(spareSw, mainSw)
		s.want("both", mainSw, ipB, true)
		s.after(30 * time.Second)
	}
}

// What can't be read moves no seat.
func TestSpareSwitchAndFailedReads(t *testing.T) {
	s := newSpareStage(t)
	s.link(1, 1)
	s.pcs(spareSw, "")
	s.want("on the spare", spareSw, ipA, false)
	s.after(20 * time.Second)
	s.arp.err = context.DeadlineExceeded
	cycle(context.Background(), s.pl, s.ping)
	pub, _ := s.pl.Get("ws-p")
	if p := pub.Teams[0].Seats[0].Port; p == nil || p.Device != spareSw {
		t.Errorf("a failed ARP read moved the seat to %+v", p)
	}
	s.arp.err = nil
	bad := &toggleFDB{fakeFDBEvidence: s.fdb, err: context.DeadlineExceeded}
	s.pl.FDB = bad
	cycle(context.Background(), s.pl, s.ping)
	pub, _ = s.pl.Get("ws-p")
	if p := pub.Teams[0].Seats[0].Port; p == nil || p.Device != spareSw {
		t.Errorf("a failed MAC table read moved the seat to %+v", p)
	}
	bad.err = nil
	s.pcs(spareSw, "")
	s.want("read again", spareSw, ipA, false)
}

// The switches are changed while the monitor is off, and only the spare is
// there when it starts.
func TestSpareSwitchChangedWhileOff(t *testing.T) {
	s := newSpareStage(t)
	s.pcs(mainSw, "")
	s.want("main in use", mainSw, ipA, false)
	s.after(time.Hour)
	s.seats.rows = []collect.DeviceSeatPort{sparePort(spareSw, 1)}
	s.pcs(spareSw, "")
	s.start()
	s.want("only the spare", spareSw, ipA, false)
}
