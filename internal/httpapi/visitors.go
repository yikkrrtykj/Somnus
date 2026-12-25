package httpapi

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
)

// Watching needs no account: the routes marked Open answer a request
// without a session as auth.Visitor. Everything else, and so every route
// added later, needs a session. What keeps a crowd of open pages from
// slowing the monitoring down or taking the places of who is signed in:
//
//   - Per address: a budget of requests, far above what one busy network
//     behind one address needs, and a smaller one of costly reads.
//   - Costly reads (history out of Prometheus): visitors run at most
//     visitorCostly of them at once, all together; the others wait their
//     turn for a moment. The history service has places for more, so a
//     signed-in reader finds one free.
//   - Event streams: visitors hold at most three quarters of the places.
type visitorGate struct {
	mu      sync.Mutex
	clients map[string]*visitorClient
	costly  chan struct{}
}

type visitorClient struct {
	all, costly tokens
}

type tokens struct {
	left float64
	at   time.Time
}

const (
	visitorBurst        = 1200
	visitorPerSecond    = 150 // 200 event screens, each asking about 0.7 times a second
	visitorCostlyBurst  = 200
	visitorCostlyPerSec = 10
	visitorCostly       = 2
	visitorWait         = 4 * time.Second
	visitorClientsMax   = 4096
)

func newVisitorGate() *visitorGate {
	return &visitorGate{clients: map[string]*visitorClient{}, costly: make(chan struct{}, visitorCostly)}
}

func (t *tokens) take(now time.Time, burst, perSecond float64) bool {
	if d := now.Sub(t.at); d > 0 {
		t.left = min(burst, t.left+d.Seconds()*perSecond)
		t.at = now
	}
	if t.left < 1 {
		return false
	}
	t.left--
	return true
}

var errVisitorLimit = apperr.Reasoned(apperr.CodeRateLimited, "visitor_limit", "too many requests from this address", map[string]any{"retry_after_seconds": 2})

// allow counts one request of client against its budgets.
func (g *visitorGate) allow(client string, costly bool, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.clients[client]
	if c == nil {
		if len(g.clients) >= visitorClientsMax {
			g.forgetIdle(now)
		}
		c = &visitorClient{all: tokens{visitorBurst, now}, costly: tokens{visitorCostlyBurst, now}}
		g.clients[client] = c
	}
	return c.all.take(now, visitorBurst, visitorPerSecond) && (!costly || c.costly.take(now, visitorCostlyBurst, visitorCostlyPerSec))
}

// forgetIdle drops the clients whose budgets are full again, or the one
// seen longest ago when none is.
func (g *visitorGate) forgetIdle(now time.Time) {
	oldest, at := "", now
	for k, c := range g.clients {
		if now.Sub(c.all.at).Seconds()*visitorCostlyPerSec >= visitorCostlyBurst {
			delete(g.clients, k)
		} else if oldest == "" || c.all.at.Before(at) {
			oldest, at = k, c.all.at
		}
	}
	if len(g.clients) >= visitorClientsMax {
		delete(g.clients, oldest)
	}
}

// enter waits for a place for a costly read; leave gives it back.
func (g *visitorGate) enter(ctx context.Context) (leave func(), err error) {
	t := time.NewTimer(visitorWait)
	defer t.Stop()
	select {
	case g.costly <- struct{}{}:
		return func() { <-g.costly }, nil
	case <-t.C:
		return nil, errVisitorLimit
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// visitorKey is what a visitor's budgets and streams are counted by: the
// address, and for IPv6 its /64. This server itself (a reverse proxy
// without trusted_proxy_header) counts as one address like any other.
func visitorKey(client string) string {
	if a, err := netip.ParseAddr(client); err == nil && a.Unmap().Is4() {
		return a.Unmap().String()
	}
	return auth.ClientKey(client)
}
