package players

import (
	"strings"
	"testing"
)

// V1 accepted team or seat 0, so V2 keeps the entry but warns about it.
func TestStaticZeroTeamOrSeatWarns(t *testing.T) {
	got, warn := ParseStatic([]string{"team0-3=10.0.0.5", "team2-0=10.0.0.6", "team2-3=10.0.0.7"}, nil, nil, NetworkWired)
	if len(got) != 3 {
		t.Fatalf("entries = %d, want 3 (zero must still be accepted)", len(got))
	}
	n := 0
	for _, w := range warn {
		if strings.Contains(w, "team or seat is 0") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("zero warnings = %d (%v), want 2", n, warn)
	}
}
