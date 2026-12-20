package snmp

import (
	"fmt"
	"testing"
	"time"
)

// coreSwitch is one switch that holds every MAC of the site (a core):
// before the per-key index, each Lookup scanned its whole table.
func coreSwitch(n int) (*FDBCache, *ARPCache, time.Time) {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	lim := DefaultFDBLimits()
	lim.MaxPerDevice, lim.MaxEntries = n+16, n+16
	f := NewFDBCache(lim, 15*time.Minute)
	fe := make([]FDBEntry, n)
	for i := range fe {
		fe[i] = FDBEntry{MAC: fmt.Sprintf("02:00:00:%02x:%02x:%02x", i>>16, (i>>8)&0xff, i&0xff), FDBID: 40 + i%2, IfIndex: 1 + i%48}
	}
	attr := FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true}
	f.Update("ws", "10.0.0.1", attr, t0, fe, true)
	alim := DefaultARPLimits()
	alim.MaxPerDevice, alim.MaxEntries = n+16, n+16
	a := NewARPCache(alim, 15*time.Minute)
	ae := make([]ARPEntry, n)
	for i := range ae {
		ae[i] = ARPEntry{IP: fmt.Sprintf("10.%d.%d.%d", i>>16, (i>>8)&0xff, i&0xff), MAC: fe[i].MAC, IfIndex: 1}
	}
	a.Update("ws", "10.0.0.1", attr, t0, ae, true)
	return f, a, t0
}

// Lookups by key return exactly the entries of that key, also after an
// entry moves port (remove and re-add) and after entries expire.
func TestIndexedLookupsReturnOnlyTheirKey(t *testing.T) {
	f, a, t0 := coreSwitch(2000)
	mac := "02:00:00:00:00:07"
	if got := f.Lookup("ws", mac, t0); len(got) != 1 || got[0].FDBID != 41 || got[0].IfIndex != 8 {
		t.Fatalf("fdb lookup: %+v", got)
	}
	// The same MAC learned in a second FDB on another port.
	f.Update("ws", "10.0.0.1", FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true}, t0.Add(time.Minute),
		[]FDBEntry{{MAC: mac, FDBID: 41, IfIndex: 9}, {MAC: mac, FDBID: 99, IfIndex: 3}}, false)
	got := f.Lookup("ws", mac, t0.Add(time.Minute))
	if len(got) != 2 || got[0].FDBID != 41 || got[0].IfIndex != 9 || got[1].FDBID != 99 {
		t.Fatalf("fdb lookup after move: %+v", got)
	}
	if got := a.LookupByMAC("ws", mac, t0); len(got) != 1 || got[0].IP != "10.0.0.7" {
		t.Fatalf("arp by mac: %+v", got)
	}
	if got := a.LookupByIP("ws", "10.0.0.7", t0); len(got) != 1 || got[0].MAC != mac {
		t.Fatalf("arp by ip: %+v", got)
	}
	if got := f.Lookup("ws", "02:00:00:00:00:08", t0.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("expired entry returned: %+v", got)
	}
}

func BenchmarkFDBLookupCoreSwitch(b *testing.B) {
	f, _, t0 := coreSwitch(50000)
	b.ReportAllocs()
	for b.Loop() {
		f.Lookup("ws", "02:00:00:00:30:39", t0)
	}
}

func BenchmarkARPLookupByMACCoreSwitch(b *testing.B) {
	_, a, t0 := coreSwitch(50000)
	b.ReportAllocs()
	for b.Loop() {
		a.LookupByMAC("ws", "02:00:00:00:30:39", t0)
	}
}

// proxyARP is a router answering for n addresses with its own MAC.
func proxyARP(n int) (*ARPCache, []ARPEntry, FDBAttribution, time.Time) {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	lim := DefaultARPLimits()
	lim.MaxPerDevice, lim.MaxEntries = n+16, n+16
	a := NewARPCache(lim, 15*time.Minute)
	ae := make([]ARPEntry, n)
	for i := range ae {
		ae[i] = ARPEntry{IP: fmt.Sprintf("10.%d.%d.%d", i>>16, (i>>8)&0xff, i&0xff), MAC: "02:aa:00:00:00:01", IfIndex: 1}
	}
	attr := FDBAttribution{DeviceID: "gw", Epoch: "e1", Confirmed: true}
	return a, ae, attr, t0
}

// Many entries under one MAC: a full refresh replaces the whole set and a
// smaller refresh leaves only what it reported.
func TestARPSharedMACRefresh(t *testing.T) {
	a, ae, attr, t0 := proxyARP(4000)
	a.Update("ws", "10.0.0.254", attr, t0, ae, true)
	if got := a.LookupByMAC("ws", "02:aa:00:00:00:01", t0); len(got) != 4000 {
		t.Fatalf("after first refresh: %d entries", len(got))
	}
	a.Update("ws", "10.0.0.254", attr, t0.Add(time.Minute), ae[:1000], true)
	if got := a.LookupByMAC("ws", "02:aa:00:00:00:01", t0.Add(time.Minute)); len(got) != 1000 {
		t.Fatalf("after smaller refresh: %d entries", len(got))
	}
	if got := a.LookupByIP("ws", ae[2000].IP, t0.Add(time.Minute)); len(got) != 0 {
		t.Fatalf("dropped entry still indexed: %+v", got)
	}
	if s := a.Stats(); s.Entries != 1000 {
		t.Fatalf("stats entries %d", s.Entries)
	}
}

func BenchmarkARPFullRefreshSharedMAC(b *testing.B) {
	a, ae, attr, t0 := proxyARP(16384)
	a.Update("ws", "10.0.0.254", attr, t0, ae, true)
	at := t0
	b.ReportAllocs()
	for b.Loop() {
		at = at.Add(time.Second)
		if r := a.Update("ws", "10.0.0.254", attr, at, ae, true); !r.Applied || r.Truncated {
			b.Fatalf("refresh accepted %+v", r)
		}
	}
}

// BenchmarkARPCompleteRefreshCoreSwitch is the production write path: a
// complete re-read of a 50,000-entry ARP table (review: about 217 ms per
// refresh while per-IP and per-MAC indexes were maintained).
func BenchmarkARPCompleteRefreshCoreSwitch(b *testing.B) {
	_, a, t0 := coreSwitch(50000)
	attr := FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true}
	ae := make([]ARPEntry, 50000)
	for i := range ae {
		ae[i] = ARPEntry{IP: fmt.Sprintf("10.%d.%d.%d", i>>16, (i>>8)&0xff, i&0xff), MAC: fmt.Sprintf("02:00:00:%02x:%02x:%02x", i>>16, (i>>8)&0xff, i&0xff), IfIndex: 1}
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		a.Update("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Second), ae, true)
	}
}
