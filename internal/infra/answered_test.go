package infra

import (
	"path/filepath"
	"testing"
	"time"
)

// A gateway nobody asked to ping that never answers is neither down nor in
// the counts; from its first answer on it is watched as any other, also
// after a restart and an apply.
func TestNeverAnsweredIsNotDown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "answered.json")
	isp := GatewayTarget{ID: "g", Name: "ISP-B", Kind: "isp_gateway", Address: "203.0.113.9", Job: GatewayJob("isp_gateway"), Key: true}
	auto := map[string][]GatewayTarget{"w": {isp}}
	at := end
	lost := icmp(isp.Job, isp.Address, at.Add(-80*time.Second), at, 2*time.Second, always(0), nil, 5)
	look := func(a *Answered, s []Series) GatewayResult {
		x := isp
		x.Silent = a.Silent("w", x.Job, x.Address)
		return ComputeGateways([]GatewayTarget{x}, s, nil, testQuality, nil, at)[0]
	}

	a := NewAnswered(path)
	if r := look(a, lost); r.State != Down || !r.Key {
		t.Fatalf("a target written in the configuration: %+v", r)
	}
	a.SetAuto(auto)
	if r := look(a, lost); r.State != Unknown || r.Reachability != Unknown || r.Reason != ReasonNeverAnswered || r.Key || r.Loss != nil || r.Answered {
		t.Fatalf("never answered: %+v", r)
	}
	// It answered within the window, but nothing has recorded it yet.
	was := merge(
		icmp(isp.Job, isp.Address, at.Add(-80*time.Second), at.Add(-41*time.Second), 2*time.Second, always(1), nil, 5),
		icmp(isp.Job, isp.Address, at.Add(-40*time.Second), at, 2*time.Second, always(0), nil, 5))
	if r := look(a, was); r.State != Down || !r.Key || !r.Answered {
		t.Fatalf("answered in the window: %+v", r)
	}

	if err := a.Mark("w", []GatewayTarget{isp}); err != nil {
		t.Fatal(err)
	}
	a.SetAuto(auto)
	if r := look(a, lost); r.State != Down {
		t.Fatalf("answered, then an apply: %+v", r)
	}
	again := NewAnswered(path)
	again.SetAuto(auto)
	if r := look(again, lost); r.State != Down {
		t.Fatalf("answered, then a restart: %+v", r)
	}
	if again.SetAuto(map[string][]GatewayTarget{"other": {isp}}); !again.Silent("other", isp.Job, isp.Address) {
		t.Fatal("an answer counts for its own workspace only")
	}
	var none *Answered
	if none.SetAuto(auto); none.Silent("w", isp.Job, isp.Address) || none.Mark("w", []GatewayTarget{isp}) != nil {
		t.Fatal("nil")
	}
}
