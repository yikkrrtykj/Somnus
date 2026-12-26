package players

import (
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// TestProjectionLossFollowsStatus (VB-02): the seat's loss on the event
// screen is the loss of the entry that decided its status, so a seat shown
// with a loss % always has the matching colour (and vice versa).
func TestProjectionLossFollowsStatus(t *testing.T) {
	rtt := 12.0
	mk := func(loss *float64) SeatEntry {
		var se SeatEntry
		se.health(ping.Result{Target: ping.Target{Key: "player-ping|10.0.0.1", Scope: "ok"}, State: "up", RTTms: &rtt, Loss: loss, Lossy: loss != nil && *loss > 0}, nil)
		return se
	}
	l23, l0 := 0.23, 0.0
	lossy, clean, unknown := mk(&l23), mk(&l0), mk(nil)
	if lossy.Status != StatusLoss || clean.Status != StatusOnline || unknown.Status != StatusOnline {
		t.Fatalf("statuses: %s %s %s", lossy.Status, clean.Status, unknown.Status)
	}
	p := &Published{View: View{Teams: []Team{{Team: 1, Seats: []Seat{
		{Team: 1, Seat: 1, Status: lossy.Status, Entries: []SeatEntry{lossy}},
		{Team: 1, Seat: 2, Status: clean.Status, Entries: []SeatEntry{clean}},
		{Team: 1, Seat: 3, Status: unknown.Status, Entries: []SeatEntry{unknown}},
	}}}}}
	seats := p.projection().Teams[0].Seats
	if seats[0].Loss == nil || *seats[0].Loss != 0.23 || seats[0].Status != StatusLoss {
		t.Fatalf("lossy seat: %+v", seats[0])
	}
	if seats[1].Loss == nil || *seats[1].Loss != 0 {
		t.Fatalf("clean seat: %+v", seats[1])
	}
	if seats[2].Loss != nil {
		t.Fatalf("a seat without a loss sample shows one: %+v", seats[2])
	}
}
