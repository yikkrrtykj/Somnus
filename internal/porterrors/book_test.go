package porterrors

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestBook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "port_errors.json")
	b := New(path)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }

	// Only so many ports of a switch, the newest errors first.
	for i := range PerDevice + 3 {
		b.Seen("ws", "sw1", fmt.Sprintf("p%02d", i), now.Add(time.Duration(i)*time.Second))
	}
	b.Seen("ws", "sw2", "q", now)
	due := b.Due("ws", at(1))
	if len(due["sw1"]) != PerDevice || due["sw1"][0] != "p10" || len(due["sw2"]) != 1 {
		t.Fatalf("due: %v", due)
	}
	if got := b.Due("ws", at(1).Add(30*time.Second)); len(got) != 0 {
		t.Errorf("read again within the minute: %v", got)
	}
	if got := b.Due("ws", at(2)); len(got["sw2"]) != 1 {
		t.Errorf("not read again after a minute: %v", got)
	}
	// Later only now and then, and after a day not at all.
	b.Due("ws", at(20))
	if got := b.Due("ws", at(25)); len(got) != 0 {
		t.Errorf("still read every minute: %v", got)
	}
	if got := b.Due("ws", at(31)); len(got["sw2"]) != 1 {
		t.Errorf("no read to compare with: %v", got)
	}
	if got := b.Due("ws", at(25*60)); len(got) != 0 {
		t.Errorf("read a day later: %v", got)
	}

	fcs := func(n uint64) map[string]uint64 { return map[string]uint64{"fcs": n} }
	for m, n := range []uint64{1, 1, 1, 1, 4, 4, 4} {
		b.Add("ws", "q", Read{At: at(m), In: n, Kinds: fcs(n)})
	}
	b.Add("ws", "never seen", Read{At: now})
	reads := b.Between("ws", "q", at(0), at(9))
	if len(reads) != 4 || !reads[1].At.Equal(at(3)) || !reads[2].At.Equal(at(4)) || !reads[3].At.Equal(at(6)) {
		t.Fatalf("reads: %+v", reads)
	}
	// The one before and the one after a period belong to it.
	if got := b.Between("ws", "q", at(3).Add(time.Second), at(3).Add(2*time.Second)); len(got) != 2 || got[0].In != 1 || got[1].In != 4 {
		t.Errorf("around the change: %+v", got)
	}
	if got := b.Between("ws", "never seen", at(0), at(9)); got == nil || len(got) != 0 {
		t.Errorf("a port that was not read: %v", got)
	}

	if err := b.Save(at(7), true); err != nil {
		t.Fatal(err)
	}
	c := New(path)
	if got := c.Between("ws", "q", at(0), at(9)); len(got) != 4 || got[3].Kinds["fcs"] != 4 {
		t.Errorf("after a restart: %+v", got)
	}
	if got := c.Due("ws", at(8)); len(got["sw2"]) != 1 {
		t.Errorf("after a restart the port is not read: %v", got)
	}
	if err := c.Forget("ws"); err != nil {
		t.Fatal(err)
	}
	if got := New(path).Between("ws", "q", at(0), at(9)); len(got) != 0 {
		t.Errorf("kept for a deleted Workspace: %v", got)
	}
}
