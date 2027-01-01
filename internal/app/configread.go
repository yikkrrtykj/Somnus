package app

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// A switch says when somebody leaves its configuration mode. Its ports are
// read every five minutes, so a description just written (team 1-2) would
// take that long to become a seat: after such a log they are read at once.
// Without logs from the switch, and for what is not Cisco, the five minutes
// stay.
const (
	// configQuiet: several changes in a row are one. configWait bounds it.
	configQuiet = 5 * time.Second
	configWait  = 30 * time.Second
	// configEvery is the shortest time between two reads of one switch.
	configEvery = time.Minute
	// configKeep: by then the ordinary read was made.
	configKeep = 5 * time.Minute
)

func isConfigChange(text string) bool { return strings.Contains(text, "%SYS-5-CONFIG_I:") }

// configReads holds the switches whose ports are to be read soon.
type configReads struct {
	mu   sync.Mutex
	due  map[netip.Addr]configRead
	read map[netip.Addr]time.Time // the last one, for configEvery
}

type configRead struct{ first, at time.Time }

func (c *configReads) changed(addr netip.Addr, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.due == nil {
		c.due, c.read = map[netip.Addr]configRead{}, map[netip.Addr]time.Time{}
	}
	r, waiting := c.due[addr]
	if !waiting {
		r.first = now
	}
	r.at = now.Add(configQuiet)
	if last := r.first.Add(configWait); r.at.After(last) {
		r.at = last
	}
	if next := c.read[addr].Add(configEvery); r.at.Before(next) {
		r.at = next
	}
	c.due[addr] = r
}

// run brings the reads that are due forward. soon reports whether it could:
// while the switch is being read, it is asked again.
func (c *configReads) run(now time.Time, soon func(netip.Addr) bool) {
	c.mu.Lock()
	var due []netip.Addr
	for a, r := range c.due {
		if now.Sub(r.first) >= configKeep {
			delete(c.due, a)
		} else if !now.Before(r.at) {
			due = append(due, a)
		}
	}
	for a, at := range c.read {
		if now.Sub(at) >= configEvery {
			delete(c.read, a)
		}
	}
	c.mu.Unlock()
	for _, a := range due {
		if !soon(a) {
			continue
		}
		c.mu.Lock()
		delete(c.due, a)
		c.read[a] = now
		c.mu.Unlock()
	}
}
