// Package routetrace finds the way the packets of this server take to a
// target, router by router, and compares it with the one that was marked as
// normal. It says from which router on the two differ; whose fault that is,
// nobody can read from it. somnus-probe (probe/README.md is the contract)
// sends the packets, here is what they mean and what is kept.
package routetrace

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Target is a configured target that can be traced.
type Target struct {
	// Key stays the same when the address of the target is changed.
	Key     string `json:"key"`
	Name    string `json:"name"`
	Group   string `json:"group"`
	Address string `json:"address"`
}

// Line is an Internet line the packets may leave by.
type Line struct {
	Name string `json:"name"`
	// Gateway is the router behind it, Address its own on the firewall.
	Gateway string `json:"gateway,omitempty"`
	Address string `json:"address,omitempty"`
}

// How the line of a run is known.
const (
	LineSeen    = "seen"    // its gateway is on the way
	LineOnly    = "only"    // there is no other
	LineUnknown = "unknown" // several, and none of their gateways answered
	LineInside  = "inside"  // the target is behind no line
	LineNone    = "none"    // no line is configured
)

// Hop is one router of the way, or the target at its end.
type Hop struct {
	N int `json:"n"`
	// Addresses that answered, the most frequent first; none: silence.
	Addresses []string `json:"addresses"`
	Sent      int      `json:"sent"`
	Answered  int      `json:"answered"`
	// RTTms is the median round trip.
	RTTms *float64 `json:"rtt_ms"`
	// Target: the target itself answered here.
	Target bool `json:"target,omitempty"`
	// Refused: who answered says that it goes no further.
	Refused bool `json:"refused,omitempty"`
}

// Run is one trace.
type Run struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Name      string    `json:"name"`
	Address   string    `json:"address"`
	Hops      []Hop     `json:"hops"`
	LineState string    `json:"line_state"`
	Line      *Line     `json:"line,omitempty"`
}

// end is the hop where the target answered, nil when it did not.
func (r Run) end() *Hop {
	for i := range r.Hops {
		if r.Hops[i].Target {
			return &r.Hops[i]
		}
	}
	return nil
}

const maxHops = 30

// parse reads the answer of somnus-probe: "HOP ADDRESS MILLISECONDS WHO" to a
// packet, "HOP - - -" to one without an answer. A line that cannot be read
// spoils it: half of a way would look like all of it.
func parse(r io.Reader) ([]Hop, error) {
	type seen struct {
		hop   Hop
		count map[string]int
		rtt   []float64
	}
	by := map[int]*seen{}
	last := 0
	s := bufio.NewScanner(r)
	for s.Scan() {
		bad := fmt.Errorf("cannot read %q", s.Text())
		w := strings.Fields(s.Text())
		if len(w) < 4 {
			return nil, bad
		}
		n, err := strconv.Atoi(w[0])
		if err != nil || n < 1 || n > maxHops {
			return nil, bad
		}
		h := by[n]
		if h == nil {
			h = &seen{hop: Hop{N: n, Addresses: []string{}}, count: map[string]int{}}
			by[n], last = h, max(last, n)
		}
		h.hop.Sent++
		if w[1] == "-" {
			continue
		}
		a, err := netip.ParseAddr(w[1])
		ms, err2 := strconv.ParseFloat(w[2], 64)
		if err != nil || err2 != nil || !a.Is4() || !(ms >= 0) {
			return nil, bad
		}
		h.hop.Answered++
		h.count[a.String()]++
		h.rtt = append(h.rtt, ms)
		switch w[3] {
		case "target":
			h.hop.Target = true
		case "refused":
			h.hop.Refused = true
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if last == 0 {
		return nil, fmt.Errorf("an empty answer")
	}
	out := make([]Hop, 0, last)
	for n := 1; n <= last; n++ {
		h := by[n]
		if h == nil {
			return nil, fmt.Errorf("hop %d is missing", n)
		}
		for a := range h.count {
			h.hop.Addresses = append(h.hop.Addresses, a)
		}
		slices.SortFunc(h.hop.Addresses, func(a, b string) int {
			return cmp.Or(cmp.Compare(h.count[b], h.count[a]), cmp.Compare(a, b))
		})
		h.hop.RTTms = median(h.rtt)
		out = append(out, h.hop)
	}
	return out, nil
}

func median(v []float64) *float64 {
	if len(v) == 0 {
		return nil
	}
	slices.Sort(v)
	m := v[len(v)/2]
	if len(v)%2 == 0 {
		m = (m + v[len(v)/2-1]) / 2
	}
	return &m
}

// lineOf tells by which line the packets of a run left: the one whose gateway
// is on the way.
func lineOf(lines []Line, address string, hops []Hop) (string, *Line) {
	for _, h := range hops {
		for _, l := range lines {
			if l.Gateway != "" && slices.Contains(h.Addresses, l.Gateway) {
				return LineSeen, &l
			}
		}
	}
	a, err := netip.ParseAddr(address)
	switch {
	case err == nil && (a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast()):
		return LineInside, nil
	case len(lines) == 0:
		return LineNone, nil
	case len(lines) == 1:
		return LineOnly, &lines[0]
	}
	return LineUnknown, nil
}

// Diff is what differs between the normal run and another.
type Diff struct {
	// Different are the hops where other routers answer, First the nearest of
	// them (0: none). Where several ways are open to the same place, one
	// router in common is enough to be the same.
	Different []int `json:"different"`
	First     int   `json:"first"`
	// Unseen is how many hops right before First were silent in one of the
	// runs: it may have begun at any of them.
	Unseen int `json:"unseen"`
	// Slower: the target answers clearly later. SlowerFrom is the hop from
	// which on all are later (0: not seen along the way).
	Slower     bool `json:"slower"`
	SlowerFrom int  `json:"slower_from"`
	// Moved: the target had another address, so the ways need not be alike.
	Moved bool `json:"moved"`
	// OtherLine: the packets left by another line.
	OtherLine bool `json:"other_line"`
}

// slower is how much later a target answers before it is called so: a few
// milliseconds come and go by themselves.
func slower(was, is float64) bool { return is-was > max(5, was/5) }

// Compare says what differs in run from the normal one.
func Compare(normal, run Run) Diff {
	d := Diff{Different: []int{}, Moved: normal.Address != run.Address,
		OtherLine: normal.LineState == LineSeen && run.LineState == LineSeen && normal.Line.Name != run.Line.Name}
	same := 0 // the last hop known to be the same
	both := min(len(normal.Hops), len(run.Hops))
	for i := range both {
		a, b := normal.Hops[i], run.Hops[i]
		switch {
		case a.Target != b.Target:
			// The end of one way only, whether or not the other answers there.
		case len(a.Addresses) == 0 || len(b.Addresses) == 0:
			continue
		case a.Target || slices.ContainsFunc(a.Addresses, func(x string) bool { return slices.Contains(b.Addresses, x) }):
			if d.First == 0 {
				same = a.N
			}
			continue
		}
		d.Different = append(d.Different, a.N)
		if d.First == 0 {
			d.First, d.Unseen = a.N, a.N-same-1
		}
	}
	was, is := normal.end(), run.end()
	if was == nil || is == nil || was.RTTms == nil || is.RTTms == nil || !slower(*was.RTTms, *is.RTTms) {
		return d
	}
	d.Slower = true
	more := *is.RTTms - *was.RTTms
	// From behind, as long as a hop is later by a good part of it. A router
	// that only answers late itself is followed by ones that do not.
	for i := both - 1; i >= 0; i-- {
		a, b := normal.Hops[i], run.Hops[i]
		if a.RTTms == nil || b.RTTms == nil || d.First > 0 && a.N >= d.First {
			continue
		}
		if *b.RTTms-*a.RTTms < more/2 {
			break
		}
		d.SlowerFrom = a.N
	}
	return d
}
