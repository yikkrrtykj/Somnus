package fastping

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// wire answers what drop lets through, after delay.
type wire struct {
	mu    sync.Mutex
	drop  func(a netip.Addr, n int) bool
	delay time.Duration
	sent  map[netip.Addr]int
	back  chan [2][]byte
	done  chan struct{}
}

func newWire() *wire {
	return &wire{sent: map[netip.Addr]int{}, back: make(chan [2][]byte, 1024), done: make(chan struct{}), delay: 3 * time.Millisecond}
}

func (w *wire) WriteTo(b []byte, to net.Addr) (int, error) {
	a, _ := netip.AddrFromSlice(to.(*net.IPAddr).IP)
	w.mu.Lock()
	w.sent[a]++
	n, drop := w.sent[a], w.drop
	w.mu.Unlock()
	if checksum(b) != 0 {
		return 0, errors.New("bad checksum")
	}
	if drop != nil && drop(a, n) {
		return len(b), nil
	}
	r := append([]byte(nil), b...)
	r[0] = 0
	time.AfterFunc(w.delay, func() {
		select {
		case w.back <- [2][]byte{r, a.AsSlice()}:
		case <-w.done:
		}
	})
	return len(b), nil
}

func (w *wire) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case m := <-w.back:
		return copy(b, m[0]), &net.IPAddr{IP: m[1]}, nil
	case <-w.done:
		return 0, nil, net.ErrClosed
	}
}

func (w *wire) Close() error { close(w.done); return nil }

func (w *wire) count(a netip.Addr) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sent[a]
}

func (w *wire) cut(f func(netip.Addr, int) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.drop = f
}

var seat, sw = netip.MustParseAddr("10.10.1.11"), netip.MustParseAddr("10.0.0.1")

func run(t *testing.T, f func(p *Pinger, w *wire)) {
	synctest.Test(t, func(t *testing.T) {
		w := newWire()
		p := New(nil)
		p.listen = func() (conn, error) { return w, nil }
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { p.Run(ctx); close(ended) }()
		f(p, w)
		stop()
		<-ended
	})
}

func at(t *testing.T, p *Pinger, a netip.Addr) float64 {
	t.Helper()
	l, ok := p.Loss(a.String())
	if !ok {
		t.Fatalf("no loss of %s", a)
	}
	return math.Round(l.Fraction * 100)
}

// One lost ping is 2 % at five a second and 5 % at two, and gone from the
// figure after ten seconds.
func TestOneLostPing(t *testing.T) {
	run(t, func(p *Pinger, w *wire) {
		p.Want("ws", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond, sw: 500 * time.Millisecond})
		if _, ok := p.Loss(seat.String()); ok {
			t.Fatal("a loss before any answer")
		}
		time.Sleep(20 * time.Second)
		if n := w.count(seat); n < 95 || n > 101 {
			t.Fatalf("%d pings in 20 s to the seat", n)
		}
		if n := w.count(sw); n < 37 || n > 41 {
			t.Fatalf("%d pings in 20 s to the switch", n)
		}
		if at(t, p, seat) != 0 || at(t, p, sw) != 0 {
			t.Fatal("loss with every ping answered")
		}
		from := map[netip.Addr]int{seat: w.count(seat), sw: w.count(sw)}
		w.cut(func(a netip.Addr, n int) bool { return n == from[a]+1 })
		time.Sleep(3 * time.Second)
		if a, b := at(t, p, seat), at(t, p, sw); a != 2 || b != 5 {
			t.Fatalf("one lost ping: %v %% and %v %%", a, b)
		}
		time.Sleep(9 * time.Second)
		if at(t, p, seat) != 0 || at(t, p, sw) != 0 {
			t.Fatal("still lossy ten seconds later")
		}
		if l, _ := p.Loss(seat.String()); l.Clean {
			t.Fatal("clean ten seconds after a loss")
		}
		time.Sleep(20 * time.Second)
		if l, _ := p.Loss(seat.String()); !l.Clean {
			t.Fatal("not clean half a minute after a loss")
		}
	})
}

// A cable out for half a minute: 100 %, and from the moment it is back the
// figure falls step by step to 0 within some ten seconds. Meanwhile the
// absent host is asked for once a second only.
func TestOutageAndRecovery(t *testing.T) {
	run(t, func(p *Pinger, w *wire) {
		p.Want("ws", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond})
		time.Sleep(20 * time.Second)
		w.cut(func(netip.Addr, int) bool { return true })
		time.Sleep(13 * time.Second)
		if at(t, p, seat) != 100 {
			t.Fatalf("out for 13 s: %v %%", at(t, p, seat))
		}
		before := w.count(seat)
		time.Sleep(17 * time.Second)
		if n := w.count(seat) - before; n < 15 || n > 19 {
			t.Fatalf("%d pings in 17 s to an absent host", n)
		}
		w.cut(nil)
		time.Sleep(2 * time.Second)
		last := at(t, p, seat)
		if last < 60 || last >= 100 {
			t.Fatalf("back for 2 s: %v %%", last)
		}
		steps := 0
		for range 10 {
			time.Sleep(time.Second)
			now := at(t, p, seat)
			if now > last {
				t.Fatalf("rose from %v to %v after recovery", last, now)
			}
			if now < last {
				steps++
			}
			last = now
		}
		if last != 0 || steps < 6 {
			t.Fatalf("12 s after recovery %v %%, in %d steps", last, steps)
		}
	})
}

// The counters add up to the time covered, and what nobody wants is left.
func TestCountersAndOwners(t *testing.T) {
	run(t, func(p *Pinger, w *wire) {
		p.Want("a", map[netip.Addr]time.Duration{seat: 500 * time.Millisecond})
		p.Want("b", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond, sw: 500 * time.Millisecond})
		w.cut(func(a netip.Addr, n int) bool { return a == sw && n%4 == 0 })
		time.Sleep(60 * time.Second)
		var b strings.Builder
		p.write(&b)
		p.mu.Lock()
		s, l := p.targets[sw].seconds, p.targets[sw].lostSeconds
		p.mu.Unlock()
		if s < 57 || s > 61 || l/s < 0.22 || l/s > 0.27 || !strings.Contains(b.String(), `monitor_ping_lost_seconds_total{target_ip="10.0.0.1"} `) {
			t.Fatalf("%v s, %v lost:\n%s", s, l, b.String())
		}
		// Missing from one round it goes on; its owner gone, it stops.
		p.Want("b", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond, sw: 500 * time.Millisecond})
		p.Want("b", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond})
		if _, ok := p.Loss(sw.String()); !ok {
			t.Fatal("one round without it ended a target")
		}
		p.Want("b", nil)
		if _, ok := p.Loss(sw.String()); ok {
			t.Fatal("a target without owners goes on")
		}
		before := w.count(seat)
		time.Sleep(10 * time.Second)
		if n := w.count(seat) - before; n < 19 || n > 22 {
			t.Fatalf("%d pings in 10 s once only the slower owner is left", n)
		}
	})
}

// Late, foreign and repeated answers count for nothing.
func TestAnswersThatDoNotCount(t *testing.T) {
	run(t, func(p *Pinger, w *wire) {
		w.delay = 1200 * time.Millisecond
		p.Want("ws", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond})
		time.Sleep(15 * time.Second)
		if at(t, p, seat) != 100 {
			t.Fatalf("answers after the timeout: %v %%", at(t, p, seat))
		}
		b := make([]byte, size)
		binary.BigEndian.PutUint16(b[4:], p.id)
		p.receive(b, &net.IPAddr{IP: seat.AsSlice()})
		p.receive(b[:9], &net.IPAddr{IP: seat.AsSlice()})
		if at(t, p, seat) != 100 {
			t.Fatal("a stranger's reply counted")
		}
	})
}

// Without the right to a socket there is no figure, and it is tried again.
func TestNoSocket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(nil)
		w, tries := newWire(), 0
		p.listen = func() (conn, error) {
			if tries++; tries < 3 {
				return nil, errors.New("operation not permitted")
			}
			return w, nil
		}
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { p.Run(ctx); close(ended) }()
		p.Want("ws", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond})
		time.Sleep(90 * time.Second)
		if _, ok := p.Loss(seat.String()); ok {
			t.Fatal("loss without a socket")
		}
		time.Sleep(60 * time.Second)
		if at(t, p, seat) != 0 {
			t.Fatal("no figure once the socket opened")
		}
		stop()
		<-ended
	})
	var none *Pinger
	none.Want("ws", nil)
	if _, ok := none.Loss("10.0.0.1"); ok {
		t.Fatal("a figure from nothing")
	}
}
