package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestScreenCodesCannotBeGuessedNorLocked(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	g := newCodeGuard()
	wrong := func(key string) bool { return g.try(key, now, func() bool { return false }) }
	right := func(key string) bool { return g.try(key, now, func() bool { return true }) }
	// Right codes cost nothing: a whole crew behind one address.
	for range 500 {
		if !right("10.0.0.1") {
			t.Fatal("a right code was refused")
		}
	}
	// One client: ten wrong ones, then one every two minutes.
	n := 0
	for wrong("10.0.0.2") {
		n++
	}
	if n != codeClientBurst || right("10.0.0.2") || !right("10.0.0.1") {
		t.Fatalf("%d wrong codes", n)
	}
	now = now.Add(codeClientRefill)
	if !wrong("10.0.0.2") || wrong("10.0.0.2") {
		t.Fatal("refill")
	}
	// Many clients together use up the common budget; from then on whoever
	// guessed waits, and a new screen still opens at its first try.
	total := 0
	for i := range 300 {
		for wrong(fmt.Sprintf("10.1.%d.%d", i/250, i%250)) {
			total++
		}
	}
	if total > codeGlobalBurst+300 {
		t.Fatalf("%d guesses by 300 clients", total)
	}
	if !right("10.0.0.77") || !right("10.0.0.1") {
		t.Fatal("a new screen is locked out by others' guesses")
	}
	// The next hour of the same 300: about one a minute altogether.
	total = 0
	for range 60 {
		now = now.Add(time.Minute)
		for i := range 300 {
			for wrong(fmt.Sprintf("10.1.%d.%d", i/250, i%250)) {
				total++
			}
		}
	}
	if total > 61 {
		t.Fatalf("%d guesses in an hour", total)
	}
	// The table is bounded.
	for i := range codeMaxClients + 50 {
		wrong(fmt.Sprintf("c%d", i))
	}
	if len(g.clients) > codeMaxClients {
		t.Fatalf("%d clients", len(g.clients))
	}
}
