// Package fastping sends the dense pings behind the loss figures: several a
// second to every target, where the Blackbox probes send one every two
// seconds. Whether a device is up, and every alert, keeps to the Blackbox
// probes; only how much is lost is read here. Without the right to open the
// socket nothing is sent and the figures stay those of the probes.
package fastping

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"sync"
	"time"
)

const (
	// Window is what the loss is told over.
	Window = 10 * time.Second
	// CleanAfter: a target that lost nothing for so long is no longer lossy,
	// whatever the slower probes still remember.
	CleanAfter = 30 * time.Second
	// timeout after which an unanswered ping is lost (the Blackbox one).
	timeout = time.Second
	// tick of the sender: pings of different targets are spread over it.
	tick = 20 * time.Millisecond
	// A target that answers nothing is asked once a second: a router should
	// not search for an absent host many times a second. The first answer
	// brings the full rate back.
	quietAfter = 10
	quietEvery = time.Second
	// keep: an address its owner did not ask for in one round (a reading in
	// between failed) goes on for so long.
	keep = 30 * time.Second
	// minResults before there is a figure at all.
	minResults = 5
	// MinEvery and MaxEvery bound the spacing of one target's pings.
	MinEvery = 100 * time.Millisecond
	MaxEvery = 10 * time.Second
	// ring holds more pings than CleanAfter has at the highest rate.
	ring = 512
)

// Loss is what the pings of the last seconds say.
type Loss struct {
	// Fraction lost over Window, 0..1, by time: a ping stands for the
	// spacing it was sent with.
	Fraction float64
	// Clean: nothing was lost for CleanAfter.
	Clean bool
}

type state int8

const (
	none state = iota
	waiting
	answered
	lost
)

type probe struct {
	at    time.Time
	every time.Duration
	st    state
}

// wish is what one owner asked for, last at seen.
type wish struct {
	every time.Duration
	seen  time.Time
}

type target struct {
	addr   netip.Addr
	ip     *net.IPAddr
	owners map[string]wish
	every  time.Duration
	next   time.Time
	seq    uint16
	probes [ring]probe
	// open is the oldest ping that may still be answered.
	open uint16
	// row counts the pings lost since the last answer.
	row      int
	lastLost time.Time
	// since: when its first ping went out.
	since time.Time
	// Totals since the target was first asked for, in seconds.
	seconds, lostSeconds float64
}

type conn interface {
	WriteTo(b []byte, a net.Addr) (int, error)
	ReadFrom(b []byte) (int, net.Addr, error)
	Close() error
}

// Pinger pings every wanted address.
type Pinger struct {
	Logger *slog.Logger
	// open opens the ICMP socket (tests).
	listen func() (conn, error)
	now    func() time.Time

	id    uint16
	magic [8]byte

	mu      sync.Mutex
	targets map[netip.Addr]*target
	running bool
}

// New returns a pinger that asks for nothing yet.
func New(logger *slog.Logger) *Pinger {
	p := &Pinger{Logger: logger, now: time.Now, targets: map[netip.Addr]*target{},
		listen: func() (conn, error) { return net.ListenPacket("ip4:icmp", "0.0.0.0") }}
	if p.Logger == nil {
		p.Logger = slog.New(slog.DiscardHandler)
	}
	var b [10]byte
	_, _ = rand.Read(b[:])
	p.id = binary.BigEndian.Uint16(b[:2])
	copy(p.magic[:], b[2:])
	return p
}

// Want replaces the addresses owner asks for with the spacing of their
// pings. An address wanted by several is pinged once, at the denser rate.
// With nothing wanted the owner is gone and so are its addresses, at once.
func (p *Pinger) Want(owner string, want map[netip.Addr]time.Duration) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for a, every := range want {
		if !a.Is4() || every <= 0 {
			continue
		}
		t := p.targets[a]
		if t == nil {
			b := a.As4()
			t = &target{addr: a, ip: &net.IPAddr{IP: net.IP(b[:])}, owners: map[string]wish{}}
			// Not all at once.
			t.next = now.Add(time.Duration(binary.BigEndian.Uint32(b[:])*2654435761%500) * time.Millisecond)
			p.targets[a] = t
		}
		t.owners[owner] = wish{min(max(every, MinEvery), MaxEvery), now}
	}
	for a, t := range p.targets {
		if len(want) == 0 || now.Sub(t.owners[owner].seen) > keep {
			delete(t.owners, owner)
		}
		if len(t.owners) == 0 {
			delete(p.targets, a)
			continue
		}
		t.every = MaxEvery
		for _, w := range t.owners {
			t.every = min(t.every, w.every)
		}
	}
}

// Loss returns the loss of an address, false while there is none to tell.
func (p *Pinger) Loss(address string) (Loss, bool) {
	if p == nil {
		return Loss{}, false
	}
	a, err := netip.ParseAddr(address)
	if err != nil {
		return Loss{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.targets[a]
	if t == nil || !p.running {
		return Loss{}, false
	}
	now := p.now()
	var all, gone time.Duration
	n := 0
	for i := range t.probes {
		b := &t.probes[i]
		if b.st < answered || now.Sub(b.at) > Window {
			continue
		}
		n++
		all += b.every
		if b.st == lost {
			gone += b.every
		}
	}
	if n < minResults {
		return Loss{}, false
	}
	return Loss{Fraction: float64(gone) / float64(all), Clean: now.Sub(t.lastLost) > CleanAfter && now.Sub(t.since) > CleanAfter}, true
}

// Run sends and receives until ctx ends. A socket that cannot be opened, or
// broke, is tried again every minute.
func (p *Pinger) Run(ctx context.Context) {
	said := false
	for ctx.Err() == nil {
		c, err := p.listen()
		if err == nil {
			said = false
			p.serve(ctx, c)
		} else if !said {
			said = true
			p.Logger.Warn("dense pings are off, loss is read from the 2 s probes", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Minute):
		}
	}
}

func (p *Pinger) serve(ctx context.Context, c conn) {
	ctx, cancel := context.WithCancel(ctx)
	p.mu.Lock()
	p.running = true
	p.mu.Unlock()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		b := make([]byte, 1500)
		for {
			n, from, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			p.receive(b[:n], from)
		}
	}()
	defer func() {
		cancel()
		_ = c.Close()
		wg.Wait()
		p.mu.Lock()
		p.running = false
		p.mu.Unlock()
	}()
	tk := time.NewTicker(tick)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			p.send(c)
		}
	}
}

const size = 8 + 8 + 4

func (p *Pinger) send(c conn) {
	now := p.now()
	type out struct {
		ip *net.IPAddr
		b  [size]byte
	}
	var due []out
	p.mu.Lock()
	for _, t := range p.targets {
		t.expire(now)
		if now.Before(t.next) {
			continue
		}
		every := t.every
		if t.row >= quietAfter {
			every = max(every, quietEvery)
		}
		if t.since.IsZero() {
			t.since = now
		}
		t.seq++
		if t.seq-t.open >= ring {
			t.open = t.seq - ring + 1
		}
		t.probes[t.seq%ring] = probe{at: now, every: every, st: waiting}
		// On from when it was due, unless the process was held up.
		t.next = t.next.Add(every)
		if t.next.Before(now) {
			t.next = now.Add(every)
		}
		o := out{ip: t.ip}
		o.b[0] = 8
		binary.BigEndian.PutUint16(o.b[4:], p.id)
		binary.BigEndian.PutUint16(o.b[6:], t.seq)
		copy(o.b[8:], p.magic[:])
		a := t.addr.As4()
		copy(o.b[16:], a[:])
		binary.BigEndian.PutUint16(o.b[2:], checksum(o.b[:]))
		due = append(due, o)
	}
	p.mu.Unlock()
	for i := range due {
		// A ping the system refuses (no route, no neighbour) got no answer
		// either: it runs into its timeout like any other.
		_, _ = c.WriteTo(due[i].b[:], due[i].ip)
	}
}

func (p *Pinger) receive(b []byte, from net.Addr) {
	if len(b) != size || b[0] != 0 || binary.BigEndian.Uint16(b[4:]) != p.id || [8]byte(b[8:16]) != p.magic {
		return
	}
	a := netip.AddrFrom4([4]byte(b[16:20]))
	ip, ok := from.(*net.IPAddr)
	if !ok {
		return
	}
	if src, ok := netip.AddrFromSlice(ip.IP); !ok || src.Unmap() != a {
		return
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.targets[a]
	if t == nil {
		return
	}
	seq := binary.BigEndian.Uint16(b[6:])
	q := &t.probes[seq%ring]
	if t.seq-seq >= ring || q.st != waiting || now.Sub(q.at) > timeout {
		return
	}
	q.st = answered
	t.seconds += q.every.Seconds()
	if t.row >= quietAfter {
		t.next = now
	}
	t.row = 0
}

// expire marks the pings nobody answered in time.
func (t *target) expire(now time.Time) {
	for ; t.open != t.seq+1; t.open++ {
		q := &t.probes[t.open%ring]
		if q.st == waiting {
			if now.Sub(q.at) <= timeout {
				return
			}
			q.st = lost
			t.seconds += q.every.Seconds()
			t.lostSeconds += q.every.Seconds()
			t.lastLost = q.at
			t.row++
		}
	}
}

func checksum(b []byte) uint16 {
	var s uint32
	for i := 0; i+1 < len(b); i += 2 {
		s += uint32(b[i])<<8 | uint32(b[i+1])
	}
	for s>>16 > 0 {
		s = s&0xffff + s>>16
	}
	return ^uint16(s)
}

// The totals Prometheus keeps, so the charts have the loss of any time.
const (
	MetricSeconds     = "monitor_ping_seconds_total"
	MetricLostSeconds = "monitor_ping_lost_seconds_total"
	// JobName of the scrape.
	JobName = "monitor-ping"
)

// ServeHTTP writes the totals of every target in the Prometheus text format.
func (p *Pinger) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	p.write(w)
}

func (p *Pinger) write(w io.Writer) {
	type row struct {
		addr      netip.Addr
		all, lost float64
	}
	p.mu.Lock()
	rows := make([]row, 0, len(p.targets))
	if p.running {
		for a, t := range p.targets {
			if t.seconds > 0 {
				rows = append(rows, row{a, t.seconds, t.lostSeconds})
			}
		}
	}
	p.mu.Unlock()
	sort.Slice(rows, func(i, j int) bool { return rows[i].addr.Less(rows[j].addr) })
	fmt.Fprintf(w, "# HELP %s Time covered by the dense pings to a target.\n# TYPE %[1]s counter\n", MetricSeconds)
	for _, r := range rows {
		fmt.Fprintf(w, "%s{target_ip=%q} %g\n", MetricSeconds, r.addr, r.all)
	}
	fmt.Fprintf(w, "# HELP %s The part of it whose pings were lost.\n# TYPE %[1]s counter\n", MetricLostSeconds)
	for _, r := range rows {
		fmt.Fprintf(w, "%s{target_ip=%q} %g\n", MetricLostSeconds, r.addr, r.lost)
	}
}
