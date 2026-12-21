package snmp

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"
)

// fdbState is a device's entries plus the cache's derived counts and MAC
// index for it, compared between caches.
func fdbState(c *FDBCache, ws, address string) (map[fdbKey]fdbSeen, map[int]int, int, int, map[string]map[int]struct{}) {
	d := c.devs[devKey(ws, address)]
	idx := map[string]map[int]struct{}{}
	for mac, recs := range c.macs[ws] {
		if fids := recs[d]; fids != nil {
			idx[mac] = fids
		}
	}
	return d.entries, d.perPort, c.perWS[ws], c.total, idx
}

// A complete read of the same device and epoch that fits every bound is
// applied in place; the result must equal rebuilding the device from that
// table alone (entries, per-port counts, totals and the MAC index), across
// random sequences of reads with removals, moves between ports, remapped
// ports and duplicate rows.
func TestFDBInPlaceCompleteReadMatchesRebuild(t *testing.T) {
	limits := FDBLimits{MaxDevices: 10, MaxPerDevice: 400, MaxPerWorkspace: 1000, MaxEntries: 1000, MaxDevicesPerWork: 10}
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for seed := uint64(1); seed <= 30; seed++ {
		rng := rand.New(rand.NewPCG(seed, 3))
		attr := func() FDBAttribution {
			ports := map[int]string{}
			for i := 1; i <= 8; i++ {
				ports[i] = fmt.Sprintf("p%d-%d", i, rng.IntN(2)) // ports may remap between reads
			}
			return FDBAttribution{DeviceID: "d1", Epoch: "e", Confirmed: true, Ports: ports}
		}
		table := func() []FDBEntry {
			n := rng.IntN(300)
			out := make([]FDBEntry, 0, n+5)
			for i := 0; i < n; i++ {
				out = append(out, FDBEntry{MAC: fmt.Sprintf("02:00:00:00:%02x:%02x", rng.IntN(2), rng.IntN(200)), FDBID: rng.IntN(2), IfIndex: 1 + rng.IntN(8)})
			}
			for i := 0; i < 5 && n > 0; i++ { // duplicate rows: the last one wins
				out = append(out, out[rng.IntN(n)])
			}
			return out
		}
		live := NewFDBCache(limits, time.Hour)
		live.Update("ws", "192.0.2.9", FDBAttribution{DeviceID: "other", Epoch: "e", Confirmed: true}, t0, table(), true)
		for step := 0; step < 12; step++ {
			at, a, tb := t0.Add(time.Duration(step+1)*time.Minute), attr(), table()
			live.Update("ws", "192.0.2.1", a, at, tb, true)
			fresh := NewFDBCache(limits, time.Hour)
			fresh.Update("ws", "192.0.2.9", FDBAttribution{DeviceID: "other", Epoch: "e", Confirmed: true}, t0, nil, true)
			for k, v := range live.devs[devKey("ws", "192.0.2.9")].entries { // same neighbour load
				fresh.devs[devKey("ws", "192.0.2.9")].entries[k] = v
				fresh.addIndex(fresh.devs[devKey("ws", "192.0.2.9")], k, v)
			}
			fresh.Update("ws", "192.0.2.1", a, at, tb, true)
			ge, gp, gw, gt, gi := fdbState(live, "ws", "192.0.2.1")
			we, wp, ww, wt, wi := fdbState(fresh, "ws", "192.0.2.1")
			if !reflect.DeepEqual(ge, we) || !reflect.DeepEqual(gp, wp) || gw != ww || gt != wt || !reflect.DeepEqual(gi, wi) {
				t.Fatalf("seed %d step %d: in-place differs from rebuild: %d/%d entries, ws %d/%d, total %d/%d", seed, step, len(ge), len(we), gw, ww, gt, wt)
			}
		}
	}
}

// A complete read that does not fit a bound is rebuilt as before: the
// first entries of the table are kept, not the ones already cached.
func TestFDBOverLimitCompleteReadKeepsTableOrder(t *testing.T) {
	limits := FDBLimits{MaxDevices: 10, MaxPerDevice: 3, MaxPerWorkspace: 100, MaxEntries: 100, MaxDevicesPerWork: 10}
	c := NewFDBCache(limits, time.Hour)
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	attr := FDBAttribution{DeviceID: "d1", Epoch: "e", Confirmed: true}
	mac := func(i int) string { return fmt.Sprintf("02:00:00:00:00:%02x", i) }
	row := func(macs ...int) []FDBEntry {
		var out []FDBEntry
		for _, m := range macs {
			out = append(out, FDBEntry{MAC: mac(m), IfIndex: 1})
		}
		return out
	}
	c.Update("ws", "192.0.2.1", attr, t0, row(5, 6, 7), true)
	res := c.Update("ws", "192.0.2.1", attr, t0.Add(time.Minute), row(1, 2, 3, 5, 6, 7), true)
	if !res.Truncated || res.Entries != 3 {
		t.Fatalf("over-limit read: %+v", res)
	}
	for _, m := range []int{1, 2, 3} {
		if len(c.Lookup("ws", mac(m), t0.Add(time.Minute))) != 1 {
			t.Fatalf("table order not kept: %s missing", mac(m))
		}
	}
	// Back within the bound, the next complete read is applied in place.
	if res := c.Update("ws", "192.0.2.1", attr, t0.Add(2*time.Minute), row(2, 3), true); res.Truncated || res.Entries != 2 {
		t.Fatalf("in-place read after truncation: %+v", res)
	}
	if len(c.Lookup("ws", mac(1), t0.Add(2*time.Minute))) != 0 || c.total != 2 || c.perWS["ws"] != 2 {
		t.Fatalf("stale entry kept: total %d ws %d", c.total, c.perWS["ws"])
	}
}

func BenchmarkFDBCompleteRefresh(b *testing.B) {
	c := NewFDBCache(DefaultFDBLimits(), time.Hour)
	entries := make([]FDBEntry, 50000)
	for i := range entries {
		entries[i] = FDBEntry{MAC: fmt.Sprintf("02:00:%02x:%02x:%02x:00", i>>16, (i>>8)&0xff, i&0xff), IfIndex: 1 + i%48}
	}
	attr := FDBAttribution{DeviceID: "core", Epoch: "e", Confirmed: true}
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	c.Update("ws", "192.0.2.1", attr, at, entries, true)
	b.ReportAllocs()
	for b.Loop() {
		at = at.Add(time.Second)
		c.Update("ws", "192.0.2.1", attr, at, entries, true)
	}
}
