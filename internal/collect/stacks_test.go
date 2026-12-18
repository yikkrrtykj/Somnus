package collect

import (
	"net/netip"
	"testing"
	"time"

	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

func stackReport(status string, ring int, states ...int) snmp.Report {
	r := snmp.Report{Sections: map[string]snmp.Section{snmp.CapStackWise: {Status: status}}, StackRing: ring, Finished: time.Unix(100, 0)}
	for i, s := range states {
		r.Stack = append(r.Stack, snmp.StackMember{Number: i + 1, Role: 2, State: s})
	}
	return r
}

func TestRecordStackKeepsBaselineAndForgets(t *testing.T) {
	e := &Engine{stacks: map[string]StackStatus{}}
	e.recordStack("ev", "10.0.0.2", stackReport(snmp.SectionComplete, 1, 4, 4, 4))
	e.recordStack("ev", "10.0.0.1", stackReport(snmp.SectionComplete, 0, 4))
	e.recordStack("other", "10.0.0.3", stackReport(snmp.SectionComplete, 1, 4, 4))
	got := e.Stacks("ev")
	if len(got) != 2 || got[0].Address != "10.0.0.1" || got[1].Expected != 3 || got[1].Ring != 1 || got[0].Expected != 0 {
		t.Fatalf("first reads: %+v", got)
	}
	// A member drops out: the baseline stays at three.
	e.recordStack("ev", "10.0.0.2", stackReport(snmp.SectionComplete, 2, 4, 4, 9))
	if s := e.Stacks("ev")[1]; s.Expected != 3 || len(s.Members) != 3 || s.Ring != 2 {
		t.Fatalf("after loss: %+v", s)
	}
	// A failed walk keeps the last read; unsupported forgets it.
	e.recordStack("ev", "10.0.0.2", stackReport(snmp.SectionTimeout, 0))
	if s := e.Stacks("ev")[1]; len(s.Members) != 3 {
		t.Fatalf("timeout dropped the read: %+v", s)
	}
	e.recordStack("ev", "10.0.0.2", stackReport(snmp.SectionUnsupported, 0))
	if got := e.Stacks("ev"); len(got) != 1 {
		t.Fatalf("unsupported kept: %+v", got)
	}
	e.recordStack("ev", "10.0.0.1", snmp.Report{})
	if got := e.Stacks("ev"); len(got) != 1 {
		t.Fatalf("a run without the section changed the read: %+v", got)
	}
	// The copy handed out is not the stored slice.
	e.Stacks("other")[0].Members[0].State = 1
	if e.Stacks("other")[0].Members[0].State != 4 {
		t.Fatal("caller changed the stored read")
	}
}

func TestStacksCarryPeriodForFreshness(t *testing.T) {
	addr := netip.MustParseAddr("10.0.0.2")
	e := &Engine{stacks: map[string]StackStatus{}, active: map[string]Workspace{
		"ev": {ID: "ev", Targets: []Target{{Address: addr, InventoryPeriod: time.Minute}}}}}
	e.recordStack("ev", "10.0.0.2", stackReport(snmp.SectionComplete, 1, 4, 4))
	e.recordStack("ev", "10.0.0.9", stackReport(snmp.SectionComplete, 1, 4, 4))
	got := e.Stacks("ev")
	at := time.Unix(100, 0)
	if len(got) != 2 || got[0].Period != time.Minute || got[1].Period != 0 {
		t.Fatalf("periods %+v", got)
	}
	// Three periods of the target's own cadence, or of the default when
	// the target is no longer planned.
	if !got[0].Fresh(at.Add(3*time.Minute)) || got[0].Fresh(at.Add(3*time.Minute+time.Second)) {
		t.Fatal("one-minute target")
	}
	if !got[1].Fresh(at.Add(3*DefaultInventoryPeriod)) || got[1].Fresh(at.Add(3*DefaultInventoryPeriod+time.Second)) {
		t.Fatal("default period")
	}
	if (StackStatus{}).Fresh(at) {
		t.Fatal("a read with no time is never fresh")
	}
}
