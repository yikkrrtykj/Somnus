package snmp

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strings"
	"sync"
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
	physTable := true
	t := walkColumnRows(ctx, s, maxRows, oidIPNetToPhysicalPhysAddress, oidIPNetToPhysicalType)
	var entries []ARPEntry
	bad := 0
	var sawIPv4, sawOther bool
	if t.status == SectionComplete {
		entries, bad, sawIPv4, sawOther = c.parseARPTbl(t, true, r)
	}
	if t.status == SectionEmpty || (t.status == SectionComplete && !sawIPv4 && sawOther) {
		physTable = false
		t = walkColumnRows(ctx, s, maxRows, oidIPNetToMediaPhysAddress, oidIPNetToMediaType)
		entries, bad, _, _ = c.parseARPTbl(t, false, r)
	} else if t.status != SectionComplete && t.status != SectionEmpty {
		entries, bad, _, _ = c.parseARPTbl(t, physTable, r)
	}
	r.ARP = entries
	c.finish(r, CapARP, t.meta(), len(r.ARP), bad)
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
type ARPLimits struct {
	MaxDevices        int `json:"max_devices"`
	MaxPerDevice      int `json:"max_entries_per_device"`
	MaxPerWorkspace   int `json:"max_entries_per_workspace"`
	MaxEntries        int `json:"max_entries"`
	MaxDevicesPerWork int `json:"max_devices_per_workspace"`
}

// DefaultARPLimits returns bounded default capacities for ARPCache.
func DefaultARPLimits() ARPLimits {
	return ARPLimits{MaxDevices: 4000, MaxPerDevice: 16384, MaxPerWorkspace: 100000, MaxEntries: 250000, MaxDevicesPerWork: 2000}
}

// ARPCounters are cumulative ARP cache counters.
type ARPCounters struct {
	Late                int64 `json:"late"`
	Rejected            int64 `json:"devices_rejected"`
	AttributionDropped  int64 `json:"entries_dropped_attribution_change"`
	Unconfirmed         int64 `json:"unconfirmed_reads"`
	TruncatedDevice     int64 `json:"truncated_device_limit"`
	TruncatedWorkspace  int64 `json:"truncated_workspace_limit"`
	TruncatedGlobal     int64 `json:"truncated_global_limit"`
	Expired             int64 `json:"entries_expired"`
	DevicesExpired      int64 `json:"devices_expired"`
	PeakEntries         int64 `json:"peak_entries"`
	LookupMaxHeldMicros int64 `json:"lookup_max_lock_micros"`
}

// ARPStats summarises the ARP cache.
type ARPStats struct {
	Devices     int            `json:"devices"`
	Entries     int            `json:"entries"`
	Truncated   int            `json:"truncated_devices"`
	Unconfirmed int            `json:"unconfirmed_devices"`
	Limits      ARPLimits      `json:"limits"`
	Workspaces  map[string]int `json:"entries_per_workspace"`
	Counters    ARPCounters    `json:"counters"`
}

type arpKey struct {
	ip      string
	ifIndex int
}

type arpSeen struct {
	mac  string
	seen time.Time
}

type arpDevice struct {
	ws, address string
	attr        FDBAttribution
	readAt      time.Time
	complete    bool
	truncated   bool
	entries     map[arpKey]arpSeen
}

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
}

// ARPCache is the bounded, workspace-isolated, memory-only SNMP ARP cache.
type ARPCache struct {
	mu     sync.Mutex
	limits ARPLimits
	maxAge time.Duration
	devs   map[string]*arpDevice
	perWS  map[string]int
	total  int
	stats  ARPCounters
}

// NewARPCache constructs a bounded ARPCache.
func NewARPCache(limits ARPLimits, maxAge time.Duration) *ARPCache {
	if limits.MaxDevices <= 0 {
		limits = DefaultARPLimits()
	}
	if maxAge <= 0 {
		maxAge = 15 * time.Minute
	}
	return &ARPCache{
		limits: limits, maxAge: maxAge, devs: map[string]*arpDevice{},
		perWS: map[string]int{},
	}
}

// countEntry counts a stored entry. The cache keeps no per-IP or per-MAC
// index: production reads whole Workspace snapshots, and maintaining two
// nested indexes made a 50,000-entry refresh about four times slower and
// held most of the cache's memory.
func (c *ARPCache) countEntry(d *arpDevice) {
	c.perWS[d.ws]++
	c.total++
	if int64(c.total) > c.stats.PeakEntries {
		c.stats.PeakEntries = int64(c.total)
	}
}

func (c *ARPCache) removeEntry(d *arpDevice, k arpKey) {
	if _, ok := d.entries[k]; !ok {
		return
	}
	delete(d.entries, k)
	if c.perWS[d.ws]--; c.perWS[d.ws] <= 0 {
		delete(c.perWS, d.ws)
	}
	c.total--
}

// clear removes every entry of d: the counts removeEntry keeps, adjusted
// once (the cache keeps no index to update per entry).
func (c *ARPCache) clear(d *arpDevice) int {
	n := len(d.entries)
	if n == 0 {
		return 0
	}
	clear(d.entries)
	if c.perWS[d.ws] -= n; c.perWS[d.ws] <= 0 {
		delete(c.perWS, d.ws)
	}
	c.total -= n
	return n
}

func (c *ARPCache) dropDevice(key string, d *arpDevice) {
	c.clear(d)
	delete(c.devs, key)
}

func (c *ARPCache) workspaceShare(ws string) int {
	seen := map[string]bool{ws: true}
	for _, d := range c.devs {
		seen[d.ws] = true
	}
	return min(c.limits.MaxPerWorkspace, c.limits.MaxEntries/len(seen))
}

func (c *ARPCache) wsDevices(ws string) int {
	n := 0
	for _, d := range c.devs {
		if d.ws == ws {
			n++
		}
	}
	return n
}

// Update applies one read of an agent's ARP table taken at readAt.
func (c *ARPCache) Update(ws, address string, attr FDBAttribution, readAt time.Time, entries []ARPEntry, complete bool) UpdateResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !attr.Confirmed {
		attr = FDBAttribution{Epoch: attr.Epoch}
		c.stats.Unconfirmed++
	}
	key := devKey(ws, address)
	d, ok := c.devs[key]
	if !ok {
		if len(c.devs) >= c.limits.MaxDevices || c.wsDevices(ws) >= c.limits.MaxDevicesPerWork {
			c.stats.Rejected++
			return UpdateResult{Rejected: true}
		}
		d = &arpDevice{ws: ws, address: address, entries: map[arpKey]arpSeen{}}
		c.devs[key] = d
	}
	if !readAt.After(d.readAt) {
		c.stats.Late++
		return UpdateResult{Late: true, Entries: len(d.entries)}
	}
	res := UpdateResult{Applied: true}
	// replaced: the record was emptied, so every entry left was seen by
	// this read and none can be expired below.
	replaced := true
	switch {
	case !d.attr.same(attr) && len(d.entries) > 0:
		res.Discarded = c.clear(d)
		c.stats.AttributionDropped += int64(res.Discarded)
		d.truncated = false
		d.complete = complete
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
		v := arpSeen{mac: mac, seen: readAt}
		if old, exists := d.entries[k]; exists {
			if old.mac != v.mac {
				c.removeEntry(d, k)
			} else {
				d.entries[k] = v
				continue
			}
		}
		switch {
		case len(d.entries) >= c.limits.MaxPerDevice:
			c.stats.TruncatedDevice++
		case c.perWS[ws] >= wsCap:
			c.stats.TruncatedWorkspace++
		case c.total >= c.limits.MaxEntries:
			c.stats.TruncatedGlobal++
		default:
			d.entries[k] = v
			c.countEntry(d)
			continue
		}
		d.truncated = true
		d.complete = false
	}
	if !replaced || c.maxAge < 0 {
		for k, v := range d.entries {
			if readAt.Sub(v.seen) > c.maxAge {
				c.removeEntry(d, k)
				c.stats.Expired++
			}
		}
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
		ObservedAt: v.seen, Age: now.Sub(v.seen), Truncated: d.truncated, Incomplete: !d.complete || d.truncated,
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
	if us := time.Since(held).Microseconds(); us > c.stats.LookupMaxHeldMicros {
		c.stats.LookupMaxHeldMicros = us
	}
	c.mu.Unlock()
	if len(out) == 0 {
		return nil // as before: nothing fresh is nil, not empty
	}
	sortARPLocations(out)
	return out
}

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
	if us := time.Since(held).Microseconds(); us > c.stats.LookupMaxHeldMicros {
		c.stats.LookupMaxHeldMicros = us
	}
	c.mu.Unlock()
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

// Expire drops entries older than maxAge and empty stale devices.
func (c *ARPCache) Expire(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, d := range c.devs {
		for k, v := range d.entries {
			if now.Sub(v.seen) > c.maxAge {
				c.removeEntry(d, k)
				c.stats.Expired++
			}
		}
		if len(d.entries) == 0 && now.Sub(d.readAt) > c.maxAge {
			delete(c.devs, key)
			c.stats.DevicesExpired++
		}
	}
}

// Forget drops one device's ARP entries.
func (c *ARPCache) Forget(ws, address string) {
	c.mu.Lock()
	if d, ok := c.devs[devKey(ws, address)]; ok {
		c.dropDevice(devKey(ws, address), d)
	}
	c.mu.Unlock()
}

// ForgetWorkspace drops every ARP entry belonging to ws.
func (c *ARPCache) ForgetWorkspace(ws string) {
	c.mu.Lock()
	for k, d := range c.devs {
		if d.ws == ws {
			c.dropDevice(k, d)
		}
	}
	c.mu.Unlock()
}

// Stats returns cache occupancy and counters.
func (c *ARPCache) Stats() ARPStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := ARPStats{Devices: len(c.devs), Entries: c.total, Limits: c.limits, Counters: c.stats, Workspaces: map[string]int{}}
	for ws, n := range c.perWS {
		s.Workspaces[ws] = n
	}
	for _, d := range c.devs {
		if d.truncated {
			s.Truncated++
		}
		if !d.attr.Confirmed {
			s.Unconfirmed++
		}
	}
	return s
}
