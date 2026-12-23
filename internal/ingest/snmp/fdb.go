package snmp

import (
	"sort"
	"time"
)

// FDBCache is the bounded, shared forwarding-table cache (B1-6, B1-R02).
// It is memory only: forwarding entries churn too fast for SQLite and are
// evidence for later projections (server attachment, player seats), not
// identity.
//
// Every record (one Workspace and management address) carries the
// attribution of the read that produced it: the device the database showed
// holding the address, the boot epoch the read continued, and whether that
// continuity was proven (Confirmed). Rules:
//   - A read with a different attribution (another device, another epoch,
//     or unconfirmed on either side) discards every earlier entry first:
//     entries are never inherited across physical devices, reboots or
//     unproven continuity.
//   - Only a confirmed read of the same device and epoch may merge into the
//     record (a partial read adds or refreshes, a complete read replaces).
//     An unconfirmed read always replaces the record and is served without
//     device or port.
//   - Every entry is bound to the stable port its ifIndex mapped to in the
//     read that saw it. A merge drops the earlier entries whose binding is
//     not the new read's mapping (module swap, ifIndex reuse, frozen or
//     restored mapping): an entry is never re-attributed to another
//     physical port by a later partial read.
//   - What the cache serves is what the last read proved. Whether that is
//     still current (identity decisions, port mappings or the Workspace
//     changed since) is checked by the caller against the database at
//     lookup time (collect.Engine.LookupFDBEvidence).
//
// Confidence: a confirmed read is tied to the device by system continuity
// only (same sysName and sysObjectID, sysUpTime continuing the accepted
// boot epoch of the verified device the database shows at the address).
// An FDB read does not read serials or ENTITY data, so it is not new
// physical identity evidence: a swap that keeps the name, model and an
// uptime consistent with the epoch is not seen until the next inventory
// run.
//   - A read not newer than the record is late and ignored.
//   - Entries are bounded per device, per Workspace and globally; a read
//     beyond a bound is truncated (counted), never evicting another
//     Workspace's entries.
type FDBCache struct {
	deviceCache[fdbKey, fdbSeen]
	// macs indexes records by Workspace and MAC: Lookup costs the hits,
	// not the cache size.
	macs  map[string]map[string]map[*fdbDevice]map[int]struct{} // ws -> mac -> record -> FDB ids of that MAC
	stats FDBCounters
}

// FDBLimits bound the cache.
type FDBLimits = CacheLimits

// DefaultFDBLimits: at most 500 000 entries in all (about 230 MB at the
// measured ~470 B per entry with the MAC index), 250 000 per Workspace
// (lowered to an equal share of the global bound when several Workspaces
// hold entries) and 50 000 per device, so the 2 000 × 50 000 per-device
// product is never a resource target.
func DefaultFDBLimits() FDBLimits {
	return FDBLimits{MaxDevices: 4000, MaxPerDevice: 50000, MaxPerWorkspace: 250000, MaxEntries: 500000, MaxDevicesPerWork: 2000}
}

// FDBAttribution is what the read is attributed to.
type FDBAttribution struct {
	DeviceID string
	Epoch    string
	// Confirmed: the database shows DeviceID holding the address with a
	// stable (verified) identity and the read continues its boot epoch and
	// system identity. Unconfirmed reads carry no device or ports.
	Confirmed bool
	// Ports maps ifIndex to the stable port current in Epoch (frozen or
	// ended mappings are absent).
	Ports map[int]string
}

func (a FDBAttribution) same(b FDBAttribution) bool {
	return a.Confirmed && b.Confirmed && a.DeviceID == b.DeviceID && a.Epoch == b.Epoch
}

type fdbKey struct {
	mac string
	fid int
}

type fdbSeen struct {
	ifIndex int
	port    string // stable port of ifIndex in the read that saw the entry ("" unmapped or unconfirmed)
	seen    time.Time
}

func (v fdbSeen) seenAt() time.Time { return v.seen }

type fdbDevice = cacheDevice[fdbKey, fdbSeen]

// NewFDBCache returns a cache with the given limits. Entries not seen
// within maxAge are ignored and pruned.
func NewFDBCache(limits FDBLimits, maxAge time.Duration) *FDBCache {
	c := &FDBCache{macs: map[string]map[string]map[*fdbDevice]map[int]struct{}{}}
	c.deviceCache = newDeviceCache[fdbKey, fdbSeen](limits, maxAge, &c.stats.CacheCounters)
	c.onRemove = c.unindex
	return c
}

// UpdateResult reports what an update did.
type UpdateResult struct {
	Applied   bool `json:"applied"`
	Late      bool `json:"late,omitempty"`
	Truncated bool `json:"truncated,omitempty"`
	Rejected  bool `json:"rejected,omitempty"` // device limit reached
	// Discarded counts earlier entries dropped because the attribution
	// changed (no inheritance).
	Discarded int `json:"discarded,omitempty"`
	Entries   int `json:"entries"`
}

// FDBCounters are cumulative cache counters (fixed names).
type FDBCounters struct {
	CacheCounters
	PortRemapDropped int64 `json:"entries_dropped_port_remap"`
}

func (c *FDBCache) addIndex(d *fdbDevice, k fdbKey, v fdbSeen) {
	byMAC := c.macs[d.ws]
	if byMAC == nil {
		byMAC = map[string]map[*fdbDevice]map[int]struct{}{}
		c.macs[d.ws] = byMAC
	}
	recs := byMAC[k.mac]
	if recs == nil {
		recs = map[*fdbDevice]map[int]struct{}{}
		byMAC[k.mac] = recs
	}
	// The index keeps one record's FDB ids of a MAC as a set, so removing
	// one is constant time even when thousands of entries share a MAC.
	fids := recs[d]
	if fids == nil {
		fids = map[int]struct{}{}
		recs[d] = fids
	}
	fids[k.fid] = struct{}{}
	d.perPort[v.ifIndex]++
	c.countEntry(d)
}

// unindex removes an entry just deleted from d from the port counts and
// the MAC index.
func (c *FDBCache) unindex(d *fdbDevice, k fdbKey, v fdbSeen) {
	if d.perPort[v.ifIndex]--; d.perPort[v.ifIndex] <= 0 {
		delete(d.perPort, v.ifIndex)
	}
	byMAC := c.macs[d.ws]
	if fids := byMAC[k.mac][d]; fids != nil {
		delete(fids, k.fid)
		if len(fids) == 0 {
			delete(byMAC[k.mac], d)
			if len(byMAC[k.mac]) == 0 {
				delete(byMAC, k.mac)
			}
		}
	}
	if len(byMAC) == 0 {
		delete(c.macs, d.ws)
	}
}

// Update applies one read of a switch's table taken at readAt.
func (c *FDBCache) Update(ws, address string, attr FDBAttribution, readAt time.Time, entries []FDBEntry, complete bool) UpdateResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, attr, res, ok := c.begin(ws, address, attr, readAt)
	if !ok {
		return res
	}
	if d.perPort == nil {
		d.perPort = map[int]int{}
	}
	wsCap := c.workspaceShare(ws)
	// replaced: the record was emptied, so every entry left was seen by
	// this read.
	replaced := true
	switch {
	case !d.attr.same(attr) && len(d.entries) > 0:
		res.Discarded = c.clear(d)
		c.stats.AttributionDropped += int64(res.Discarded)
		d.truncated = false
		d.complete = complete
	case complete && len(d.entries) > 0 && d.attr.same(attr) && c.refreshInPlace(d, attr, readAt, entries, wsCap):
		// The same result as the rebuild below, without emptying and
		// re-filling the record and the MAC index.
		d.attr, d.readAt = attr, readAt
		d.truncated, d.complete = false, true
		res.Entries = len(d.entries)
		return res
	case complete || !attr.Confirmed:
		c.clear(d)
		d.truncated = false
		d.complete = complete
	default:
		replaced = false
		// A partial merge in the same device and epoch: an earlier entry
		// stays only while its ifIndex still maps to the port it was
		// bound to.
		d.complete = false
		for k, v := range d.entries {
			if v.port != attr.Ports[v.ifIndex] {
				c.removeEntry(d, k)
				c.stats.PortRemapDropped++
			}
		}
	}
	d.attr, d.readAt = attr, readAt
	for _, e := range entries {
		mac := normMAC(e.MAC)
		if mac == "" {
			continue
		}
		k := fdbKey{mac, e.FDBID}
		v := fdbSeen{ifIndex: e.IfIndex, port: attr.Ports[e.IfIndex], seen: readAt}
		if old, exists := d.entries[k]; exists {
			if old.ifIndex != v.ifIndex || old.port != v.port {
				c.removeEntry(d, k)
			} else {
				d.entries[k] = v
				continue
			}
		}
		if c.admit(d, wsCap) {
			d.entries[k] = v
			c.addIndex(d, k, v)
		}
	}
	if !replaced || c.maxAge < 0 {
		c.expireEntries(d, readAt)
	}
	res.Truncated, res.Entries = d.truncated, len(d.entries)
	return res
}

type fdbFresh struct {
	k fdbKey
	v fdbSeen
}

// refreshInPlace applies a complete read of the device and epoch d already
// holds by updating d in place: entries the read saw again keep their
// place in the MAC index, only those it no longer shows are removed and
// only new ones are added. It is the rebuild (clear, then add every row in
// order) made cheap, and gives the same record, port counts, totals and
// index: the rebuild truncates only when the read's distinct entries
// exceed a bound, so in place is used only when they fit every bound. It
// reports false when they do not; the entries it updated are then still
// consistently counted, and the caller rebuilds (clearing them first).
func (c *FDBCache) refreshInPlace(d *fdbDevice, attr FDBAttribution, readAt time.Time, entries []FDBEntry, wsCap int) bool {
	// Every entry held was seen by an earlier read (seen <= d.readAt <
	// readAt); one this read saw is stamped readAt.
	matched := 0
	var fresh []fdbFresh
	var freshAt map[fdbKey]int
	for _, e := range entries {
		mac := normMAC(e.MAC)
		if mac == "" {
			continue
		}
		k := fdbKey{mac, e.FDBID}
		v := fdbSeen{ifIndex: e.IfIndex, port: attr.Ports[e.IfIndex], seen: readAt}
		if old, ok := d.entries[k]; ok {
			if old.seen.Before(readAt) {
				matched++
			}
			if old.ifIndex != v.ifIndex {
				if d.perPort[old.ifIndex]--; d.perPort[old.ifIndex] <= 0 {
					delete(d.perPort, old.ifIndex)
				}
				d.perPort[v.ifIndex]++
			}
			d.entries[k] = v
			continue
		}
		// A row repeated in the read: the last one wins, as in the rebuild.
		if i, ok := freshAt[k]; ok {
			fresh[i].v = v
			continue
		}
		if freshAt == nil {
			freshAt = map[fdbKey]int{}
		}
		freshAt[k] = len(fresh)
		fresh = append(fresh, fdbFresh{k, v})
	}
	n := matched + len(fresh)
	if n > c.limits.MaxPerDevice || c.perWS[d.ws]-len(d.entries)+n > wsCap || c.total-len(d.entries)+n > c.limits.MaxEntries {
		return false
	}
	// Remove before adding, so the total never passes what the rebuild
	// reaches (PeakEntries).
	if matched < len(d.entries) {
		for k, v := range d.entries {
			if v.seen.Before(readAt) {
				c.removeEntry(d, k)
			}
		}
	}
	for _, f := range fresh {
		d.entries[f.k] = f.v
		c.addIndex(d, f.k, f.v)
	}
	return true
}

// Attribution values of a location.
const (
	FDBConfirmed   = "confirmed"
	FDBUnconfirmed = "unconfirmed"
)

// FDBLocation is where a MAC was learned.
type FDBLocation struct {
	Address string `json:"address"`
	// Attribution: confirmed (DeviceID, BootEpoch and PortID are stable
	// identity) or unconfirmed (an independent observation of whatever
	// answered at Address: no device, no port).
	Attribution string `json:"attribution"`
	// Evidence is how a confirmed attribution was proven: always
	// "system_continuity" (see FDBCache: not physical identity evidence).
	Evidence  string `json:"evidence,omitempty"`
	DeviceID  string `json:"device_id,omitempty"`
	BootEpoch string `json:"boot_epoch,omitempty"`
	IfIndex   int    `json:"if_index"`
	// PortID is the stable port of IfIndex in BootEpoch; empty when the
	// mapping is frozen, ended or unknown (PortMapped false).
	PortID     string `json:"port_id,omitempty"`
	PortMapped bool   `json:"port_mapped"`
	FDBID      int    `json:"fdb_id,omitempty"`
	// ObservedAt is the read that last saw the entry (collection time).
	ObservedAt time.Time     `json:"observed_at"`
	Age        time.Duration `json:"age"`
	// PortMACs is how many MACs the same port carries: one MAC on a port
	// is edge evidence, many is an uplink or shared segment. Callers
	// decide; the cache does not.
	PortMACs int `json:"port_macs"`
	// Truncated warns that the switch's table was cut at a bound.
	Truncated bool `json:"truncated,omitempty"`
	// Incomplete warns that the switch's FDB walk was partial or truncated
	// and cannot prove edge-port status or absence from another port.
	Incomplete bool `json:"incomplete,omitempty"`
	// Historical is set when a lookup-time check found the confirmed
	// attribution no longer current: the location is then served as
	// unconfirmed (identity changed) or without a port (mapping changed),
	// and what the read had proven is kept here as history only.
	Historical *FDBHistory `json:"historical,omitempty"`
}

// FDBHistory is a confirmed attribution that is no longer current.
type FDBHistory struct {
	Reason    string `json:"reason"`
	DeviceID  string `json:"device_id"`
	BootEpoch string `json:"boot_epoch"`
	PortID    string `json:"port_id,omitempty"`
}

// EvidenceContinuity is the evidence of a confirmed FDB attribution.
const EvidenceContinuity = "system_continuity"

// Lookup returns every fresh location of mac in the Workspace. It costs
// the number of hits (indexed), not the cache size.
func (c *FDBCache) Lookup(ws, mac string, now time.Time) []FDBLocation {
	mac = normMAC(mac)
	if mac == "" {
		return nil
	}
	c.mu.Lock()
	held := time.Now()
	var out []FDBLocation
	for d, fids := range c.macs[ws][mac] {
		for fid := range fids {
			k := fdbKey{mac, fid}
			v, ok := d.entries[k]
			if !ok || now.Sub(v.seen) > c.maxAge {
				continue
			}
			loc := FDBLocation{Address: d.address, Attribution: FDBUnconfirmed, IfIndex: v.ifIndex, FDBID: k.fid,
				ObservedAt: v.seen, Age: now.Sub(v.seen), PortMACs: d.perPort[v.ifIndex], Truncated: d.truncated,
				Incomplete: !d.complete || d.truncated}
			if d.attr.Confirmed {
				loc.Attribution, loc.Evidence, loc.DeviceID, loc.BootEpoch = FDBConfirmed, EvidenceContinuity, d.attr.DeviceID, d.attr.Epoch
				loc.PortID, loc.PortMapped = v.port, v.port != ""
			}
			out = append(out, loc)
		}
	}
	c.noteHeld(held)
	c.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Address != out[j].Address {
			return out[i].Address < out[j].Address
		}
		return out[i].FDBID < out[j].FDBID
	})
	return out
}

// MACsOnPorts adds to macs the fresh MACs learned on the given ports of
// the switch at address.
func (c *FDBCache) MACsOnPorts(ws, address string, ifIndexes map[int]bool, now time.Time, macs map[string]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.devs[devKey(ws, address)]
	if d == nil {
		return
	}
	for k, v := range d.entries {
		if ifIndexes[v.ifIndex] && now.Sub(v.seen) <= c.maxAge {
			macs[k.mac] = true
		}
	}
}

// FDBStats summarises the cache.
type FDBStats = CacheStats[FDBCounters]

// Stats returns the cache size.
func (c *FDBCache) Stats() FDBStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return stats(&c.deviceCache, c.stats)
}
