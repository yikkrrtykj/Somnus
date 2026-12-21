package infra

import (
	"fmt"
	"math/rand"
	"testing"
	"time"
)

// refSegKey is the earlier Seg.Key, kept as the reference.
func refSegKey(s Seg) string {
	return s.DeviceID + "|" + s.PortID + "|" + fmt.Sprint(s.IfIndex) + "|" + s.Epoch + "|" + s.From.UTC().Format(time.RFC3339Nano)
}

func randomSeg(rng *rand.Rand) Seg {
	pick := func(xs ...string) string { return xs[rng.Intn(len(xs))] }
	from := time.Unix(1_700_000_000+int64(rng.Intn(4)), int64(rng.Intn(3))*1_500_000).In(time.FixedZone("x", 3600*rng.Intn(3)))
	return Seg{
		From: from, To: from.Add(time.Duration(rng.Intn(3)) * time.Minute),
		DeviceID: pick("sw1", "sw2", ""), PortID: pick("p1", "p2", ""),
		IfIndex: rng.Intn(3) - 1, Epoch: pick("b1", "b2", ""),
	}
}

// Key keeps its text, and sameDomain agrees with comparing Keys (IDs
// without the separator).
func TestSegKeyAndSameDomainMatchReference(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 20000; i++ {
		a, b := randomSeg(rng), randomSeg(rng)
		if got, want := a.Key(), refSegKey(a); got != want {
			t.Fatalf("Key = %q, want %q", got, want)
		}
		if got, want := a.sameDomain(b), refSegKey(a) == refSegKey(b); got != want {
			t.Fatalf("sameDomain(%+v, %+v) = %v, want %v", a, b, got, want)
		}
	}
}
