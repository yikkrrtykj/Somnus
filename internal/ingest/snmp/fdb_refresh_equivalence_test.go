package snmp

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
)

// rebuildUpdate is FDBCache.Update as it was before complete reads were
// applied in place (verbatim, with identity.NormalizeMAC): the reference
// the cache must stay identical to.
func rebuildUpdate(c *FDBCache, ws, address string, attr FDBAttribution, readAt time.Time, entries []FDBEntry, complete bool) UpdateResult {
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
		d = &fdbDevice{ws: ws, address: address, entries: map[fdbKey]fdbSeen{}, perPort: map[int]int{}}
		c.addDevice(key, d)
	}
	if !readAt.After(d.readAt) {
		c.stats.Late++
		return UpdateResult{Late: true, Entries: len(d.entries)}
	}
	res := UpdateResult{Applied: true}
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
		for k, v := range d.entries {
			if v.port != attr.Ports[v.ifIndex] {
				c.removeEntry(d, k)
				c.stats.PortRemapDropped++
			}
		}
	}
	d.attr, d.readAt = attr, readAt
	wsCap := c.workspaceShare(ws)
	for _, e := range entries {
		mac := identity.NormalizeMAC(e.MAC)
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
		switch {
		case len(d.entries) >= c.limits.MaxPerDevice:
			c.stats.TruncatedDevice++
		case c.perWS[ws] >= wsCap:
			c.stats.TruncatedWorkspace++
		case c.total >= c.limits.MaxEntries:
			c.stats.TruncatedGlobal++
		default:
			d.entries[k] = v
			c.addIndex(d, k, v)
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

// fdbState is everything a cache holds, with records named by their key
// (the MAC index holds record pointers, which differ between caches).
type fdbState struct {
	Devs  map[string]fdbDevState
	Index map[string]map[string]map[string]map[int]struct{}
	PerWS map[string]int
	Total int
	Stats FDBCounters
}

type fdbDevState struct {
	WS, Address         string
	Attr                FDBAttribution
	ReadAt              time.Time
	Complete, Truncated bool
	Entries             map[fdbKey]fdbSeen
	PerPort             map[int]int
}

func snapshotFDB(c *FDBCache) fdbState {
	c.mu.Lock()
	defer c.mu.Unlock()
	name := map[*fdbDevice]string{}
	s := fdbState{Devs: map[string]fdbDevState{}, Index: map[string]map[string]map[string]map[int]struct{}{}, PerWS: map[string]int{}, Total: c.total, Stats: c.stats}
	for k, d := range c.devs {
		name[d] = k
		s.Devs[k] = fdbDevState{WS: d.ws, Address: d.address, Attr: d.attr, ReadAt: d.readAt, Complete: d.complete, Truncated: d.truncated,
			Entries: maps(d.entries), PerPort: maps(d.perPort)}
	}
	for ws, byMAC := range c.macs {
		s.Index[ws] = map[string]map[string]map[int]struct{}{}
		for mac, recs := range byMAC {
			s.Index[ws][mac] = map[string]map[int]struct{}{}
			for d, fids := range recs {
				n, ok := name[d]
				if !ok {
					n = "orphan:" + d.ws + "|" + d.address
				}
				s.Index[ws][mac][n] = maps(fids)
			}
		}
	}
	for ws, n := range c.perWS {
		s.PerWS[ws] = n
	}
	s.Stats.LookupMaxHeldMicros = 0 // wall-clock lock hold time, not state
	return s
}

func maps[K interface{ int | fdbKey }, V any](m map[K]V) map[K]V {
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// checkFDBConsistent verifies the counters the cache keeps beside its
// records: per-port counts, per-Workspace and global totals, and that the
// MAC index holds exactly the records' entries.
func checkFDBConsistent(t *testing.T, s fdbState) {
	t.Helper()
	perWS, total, indexed := map[string]int{}, 0, 0
	for k, d := range s.Devs {
		pp := map[int]int{}
		for key, v := range d.Entries {
			pp[v.ifIndex]++
			if _, ok := s.Index[d.WS][key.mac][k][key.fid]; !ok {
				t.Fatalf("%s: entry %v not indexed", k, key)
			}
		}
		if !reflect.DeepEqual(pp, d.PerPort) {
			t.Fatalf("%s: per-port %v, entries say %v", k, d.PerPort, pp)
		}
		if len(d.Entries) > 0 {
			perWS[d.WS] += len(d.Entries)
		}
		total += len(d.Entries)
	}
	for _, byMAC := range s.Index {
		for _, recs := range byMAC {
			for _, fids := range recs {
				indexed += len(fids)
			}
		}
	}
	if total != s.Total || indexed != total || !reflect.DeepEqual(perWS, s.PerWS) {
		t.Fatalf("totals: total %d indexed %d entries %d, per Workspace %v vs %v", s.Total, indexed, total, s.PerWS, perWS)
	}
}

// A complete read applied in place leaves the cache exactly as the
// rebuild did — records, per-port counts, totals, MAC index, counters and
// results — over random sequences of complete and partial reads with
// deletes, port moves, port remaps, repeated rows, attribution changes,
// late reads, expiry and truncation at every bound.
func TestFDBInPlaceRefreshMatchesRebuild(t *testing.T) {
	type variant struct {
		name   string
		limits FDBLimits
		maxAge time.Duration
	}
	variants := []variant{
		{"roomy", FDBLimits{MaxDevices: 16, MaxPerDevice: 1000, MaxPerWorkspace: 1000, MaxEntries: 1000, MaxDevicesPerWork: 8}, 15 * time.Minute},
		{"device-bound", FDBLimits{MaxDevices: 16, MaxPerDevice: 24, MaxPerWorkspace: 1000, MaxEntries: 1000, MaxDevicesPerWork: 8}, 15 * time.Minute},
		{"workspace-bound", FDBLimits{MaxDevices: 16, MaxPerDevice: 40, MaxPerWorkspace: 50, MaxEntries: 1000, MaxDevicesPerWork: 8}, 15 * time.Minute},
		{"global-bound", FDBLimits{MaxDevices: 16, MaxPerDevice: 40, MaxPerWorkspace: 1000, MaxEntries: 70, MaxDevicesPerWork: 8}, 15 * time.Minute},
		{"device-count-bound", FDBLimits{MaxDevices: 3, MaxPerDevice: 30, MaxPerWorkspace: 60, MaxEntries: 90, MaxDevicesPerWork: 2}, 15 * time.Minute},
		{"short-age", FDBLimits{MaxDevices: 16, MaxPerDevice: 30, MaxPerWorkspace: 60, MaxEntries: 90, MaxDevicesPerWork: 8}, 3 * time.Minute},
		{"negative-age", FDBLimits{MaxDevices: 16, MaxPerDevice: 30, MaxPerWorkspace: 60, MaxEntries: 90, MaxDevicesPerWork: 8}, -time.Second},
	}
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	inPlaceCandidates := 0
	for vi, vr := range variants {
		for seed := uint64(0); seed < 20; seed++ {
			r := rand.New(rand.NewPCG(seed, uint64(vi)))
			got, want := NewFDBCache(vr.limits, vr.maxAge), NewFDBCache(vr.limits, vr.maxAge)
			wss := []string{"ws1", "ws2", "ws3"}
			addrs := []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}
			macs := make([]string, 48)
			for i := range macs {
				macs[i] = fmt.Sprintf("02:00:00:00:%02x:%02x", i/7, i)
			}
			portsOf := func() map[int]string {
				// Port remaps: an ifIndex maps to one of two stable ports or
				// is unmapped (frozen or ended mapping).
				p := map[int]string{}
				for i := 1; i <= 6; i++ {
					switch r.IntN(6) {
					case 0:
					case 1:
						p[i] = fmt.Sprintf("q%d", i)
					default:
						p[i] = fmt.Sprintf("p%d", i)
					}
				}
				return p
			}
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
				attr.Ports = portsOf()
				if r.IntN(3) > 0 {
					attr.Ports = map[int]string{1: "p1", 2: "p2", 3: "p3", 4: "p4", 5: "p5", 6: "p6"}
				}
				// Mostly newer reads, sometimes late, sometimes far apart.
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
				n := r.IntN(45)
				rows := make([]FDBEntry, 0, n)
				for i := 0; i < n; i++ {
					m := macs[r.IntN(len(macs))]
					switch r.IntN(20) {
					case 0:
						m = "zz:not-a-mac"
					case 1:
						m = "0200.0000." + m[12:14] + m[15:17] // another notation of a MAC
					case 2:
						m = "02-00-00-00-" + m[12:14] + "-" + m[15:17]
					}
					rows = append(rows, FDBEntry{MAC: m, FDBID: 40 + r.IntN(2), IfIndex: 1 + r.IntN(6)})
					if r.IntN(8) == 0 && len(rows) > 0 {
						rows = append(rows, rows[r.IntN(len(rows))]) // repeated row
					}
				}
				complete := r.IntN(3) > 0
				before := snapshotFDB(got)
				if d := before.Devs[key]; complete && len(d.Entries) > 0 && d.Attr.Confirmed && attr.Confirmed &&
					d.Attr.DeviceID == attr.DeviceID && d.Attr.Epoch == attr.Epoch && at.After(d.ReadAt) {
					inPlaceCandidates++
				}
				gr := got.Update(ws, addr, attr, at, rows, complete)
				wr := rebuildUpdate(want, ws, addr, attr, at, rows, complete)
				if gr != wr {
					t.Fatalf("%s seed %d step %d: result %+v, rebuild %+v", vr.name, seed, step, gr, wr)
				}
				gs, wsn := snapshotFDB(got), snapshotFDB(want)
				if !reflect.DeepEqual(gs, wsn) {
					t.Fatalf("%s seed %d step %d: state differs from the rebuild\n got %+v\nwant %+v", vr.name, seed, step, gs.Stats, wsn.Stats)
				}
				checkFDBConsistent(t, gs)
				lookAt := at.Add(time.Duration(r.IntN(120)) * time.Second)
				for _, m := range macs[:8] {
					if g, w := got.Lookup(ws, m, lookAt), want.Lookup(ws, m, lookAt); !reflect.DeepEqual(g, w) {
						t.Fatalf("%s seed %d step %d: lookup %s %+v vs %+v", vr.name, seed, step, m, g, w)
					}
				}
			}
		}
	}
	if inPlaceCandidates < 1500 {
		t.Fatalf("only %d complete re-reads of the same device and epoch exercised", inPlaceCandidates)
	}
	t.Logf("%d complete re-reads of the same device and epoch compared", inPlaceCandidates)
}

// A complete re-read whose distinct entries exceed a bound keeps the
// rebuild's semantics: the table is cut in read order (the first rows
// win, also over entries the record already held), the record is marked
// truncated and incomplete, and the cut is counted.
func TestFDBCompleteRereadOverBoundKeepsReadOrder(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	attr := FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true, Ports: map[int]string{1: "p1", 2: "p2"}}
	mac := func(i int) string { return fmt.Sprintf("02:00:00:00:00:%02x", i) }
	row := func(i, port int) FDBEntry { return FDBEntry{MAC: mac(i), FDBID: 1, IfIndex: port} }

	t.Run("device bound", func(t *testing.T) {
		c := NewFDBCache(FDBLimits{MaxDevices: 4, MaxPerDevice: 5, MaxPerWorkspace: 100, MaxEntries: 100, MaxDevicesPerWork: 4}, 15*time.Minute)
		c.Update("ws", "a", attr, t0, []FDBEntry{row(1, 1), row(2, 1), row(3, 1), row(4, 1), row(5, 1)}, true)
		// Two new MACs first, then the five held ones (one moved port).
		r := c.Update("ws", "a", attr, t0.Add(time.Minute), []FDBEntry{row(6, 2), row(7, 2), row(1, 1), row(2, 2), row(3, 1), row(4, 1), row(5, 1)}, true)
		if !r.Applied || !r.Truncated || r.Entries != 5 {
			t.Fatalf("result %+v", r)
		}
		for i, want := range map[int]int{6: 1, 7: 1, 1: 1, 2: 1, 3: 1, 4: 0, 5: 0} {
			if got := len(c.Lookup("ws", mac(i), t0.Add(time.Minute))); got != want {
				t.Fatalf("mac %d: %d locations, want %d", i, got, want)
			}
		}
		loc := c.Lookup("ws", mac(2), t0.Add(time.Minute))[0]
		if loc.PortID != "p2" || loc.PortMACs != 3 || !loc.Truncated || !loc.Incomplete {
			t.Fatalf("moved entry %+v", loc)
		}
		if s := c.Stats(); s.Counters.TruncatedDevice != 2 || s.Entries != 5 || s.Truncated != 1 {
			t.Fatalf("stats %+v", s)
		}
		// Exactly at the bound (repeated rows count once): in place, not cut.
		r = c.Update("ws", "a", attr, t0.Add(2*time.Minute), []FDBEntry{row(5, 1), row(4, 1), row(3, 2), row(3, 2), row(9, 1), row(4, 1), row(8, 1)}, true)
		if !r.Applied || r.Truncated || r.Entries != 5 {
			t.Fatalf("at the bound: %+v", r)
		}
		if loc := c.Lookup("ws", mac(3), t0.Add(2*time.Minute)); len(loc) != 1 || loc[0].Truncated || loc[0].Incomplete || loc[0].PortID != "p2" {
			t.Fatalf("at the bound: %+v", loc)
		}
		if len(c.Lookup("ws", mac(6), t0.Add(2*time.Minute))) != 0 {
			t.Fatal("entry gone from a complete read kept")
		}
	})

	t.Run("workspace fair share", func(t *testing.T) {
		// Two Workspaces share 20 entries: each may hold 10.
		c := NewFDBCache(FDBLimits{MaxDevices: 4, MaxPerDevice: 100, MaxPerWorkspace: 100, MaxEntries: 20, MaxDevicesPerWork: 4}, 15*time.Minute)
		var rows []FDBEntry
		for i := 0; i < 11; i++ {
			rows = append(rows, row(i, 1))
		}
		c.Update("ws1", "a", attr, t0, rows[:10], true)
		c.Update("ws2", "b", FDBAttribution{DeviceID: "x", Epoch: "e1", Confirmed: true}, t0, rows[:4], true)
		r := c.Update("ws1", "a", attr, t0.Add(time.Minute), append([]FDBEntry{row(11, 2)}, rows...), true)
		if !r.Truncated || r.Entries != 10 {
			t.Fatalf("result %+v", r)
		}
		if got := c.Lookup("ws1", mac(11), t0.Add(time.Minute)); len(got) != 1 || got[0].PortID != "p2" {
			t.Fatalf("first row of the read not kept: %+v", got)
		}
		if got := c.Lookup("ws1", mac(9), t0.Add(time.Minute)); len(got) != 0 {
			t.Fatalf("row past the share kept: %+v", got)
		}
		if s := c.Stats(); s.Counters.TruncatedWorkspace != 2 || s.Workspaces["ws1"] != 10 || s.Workspaces["ws2"] != 4 {
			t.Fatalf("stats %+v", s)
		}
	})
}

// normMAC and usableMAC agree with identity.NormalizeMAC and
// identity.UsableChassisMAC for any text, and macText writes the
// canonical form.
func TestFastMACHelpersMatchIdentity(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	alphabet := "0123456789abcdefABCDEFgz:-. "
	samples := []string{"", "00:00:00:00:00:00", "ff:ff:ff:ff:ff:ff", "FF:FF:FF:FF:FF:FF", "01:00:5e:00:00:01", "0200.5e00.5301",
		"02:00:5E:00:53:01", "02:00:5e:00:53:0", "02:00:5e:00:53:011", "02-00-5e-00-53-01", " 02:00:5e:00:53:01", "02::00:5e:00:53:01"}
	for i := 0; i < 200000; i++ {
		var b []byte
		if r.IntN(2) == 0 {
			// Canonical-looking: 17 bytes with colons, sometimes perturbed.
			for j := 0; j < 17; j++ {
				if j%3 == 2 {
					b = append(b, ':')
				} else {
					b = append(b, "0123456789abcdef"[r.IntN(16)])
				}
			}
			if r.IntN(3) == 0 {
				b[r.IntN(17)] = alphabet[r.IntN(len(alphabet))]
			}
		} else {
			for j := r.IntN(20); j > 0; j-- {
				b = append(b, alphabet[r.IntN(len(alphabet))])
			}
		}
		samples = append(samples, string(b))
	}
	for _, s := range samples {
		n := identity.NormalizeMAC(s)
		if got := normMAC(s); got != n {
			t.Fatalf("normMAC(%q) = %q, NormalizeMAC %q", s, got, n)
		}
		if got, want := usableMAC(normMAC(s)), identity.UsableChassisMAC(n); got != want {
			t.Fatalf("usableMAC(%q) = %v, UsableChassisMAC %v", s, got, want)
		}
	}
	for i := 0; i < 100000; i++ {
		b := []byte{byte(r.IntN(256)), byte(r.IntN(256)), byte(r.IntN(256)), byte(r.IntN(256)), byte(r.IntN(256)), byte(r.IntN(256))}
		if i < 256 {
			b[0] = byte(i)
		}
		want := fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
		if got := macText(b); got != want || !canonicalMAC(got) {
			t.Fatalf("macText(%x) = %q, want %q", b, got, want)
		}
	}
	if macText([]byte{1, 2, 3}) != "" {
		t.Fatal("short MAC")
	}
}
