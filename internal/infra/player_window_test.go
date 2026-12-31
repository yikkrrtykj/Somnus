package infra

import (
	"testing"
	"time"
)

// A player's loss is that of the last minute, and a PC or a phone that was
// just plugged in has its numbers after ten seconds, not after minutes.
func TestPlayerLossIsTheLastMinute(t *testing.T) {
	player := GatewayTarget{ID: "p", Name: "p", Kind: "player", Address: "10.9.1.11", Job: PlayerPingJob}
	two := 2 * time.Second
	at := func(ago time.Duration) time.Time { return end.Add(-ago) }
	see := func(s []Series) GatewayResult {
		return ComputeGateways([]GatewayTarget{player}, s, nil, testQuality, nil, end)[0]
	}
	lossIs := func(r GatewayResult, lo, hi float64) bool { return r.Loss != nil && *r.Loss >= lo && *r.Loss <= hi }

	// Unplugged for 20 s, back for 10 s: a third of the minute.
	out := func(back time.Duration) []Series {
		return icmp(player.Job, player.Address, at(5*time.Minute), end, two, func(x time.Time) float64 {
			if x.After(at(back+20*time.Second)) && !x.After(at(back)) {
				return 0
			}
			return 1
		}, nil, 5)
	}
	if r := see(out(10 * time.Second)); !lossIs(r, 0.3, 0.36) || r.WindowSeconds != 60 {
		t.Fatalf("back for 10 s: %+v", r)
	}
	if r := see(out(62 * time.Second)); !lossIs(r, 0, 0) || r.RTTMeanMs == nil {
		t.Fatalf("back for a minute: %+v", r)
	}
	// A new address: nothing before it was plugged in.
	if r := see(icmp(player.Job, player.Address, at(6*time.Second), end, two, always(1), nil, 5)); r.Loss != nil {
		t.Fatalf("four probes: %+v", r)
	}
	if r := see(icmp(player.Job, player.Address, at(10*time.Second), end, two, always(1), nil, 5)); !lossIs(r, 0, 0) || r.RTTMeanMs == nil || r.Quality != "good" {
		t.Fatalf("new for 10 s: %+v", r)
	}
	// Probes that are missing are still not counted as answered.
	holes := dropSamples(icmp(player.Job, player.Address, at(5*time.Minute), end, two, always(1), nil, 5), func(x time.Time) bool { return x.Unix()%4 == end.Unix()%4 })
	if r := see(holes); r.Loss != nil {
		t.Fatalf("half of the probes missing: %+v", r)
	}
}
