package topology

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// refOverlayTargets is the former overlay loop over every result of
// ping.ExpireResults, kept as the reference.
func refOverlayTargets(pv *ping.View, now time.Time) (map[string][]ping.Result, time.Time) {
	out := map[string][]ping.Result{}
	var statusVU time.Time
	for _, t := range ping.ExpireResults(pv.Targets, pv.ValidUntilTime(), now) {
		if t.DeviceID != "" && t.State != ping.StateExpired && t.ValidUntil != nil {
			if vu, err := timefmt.Parse(*t.ValidUntil); err == nil && (statusVU.IsZero() || vu.Before(statusVU)) {
				statusVU = vu
			}
		}
		if t.State == ping.StateExpired {
			t.State, t.Reason = "stale", "ping_expired"
		}
		if t.DeviceID != "" {
			out[t.DeviceID] = append(out[t.DeviceID], t)
		}
	}
	return out, statusVU
}

// The overlay skips results without a device before copying or checking
// them, with the same node targets, states and status validity.
func TestOverlayMatchesExpireResultsLoop(t *testing.T) {
	r := rand.New(rand.NewSource(17))
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	states := []string{"up", "down", "degraded", "stale", "unknown"}
	for i := 0; i < 2000; i++ {
		var rs []ping.Result
		var nodes []Node
		for d := 0; d < 6; d++ {
			nodes = append(nodes, Node{ID: fmt.Sprintf("d%d", d)})
		}
		for n := r.Intn(20); n > 0; n-- {
			res := ping.Result{Target: ping.Target{Key: fmt.Sprintf("k%d", n)}, State: states[r.Intn(len(states))]}
			if r.Intn(3) > 0 {
				res.DeviceID = fmt.Sprintf("d%d", r.Intn(7))
			}
			switch r.Intn(4) {
			case 0:
			case 1:
				bad := "not-a-time"
				res.ValidUntil = &bad
			default:
				vu := timefmt.Format(now.Add(time.Duration(r.Intn(60)-20) * time.Second))
				res.ValidUntil = &vu
			}
			rs = append(rs, res)
		}
		pv := ping.NewView("w", int64(i+1), 1, now.Add(time.Duration(r.Intn(30)-10)*time.Second), rs)
		wantTargets, wantVU := refOverlayTargets(pv, now)
		p := &Published{structNodes: nodes, degree: map[string]int{}}
		p.overlay(pv, now)
		if !reflect.DeepEqual(p.pingTargets, wantTargets) || !p.statusUntil.Equal(wantVU) {
			t.Fatalf("step %d: targets %+v until %v, want %+v until %v", i, p.pingTargets, p.statusUntil, wantTargets, wantVU)
		}
		if wantVU.IsZero() != (p.StatusValidUntil == nil) {
			t.Fatalf("step %d: status_valid_until %v, want %v", i, p.StatusValidUntil, wantVU)
		}
	}
}
