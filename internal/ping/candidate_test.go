package ping

import (
	"testing"
	"time"
)

// A candidate's result is only for the players runtime: no row, no lookup
// key and no influence on the validity of the published results.
func TestCandidateResultsAreNotPartOfTheView(t *testing.T) {
	now := time.Now().UTC()
	mk := func(addr string, candidate bool) Result {
		return Result{Target: Target{Key: "player-ping|" + addr, Group: GroupPlayer, Address: addr, Scope: "ok", Candidate: candidate}, State: "down"}
	}
	v := NewView("ws", 1, 1, now.Add(time.Minute), []Result{mk("10.20.0.1", false), mk("10.20.0.2", true), mk("10.20.0.3", false)})
	if len(v.Targets) != 2 || v.Targets[1].Address != "10.20.0.3" || len(v.Candidates()) != 1 || v.Candidates()[0].Address != "10.20.0.2" {
		t.Fatalf("targets %+v candidates %+v", v.Targets, v.Candidates())
	}
	if _, ok := v.Target("player-ping|10.20.0.2"); ok {
		t.Fatal("a candidate can be looked up in the view")
	}
	if r, ok := v.Target("player-ping|10.20.0.3"); !ok || r.Address != "10.20.0.3" {
		t.Fatalf("key index broken: %+v %v", r, ok)
	}
}
