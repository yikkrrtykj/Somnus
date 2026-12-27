package topology

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// The log of the graph tells which links came, went and ran out; its first
// state is no change, and neither is a value of a link that stays.
func TestLinkChanges(t *testing.T) {
	s := testutil.Store(t)
	testutil.Workspace(t, s, "w")
	ctx := context.Background()
	t0 := testutil.Clock(100)
	rec := &Recorder{Store: s, CheckpointChanges: 3, CheckpointInterval: time.Hour, Retention: 24 * time.Hour}
	g := NewGraph()
	for _, d := range []string{"sw1", "sw2", "sw3"} {
		device(t, s, d, "switch", "core")
		g.Nodes[d] = Node{ID: d, Kind: "switch", Role: "core", Name: d, IdentityState: "verified", Lifecycle: "active"}
	}
	edge := func(id, a, b, validity string) Edge {
		return Edge{ID: id, A: End{Device: a, Port: a + "-p", PortName: "Gi1"}, B: End{Device: b, Port: b + "-p", PortName: "Gi2"}, Validity: validity}
	}
	at := func(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }
	record := func(minutes int, edges ...Edge) {
		t.Helper()
		next := g.Clone()
		clear(next.Edges)
		for _, e := range edges {
			next.Edges[e.ID] = e
		}
		if _, err := rec.Record(ctx, "w", next, at(minutes)); err != nil {
			t.Fatal(err)
		}
	}
	record(0, edge("a", "sw1", "sw2", EvidenceValid))
	record(10, edge("a", "sw1", "sw2", EvidenceValid), edge("b", "sw2", "sw3", EvidenceValid))
	record(20, edge("a", "sw1", "sw2", EvidenceExpired), edge("b", "sw2", "sw3", EvidenceValid))
	record(30, edge("a", "sw1", "sw2", EvidenceValid), edge("b", "sw2", "sw3", EvidenceValid))
	record(40, edge("a", "sw1", "sw2", EvidenceValid))
	for _, c := range []struct {
		from, to int
		want     []string
	}{
		{-60, 60, []string{"removed sw2 sw3", "added sw1 sw2", "expired sw1 sw2", "added sw2 sw3"}},
		{15, 25, []string{"expired sw1 sw2"}},
		{45, 60, nil},
		{-60, -30, nil},
	} {
		list, more, err := LinkChanges(ctx, s, "w", at(c.from), at(c.to), 100)
		if err != nil || more {
			t.Fatal(err, more)
		}
		var got []string
		for _, l := range list {
			got = append(got, fmt.Sprintf("%s %s %s", l.Op, l.AName, l.BName))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%d to %d: %v, want %v", c.from, c.to, got, c.want)
		}
	}
	if list, more, err := LinkChanges(ctx, s, "w", at(-60), at(60), 1); err != nil || !more || len(list) != 1 || list[0].Op != LinkRemoved {
		t.Errorf("%+v %v %v", list, more, err)
	}
}
