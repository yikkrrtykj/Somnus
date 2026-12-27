package ping

import (
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// The number of the chosen target is the last point of its curve, a lost ping
// is a point as well, a hole is none, and a reading past its time is stale.
func TestEventPing(t *testing.T) {
	now := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)
	ms := func(v float64) *float64 { return &v }
	at := func(s int) string { return timefmt.Format(now.Add(time.Duration(s) * time.Second)) }
	sample, until := at(-2), at(8)
	r := Result{Target: Target{Key: "custom:c1:1", Address: "223.5.5.5"}, State: "up", RTTms: ms(31), RTTMeanMs: ms(30), Loss: ms(0), SampleAt: &sample, ValidUntil: &until,
		Trend: []Point{{At: at(-90), Valid: true, OK: true, RTTms: ms(9)}, {At: at(-6), Valid: true, OK: true, RTTms: ms(29)}, {At: at(-5)}, {At: at(-4), Valid: true}, {At: at(-2), Valid: true, OK: true, RTTms: ms(31)}, {At: at(-1), Valid: true, OK: true, RTTms: ms(50)}}}
	v := NewView("w", 1, 1, now.Add(10*time.Second), []Result{r})
	if v.EventPing(now) != nil {
		t.Fatal("nothing is chosen")
	}
	v.Custom = []CustomView{{CustomTarget: CustomTarget{Name: "other"}, Key: "x"}, {CustomTarget: CustomTarget{Name: "阿里 223.5.5.5", Wall: true}, Key: r.Key}}
	p := v.EventPing(now)
	if p == nil || p.Key != r.Key || p.Server.Name != "阿里" || p.Server.State != "up" || len(p.Server.Newest) != 3 {
		t.Fatalf("%+v", p)
	}
	last := p.Server.Newest[2]
	if *last[1] != *p.Server.RTTms || *last[0] != float64(now.Unix()-2) || p.Server.Newest[1][1] != nil || *p.Server.Newest[1][2] != 1 {
		t.Errorf("%v", p.Server.Newest)
	}
	if s := v.EventPing(now.Add(9 * time.Second)); s.Server.State != infra.Stale {
		t.Errorf("past its time: %+v", s.Server)
	}
	v.Custom[1].Key = "" // turned off, or its name does not resolve
	if v.EventPing(now) != nil {
		t.Error("shown though it is not pinged")
	}
}
