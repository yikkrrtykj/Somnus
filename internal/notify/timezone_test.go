package notify

import (
	"testing"
	"time"
)

// The card times never depend on the server's own zone: a fresh Linux
// server is often on UTC and the card would be eight hours off.
func TestCardTimeZone(t *testing.T) {
	old := time.Local
	t.Cleanup(func() { time.Local = old })
	time.Local = time.UTC
	at := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	for zone, want := range map[string]string{
		"": "2026-12-23 12:00:00", "Asia/Shanghai": "2026-12-23 12:00:00", "Asia/Tbilisi": "2026-12-23 08:00:00", "No/Such": "2026-12-23 12:00:00",
	} {
		if got := cardTime(at, zone); got != want {
			t.Errorf("%q: %s, want %s", zone, got, want)
		}
	}
}
