package auth

import (
	"sync"
	"time"
)

// codeGuard bounds how fast screen codes can be guessed. Six digits are few
// (900,000), so wrong codes are what is counted; a right one costs nothing.
//
//   - Per client: codeClientBurst wrong codes, then one every
//     codeClientRefill. Only that client waits.
//   - All clients together: once codeGlobalBurst is used up (refilled slowly),
//     a client that had a wrong code within codeMemory is refused. One that
//     had none still gets in with its first try, so nobody can keep a new
//     screen out by guessing on purpose.
//
// Screens that are open hold a session and never come here.
type codeGuard struct {
	// one: codes are looked up one after the other (a read of one row), so
	// the result of each is known before the next is let through. Counting
	// tries in flight instead would refuse a crew that opens the address at
	// the same moment behind one proxy.
	one     sync.Mutex
	mu      sync.Mutex
	clients map[string]*codeClient
	global  bucket
}

type codeClient struct {
	bucket
	failed time.Time // the last wrong code
}

const (
	codeClientBurst  = 10
	codeClientRefill = 2 * time.Minute
	codeGlobalBurst  = 200
	codeGlobalRefill = time.Minute
	codeMemory       = 6 * time.Hour
	codeMaxClients   = 4096
)

func newCodeGuard() *codeGuard {
	return &codeGuard{clients: map[string]*codeClient{}, global: bucket{tokens: codeGlobalBurst}}
}

func (b *bucket) refill(now time.Time, burst float64, every time.Duration) {
	if d := now.Sub(b.last); d > 0 {
		if !b.last.IsZero() {
			b.tokens = min(burst, b.tokens+d.Seconds()/every.Seconds())
		}
		b.last = now
	}
}

// try runs look, which tells whether the code was right, unless key has to
// wait (false).
func (g *codeGuard) try(key string, now time.Time, look func() bool) bool {
	g.one.Lock()
	defer g.one.Unlock()
	if !g.take(key, now) {
		return false
	}
	g.settle(key, look(), now)
	return true
}

// take reserves one try; settle must follow when it is granted.
func (g *codeGuard) take(key string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.clients[key]
	if c == nil {
		if len(g.clients) >= codeMaxClients {
			g.forgetOldest()
		}
		c = &codeClient{bucket: bucket{tokens: codeClientBurst, last: now}}
		g.clients[key] = c
	}
	c.refill(now, codeClientBurst, codeClientRefill)
	g.global.refill(now, codeGlobalBurst, codeGlobalRefill)
	if c.tokens < 1 || g.global.tokens < 1 && !c.failed.IsZero() && now.Sub(c.failed) < codeMemory {
		return false
	}
	c.tokens--
	g.global.tokens = max(0, g.global.tokens-1)
	return true
}

// settle records the result of a granted try.
func (g *codeGuard) settle(key string, right bool, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.clients[key]
	if c == nil {
		return
	}
	if !right {
		c.failed = now
		return
	}
	c.tokens = min(codeClientBurst, c.tokens+1)
	g.global.tokens = min(codeGlobalBurst, g.global.tokens+1)
}

func (g *codeGuard) forgetOldest() {
	oldest := ""
	var at time.Time
	for k, c := range g.clients {
		if oldest == "" || c.failed.Before(at) {
			oldest, at = k, c.failed
		}
	}
	delete(g.clients, oldest)
}
