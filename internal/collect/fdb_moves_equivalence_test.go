package collect

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// originalTrackFDBMoves is trackFDBMoves as it was before the streak key
// was built lazily and MACs were normalised without allocating (verbatim
// but for its name): the reference it must stay identical to.
func (e *Engine) originalTrackFDBMoves(ws, address string, attr snmp.FDBAttribution, at time.Time, entries []snmp.FDBEntry, complete bool, period time.Duration) {
	if !attr.Confirmed {
		return
	}
	key := ws + "|" + address
	type report struct {
		host string
		f    MACFlap
	}
	var out []report
	e.mu.Lock()
	sink := e.macFlap
	prev := e.fdbLast[key]
	if prev == nil || prev.device != attr.DeviceID || prev.epoch != attr.Epoch {
		prev = &fdbPorts{device: attr.DeviceID, epoch: attr.Epoch, where: map[fdbMacKey]int{}}
		e.dropStreaksLocked(key)
	}
	if period <= 0 {
		period = DefaultFDBPeriod
	}
	cur := make(map[fdbMacKey]int, len(entries))
	for _, en := range entries {
		mac := identity.NormalizeMAC(en.MAC)
		if mac == "" || en.IfIndex <= 0 {
			continue
		}
		k := fdbMacKey{mac, en.FDBID}
		cur[k] = en.IfIndex
		sk := key + "|" + mac + "|" + strconv.Itoa(en.FDBID)
		was, seen := prev.where[k]
		s := e.fdbStreaks[sk]
		switch {
		case !seen:
		case was == en.IfIndex:
			// Back to staying put: the run ends.
			delete(e.fdbStreaks, sk)
		default:
			if s == nil {
				if len(e.fdbStreaks) >= MaxFlapMACs {
					continue
				}
				s = &fdbStreak{first: prev.at}
				e.fdbStreaks[sk] = s
			}
			s.moves++
			s.from, s.to, s.lastRead = was, en.IfIndex, at
			if s.moves >= fdbFlapStreak && sink != nil {
				vlan := ""
				if en.FDBID > 0 {
					vlan = strconv.Itoa(en.FDBID)
				}
				out = append(out, report{address, MACFlap{MAC: mac, VLAN: vlan,
					PortA: e.ifName(key, was), PortB: e.ifName(key, en.IfIndex), Moves: s.moves,
					Window: at.Sub(s.first), Quiet: max(3*period, 3*time.Minute)}})
			}
		}
	}
	if complete {
		// A MAC gone from the whole table starts over when it comes back,
		// and frees its place.
		prefix := key + "|"
		for sk := range e.fdbStreaks {
			if !strings.HasPrefix(sk, prefix) {
				continue
			}
			rest := sk[len(prefix):]
			i := strings.LastIndexByte(rest, '|')
			fdb, err := strconv.Atoi(rest[i+1:])
			if i < 0 || err != nil {
				delete(e.fdbStreaks, sk)
				continue
			}
			if _, ok := cur[fdbMacKey{rest[:i], fdb}]; !ok {
				delete(e.fdbStreaks, sk)
			}
		}
		prev.where = cur
	} else {
		for k, v := range cur {
			prev.where[k] = v
		}
	}
	prev.at = at
	e.fdbLast[key] = prev
	e.mu.Unlock()
	for _, r := range out {
		sink(ws, r.host, r.f, at)
	}
}

type flapReport struct {
	WS, Host string
	F        MACFlap
	At       time.Time
}

func movesEngine(out *[]flapReport) *Engine {
	e := &Engine{fdbLast: map[string]*fdbPorts{}, fdbStreaks: map[string]*fdbStreak{}, ifNames: map[string]map[int]string{}}
	e.SetMACFlapSink(func(ws, host string, f MACFlap, at time.Time) { *out = append(*out, flapReport{ws, host, f, at}) })
	e.ifNames["ws|10.0.0.1"] = map[int]string{1: "Gi1/0/1", 2: "Gi1/0/2"}
	return e
}

// Following MAC moves reports the same flaps and keeps the same tables
// and streaks as before, over random reads of two switches: MACs that
// stay, move back and forth or leave, partial and complete reads, new
// boot epochs, unconfirmed reads, repeated rows, invalid MACs and ports,
// MACs in other notations and the bound on followed MACs.
func TestTrackFDBMovesMatchesOriginal(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for seed := uint64(0); seed < 300; seed++ {
		r := rand.New(rand.NewPCG(seed, 5))
		var gotOut, wantOut []flapReport
		got, want := movesEngine(&gotOut), movesEngine(&wantOut)
		macs := make([]string, 30)
		for i := range macs {
			macs[i] = fmt.Sprintf("02:00:00:00:00:%02x", i)
		}
		at := t0
		for step := 0; step < 60; step++ {
			at = at.Add(15 * time.Second)
			addr := []string{"10.0.0.1", "10.0.0.2"}[r.IntN(2)]
			attr := snmp.FDBAttribution{DeviceID: "d-" + addr, Epoch: "e1", Confirmed: r.IntN(15) > 0}
			if r.IntN(20) == 0 {
				attr.Epoch = "e2"
			}
			var rows []snmp.FDBEntry
			for i, m := range macs[:5+r.IntN(25)] {
				if r.IntN(6) == 0 {
					continue
				}
				port := 1 + i%3
				if i < 6 && r.IntN(2) == 0 {
					port = 4 + r.IntN(2) // flapping
				}
				switch r.IntN(25) {
				case 0:
					m = "bad"
				case 1:
					port = 0
				case 2:
					m = strings.ToUpper(m)
				}
				rows = append(rows, snmp.FDBEntry{MAC: m, FDBID: r.IntN(2) * 10, IfIndex: port})
				if r.IntN(10) == 0 {
					rows = append(rows, rows[r.IntN(len(rows))])
				}
			}
			complete := r.IntN(4) > 0
			period := time.Duration(r.IntN(3)) * time.Minute
			got.trackFDBMoves("ws", addr, attr, at, rows, complete, period)
			want.originalTrackFDBMoves("ws", addr, attr, at, rows, complete, period)
			if !reflect.DeepEqual(gotOut, wantOut) {
				t.Fatalf("seed %d step %d: reports\n got %+v\nwant %+v", seed, step, gotOut, wantOut)
			}
			if !reflect.DeepEqual(got.fdbLast, want.fdbLast) || !reflect.DeepEqual(got.fdbStreaks, want.fdbStreaks) {
				t.Fatalf("seed %d step %d: state differs\n got %+v %+v\nwant %+v %+v", seed, step, got.fdbLast, got.fdbStreaks, want.fdbLast, want.fdbStreaks)
			}
		}
		if seed == 0 && len(gotOut) == 0 {
			t.Fatal("no flap reported: the sequence does not exercise streaks")
		}
	}
	// The bound on followed MACs.
	var gotOut, wantOut []flapReport
	got, want := movesEngine(&gotOut), movesEngine(&wantOut)
	for i := 0; i < MaxFlapMACs+5; i++ {
		sk := "other|" + strconv.Itoa(i)
		got.fdbStreaks[sk], want.fdbStreaks[sk] = &fdbStreak{}, &fdbStreak{}
	}
	attr := snmp.FDBAttribution{DeviceID: "d", Epoch: "e1", Confirmed: true}
	for i := 0; i < 5; i++ {
		rows := []snmp.FDBEntry{{MAC: "02:00:00:00:00:01", IfIndex: 1 + i%2}, {MAC: "02:00:00:00:00:02", IfIndex: 3}}
		got.trackFDBMoves("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Minute), rows, true, 0)
		want.originalTrackFDBMoves("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Minute), rows, true, 0)
	}
	if !reflect.DeepEqual(gotOut, wantOut) || !reflect.DeepEqual(got.fdbStreaks, want.fdbStreaks) {
		t.Fatalf("at the bound: %+v vs %+v", gotOut, wantOut)
	}
}
