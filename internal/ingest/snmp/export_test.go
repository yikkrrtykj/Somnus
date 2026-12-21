package snmp

import (
	"net/netip"
	"time"
)

// Lookups by IP or MAC are only used by tests: production reads whole
// Workspace snapshots (ARPCache.SnapshotWorkspace).

// LookupByIP returns every fresh ARP entry for ipv4 in ws.
func (c *ARPCache) LookupByIP(ws, ip string, now time.Time) []ARPLocation {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is4() {
		return nil
	}
	ip = a.String()
	return c.find(ws, now, func(k arpKey, _ arpSeen) bool { return k.ip == ip })
}

// LookupByMAC returns every fresh ARP entry matching mac in ws.
func (c *ARPCache) LookupByMAC(ws, mac string, now time.Time) []ARPLocation {
	mac = normMAC(mac)
	if mac == "" {
		return nil
	}
	return c.find(ws, now, func(_ arpKey, v arpSeen) bool { return v.mac == mac })
}

// find scans ws's fresh entries (lookups are rare; snapshots are the
// production path).
func (c *ARPCache) find(ws string, now time.Time, match func(arpKey, arpSeen) bool) []ARPLocation {
	c.mu.Lock()
	held := time.Now()
	var out []ARPLocation
	for _, d := range c.devs {
		if d.ws != ws {
			continue
		}
		for k, v := range d.entries {
			if now.Sub(v.seen) > c.maxAge || !match(k, v) {
				continue
			}
			out = append(out, c.buildLoc(d, k, v, now))
		}
	}
	c.noteHeld(held)
	c.mu.Unlock()
	sortARPLocations(out)
	return out
}
