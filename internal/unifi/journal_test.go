package unifi

import (
	"path/filepath"
	"testing"
	"time"
)

func TestCompareTellsWhatHappened(t *testing.T) {
	now := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	was := map[string]*apWas{}
	ap := AP{MAC: "aa", Name: "舞台A-主", Online: true, Version: "6.6.55", Uptime: time.Hour, LastSeen: now.Add(-3 * time.Second),
		Radios: []Radio{{Band: "2.4", Channel: 6}, {Band: "5", Channel: 36}, {Band: "5", Channel: 149}}}
	read := func(d time.Duration) []Happening {
		now = now.Add(d)
		return compare(was, []AP{ap}, now)
	}
	// The first list, the next one, and one with a late report tell nothing.
	if got := read(0); len(got) != 0 {
		t.Fatal(got)
	}
	ap.Uptime += 10 * time.Second
	if got := read(5 * time.Second); len(got) != 0 {
		t.Fatal(got)
	}
	// Away: what the controller leaves out is not a change.
	keep := ap
	ap = AP{MAC: "aa", Name: "舞台A-主"}
	if got := read(5 * time.Second); len(got) != 0 {
		t.Fatal(got)
	}
	// Back on another channel, still running.
	ap = keep
	ap.Radios = []Radio{{Band: "2.4", Channel: 1}, {Band: "5", Channel: 36}, {Band: "5", Channel: 157}}
	ap.Uptime, ap.LastSeen = keep.Uptime+20*time.Second, now.Add(20*time.Second)
	got := read(20 * time.Second)
	if len(got) != 2 || got[0].Kind != APChannel || got[0].Band != "2.4" || got[0].From != "6" || got[0].To != "1" || got[1].Band != "5" || got[1].From != "149" || got[1].To != "157" {
		t.Fatalf("%+v", got)
	}
	// It restarted a minute ago.
	ap.Uptime, ap.LastSeen = time.Minute, now.Add(4*time.Minute+58*time.Second)
	got = read(5 * time.Minute)
	if len(got) != 1 || got[0].Kind != APRestart || now.Sub(got[0].At) != time.Minute+2*time.Second {
		t.Fatalf("%+v", got)
	}
	// An upgrade restarts it too: one record.
	ap.Version, ap.Uptime = "6.6.77", 30*time.Second
	ap.LastSeen = now.Add(time.Hour)
	got = read(time.Hour)
	if len(got) != 1 || got[0].Kind != APUpgraded || got[0].From != "6.6.55" || got[0].To != "6.6.77" {
		t.Fatalf("%+v", got)
	}
}

func TestJournalKeepsAWeek(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ap_events.json")
	now := time.Now().UTC().Truncate(time.Second)
	j := NewJournal(path)
	for i, at := range []time.Time{now.Add(-9 * 24 * time.Hour), now.Add(-time.Hour), now, now.Add(-2 * time.Hour)} {
		if err := j.add("ws", []Happening{{At: at, Kind: APChannel, MAC: "aa", From: string(rune('a' + i))}}, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.add("other", []Happening{{At: now, Kind: APRestart}}, now); err != nil {
		t.Fatal(err)
	}
	j = NewJournal(path)
	got := j.Since("ws", now.Add(-8*24*time.Hour))
	if len(got) != 3 || got[0].From != "d" || got[1].From != "b" || got[2].From != "c" || len(j.Since("ws", now)) != 1 {
		t.Fatalf("%+v", got)
	}
	if err := j.Forget("ws"); err != nil {
		t.Fatal(err)
	}
	if j = NewJournal(path); len(j.Since("ws", time.Time{})) != 0 || len(j.Since("other", time.Time{})) != 1 {
		t.Fatal("not only the deleted event was dropped")
	}
	var none *Journal
	if none.Since("ws", now) != nil || none.add("ws", nil, now) != nil || none.Forget("ws") != nil {
		t.Fatal("nil journal")
	}
}
