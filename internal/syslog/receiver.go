package syslog

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sort"
	"sync"
	"time"
)

// MaxDatagram bounds one received message (longer datagrams are cut).
const MaxDatagram = 2048

// receiveBuffer is what the kernel is asked to hold until a datagram is read:
// all switches may log at the same moment. Linux gives at most
// net.core.rmem_max.
const receiveBuffer = 4 << 20

// Receiver reads syslog datagrams. Only sources Resolve maps to a
// Workspace are handed to Handle; the rest are counted and dropped.
type Receiver struct {
	// Resolve maps a source address to its Workspace (false: unknown).
	Resolve func(netip.Addr) (string, bool)
	// Handle receives every accepted message; it must not block.
	Handle func(ws string, src netip.Addr, f Frame, at time.Time)
	Now    func() time.Time

	mu      sync.Mutex
	stats   ReceiverStats
	unknown map[netip.Addr]time.Time
	conn    net.PacketConn
}

// ReceiverStats are the receiver's counters.
type ReceiverStats struct {
	Listening string `json:"listening,omitempty"`
	Error     string `json:"error,omitempty"`
	Received  int64  `json:"received"`
	Accepted  int64  `json:"accepted"`
	Unknown   int64  `json:"unknown_source"`
	// UnknownSources are the latest addresses not in the collection plan
	// (at most 16), so a device logging from another interface can be
	// found.
	UnknownSources []string `json:"unknown_sources,omitempty"`
}

// Stats returns a copy of the counters.
func (r *Receiver) Stats() ReceiverStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.stats
	type seen struct {
		addr netip.Addr
		at   time.Time
	}
	list := make([]seen, 0, len(r.unknown))
	for a, t := range r.unknown {
		list = append(list, seen{a, t})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].at.After(list[j].at) })
	s.UnknownSources = nil
	for _, x := range list {
		s.UnknownSources = append(s.UnknownSources, x.addr.String())
	}
	return s
}

// Listen binds addr (UDP). Errors are kept in the stats too.
func (r *Receiver) Listen(addr string) error {
	conn, err := net.ListenPacket("udp", addr)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.stats.Error = err.Error()
		return err
	}
	if c, ok := conn.(*net.UDPConn); ok {
		_ = c.SetReadBuffer(receiveBuffer) // without it as before
	}
	r.conn, r.stats.Listening, r.stats.Error = conn, conn.LocalAddr().String(), ""
	return nil
}

// Run reads until ctx ends (Listen first).
func (r *Receiver) Run(ctx context.Context) {
	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	if conn == nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer conn.Close()
	now := r.Now
	if now == nil {
		now = time.Now
	}
	buf := make([]byte, 64<<10)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok {
			continue
		}
		src, ok := netip.AddrFromSlice(ua.IP)
		if !ok {
			continue
		}
		r.accept(src.Unmap(), buf[:min(n, MaxDatagram)], now())
	}
}

func (r *Receiver) accept(src netip.Addr, b []byte, at time.Time) {
	ws, ok := r.Resolve(src)
	r.mu.Lock()
	r.stats.Received++
	if !ok {
		r.stats.Unknown++
		if r.unknown == nil {
			r.unknown = map[netip.Addr]time.Time{}
		}
		if _, seen := r.unknown[src]; !seen && len(r.unknown) >= 16 {
			var oldest netip.Addr
			var t time.Time
			for a, s := range r.unknown {
				if t.IsZero() || s.Before(t) {
					oldest, t = a, s
				}
			}
			delete(r.unknown, oldest)
		}
		r.unknown[src] = at
		r.mu.Unlock()
		return
	}
	r.stats.Accepted++
	r.mu.Unlock()
	r.Handle(ws, src, ParseFrame(b), at)
}
