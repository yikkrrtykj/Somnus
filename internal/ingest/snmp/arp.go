package snmp

import (
	"cmp"
	"context"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

// DefaultMaxARPRows bounds one ARP table SNMP walk when Collector.MaxARPRows is unset.
const DefaultMaxARPRows = 16384

// ARPEntry is one validated IPv4 ARP entry read from an L3 agent.
type ARPEntry struct {
	IP      string `json:"ip"`
	MAC     string `json:"mac"`
	IfIndex int    `json:"if_index"`
	Type    int    `json:"type,omitempty"`
	Source  string `json:"source,omitempty"`
}

func (c Collector) arp(ctx context.Context, s *Session, r *Report) {
	maxRows := c.MaxARPRows
	if maxRows <= 0 {
		maxRows = DefaultMaxARPRows
	}
	physTable := !held(c.Memo.noPhysicalARP, r.SystemAt, memoHold)
	if svis := c.Memo.svisOf(c.ARPVLANs); len(svis) > 0 {
		t := c.arpOf(ctx, s, maxRows, physTable, svis)
		if entries, bad, _, _ := c.parseARPTbl(t, physTable, r); len(entries) > 0 || t.err != nil {
			r.ARP, r.ARPInterfaces = entries, svis
			finish(r, CapARP, t.meta(), len(r.ARP), bad)
			return
		}
		r.ARPInvalid = 0
	}
	t := columns{status: SectionEmpty}
	if physTable {
		t = walkColumnRows(ctx, s, maxRows, oidIPNetToPhysicalPhysAddress, oidIPNetToPhysicalType)
	}
	var entries []ARPEntry
	bad := 0
	var sawIPv4, sawOther bool
	if t.status == SectionComplete {
		entries, bad, sawIPv4, sawOther = c.parseARPTbl(t, true, r)
	}
	if t.status == SectionEmpty || (t.status == SectionComplete && !sawIPv4 && sawOther) {
		asked := physTable
		physTable = false
		t = walkColumnRows(ctx, s, maxRows, oidIPNetToMediaPhysAddress, oidIPNetToMediaType)
		entries, bad, _, _ = c.parseARPTbl(t, false, r)
		if asked && t.status == SectionComplete && len(entries) > 0 {
			c.Memo.noPhysicalARP = r.SystemAt
		}
	} else if t.status != SectionComplete && t.status != SectionEmpty {
		entries, bad, _, _ = c.parseARPTbl(t, physTable, r)
	}
	r.ARP = entries
	finish(r, CapARP, t.meta(), len(r.ARP), bad)
}

// arpOf reads the part of the ARP table that belongs to the interfaces: the
// index of both tables begins with the interface.
func (c Collector) arpOf(ctx context.Context, s *Session, maxRows int, physTable bool, interfaces []int) columns {
	cols, version := []OID{oidIPNetToMediaPhysAddress, oidIPNetToMediaType}, []uint32(nil)
	if physTable {
		cols, version = []OID{oidIPNetToPhysicalPhysAddress, oidIPNetToPhysicalType}, []uint32{1} // ipv4(1)
	}
	out := columns{cols: cols, data: make([][]Varbind, len(cols)), status: SectionEmpty}
	for _, i := range interfaces { // in order, as each expects the rows
		of := make([]OID, len(cols))
		for n, col := range cols {
			of[n] = append(append(slices.Clone(col), uint32(i)), version...)
		}
		t := walkColumnRows(ctx, s, maxRows, of...)
		for n := range cols {
			out.data[n] = append(out.data[n], t.data[n]...)
		}
		out.count += t.count
		if out.status == SectionEmpty {
			out.status = t.status
		} else if t.status != SectionEmpty {
			out.status = worst(out.status, t.status)
		}
		if out.err = t.err; t.err != nil {
			break
		}
	}
	return out
}

// vlanInterface matches the name of the interface a layer 3 switch has in a
// VLAN: Vlan100, Vl100, Vlanif100, Vlan-interface100.
var vlanInterface = regexp.MustCompile(`(?i)^vl(?:an)?(?:if|-interface)?(\d{1,4})$`)

// svisOf are the interfaces the agent has in the VLANs, in order; nil when
// it has none in one of them, or its interfaces were not read yet.
func (m *Memo) svisOf(vlans []int) []int {
	var out []int
	for _, v := range vlans {
		i, ok := m.svis[v]
		if !ok {
			return nil
		}
		out = append(out, i)
	}
	slices.Sort(out)
	return out
}

func (c Collector) parseARPTbl(t columns, physTable bool, r *Report) (out []ARPEntry, bad int, sawIPv4, sawOther bool) {
	srcName := "ip_net_to_media"
	if physTable {
		srcName = "ip_net_to_physical"
	}
	t.each(func(o OID, row []Varbind, has []bool) {
		var ifIndex int
		var ip netip.Addr
		if physTable {
			if len(o) < 4 || o[0] == 0 {
				bad++
				return
			}
			if o[1] != 1 { // skip non-IPv4 (e.g. IPv6) cleanly
				sawOther = true
				return
			}
			sawIPv4 = true
			if o[2] != 4 || len(o) != 7 || o[3] > 255 || o[4] > 255 || o[5] > 255 || o[6] > 255 {
				bad++
				return
			}
			ifIndex = int(o[0])
			ip = netip.AddrFrom4([4]byte{byte(o[3]), byte(o[4]), byte(o[5]), byte(o[6])})
		} else {
			if len(o) != 5 || o[0] == 0 || o[1] > 255 || o[2] > 255 || o[3] > 255 || o[4] > 255 {
				bad++
				return
			}
			ifIndex = int(o[0])
			ip = netip.AddrFrom4([4]byte{byte(o[1]), byte(o[2]), byte(o[3]), byte(o[4])})
		}
		if ip.IsMulticast() || ip.IsUnspecified() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
			r.ARPInvalid++
			return
		}
		typ, okT := intOf(row[1])
		if okT && typ == 2 { // invalid(2)
			r.ARPInvalid++
			return
		}
		v, okV := row[0], has[0]
		mac := ""
		if okV && v.Kind == KindOctets {
			mac = normMAC(macText(v.Bytes))
		}
		if mac == "" || !usableMAC(mac) {
			r.ARPInvalid++
			return
		}
		out = append(out, ARPEntry{IP: ip.String(), MAC: mac, IfIndex: ifIndex, Type: typ, Source: srcName})
	})
	return out, bad, sawIPv4, sawOther
}

// ARPLimits bound the in-memory ARP cache.
type ARPLimits = CacheLimits

// DefaultARPLimits returns bounded default capacities for ARPCache.
func DefaultARPLimits() ARPLimits {
	return ARPLimits{MaxDevices: 4000, MaxPerDevice: 16384, MaxPerWorkspace: 100000, MaxEntries: 250000, MaxDevicesPerWork: 2000}
}

// ARPCounters are cumulative ARP cache counters.
type ARPCounters = CacheCounters

// ARPStats summarises the ARP cache.
type ARPStats = CacheStats[ARPCounters]

type arpKey struct {
	ip      string
	ifIndex int
}

type arpSeen struct {
	mac  string
	seen time.Time
	own  bool
}

func (v arpSeen) seenAt() time.Time { return v.seen }

type arpDevice = cacheDevice[arpKey, arpSeen]

// ARPLocation is one cached IPv4->MAC observation.
type ARPLocation struct {
	Address     string        `json:"address"`
	Attribution string        `json:"attribution"`
	DeviceID    string        `json:"device_id,omitempty"`
	BootEpoch   string        `json:"boot_epoch,omitempty"`
	IP          string        `json:"ip"`
	MAC         string        `json:"mac"`
	IfIndex     int           `json:"if_index"`
	ObservedAt  time.Time     `json:"observed_at"`
	Age         time.Duration `json:"age"`
	Truncated   bool          `json:"truncated,omitempty"`
	Incomplete  bool          `json:"incomplete,omitempty"`
	// Own: static(4) or local(5), the switch's own address rather than a
	// device it heard.
	Own bool `json:"own,omitempty"`
}

// ARPCache is the bounded, workspace-isolated, memory-only SNMP ARP cache.
// It keeps no per-IP or per-MAC index: production reads whole Workspace
// snapshots, and maintaining two nested indexes made a 50,000-entry
// refresh about four times slower and held most of the cache's memory.
type ARPCache struct {
	deviceCache[arpKey, arpSeen]
	stats ARPCounters
}

// NewARPCache constructs a bounded ARPCache.
func NewARPCache(limits ARPLimits, maxAge time.Duration) *ARPCache {
	if limits.MaxDevices <= 0 {
		limits = DefaultARPLimits()
	}
	if maxAge <= 0 {
		maxAge = 15 * time.Minute
	}
	c := &ARPCache{}
	c.deviceCache = newDeviceCache[arpKey, arpSeen](limits, maxAge, &c.stats)
	return c
}

// HasTable reports whether the whole ARP table of a known device is cached,
// so that a read of some of its interfaces can bring it up to date.
func (c *ARPCache) HasTable(ws, address string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.devs[devKey(ws, address)]
	return d != nil && d.complete && !d.truncated && d.attr.Confirmed
}

// Update applies one read of an agent's ARP table taken at readAt.
func (c *ARPCache) Update(ws, address string, attr FDBAttribution, readAt time.Time, entries []ARPEntry, complete bool) UpdateResult {
	return c.UpdateInterfaces(ws, address, attr, readAt, entries, complete, nil)
}

// UpdateInterfaces applies a read of the entries of some interfaces; those
// of the others stay as they are (HasTable). No interfaces: the whole table.
func (c *ARPCache) UpdateInterfaces(ws, address string, attr FDBAttribution, readAt time.Time, entries []ARPEntry, complete bool, interfaces []int) UpdateResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, attr, res, ok := c.begin(ws, address, attr, readAt)
	if !ok {
		return res
	}
	// replaced: the record was emptied, so every entry left was seen by
	// this read and none can be expired below.
	replaced := true
	switch {
	case !d.attr.same(attr) && len(d.entries) > 0:
		res.Discarded = c.clear(d)
		c.stats.AttributionDropped += int64(res.Discarded)
		d.truncated = false
		d.complete = complete && interfaces == nil
	case complete && attr.Confirmed && interfaces != nil:
		for k := range d.entries {
			if slices.Contains(interfaces, k.ifIndex) {
				c.removeEntry(d, k)
			}
		}
		replaced = false
	case complete || !attr.Confirmed:
		c.clear(d)
		d.truncated = false
		d.complete = complete
	default:
		d.complete = false
		replaced = false
	}
	d.attr, d.readAt = attr, readAt
	wsCap := c.workspaceShare(ws)
	for _, e := range entries {
		ip, err := netip.ParseAddr(e.IP)
		mac := normMAC(e.MAC)
		if err != nil || !ip.Is4() || ip.IsMulticast() || ip.IsUnspecified() || !usableMAC(mac) {
			continue
		}
		k := arpKey{ip: ipText(ip, e.IP), ifIndex: e.IfIndex}
		v := arpSeen{mac: mac, seen: readAt, own: e.Type == 4 || e.Type == 5}
		if old, exists := d.entries[k]; exists {
			if old.mac != v.mac {
				c.removeEntry(d, k)
			} else {
				d.entries[k] = v
				continue
			}
		}
		if c.admit(d, wsCap) {
			d.entries[k] = v
			c.countEntry(d)
		}
	}
	if !replaced || c.maxAge < 0 {
		c.expireEntries(d, readAt)
	}
	res.Truncated, res.Entries = d.truncated, len(d.entries)
	return res
}

// ipText is ip.String(), reusing text when it already is that form (the
// collector writes canonical IPv4 text), so a refresh does not allocate a
// key string per entry.
func ipText(ip netip.Addr, text string) string {
	var buf [64]byte
	if string(ip.AppendTo(buf[:0])) == text {
		return text
	}
	return ip.String()
}

func (c *ARPCache) buildLoc(d *arpDevice, k arpKey, v arpSeen, now time.Time) ARPLocation {
	loc := ARPLocation{
		Address: d.address, Attribution: FDBUnconfirmed, IP: k.ip, MAC: v.mac, IfIndex: k.ifIndex,
		ObservedAt: v.seen, Age: now.Sub(v.seen), Truncated: d.truncated, Incomplete: !d.complete || d.truncated, Own: v.own,
	}
	if d.attr.Confirmed {
		loc.Attribution, loc.DeviceID, loc.BootEpoch = FDBConfirmed, d.attr.DeviceID, d.attr.Epoch
	}
	return loc
}

// SnapshotWorkspace returns every fresh cached ARP entry for ws sorted deterministically.
func (c *ARPCache) SnapshotWorkspace(ws string, now time.Time) []ARPLocation {
	c.mu.Lock()
	held := time.Now()
	var out []ARPLocation
	// Sized once (the Workspace's entries, fresh or not): growing a slice
	// of 50,000 locations under the lock cost more than filling it.
	if n := c.perWS[ws]; n > 0 {
		out = make([]ARPLocation, 0, n)
	}
	for _, d := range c.devs {
		if d.ws != ws {
			continue
		}
		for k, v := range d.entries {
			if now.Sub(v.seen) > c.maxAge {
				continue
			}
			out = append(out, c.buildLoc(d, k, v, now))
		}
	}
	c.noteHeld(held)
	c.mu.Unlock()
	if len(out) == 0 {
		return nil // as before: nothing fresh is nil, not empty
	}
	sortARPLocations(out)
	return out
}

// sortARPLocations orders locations by IP, MAC, address and ifIndex. No
// two locations of a Workspace tie (a device holds one entry per IP and
// ifIndex), so the order is the same with any sort; slices.SortFunc avoids
// sort.Slice's reflective swaps of the large values.
func sortARPLocations(out []ARPLocation) {
	slices.SortFunc(out, func(a, b ARPLocation) int {
		if c := strings.Compare(a.IP, b.IP); c != 0 {
			return c
		}
		if c := strings.Compare(a.MAC, b.MAC); c != 0 {
			return c
		}
		if c := strings.Compare(a.Address, b.Address); c != 0 {
			return c
		}
		return cmp.Compare(a.IfIndex, b.IfIndex)
	})
}

// Stats returns cache occupancy and counters.
func (c *ARPCache) Stats() ARPStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return stats(&c.deviceCache, c.stats)
}
