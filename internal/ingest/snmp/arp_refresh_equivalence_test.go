package snmp

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
)

// originalARPUpdate is ARPCache.Update as it was before the bulk clear,
// the fast MAC and IP text paths and the skipped expiry scan (verbatim,
// with its per-entry clear): the reference the cache must stay identical
// to.
func originalARPUpdate(c *ARPCache, ws, address string, attr FDBAttribution, readAt time.Time, entries []ARPEntry, complete bool) UpdateResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	clearOne := func(d *arpDevice) int {
		n := len(d.entries)
		for k := range d.entries {
			c.removeEntry(d, k)
		}
		return n
	}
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
		c.addDevice(key, d)
	}
	if !readAt.After(d.readAt) {
		c.stats.Late++
		return UpdateResult{Late: true, Entries: len(d.entries)}
	}
	res := UpdateResult{Applied: true}
	switch {
	case !d.attr.same(attr) && len(d.entries) > 0:
		res.Discarded = clearOne(d)
		c.stats.AttributionDropped += int64(res.Discarded)
		d.truncated = false
		d.complete = complete
	case complete || !attr.Confirmed:
		clearOne(d)
		d.truncated = false
		d.complete = complete
	default:
		d.complete = false
	}
	d.attr, d.readAt = attr, readAt
	wsCap := c.workspaceShare(ws)
	for _, e := range entries {
		ip, err := netip.ParseAddr(e.IP)
		mac := identity.NormalizeMAC(e.MAC)
		if err != nil || !ip.Is4() || ip.IsMulticast() || ip.IsUnspecified() || !identity.UsableChassisMAC(mac) {
			continue
		}
		k := arpKey{ip: ip.String(), ifIndex: e.IfIndex}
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
	for k, v := range d.entries {
		if readAt.Sub(v.seen) > c.maxAge {
			c.removeEntry(d, k)
			c.stats.Expired++
		}
	}
	res.Truncated, res.Entries = d.truncated, len(d.entries)
	return res
}

func originalSortARPLocations(out []ARPLocation) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].IP != out[j].IP {
			return out[i].IP < out[j].IP
		}
		if out[i].MAC != out[j].MAC {
			return out[i].MAC < out[j].MAC
		}
		if out[i].Address != out[j].Address {
			return out[i].Address < out[j].Address
		}
		return out[i].IfIndex < out[j].IfIndex
	})
}

type arpState struct {
	Devs  map[string]arpDevState
	PerWS map[string]int
	Total int
	Stats ARPCounters
}

type arpDevState struct {
	WS, Address         string
	Attr                FDBAttribution
	ReadAt              time.Time
	Complete, Truncated bool
	Entries             map[arpKey]arpSeen
}

func snapshotARP(c *ARPCache) arpState {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := arpState{Devs: map[string]arpDevState{}, PerWS: map[string]int{}, Total: c.total, Stats: c.stats}
	for k, d := range c.devs {
		e := make(map[arpKey]arpSeen, len(d.entries))
		for ek, ev := range d.entries {
			e[ek] = ev
		}
		s.Devs[k] = arpDevState{WS: d.ws, Address: d.address, Attr: d.attr, ReadAt: d.readAt, Complete: d.complete, Truncated: d.truncated, Entries: e}
	}
	for ws, n := range c.perWS {
		s.PerWS[ws] = n
	}
	s.Stats.LookupMaxHeldMicros = 0 // wall-clock lock hold time, not state
	return s
}

// The ARP cache keeps exactly the records, totals, counters and results
// it kept before (bulk clear, fast MAC and IP text, no expiry scan of a
// replaced table) over random sequences of complete and partial reads
// with deletes, MAC changes, repeated rows, invalid and non-canonical
// rows, attribution changes, late reads, expiry and every bound.
func TestARPRefreshMatchesOriginal(t *testing.T) {
	type variant struct {
		name   string
		limits ARPLimits
		maxAge time.Duration
	}
	variants := []variant{
		{"roomy", ARPLimits{MaxDevices: 16, MaxPerDevice: 1000, MaxPerWorkspace: 1000, MaxEntries: 1000, MaxDevicesPerWork: 8}, 15 * time.Minute},
		{"device-bound", ARPLimits{MaxDevices: 16, MaxPerDevice: 20, MaxPerWorkspace: 1000, MaxEntries: 1000, MaxDevicesPerWork: 8}, 15 * time.Minute},
		{"workspace-bound", ARPLimits{MaxDevices: 16, MaxPerDevice: 40, MaxPerWorkspace: 45, MaxEntries: 1000, MaxDevicesPerWork: 8}, 15 * time.Minute},
		{"global-bound", ARPLimits{MaxDevices: 16, MaxPerDevice: 40, MaxPerWorkspace: 1000, MaxEntries: 60, MaxDevicesPerWork: 8}, 15 * time.Minute},
		{"device-count-bound", ARPLimits{MaxDevices: 3, MaxPerDevice: 30, MaxPerWorkspace: 60, MaxEntries: 90, MaxDevicesPerWork: 2}, 15 * time.Minute},
		{"short-age", ARPLimits{MaxDevices: 16, MaxPerDevice: 30, MaxPerWorkspace: 60, MaxEntries: 90, MaxDevicesPerWork: 8}, 3 * time.Minute},
	}
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for vi, vr := range variants {
		for seed := uint64(0); seed < 25; seed++ {
			r := rand.New(rand.NewPCG(seed, 100+uint64(vi)))
			got, want := NewARPCache(vr.limits, vr.maxAge), NewARPCache(vr.limits, vr.maxAge)
			wss := []string{"ws1", "ws2", "ws3"}
			addrs := []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}
			ips := []string{"10.1.0.1", "10.1.0.2", "10.1.0.3", "10.1.0.4", "10.1.0.5", "10.1.0.6", "10.1.0.7", "10.1.0.8", "10.1.1.9", "10.1.1.10",
				"10.1.1.11", "10.1.1.12", "192.168.0.1", "192.168.0.2", "172.16.0.1", "172.16.0.2", "224.0.0.1", "0.0.0.0", "010.1.0.1",
				"::ffff:10.1.0.1", "2001:db8::1", "not-an-ip", "10.1.0.1 ", "255.255.255.255"}
			macs := []string{"02:00:00:00:00:01", "02:00:00:00:00:02", "02:00:00:00:00:03", "02:00:00:00:00:04", "0200.0000.0005",
				"02-00-00-00-00-06", "02:00:00:00:00:0A", "01:00:5e:00:00:01", "ff:ff:ff:ff:ff:ff", "00:00:00:00:00:00", "zz", ""}
			now := map[string]time.Time{}
			for step := 0; step < 120; step++ {
				ws, addr := wss[r.IntN(len(wss))], addrs[r.IntN(len(addrs))]
				key := devKey(ws, addr)
				if now[key].IsZero() {
					now[key] = t0
				}
				switch op := r.IntN(40); {
				case op == 0:
					at := now[key].Add(time.Duration(r.IntN(20)) * time.Minute)
					got.Expire(at)
					want.Expire(at)
					continue
				case op == 1:
					got.Forget(ws, addr)
					want.Forget(ws, addr)
					continue
				case op == 2:
					got.ForgetWorkspace(ws)
					want.ForgetWorkspace(ws)
					continue
				}
				attr := FDBAttribution{DeviceID: "dev-" + addr, Epoch: "e1", Confirmed: true}
				switch r.IntN(12) {
				case 0:
					attr.DeviceID = "other-" + addr
				case 1:
					attr.Epoch = "e2"
				case 2:
					attr.Confirmed = false
				}
				at := now[key].Add(time.Duration(r.IntN(90)) * time.Second)
				switch r.IntN(10) {
				case 0:
					at = now[key].Add(-time.Second)
				case 1:
					at = now[key].Add(time.Duration(2+r.IntN(5)) * time.Minute)
				}
				if at.After(now[key]) {
					now[key] = at
				}
				n := r.IntN(50)
				rows := make([]ARPEntry, 0, n)
				for i := 0; i < n; i++ {
					rows = append(rows, ARPEntry{IP: ips[r.IntN(len(ips))], MAC: macs[r.IntN(len(macs))], IfIndex: 1 + r.IntN(3)})
					if r.IntN(8) == 0 {
						rows = append(rows, rows[r.IntN(len(rows))])
					}
				}
				complete := r.IntN(3) > 0
				gr := got.Update(ws, addr, attr, at, rows, complete)
				wr := originalARPUpdate(want, ws, addr, attr, at, rows, complete)
				if gr != wr {
					t.Fatalf("%s seed %d step %d: result %+v, original %+v", vr.name, seed, step, gr, wr)
				}
				if gs, wsn := snapshotARP(got), snapshotARP(want); !reflect.DeepEqual(gs, wsn) {
					t.Fatalf("%s seed %d step %d: state differs\n got %+v\nwant %+v", vr.name, seed, step, gs, wsn)
				}
				lookAt := at.Add(time.Duration(r.IntN(120)) * time.Second)
				g := got.SnapshotWorkspace(ws, lookAt)
				if w := want.SnapshotWorkspace(ws, lookAt); !reflect.DeepEqual(g, w) {
					t.Fatalf("%s seed %d step %d: snapshot %+v vs %+v", vr.name, seed, step, g, w)
				}
				// The order (and nil for nothing fresh) is the original one.
				ref := append([]ARPLocation(nil), g...)
				r.Shuffle(len(ref), func(i, j int) { ref[i], ref[j] = ref[j], ref[i] })
				originalSortARPLocations(ref)
				if (g == nil) != (len(g) == 0) || !reflect.DeepEqual(g, ref) {
					t.Fatalf("%s seed %d step %d: snapshot order %+v, original %+v", vr.name, seed, step, g, ref)
				}
				for _, ip := range ips[:4] {
					l := got.LookupByIP(ws, ip, lookAt)
					ref := append([]ARPLocation(nil), l...)
					originalSortARPLocations(ref)
					if (l == nil) != (len(l) == 0) || !reflect.DeepEqual(l, ref) {
						t.Fatalf("lookup order %+v", l)
					}
				}
			}
		}
	}
}

// ipText returns exactly ip.String(), reusing the text only when it is
// that form.
func TestIPTextIsAddrString(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 3))
	for i := 0; i < 100000; i++ {
		var s string
		switch r.IntN(4) {
		case 0:
			s = fmt.Sprintf("%d.%d.%d.%d", r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256))
		case 1:
			s = fmt.Sprintf("%03d.%d.%d.%d", r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256))
		case 2:
			s = fmt.Sprintf("::ffff:%d.%d.%d.%d", r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256))
		default:
			s = fmt.Sprintf("2001:DB8::%x", r.IntN(65536))
		}
		ip, err := netip.ParseAddr(s)
		if err != nil {
			continue
		}
		if got := ipText(ip, s); got != ip.String() {
			t.Fatalf("ipText(%q) = %q, String %q", s, got, ip.String())
		}
	}
}
