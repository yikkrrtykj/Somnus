package live

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func bigSources(n int, now time.Time) map[string]Source {
	body := json.RawMessage(`{"x":"` + strings.Repeat("a", n) + `"}`)
	src := map[string]Source{}
	for i, d := range AllDomains {
		st := State{Version: int64(i + 1), ConfigGeneration: 1, ValidUntil: now.Add(time.Hour), Full: body, Redacted: body}
		src[d] = func(string) (State, bool) { return st, true }
	}
	return src
}

// An unchanged tick encodes nothing: no domain body is marshalled again.
func TestComposeOneUnchangedEncodesNothing(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	c := NewComposer(bigSources(256<<10, now), func() time.Time { return now })
	c.SetWorkspaces([]string{"ws"})
	if !c.ComposeOne("ws") {
		t.Fatal("first compose published nothing")
	}
	allocs := testing.AllocsPerRun(20, func() {
		if c.ComposeOne("ws") {
			t.Fatal("unchanged tick published a snapshot")
		}
	})
	if allocs > 40 {
		t.Fatalf("unchanged tick: %.0f allocations; the bodies must not be encoded again", allocs)
	}
}

func BenchmarkComposeOneUnchanged(b *testing.B) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	c := NewComposer(bigSources(256<<10, now), func() time.Time { return now })
	c.SetWorkspaces([]string{"ws"})
	c.ComposeOne("ws")
	b.ReportAllocs()
	for b.Loop() {
		c.ComposeOne("ws")
	}
}

// A full ring drops from the front without copying the rest each event.
func BenchmarkComposeOneFullRing(b *testing.B) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	v := int64(0)
	src := map[string]Source{DomainPing: func(string) (State, bool) {
		v++
		return State{Version: v, ConfigGeneration: 1, ValidUntil: now.Add(time.Hour), Full: json.RawMessage(`{}`), Redacted: json.RawMessage(`{}`)}, true
	}}
	c := NewComposer(src, func() time.Time { return now })
	c.RingSize = 1024
	c.SetWorkspaces([]string{"ws"})
	for range 2048 {
		c.ComposeOne("ws")
	}
	b.ReportAllocs()
	for b.Loop() {
		c.ComposeOne("ws")
	}
}
