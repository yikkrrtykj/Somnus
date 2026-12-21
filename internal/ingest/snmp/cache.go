package snmp

import (
	"sync"
	"time"
)

// CacheLimits bound an FDB or ARP cache.
type CacheLimits struct {
	MaxDevices        int `json:"max_devices"`
	MaxPerDevice      int `json:"max_entries_per_device"`
	MaxPerWorkspace   int `json:"max_entries_per_workspace"`
	MaxEntries        int `json:"max_entries"`
	MaxDevicesPerWork int `json:"max_devices_per_workspace"`
}

// CacheCounters are the cumulative counters an FDB and an ARP cache share
// (fixed names).
type CacheCounters struct {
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

// CacheStats summarises an FDB or ARP cache.
type CacheStats[C any] struct {
	Devices     int            `json:"devices"`
	Entries     int            `json:"entries"`
	Truncated   int            `json:"truncated_devices"`
	Unconfirmed int            `json:"unconfirmed_devices"`
	Limits      CacheLimits    `json:"limits"`
	Workspaces  map[string]int `json:"entries_per_workspace"`
	Counters    C              `json:"counters"`
}

// The constraints are spelled out because a test helper in this package
// shadows comparable.
type cacheKey interface{ fdbKey | arpKey }

type cacheSeen interface {
	fdbSeen | arpSeen
	seenAt() time.Time
}

// cacheDevice is the record of one Workspace and management address: the
// attribution and time of the read that produced it and its entries.
type cacheDevice[K cacheKey, V cacheSeen] struct {
	ws, address string
	attr        FDBAttribution
	readAt      time.Time
	complete    bool
	truncated   bool
	entries     map[K]V
	perPort     map[int]int // FDB only: entries per ifIndex
}

// deviceCache is the bookkeeping FDBCache and ARPCache share: records by
// Workspace and address, entry counts per Workspace and in all, the device
// and entry bounds, expiry and the shared counters.
type deviceCache[K cacheKey, V cacheSeen] struct {
	mu     sync.Mutex
	limits CacheLimits
	maxAge time.Duration
	devs   map[string]*cacheDevice[K, V]
	wsDevs map[string]int // devices per Workspace
	perWS  map[string]int // entries per Workspace
	total  int
	cnt    *CacheCounters
	// onRemove, when set, is called for every entry removed (FDB keeps a
	// MAC index and port counts); without it a record is cleared in bulk.
	onRemove func(d *cacheDevice[K, V], k K, v V)
}

func newDeviceCache[K cacheKey, V cacheSeen](limits CacheLimits, maxAge time.Duration, cnt *CacheCounters) deviceCache[K, V] {
	return deviceCache[K, V]{limits: limits, maxAge: maxAge, devs: map[string]*cacheDevice[K, V]{},
		wsDevs: map[string]int{}, perWS: map[string]int{}, cnt: cnt}
}

func devKey(ws, address string) string { return ws + "|" + address }

// begin starts applying a read of ws/address taken at readAt: it drops a
// confirmed attribution's device and ports when the read is unconfirmed,
// creates the record within the device bounds and refuses a read not newer
// than the record. ok is false when the read is rejected or late (res
// says which).
func (c *deviceCache[K, V]) begin(ws, address string, attr FDBAttribution, readAt time.Time) (d *cacheDevice[K, V], _ FDBAttribution, res UpdateResult, ok bool) {
	if !attr.Confirmed {
		attr = FDBAttribution{Epoch: attr.Epoch}
		c.cnt.Unconfirmed++
	}
	key := devKey(ws, address)
	d, exists := c.devs[key]
	if !exists {
		if len(c.devs) >= c.limits.MaxDevices || c.wsDevices(ws) >= c.limits.MaxDevicesPerWork {
			c.cnt.Rejected++
			return nil, attr, UpdateResult{Rejected: true}, false
		}
		d = &cacheDevice[K, V]{ws: ws, address: address, entries: map[K]V{}}
		c.addDevice(key, d)
	}
	if !readAt.After(d.readAt) {
		// A read not newer than what is cached never rolls the table back.
		c.cnt.Late++
		return d, attr, UpdateResult{Late: true, Entries: len(d.entries)}, false
	}
	return d, attr, UpdateResult{Applied: true}, true
}

func (c *deviceCache[K, V]) addDevice(key string, d *cacheDevice[K, V]) {
	c.devs[key] = d
	c.wsDevs[d.ws]++
}

func (c *deviceCache[K, V]) deleteDevice(key string, d *cacheDevice[K, V]) {
	delete(c.devs, key)
	if c.wsDevs[d.ws]--; c.wsDevs[d.ws] <= 0 {
		delete(c.wsDevs, d.ws)
	}
}

func (c *deviceCache[K, V]) wsDevices(ws string) int { return c.wsDevs[ws] }

// workspaceShare is the most entries a Workspace may hold: the
// per-Workspace bound, lowered to an equal share of the global bound among
// the Workspaces holding devices (fairness: a Workspace over its share
// shrinks to it on its next complete read, so the global bound cannot
// starve a Workspace that arrives later).
func (c *deviceCache[K, V]) workspaceShare(ws string) int {
	n := len(c.wsDevs)
	if c.wsDevs[ws] == 0 {
		n++
	}
	return min(c.limits.MaxPerWorkspace, c.limits.MaxEntries/n)
}

// countEntry counts an entry just stored in d.
func (c *deviceCache[K, V]) countEntry(d *cacheDevice[K, V]) {
	c.perWS[d.ws]++
	c.total++
	if int64(c.total) > c.cnt.PeakEntries {
		c.cnt.PeakEntries = int64(c.total)
	}
}

func (c *deviceCache[K, V]) uncount(ws string, n int) {
	if c.perWS[ws] -= n; c.perWS[ws] <= 0 {
		delete(c.perWS, ws)
	}
	c.total -= n
}

func (c *deviceCache[K, V]) removeEntry(d *cacheDevice[K, V], k K) {
	v, ok := d.entries[k]
	if !ok {
		return
	}
	delete(d.entries, k)
	if c.onRemove != nil {
		c.onRemove(d, k, v)
	}
	c.uncount(d.ws, 1)
}

// clear removes every entry of d and returns how many there were.
func (c *deviceCache[K, V]) clear(d *cacheDevice[K, V]) int {
	n := len(d.entries)
	if c.onRemove != nil {
		for k := range d.entries {
			c.removeEntry(d, k)
		}
		return n
	}
	if n > 0 {
		clear(d.entries)
		c.uncount(d.ws, n)
	}
	return n
}

func (c *deviceCache[K, V]) dropDevice(key string, d *cacheDevice[K, V]) {
	c.clear(d)
	c.deleteDevice(key, d)
}

// admit reports whether a new entry fits d's device, Workspace (wsCap) and
// global bounds; when it does not, the bound is counted and d marked
// truncated.
func (c *deviceCache[K, V]) admit(d *cacheDevice[K, V], wsCap int) bool {
	switch {
	case len(d.entries) >= c.limits.MaxPerDevice:
		c.cnt.TruncatedDevice++
	case c.perWS[d.ws] >= wsCap:
		c.cnt.TruncatedWorkspace++
	case c.total >= c.limits.MaxEntries:
		c.cnt.TruncatedGlobal++
	default:
		return true
	}
	d.truncated = true
	d.complete = false
	return false
}

// expireEntries removes d's entries older than maxAge at now.
func (c *deviceCache[K, V]) expireEntries(d *cacheDevice[K, V], now time.Time) {
	for k, v := range d.entries {
		if now.Sub(v.seenAt()) > c.maxAge {
			c.removeEntry(d, k)
			c.cnt.Expired++
		}
	}
}

// noteHeld records how long a lookup held the lock since held.
func (c *deviceCache[K, V]) noteHeld(held time.Time) {
	if us := time.Since(held).Microseconds(); us > c.cnt.LookupMaxHeldMicros {
		c.cnt.LookupMaxHeldMicros = us
	}
}

// Expire drops entries not seen within maxAge and records left empty
// (memory is reclaimed even for switches that stopped answering).
func (c *deviceCache[K, V]) Expire(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, d := range c.devs {
		c.expireEntries(d, now)
		if len(d.entries) == 0 && now.Sub(d.readAt) > c.maxAge {
			c.deleteDevice(key, d)
			c.cnt.DevicesExpired++
		}
	}
}

// Forget drops one switch (removed from configuration).
func (c *deviceCache[K, V]) Forget(ws, address string) {
	c.mu.Lock()
	if d, ok := c.devs[devKey(ws, address)]; ok {
		c.dropDevice(devKey(ws, address), d)
	}
	c.mu.Unlock()
}

// ForgetWorkspace drops a Workspace's entries.
func (c *deviceCache[K, V]) ForgetWorkspace(ws string) {
	c.mu.Lock()
	for k, d := range c.devs {
		if d.ws == ws {
			c.dropDevice(k, d)
		}
	}
	c.mu.Unlock()
}

// stats returns the cache size with counters (the caller holds the lock).
func stats[C any, K cacheKey, V cacheSeen](c *deviceCache[K, V], counters C) CacheStats[C] {
	s := CacheStats[C]{Devices: len(c.devs), Entries: c.total, Limits: c.limits, Counters: counters, Workspaces: make(map[string]int, len(c.perWS))}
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
