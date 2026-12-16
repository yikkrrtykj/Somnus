package players

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// A transient FDB lookup failure must not close the confirmed seat binding
// (evidence_level confirmed -> unknown); otherwise a later port replacement is
// silently confirmed instead of being reported as seat_port_replaced.
func TestFDBFailureKeepsConfirmedPin(t *testing.T) {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-p")
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	seats := &fakeSeatLookup{rows: []collect.DeviceSeatPort{{Team: 1, Seat: 1, Address: "192.0.2.10", DeviceID: "sw-1", BootEpoch: "ep-1", IfIndex: 10101, PortID: "p-10101", PortName: "Gi1/0/1", OperStatus: 1}}}
	arp := &fakeARPLookup{rows: []collect.ARPEvidenceEntry{{Address: "192.0.2.2", IP: "10.10.1.21", MAC: "02:00:00:00:02:01", ObservedAt: now.Add(-20 * time.Second), Confirmed: true}}}
	fdb := fakeFDBEvidence{byMAC: map[string][]collect.FDBEvidenceLocation{"02:00:00:00:02:01": confirmedLoc(10101, "p-10101", now.Add(-15*time.Second))}}
	pl, prt, _, _ := seatRuntime(t, st, &now, seats, arp, fdb, `{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"]}`)
	tf := &toggleFDB{fakeFDBEvidence: fdb}
	pl.FDB = tf
	ctx := context.Background()
	cycle(ctx, pl, prt)
	confirmed := func() (string, int) {
		var port string
		var n int
		_ = st.Reader().QueryRow(`SELECT coalesce(max(port_id),''), count(*) FROM player_seat_bindings WHERE workspace_id='ws-p' AND valid_to IS NULL AND evidence_level='confirmed'`).Scan(&port, &n)
		return port, n
	}
	if p, n := confirmed(); n != 1 || p != "p-10101" {
		t.Fatalf("baseline pin: %q %d", p, n)
	}
	// One refresh with a transient FDB failure (SNMP timeout).
	now = now.Add(30 * time.Second)
	arp.rows[0].ObservedAt = now.Add(-5 * time.Second)
	tf.err = errors.New("snmp timeout")
	cycle(ctx, pl, prt)
	if p, n := confirmed(); n != 1 {
		t.Errorf("transient FDB failure closed the confirmed pin: port=%q n=%d", p, n)
	}
	tf.err = nil
	// The port is replaced (same name and ifIndex, new PortID).
	now = now.Add(30 * time.Second)
	seats.rows[0].PortID = "p-10101-new"
	arp.rows[0].ObservedAt = now.Add(-5 * time.Second)
	tf.byMAC["02:00:00:00:02:01"] = confirmedLoc(10101, "p-10101-new", now.Add(-5*time.Second))
	cycle(ctx, pl, prt)
	pub, _ := pl.Get("ws-p")
	e := pub.Teams[0].Seats[0].Entries
	if len(e) == 1 && e[0].Position == PositionConfirmed {
		p, _ := confirmed()
		t.Errorf("replacement port silently confirmed after the FDB blip; pin now %q", p)
	}
}

// A failed FDB lookup keeps the binding only while the identity is the same:
// another MAC on a static seat's address ends the old confirmed binding.
func TestFDBFailureDoesNotKeepAnotherPlayersPin(t *testing.T) {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-p")
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	seats := &fakeSeatLookup{rows: []collect.DeviceSeatPort{{Team: 1, Seat: 1, Address: "192.0.2.10", DeviceID: "sw-1", BootEpoch: "ep-1", IfIndex: 10101, PortID: "p-10101", PortName: "Gi1/0/1", OperStatus: 1}}}
	arp := &fakeARPLookup{rows: []collect.ARPEvidenceEntry{{Address: "192.0.2.2", IP: "10.10.1.21", MAC: "02:00:00:00:02:01", ObservedAt: now.Add(-20 * time.Second), Confirmed: true}}}
	fdb := fakeFDBEvidence{byMAC: map[string][]collect.FDBEvidenceLocation{"02:00:00:00:02:01": confirmedLoc(10101, "p-10101", now.Add(-15*time.Second))}}
	pl, prt, _, _ := seatRuntime(t, st, &now, seats, arp, fdb, `{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"],"static":["1-1=10.10.1.21"]}`)
	tf := &toggleFDB{fakeFDBEvidence: fdb}
	pl.FDB = tf
	ctx := context.Background()
	cycle(ctx, pl, prt)
	oldPin := func() int {
		var n int
		_ = st.Reader().QueryRow(`SELECT count(*) FROM player_seat_bindings WHERE workspace_id='ws-p' AND valid_to IS NULL AND evidence_level='confirmed' AND mac='02:00:00:00:02:01'`).Scan(&n)
		return n
	}
	if oldPin() != 1 {
		t.Fatalf("baseline pin missing")
	}
	// Another PC now answers on the address, and the FDB lookup fails.
	now = now.Add(30 * time.Second)
	arp.rows[0].MAC = "02:00:00:00:02:02"
	arp.rows[0].ObservedAt = now.Add(-5 * time.Second)
	tf.err = errors.New("snmp timeout")
	cycle(ctx, pl, prt)
	if oldPin() != 0 {
		t.Errorf("the previous player's confirmed pin stayed after another MAC took the seat")
	}
}
