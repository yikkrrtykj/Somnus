package syslog

import (
	"context"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

func TestPortEventsListEachChangeOnce(t *testing.T) {
	ctx := context.Background()
	db := testutil.Store(t)
	testutil.Workspace(t, db, "ws1")
	s := NewStore(db, 24*time.Hour, 1000)
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for i, m := range []struct{ src, text string }{
		{"10.0.0.24", "%LINEPROTO-5-UPDOWN: Line protocol on Interface GigabitEthernet1/0/8, changed state to down"},
		{"10.0.0.24", "%LINK-3-UPDOWN: Interface GigabitEthernet1/0/8, changed state to down"},
		{"10.0.0.24", "%LINK-3-UPDOWN: Interface GigabitEthernet1/0/80, changed state to down"},
		{"10.0.0.25", "%LINK-3-UPDOWN: Interface GigabitEthernet1/0/8, changed state to down"},
		{"10.0.0.24", "%LINK-3-UPDOWN: Interface GigabitEthernet1/0/8, changed state to up"},
		{"10.0.0.24", "%LINEPROTO-5-UPDOWN: Line protocol on Interface GigabitEthernet1/0/8, changed state to up"},
		{"10.0.0.24", "%PM-4-ERR_DISABLE: bpduguard error detected on Gi1/0/8, putting Gi1/0/8 in err-disable state"},
		{"10.0.0.24", "%SYS-5-CONFIG_I: Configured from console by admin on vty0 (10.0.0.5)"},
		{"10.0.0.24", "%SYS-5-RESTART: System restarted --"},
	} {
		s.Enqueue("ws1", m.src, ParseFrame([]byte("<189>"+m.text)), at.Add(time.Duration(i)*time.Second))
	}
	if _, err := s.flush(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := s.PortEvents(ctx, "ws1", []string{"10.0.0.24"}, "Gi1/0/8", at, at.Add(time.Minute))
	if err != nil || len(got) != 3 || got[0].State != StateErrDisabled || got[0].Reason != "bpduguard" || got[1].State != "up" || got[2].State != "down" {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err = s.PortEvents(ctx, "ws1", []string{"10.0.0.24"}, "", at, at.Add(time.Minute)); err != nil || len(got) != 4 {
		t.Fatalf("every port: %+v %v", got, err)
	}
	if got, err = s.PortEvents(ctx, "ws1", []string{"10.0.0.24"}, "Gi1/0/8", at.Add(time.Hour), at.Add(2*time.Hour)); err != nil || len(got) != 0 {
		t.Fatalf("another time: %+v %v", got, err)
	}
	changes, more, err := s.PortChanges(ctx, "ws1", at, at.Add(time.Minute), 100)
	if err != nil || more || len(changes) != 5 || changes[0].Source != "10.0.0.24" || changes[0].Reason != "bpduguard" || changes[2].Source != "10.0.0.25" {
		t.Fatalf("every switch: %+v %v", changes, err)
	}
	if changes, more, err = s.PortChanges(ctx, "ws1", at, at.Add(time.Minute), 2); err != nil || !more || len(changes) != 1 && len(changes) != 2 || changes[0].State != StateErrDisabled {
		t.Fatalf("the newest: %+v %v %v", changes, more, err)
	}
	notices, err := s.Notices(ctx, "ws1", at, at.Add(time.Minute), 10)
	if err != nil || len(notices) != 2 {
		t.Fatalf("%+v %v", notices, err)
	}
}
