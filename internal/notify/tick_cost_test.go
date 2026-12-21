package notify

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A steady tick of a site: about 2500 signals (Ping targets, devices,
// players), all OK and already recorded, so nothing changes.
func BenchmarkTickSiteSteady(b *testing.B) {
	h := newHarness(b, true)
	for i := range 2500 {
		cat, class := CategoryInfra, ClassDevice
		if i%10 == 0 {
			cat, class = CategoryPlayerPing, ClassPlayer
		}
		h.sigs = append(h.sigs, Signal{Key: fmt.Sprintf("ping|10.2.%d.%d", i/250, i%250), Category: cat, Class: class,
			Subject: fmt.Sprintf("dev-%04d", i), Status: StatusOK, Detail: map[string]string{"address": "10.2.0.1"}})
	}
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	for range 3 {
		if err := h.svc.Tick(context.Background(), at); err != nil {
			b.Fatal(err)
		}
		at = at.Add(time.Second)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := h.svc.Tick(context.Background(), at); err != nil {
			b.Fatal(err)
		}
		at = at.Add(time.Second)
	}
}
