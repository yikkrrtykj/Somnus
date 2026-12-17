package snmp

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"testing"
)

func indexRows(n int) map[string]int {
	r := rand.New(rand.NewPCG(1, 2))
	m := make(map[string]int, n)
	for len(m) < n {
		m[fmt.Sprintf("%d.%d.%d.%d.%d.%d.%d", r.IntN(4096), r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256))] = 0
	}
	return m
}

// The pre-parsed sort gives the same OID order as comparing parsed keys.
func TestSortedIndexesOIDOrder(t *testing.T) {
	m := indexRows(5000)
	m["10"], m["9"], m["9.1"] = 0, 0, 0
	got := sortedIndexes(m)
	want := make([]string, 0, len(m))
	for k := range m {
		want = append(want, k)
	}
	sort.Slice(want, func(i, j int) bool {
		a, _ := ParseOID(want[i])
		b, _ := ParseOID(want[j])
		return a.Compare(b) < 0
	})
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("index %d: got %s, want %s", i, got[i], want[i])
		}
	}
}

func BenchmarkSortedIndexes50k(b *testing.B) {
	m := indexRows(50000)
	b.ReportAllocs()
	for b.Loop() {
		sortedIndexes(m)
	}
}
