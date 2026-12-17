package infra

import (
	"fmt"
	"testing"
	"time"
)

func cachedState(series, samples int) *wsState {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	dd := &domainData{at: t0, series: map[string]*Series{}}
	for i := range series {
		s := &Series{Labels: map[string]string{"instance": fmt.Sprint(i)}}
		for j := range samples {
			s.Samples = append(s.Samples, Sample{At: t0.Add(time.Duration(j) * time.Second), V: float64(j)})
		}
		dd.series[fmt.Sprint(i)] = s
	}
	return &wsState{cache: map[string]*domainData{"wireless": dd}}
}

// fetched shares the cached samples; a later refresh replaces the cached
// slice and never changes what an earlier fetch returned.
func TestFetchedSharesSamplesSafely(t *testing.T) {
	st := cachedState(1, 3)
	r := &Runtime{}
	qs := map[string][]Query{"wireless": nil}
	f := r.fetched(st, qs, 0)
	got := f.Series["wireless"][0].Samples
	c := st.cache["wireless"].series["0"]
	c.Samples = mergeSamples(c.Samples, []Sample{{At: got[0].At, V: 99}})
	c.Samples = c.Samples[1:]
	if got[0].V != 0 || len(got) != 3 {
		t.Fatalf("a refresh changed an earlier fetch: %+v", got)
	}
	appended := append(got, Sample{V: 7})
	if c.Samples[len(c.Samples)-1].V == 7 || &appended[0] == &got[0] {
		t.Fatal("appending to a fetched slice wrote into the cache")
	}
	empty := cachedState(200, 0)
	allocs := testing.AllocsPerRun(10, func() { r.fetched(empty, qs, 0) })
	big := cachedState(200, 500)
	if a := testing.AllocsPerRun(10, func() { r.fetched(big, qs, 0) }); a > allocs+5 {
		t.Fatalf("fetched allocations grow with the samples: %.0f vs %.0f without samples", a, allocs)
	}
}

func BenchmarkFetched(b *testing.B) {
	st := cachedState(2000, 120)
	r := &Runtime{}
	qs := map[string][]Query{"wireless": nil}
	b.ReportAllocs()
	for b.Loop() {
		r.fetched(st, qs, 0)
	}
}
