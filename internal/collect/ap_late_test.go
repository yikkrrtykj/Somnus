package collect

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

// After a start the switches are read before the controller has listed its
// APs. The next table was five minutes away, and until then the topology said
// that no port was found for an AP that had moved to another switch.
func TestAPsListedAfterTheFirstReadAreFoundSoon(t *testing.T) {
	const ap = "02:00:00:00:00:21"
	r, ctx := setup(t, outcomeTimeout), context.Background()
	num := func(v int) snmptest.Value { return snmptest.Value{Type: gosnmp.Integer, Value: v} }
	r.access.SetVLAN(60, map[string]snmptest.Value{"1.3.6.1.2.1.17.4.3.1.2.2.0.0.0.0.33": num(5), "1.3.6.1.2.1.17.4.3.1.3.2.0.0.0.0.33": num(3), "1.3.6.1.2.1.17.1.4.1.2.5": num(10101)})
	var listed atomic.Pointer[[]AP]
	listed.Store(&[]AP{})
	r.engine.SetAPs(func(string) []AP { return *listed.Load() })
	plan := r.plan(outcomePeriod)
	for i := range plan.Workspaces[0].Targets {
		plan.Workspaces[0].Targets[i].FDBPeriod, plan.Workspaces[0].Targets[i].PlayerVLANs = 5*time.Minute, []int{60}
	}
	if err := r.engine.Apply(ctx, plan); err != nil {
		t.Fatal(err)
	}
	address := plan.Workspaces[0].Targets[1].Address.String()
	read := func() time.Time {
		r.engine.mu.Lock()
		defer r.engine.mu.Unlock()
		if a := r.engine.apAsked["ws-a|"+address]; a != nil {
			return a.at
		}
		return time.Time{}
	}
	found := func() bool {
		tables, err := r.engine.FDBTables(ctx, "ws-a", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range tables {
			for _, e := range x.Entries {
				if x.Address == address && e.MAC == ap && e.PortID != "" {
					return true
				}
			}
		}
		return false
	}
	waitFor(t, "the first table and the ports of the switch", func() bool {
		return !read().IsZero() && count(t, r.store, "SELECT count(*) FROM ports") > 0
	})
	first := read()
	r.engine.LookForAPs(ctx, time.Now().Add(time.Minute))
	listed.Store(&[]AP{{MAC: ap, Address: "10.0.60.21"}})
	// The engine is asked every 15 s. The first table may have come before
	// the switch was known; that is one read more.
	// A table is there a moment before it is noted that it was read.
	waitFor(t, "the AP, by another read", func() bool {
		r.engine.LookForAPs(ctx, time.Now().Add(2*time.Minute))
		return found() && read().After(first)
	})
	second := read()
	// Everything was asked for: the switch is left alone until its turn.
	for i := 4; i < 8; i++ {
		r.engine.LookForAPs(ctx, time.Now().Add(time.Duration(i)*time.Minute))
	}
	time.Sleep(300 * time.Millisecond)
	if got := read(); !got.Equal(second) {
		t.Fatalf("read again at %s after %s", got, second)
	}
	// Another AP is worth one read more.
	listed.Store(&[]AP{{MAC: ap, Address: "10.0.60.21"}, {MAC: "02:00:00:00:00:22", Address: "10.0.60.22"}})
	r.engine.LookForAPs(ctx, time.Now().Add(10*time.Minute))
	waitFor(t, "a read for the new AP", func() bool { return read().After(second) })
}
