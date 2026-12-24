package snmp

import (
	"math/rand/v2"
	"net/netip"
	"reflect"
	"sort"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
)

// tableOf files walked columns by row index, as walkColumns does.
func tableOf(ct columns) table {
	t := table{rows: map[string]map[int]Varbind{}, status: ct.status, err: ct.err}
	for pos, rows := range ct.data {
		t.add(pos, ct.cols[pos], rows)
	}
	return t
}

// tableFDB is the FDB parse as it was, over a filed table in
// sortedIndexes order (verbatim but for its name).
func tableFDB(q table, qbridge bool, bridge map[int]int, r *Report) int {
	bad := 0
	for _, idx := range sortedIndexes(q.rows) {
		row := q.rows[idx]
		o, _ := ParseOID(idx)
		var fid int
		var macPart OID
		switch {
		case qbridge && len(o) == 7:
			fid, macPart = int(o[0]), o[1:]
		case !qbridge && len(o) == 6:
			macPart = o
		default:
			bad++
			continue
		}
		mac := make([]byte, 6)
		valid := true
		for i, b := range macPart {
			if b > 255 {
				valid = false
			}
			mac[i] = byte(b)
		}
		bp, okp := intOf(row[0])
		status, oks := intOf(row[1])
		if !valid || !okp {
			bad++
			continue
		}
		if !oks {
			r.FDBStatusMissing++
			continue
		}
		if status != 3 {
			r.FDBNotLearned++
			continue
		}
		ifIndex, mapped := bridge[bp]
		if !mapped {
			bad++
			continue
		}
		r.FDB = append(r.FDB, FDBEntry{MAC: macText(mac), FDBID: fid, IfIndex: ifIndex})
	}
	return bad
}

// tableARP is the ARP parse as it was, over a filed table (verbatim but
// for its name and identity's MAC functions).
func tableARP(t table, physTable bool, r *Report) (out []ARPEntry, bad int, sawIPv4, sawOther bool) {
	srcName := "ip_net_to_media"
	if physTable {
		srcName = "ip_net_to_physical"
	}
	for _, idx := range sortedIndexes(t.rows) {
		row := t.rows[idx]
		o, _ := ParseOID(idx)
		var ifIndex int
		var ip netip.Addr
		if physTable {
			if len(o) < 4 || o[0] == 0 {
				bad++
				continue
			}
			if o[1] != 1 {
				sawOther = true
				continue
			}
			sawIPv4 = true
			if o[2] != 4 || len(o) != 7 || o[3] > 255 || o[4] > 255 || o[5] > 255 || o[6] > 255 {
				bad++
				continue
			}
			ifIndex = int(o[0])
			ip = netip.AddrFrom4([4]byte{byte(o[3]), byte(o[4]), byte(o[5]), byte(o[6])})
		} else {
			if len(o) != 5 || o[0] == 0 || o[1] > 255 || o[2] > 255 || o[3] > 255 || o[4] > 255 {
				bad++
				continue
			}
			ifIndex = int(o[0])
			ip = netip.AddrFrom4([4]byte{byte(o[1]), byte(o[2]), byte(o[3]), byte(o[4])})
		}
		if ip.IsMulticast() || ip.IsUnspecified() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
			r.ARPInvalid++
			continue
		}
		typ, okT := intOf(row[1])
		if okT && typ == 2 {
			r.ARPInvalid++
			continue
		}
		v, okV := row[0]
		mac := ""
		if okV && v.Kind == KindOctets {
			mac = identity.NormalizeMAC(macText(v.Bytes))
		}
		if mac == "" || !identity.UsableChassisMAC(mac) {
			r.ARPInvalid++
			continue
		}
		out = append(out, ARPEntry{IP: ip.String(), MAC: mac, IfIndex: ifIndex, Type: typ, Source: srcName})
	}
	return out, bad, sawIPv4, sawOther
}

// randomColumns is a random walk of two columns under col0 and col1: each
// column strictly increasing (as Session.Walk guarantees), rows present in
// one column only, indexes of every length and sub-identifiers past 255.
func randomColumns(r *rand.Rand, col0, col1 OID, idxLen []int, value0, value1 func() Varbind) columns {
	pool := map[string]OID{}
	for n := r.IntN(200); n > 0; n-- {
		l := idxLen[r.IntN(len(idxLen))]
		o := make(OID, l)
		for i := range o {
			switch r.IntN(12) {
			case 0:
				o[i] = uint32(256 + r.IntN(1000))
			case 1:
				o[i] = 0
			default:
				o[i] = uint32(r.IntN(6))
			}
			if i == 1 && r.IntN(4) > 0 {
				o[i] = 1
			}
			if i == 2 && r.IntN(4) > 0 {
				o[i] = 4
			}
		}
		pool[o.String()] = o
	}
	var idx []OID
	for _, o := range pool {
		idx = append(idx, o)
	}
	sort.Slice(idx, func(i, j int) bool { return idx[i].Compare(idx[j]) < 0 })
	ct := columns{cols: []OID{col0, col1}, data: make([][]Varbind, 2), status: SectionComplete}
	for _, o := range idx {
		pick := r.IntN(10)
		if pick != 0 {
			v := value0()
			v.OID = append(append(OID{}, col0...), o...)
			ct.data[0] = append(ct.data[0], v)
		}
		if pick != 1 {
			v := value1()
			v.OID = append(append(OID{}, col1...), o...)
			ct.data[1] = append(ct.data[1], v)
		}
	}
	return ct
}

// Reading the large tables column-wise gives exactly the entries, counts
// and parse errors of filing them by index and sorting.
func TestColumnWiseParseMatchesTableParse(t *testing.T) {
	for seed := uint64(0); seed < 400; seed++ {
		r := rand.New(rand.NewPCG(seed, 11))
		intValue := func(vals ...int64) func() Varbind {
			return func() Varbind {
				switch r.IntN(15) {
				case 0:
					return Varbind{Kind: KindOctets, Bytes: []byte("x")}
				case 1:
					return Varbind{Kind: KindNoSuchInstance}
				}
				return Varbind{Kind: KindInteger, Int: vals[r.IntN(len(vals))]}
			}
		}
		macValue := func() Varbind {
			switch r.IntN(10) {
			case 0:
				return Varbind{Kind: KindInteger, Int: 1}
			case 1:
				return Varbind{Kind: KindOctets, Bytes: []byte{1, 2, 3}}
			case 2:
				return Varbind{Kind: KindOctets, Bytes: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}}
			case 3:
				return Varbind{Kind: KindOctets, Bytes: []byte{0x01, 0, 0x5e, 0, 0, 1}}
			}
			return Varbind{Kind: KindOctets, Bytes: []byte{byte(r.IntN(4) * 2), 0, 0, 0, byte(r.IntN(3)), byte(r.IntN(256))}}
		}
		bridge := map[int]int{1: 11, 2: 12, 3: 13}
		for _, qbridge := range []bool{true, false} {
			lens := []int{6, 7, 5, 8, 1}
			ct := randomColumns(r, oidDot1qTpFdbPort, oidDot1qTpFdbStatus, lens, intValue(0, 1, 2, 3, 4, 9), intValue(1, 2, 3, 3, 3, 5))
			var got, want Report
			gb, _ := parseFDB(ct, qbridge, bridge, &got)
			wb := tableFDB(tableOf(ct), qbridge, bridge, &want)
			if gb != wb || !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d qbridge %v: bad %d vs %d\n got %+v\nwant %+v", seed, qbridge, gb, wb, got, want)
			}
		}
		for _, phys := range []bool{true, false} {
			lens := []int{7, 5, 4, 3, 19}
			ct := randomColumns(r, oidIPNetToPhysicalPhysAddress, oidIPNetToPhysicalType, lens, macValue, intValue(1, 2, 3, 4))
			var gotR, wantR Report
			go1, gb, gv4, go6 := Collector{}.parseARPTbl(ct, phys, &gotR)
			wo, wb, wv4, wo6 := tableARP(tableOf(ct), phys, &wantR)
			if gb != wb || gv4 != wv4 || go6 != wo6 || !reflect.DeepEqual(go1, wo) || !reflect.DeepEqual(gotR, wantR) {
				t.Fatalf("seed %d phys %v: got %v %d %v %v %+v, want %v %d %v %v %+v", seed, phys, go1, gb, gv4, go6, gotR, wo, wb, wv4, wo6, wantR)
			}
		}
	}
}
