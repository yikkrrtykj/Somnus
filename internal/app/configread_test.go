package app

import (
	"net/netip"
	"testing"
	"time"
)

func TestConfigChangeIsReadOnceSoon(t *testing.T) {
	a := netip.MustParseAddr("10.9.0.11")
	t0 := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	var c configReads
	var reads []time.Duration
	busy := false
	step := func(from, to time.Duration, logs ...time.Duration) {
		for d := from; d < to; d += time.Second {
			for _, l := range logs {
				if l == d {
					c.changed(a, t0.Add(d))
				}
			}
			c.run(t0.Add(d), func(got netip.Addr) bool {
				if got != a || busy {
					return false
				}
				reads = append(reads, d)
				return true
			})
		}
	}
	want := func(ds ...time.Duration) {
		t.Helper()
		if len(reads) != len(ds) {
			t.Fatalf("read at %v, want %v", reads, ds)
		}
		for i := range ds {
			if reads[i] != ds[i] {
				t.Fatalf("read at %v, want %v", reads, ds)
			}
		}
		reads = nil
	}
	s := time.Second
	// Two changes in a row are one read, 5 s after the last.
	step(0, 60*s, 10*s, 13*s)
	want(18 * s)
	// The next one waits until a minute after that read.
	step(60*s, 120*s, 61*s)
	want(78 * s)
	// Somebody who goes on changing does not put it off for ever.
	step(200*s, 250*s, 200*s, 204*s, 208*s, 212*s, 216*s, 220*s, 224*s, 228*s, 232*s)
	want(230 * s)
	// Being read just now: asked again until it can be.
	step(290*s, 300*s) // the log at 232 s
	want(290 * s)
	busy = true
	step(400*s, 420*s, 400*s)
	busy = false
	step(420*s, 430*s)
	want(420 * s)
	// Not for ever.
	busy = true
	step(500*s, 801*s, 500*s)
	busy = false
	step(801*s, 900*s)
	want()
	if len(c.due) != 0 || len(c.read) != 0 {
		t.Fatalf("left behind: %v %v", c.due, c.read)
	}
}

func TestIsConfigChange(t *testing.T) {
	for text, want := range map[string]bool{
		"Jan  1 2027 10:00:00: %SYS-5-CONFIG_I: Configured from console by admin on vty0 (10.0.0.2)": true,
		"%LINK-3-UPDOWN: Interface GigabitEthernet1/0/1, changed state to up":                        false,
	} {
		if isConfigChange(text) != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}
