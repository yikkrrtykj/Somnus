package infra

import (
	"context"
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

func (f fakeCounters) QueryRawSamples(_ context.Context, _ string, at time.Time) ([]prom.RawSeries, error) {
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
