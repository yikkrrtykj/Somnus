package ping

import (
	"math/rand"
	"reflect"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

// keepSamples keeps exactly the samples the former append loop kept, in
// order, whatever mix keep accepts (all, none, a prefix, gaps).
func TestKeepSamplesMatchesAppendLoop(t *testing.T) {
	r := rand.New(rand.NewSource(9))
	base := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 20000; i++ {
		n := r.Intn(12)
		in := make([]infra.Sample, n)
		for k := range in {
			in[k] = infra.Sample{At: base.Add(time.Duration(r.Intn(40)) * time.Second), V: float64(k)}
		}
		var keep func(infra.Sample) bool
		switch i % 4 {
		case 0:
			keep = func(infra.Sample) bool { return true }
		case 1:
			keep = func(infra.Sample) bool { return false }
		default:
			nb := base.Add(time.Duration(r.Intn(40)) * time.Second)
			keep = func(x infra.Sample) bool { return x.At.After(nb) }
		}
		var want []infra.Sample
		for _, x := range in {
			if keep(x) {
				want = append(want, x)
			}
		}
		got := keepSamples(in, keep)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("keepSamples(%v) = %v, want %v", in, got, want)
		}
		if len(got) < len(in) && len(got) > 0 && &got[0] == &in[0] {
			t.Fatal("a filtered result shares the input array")
		}
	}
}
