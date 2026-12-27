package infra

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

func TestLimitedPortsAreReadBeyondTheBudget(t *testing.T) {
	var subjects []PortSubject
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		subjects = append(subjects, PortSubject{Key: id, PortID: id})
	}
	has := func(list []PortSubject, id string) bool {
		for _, s := range list {
			if s.PortID == id {
				return true
			}
		}
		return false
	}
	plain, _ := SelectPortSubjects(subjects, 2)
	for _, id := range []string{"a", "c", "e"} {
		r := PortReader{Budget: 2, First: func(string) map[string]bool { return map[string]bool{id: true} }}
		kept, over := r.selectSubjects("ws1", subjects)
		if len(kept) != len(plain) || len(kept)+len(over) != len(subjects) || !has(kept, id) {
			t.Errorf("%s: kept %+v over %+v", id, kept, over)
		}
	}
	r := PortReader{Budget: 2, First: func(string) map[string]bool { return map[string]bool{"a": true, "b": true, "c": true, "d": true} }}
	if kept, over := r.selectSubjects("ws1", subjects); len(kept) != 2 || len(over) != 3 {
		t.Errorf("more limits than the budget: %+v %+v", kept, over)
	}
}

// fakeCounters answers with the readings of one time.
type fakeCounters map[time.Time][]prom.RawSeries

func (f fakeCounters) QueryRawSamples(_ context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	if !strings.HasPrefix(q, "last_over_time(") {
		return f[time.Time{}], nil // the samples of the period
	}
	return f[at], nil
}

func TestPortTotals(t *testing.T) {
	to := time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC)
	from := to.Add(-time.Hour)
	f := fakeCounters{}
	add := func(at time.Time, index, metric string, v float64) {
		f[at] = append(f[at], prom.RawSeries{Labels: map[string]string{"__name__": metric, "ifIndex": index, "target_ip": "10.0.0.24"}, Samples: []prom.Sample{{T: float64(at.Unix()), V: v}}})
	}
	add(from, "8", "ifInErrors", 100)
	add(to, "8", "ifInErrors", 1300)
	add(from, "8", "ifOutErrors", 5)
	add(to, "8", "ifOutErrors", 5)
	add(from, "9", "ifInErrors", 5000)
	add(to, "9", "ifInErrors", 7) // restarted in between
	add(to, "10", "ifInErrors", 7)
	got, err := PortTotals(context.Background(), f, "10.0.0.24", from, to)
	if err != nil || len(got) != 3 || *got[8].Errors != 1200 || got[8].Discards != nil || *got[9].Errors != 7 || got[10].Errors != nil {
		t.Fatalf("%+v %v", got, err)
	}
}

// A port without a link is not read; what it counted before is not lost, and
// one that had none for hours has no count at all.
func TestPortTotalsOfPortsWithoutALink(t *testing.T) {
	to := time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC)
	from := to.Add(-time.Hour)
	f := fakeCounters{}
	add := func(at time.Time, index, metric string, v ...float64) {
		s := prom.RawSeries{Labels: map[string]string{"__name__": metric, "ifIndex": index, "target_ip": "10.0.0.24"}}
		for i, x := range v {
			s.Samples = append(s.Samples, prom.Sample{T: float64(from.Unix() + int64(30*i)), V: x})
		}
		f[at] = append(f[at], s)
	}
	for _, i := range []string{"1", "2", "3"} {
		add(from, i, "ifOperStatus", 2)
		add(to, i, "ifOperStatus", 2)
	}
	add(from, "1", "ifInErrors", 40) // had a link before the period, and in it
	add(to, "1", "ifInErrors", 90)
	add(to, "2", "ifInErrors", 77) // its first link for hours
	add(time.Time{}, "2", "ifInErrors", 70, 71, 77)
	add(to, "4", "ifOperStatus", 1) // a switch not read before
	add(to, "4", "ifInErrors", 5)
	got, err := PortTotals(context.Background(), f, "10.0.0.24", from, to)
	if err != nil || len(got) != 4 || *got[1].Errors != 50 || *got[2].Errors != 7 || got[3].Errors != nil || got[3].Discards != nil || got[4].Errors != nil {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestLastingPortErrors(t *testing.T) {
	to := time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC)
	from := to.Add(-15 * time.Minute)
	f := fakeCounters{}
	for port, v := range map[string][4]float64{
		"1": {0, 0, 1, 1},     // a single one
		"2": {5, 9, 9, 12},    // goes on
		"3": {0, 0, 60, 60},   // a burst
		"4": {0, 1, 1, 2},     // too few
		"5": {900, 903, 2, 4}, // restarted, and goes on
	} {
		for i, x := range v {
			at := from.Add(time.Duration(i) * 5 * time.Minute)
			f[at] = append(f[at], prom.RawSeries{Labels: map[string]string{"__name__": "ifInErrors", "ifIndex": port, "target_ip": "10.0.0.24"}, Samples: []prom.Sample{{T: float64(at.Unix()), V: x}}},
				prom.RawSeries{Labels: map[string]string{"__name__": "ifInDiscards", "ifIndex": port, "target_ip": "10.0.0.24"}, Samples: []prom.Sample{{T: float64(at.Unix()), V: float64(100 * i)}}})
		}
	}
	got, err := LastingPortErrors(context.Background(), f, "10.0.0.24", from, to)
	if err != nil {
		t.Fatal(err)
	}
	for port, want := range map[int]bool{1: false, 2: true, 3: false, 4: false, 5: true} {
		if got[port] != want {
			t.Errorf("port %d: %v, want %v", port, got[port], want)
		}
	}
}
