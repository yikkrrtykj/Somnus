package httpapi

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestVisitorGateBudgets(t *testing.T) {
	g, now := newVisitorGate(), time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	n := 0
	for g.allow("10.0.0.5", false, now) {
		n++
	}
	if n != visitorBurst {
		t.Fatalf("burst %d, want %d", n, visitorBurst)
	}
	if !g.allow("10.0.0.6", false, now) {
		t.Fatal("one address used up another's budget")
	}
	if now = now.Add(time.Second); !g.allow("10.0.0.5", false, now) {
		t.Fatal("the budget does not come back")
	}
	for n = 0; g.allow("10.0.0.7", true, now); n++ {
	}
	if n != visitorCostlyBurst {
		t.Fatalf("costly burst %d, want %d", n, visitorCostlyBurst)
	}
	if !g.allow("10.0.0.7", false, now) {
		t.Fatal("charts used up the budget of the live values")
	}
	for i := range visitorClientsMax + 500 {
		g.allow(fmt.Sprint("a", i), false, now)
	}
	if len(g.clients) > visitorClientsMax {
		t.Fatalf("%d addresses remembered", len(g.clients))
	}
}

// However many visitors open charts, only a few of them read at once.
func TestVisitorGateLimitsCostlyReads(t *testing.T) {
	g := newVisitorGate()
	var leave []func()
	for range visitorCostly {
		l, err := g.enter(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		leave = append(leave, l)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := g.enter(ctx); err == nil {
		t.Fatal("one more got in")
	}
	leave[0]()
	if _, err := g.enter(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Visitors never take the last places from who is signed in.
func TestVisitorStreamsLeavePlaces(t *testing.T) {
	var l sseLimiter
	o := SSEOptions{MaxConnections: 8, MaxPerPrincipal: 2, MaxPerWorkspace: 8}
	n := 0
	for i := range 20 {
		if l.acquire(fmt.Sprint(visitorPrefix, "10.0.0.", i), "ws", o) {
			n++
		}
	}
	if n != 6 {
		t.Fatalf("visitors hold %d of 8 places, want 6", n)
	}
	if !l.acquire("usr_1", "ws", o) || !l.acquire("usr_1", "ws", o) {
		t.Fatal("no place left for a signed-in reader")
	}
	l.release(visitorPrefix+"10.0.0.0", "ws")
	l.release("usr_1", "ws")
	if !l.acquire(visitorPrefix+"10.0.0.9", "ws", o) {
		t.Fatal("a place given back is not free again")
	}
}
