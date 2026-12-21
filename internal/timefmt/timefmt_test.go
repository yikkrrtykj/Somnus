package timefmt

import (
	"math/rand"
	"sort"
	"testing"
	"time"
)

// Text order equals time order for whole seconds, fractions of any
// precision and equal instants.
func TestTextOrderIsTimeOrder(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	offsets := []time.Duration{0, 500 * time.Millisecond, time.Nanosecond, 999999999, time.Second, 10 * time.Microsecond,
		100 * time.Millisecond, 120 * time.Millisecond, 123456789, 59*time.Second + 999*time.Millisecond, time.Minute}
	var times []time.Time
	for _, o := range offsets {
		times = append(times, base.Add(o), base.Add(o)) // equal instants too
	}
	rand.New(rand.NewSource(1)).Shuffle(len(times), func(i, j int) { times[i], times[j] = times[j], times[i] })
	text := make([]string, len(times))
	for i, tm := range times {
		text[i] = Format(tm)
		if len(text[i]) != len(Layout) {
			t.Fatalf("not fixed width: %s", text[i])
		}
		back, err := Parse(text[i])
		if err != nil || !back.Equal(tm) {
			t.Fatalf("round trip %s: %v %v", text[i], back, err)
		}
	}
	sort.Strings(text)
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	for i := range text {
		if text[i] != Format(times[i]) {
			t.Fatalf("text order differs from time order at %d: %s vs %s", i, text[i], Format(times[i]))
		}
	}
	// The trimmed form written before schema 5 still parses.
	if v, err := Parse("2026-12-01T10:00:00.5Z"); err != nil || !v.Equal(base.Add(500*time.Millisecond)) {
		t.Fatalf("legacy form: %v %v", v, err)
	}
	// Non-UTC input is stored as UTC.
	if got := Format(base.In(time.FixedZone("x", 8*3600))); got != "2026-12-01T10:00:00.000000000Z" {
		t.Fatalf("utc: %s", got)
	}
}

// Format equals time.Format with Layout for any instant and zone,
// including years outside 0..9999 (time.Format's own rendering).
func TestFormatMatchesTimeFormat(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	zones := []*time.Location{time.UTC, time.FixedZone("plus", 8*3600+1800), time.FixedZone("minus", -11*3600)}
	check := func(tm time.Time) {
		t.Helper()
		if got, want := Format(tm), tm.UTC().Format(Layout); got != want {
			t.Fatalf("Format(%v) = %q, want %q", tm, got, want)
		}
	}
	for i := 0; i < 200000; i++ {
		check(time.Unix(r.Int63n(253402300800)-r.Int63n(62135596800), r.Int63n(1e9)).In(zones[i%len(zones)]))
	}
	for _, tm := range []time.Time{{}, time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(-1, 12, 31, 23, 59, 59, 999999999, time.UTC),
		time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC), time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(10000, 1, 1, 0, 0, 0, 0, time.FixedZone("x", 3600)), time.Date(2024, 2, 29, 12, 0, 0, 1, time.UTC)} {
		check(tm)
	}
}

func BenchmarkFormat(b *testing.B) {
	tm := time.Date(2026, 12, 6, 12, 0, 0, 123456789, time.UTC)
	for b.Loop() {
		_ = Format(tm)
	}
}
