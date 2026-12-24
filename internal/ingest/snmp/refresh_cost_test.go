package snmp

import (
	"fmt"
	"sort"
	"testing"
	"time"
)

// coreFDBRows is a core switch's forwarding table: n learned MACs in two
// VLANs over 48 ports, as Collector.fdb reports it.
func coreFDBRows(n int) []FDBEntry {
	fe := make([]FDBEntry, n)
	for i := range fe {
		fe[i] = FDBEntry{MAC: fmt.Sprintf("02:00:00:%02x:%02x:%02x", i>>16, (i>>8)&0xff, i&0xff), FDBID: 40 + i%2, IfIndex: 1 + i%48}
	}
	return fe
}

func corePorts() map[int]string {
	p := map[int]string{}
	for i := 1; i <= 48; i++ {
		p[i] = fmt.Sprintf("port-%d", i)
	}
	return p
}

// churn returns a copy of fe in which about 1 in 20 entries moved port,
// 1 in 50 left the table and as many new MACs were learned (a busy core
// between two reads).
func churn(fe []FDBEntry, round int) []FDBEntry {
	out := make([]FDBEntry, 0, len(fe))
	for i, e := range fe {
		switch {
		case (i+round)%50 == 0:
			continue
		case (i+round)%20 == 0:
			e.IfIndex = 1 + (e.IfIndex+round)%48
		}
		out = append(out, e)
	}
	for i := 0; i < len(fe)/50; i++ {
		j := len(fe) + round*1000 + i
		out = append(out, FDBEntry{MAC: fmt.Sprintf("06:%02x:00:%02x:%02x:%02x", round&0xff, j>>16, (j>>8)&0xff, j&0xff), FDBID: 40, IfIndex: 1 + i%48})
	}
	return out
}

// BenchmarkFDBCompleteRefreshCoreSwitch is the production write path for a
// core: a complete re-read of an unchanged 50,000-entry table in the same
// confirmed device and epoch.
func BenchmarkFDBCompleteRefreshCoreSwitch(b *testing.B) {
	fe := coreFDBRows(50000)
	lim := DefaultFDBLimits()
	f := NewFDBCache(lim, 15*time.Minute)
	attr := FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true, Ports: corePorts()}
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	f.Update("ws", "10.0.0.1", attr, t0, fe, true)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		if r := f.Update("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Second), fe, true); !r.Applied || r.Entries != 50000 {
			b.Fatalf("refresh %+v", r)
		}
	}
}

// BenchmarkFDBCompleteRefreshCoreSwitchChurn alternates two reads that
// differ by moves, departures and new MACs.
func BenchmarkFDBCompleteRefreshCoreSwitchChurn(b *testing.B) {
	fe := coreFDBRows(50000)
	reads := [][]FDBEntry{churn(fe, 1), churn(fe, 2)}
	f := NewFDBCache(DefaultFDBLimits(), 15*time.Minute)
	attr := FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true, Ports: corePorts()}
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	f.Update("ws", "10.0.0.1", attr, t0, reads[0], true)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		if r := f.Update("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Second), reads[i%2], true); !r.Applied {
			b.Fatalf("refresh %+v", r)
		}
	}
}

// BenchmarkFDBRefreshSite is one round of a site: 250 access switches of
// 200 MACs each and a 50,000-entry core, each re-read completely.
func BenchmarkFDBRefreshSite(b *testing.B) {
	f := NewFDBCache(DefaultFDBLimits(), 15*time.Minute)
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	core := coreFDBRows(50000)
	access := make([][]FDBEntry, 250)
	for s := range access {
		access[s] = make([]FDBEntry, 200)
		for i := range access[s] {
			access[s][i] = FDBEntry{MAC: core[(s*200+i)%len(core)].MAC, FDBID: 40, IfIndex: 1 + i%48}
		}
	}
	ports := corePorts()
	round := func(at time.Time) {
		f.Update("ws", "10.0.0.1", FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true, Ports: ports}, at, core, true)
		for s, rows := range access {
			f.Update("ws", fmt.Sprintf("10.1.%d.%d", s/250, s%250), FDBAttribution{DeviceID: fmt.Sprintf("sw%d", s), Epoch: "e1", Confirmed: true, Ports: ports}, at, rows, true)
		}
	}
	round(t0)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		round(t0.Add(time.Duration(i) * time.Second))
	}
}

// fdbWalk is what Session.Walk returns for the two Q-BRIDGE columns of a
// table of n learned MACs (walk order).
func fdbWalk(n int) (port, status []Varbind) {
	for i := 0; i < n; i++ {
		idx := OID{uint32(40 + i%2), 2, 0, 0, uint32(i >> 16), uint32((i >> 8) & 0xff), uint32(i & 0xff)}
		port = append(port, Varbind{OID: append(append(OID{}, oidDot1qTpFdbPort...), idx...), Kind: KindInteger, Int: int64(1 + i%48)})
		status = append(status, Varbind{OID: append(append(OID{}, oidDot1qTpFdbStatus...), idx...), Kind: KindInteger, Int: 3})
	}
	byOID := func(v []Varbind) { sort.Slice(v, func(i, j int) bool { return v[i].OID.Compare(v[j].OID) < 0 }) }
	byOID(port)
	byOID(status)
	return port, status
}

// BenchmarkParseFDBCoreSwitch files and parses a walked 50,000-entry
// Q-BRIDGE table (everything Collector.fdb does after the network).
func BenchmarkParseFDBCoreSwitch(b *testing.B) {
	port, status := fdbWalk(50000)
	bridge := map[int]int{}
	for p := 1; p <= 48; p++ {
		bridge[p] = p
	}
	b.ReportAllocs()
	for b.Loop() {
		t := columns{cols: []OID{oidDot1qTpFdbPort, oidDot1qTpFdbStatus}, data: [][]Varbind{port, status}, status: SectionComplete}
		var r Report
		if bad, _ := parseFDB(t, true, bridge, &r); bad != 0 || len(r.FDB) != 50000 {
			b.Fatalf("bad %d rows %d", bad, len(r.FDB))
		}
	}
}

// arpWalk is what Session.Walk returns for the two ipNetToPhysical
// columns of n IPv4 neighbours.
func arpWalk(n int) (phys, typ []Varbind) {
	for i := 0; i < n; i++ {
		idx := OID{uint32(1 + i%8), 1, 4, 10, uint32(i >> 16), uint32((i >> 8) & 0xff), uint32(i&0xff) | 1}
		mac := []byte{0x02, 0x00, 0x00, byte(i >> 16), byte(i >> 8), byte(i)}
		phys = append(phys, Varbind{OID: append(append(OID{}, oidIPNetToPhysicalPhysAddress...), idx...), Kind: KindOctets, Bytes: mac})
		typ = append(typ, Varbind{OID: append(append(OID{}, oidIPNetToPhysicalType...), idx...), Kind: KindInteger, Int: 3})
	}
	return phys, typ
}

// BenchmarkParseARPCoreRouter files and parses a walked 16,384-entry
// ipNetToPhysical table (the default ARP row bound).
func BenchmarkParseARPCoreRouter(b *testing.B) {
	phys, typ := arpWalk(DefaultMaxARPRows)
	b.ReportAllocs()
	for b.Loop() {
		t := columns{cols: []OID{oidIPNetToPhysicalPhysAddress, oidIPNetToPhysicalType}, data: [][]Varbind{phys, typ}, status: SectionComplete}
		var r Report
		out, bad, _, _ := Collector{}.parseARPTbl(t, true, &r)
		if bad != 0 || len(out) == 0 {
			b.Fatalf("bad %d rows %d", bad, len(out))
		}
	}
}

// BenchmarkFDBPartialRefreshCoreSwitch is a core whose walk stops at the
// default 20,000-row walk bound: every read is partial and merges into a
// 50,000-entry record.
func BenchmarkFDBPartialRefreshCoreSwitch(b *testing.B) {
	fe := coreFDBRows(50000)
	f := NewFDBCache(DefaultFDBLimits(), 15*time.Minute)
	attr := FDBAttribution{DeviceID: "core", Epoch: "e1", Confirmed: true, Ports: corePorts()}
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	f.Update("ws", "10.0.0.1", attr, t0, fe, true)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		if r := f.Update("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Second), fe[:20000], false); !r.Applied || r.Entries != 50000 {
			b.Fatalf("refresh %+v", r)
		}
	}
}

// BenchmarkARPSnapshotCoreRouter is the ARP evidence read: every fresh
// entry of a Workspace whose core holds 50,000.
func BenchmarkARPSnapshotCoreRouter(b *testing.B) {
	_, a, t0 := coreSwitch(50000)
	b.ReportAllocs()
	for b.Loop() {
		if got := a.SnapshotWorkspace("ws", t0); len(got) != 50000 {
			b.Fatalf("%d", len(got))
		}
	}
}
