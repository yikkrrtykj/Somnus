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

// origMoves.track is trackFDBMoves as it was before the streak key was
// built lazily, MACs were normalised without allocating and streaks were
// kept per switch (verbatim but for where its state lives): the reference
// it must stay identical to. origMoves holds the state it kept: the tables and a
// flat streak map keyed by switch, MAC and FDB id.
type origMoves struct {
	e       *Engine // sink and interface names
	last    map[string]*fdbPorts
	streaks map[string]*fdbStreak
}

func newOrigMoves(e *Engine) *origMoves {
	return &origMoves{e: e, last: map[string]*fdbPorts{}, streaks: map[string]*fdbStreak{}}
}

// flatStreaks is the engine's streaks keyed as the original kept them.
func flatStreaks(e *Engine) map[string]*fdbStreak {
	out := map[string]*fdbStreak{}
	n := 0
	for key, byMAC := range e.fdbStreaks {
		for k, s := range byMAC {
			out[key+"|"+k.mac+"|"+strconv.Itoa(k.fdb)] = s
			n++
		}
	}
	if n != e.flapMACs {
		panic(fmt.Sprintf("flapMACs %d, streaks %d", e.flapMACs, n))
	}
	return out
}

func (o *origMoves) track(ws, address string, attr snmp.FDBAttribution, at time.Time, entries []snmp.FDBEntry, complete bool, period time.Duration) {
	if !attr.Confirmed {
		return
	}
	key := ws + "|" + address
	type report struct {
		host string
		f    MACFlap
	}
	var out []report
	o.e.mu.Lock()
	sink := o.e.macFlap
	prev := o.last[key]
	if prev == nil || prev.device != attr.DeviceID || prev.epoch != attr.Epoch {
		prev = &fdbPorts{device: attr.DeviceID, epoch: attr.Epoch, where: map[fdbMacKey]int{}}
		for sk := range o.streaks {
			if strings.HasPrefix(sk, key+"|") {
				delete(o.streaks, sk)
			}
		}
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
		s := o.streaks[sk]
		switch {
		case !seen:
		case was == en.IfIndex:
			// Back to staying put: the run ends.
			delete(o.streaks, sk)
		default:
			if s == nil {
				if len(o.streaks) >= MaxFlapMACs {
					continue
				}
				s = &fdbStreak{first: prev.at}
				o.streaks[sk] = s
			}
			s.moves++
			s.from, s.to, s.lastRead = was, en.IfIndex, at
			if s.moves >= fdbFlapStreak && sink != nil {
				vlan := ""
				if en.FDBID > 0 {
					vlan = strconv.Itoa(en.FDBID)
				}
				out = append(out, report{address, MACFlap{MAC: mac, VLAN: vlan,
					PortA: o.e.ifName(key, was), PortB: o.e.ifName(key, en.IfIndex), Moves: s.moves,
					Window: at.Sub(s.first), Quiet: max(3*period, 3*time.Minute)}})
			}
		}
	}
	if complete {
		// A MAC gone from the whole table starts over when it comes back,
		// and frees its place.
		prefix := key + "|"
		for sk := range o.streaks {
			if !strings.HasPrefix(sk, prefix) {
				continue
			}
			rest := sk[len(prefix):]
			i := strings.LastIndexByte(rest, '|')
			fdb, err := strconv.Atoi(rest[i+1:])
			if i < 0 || err != nil {
				delete(o.streaks, sk)
				continue
			}
			if _, ok := cur[fdbMacKey{rest[:i], fdb}]; !ok {
				delete(o.streaks, sk)
			}
		}
		prev.where = cur
	} else {
		for k, v := range cur {
			prev.where[k] = v
		}
	}
	prev.at = at
	o.last[key] = prev
	o.e.mu.Unlock()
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
	e := &Engine{fdbLast: map[string]*fdbPorts{}, fdbStreaks: map[string]map[fdbMacKey]*fdbStreak{}, ifNames: map[string]map[int]string{}}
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
		got, want := movesEngine(&gotOut), newOrigMoves(movesEngine(&wantOut))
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
			want.track("ws", addr, attr, at, rows, complete, period)
			if !reflect.DeepEqual(gotOut, wantOut) {
				t.Fatalf("seed %d step %d: reports\n got %+v\nwant %+v", seed, step, gotOut, wantOut)
			}
			if !reflect.DeepEqual(got.fdbLast, want.last) || !reflect.DeepEqual(flatStreaks(got), want.streaks) {
				t.Fatalf("seed %d step %d: state differs\n got %+v %+v\nwant %+v %+v", seed, step, got.fdbLast, flatStreaks(got), want.last, want.streaks)
			}
			held := 0
			for _, p := range got.fdbLast {
				held += len(p.where)
			}
			if held != got.fdbLastEntries {
				t.Fatalf("seed %d step %d: fdbLastEntries %d, held %d", seed, step, got.fdbLastEntries, held)
			}
		}
		if seed == 0 && len(gotOut) == 0 {
			t.Fatal("no flap reported: the sequence does not exercise streaks")
		}
	}
	// The bound on followed MACs.
	var gotOut, wantOut []flapReport
	got, want := movesEngine(&gotOut), newOrigMoves(movesEngine(&wantOut))
	got.fdbStreaks["ws|other"] = map[fdbMacKey]*fdbStreak{}
	for i := 0; i < MaxFlapMACs+5; i++ {
		got.fdbStreaks["ws|other"][fdbMacKey{"m" + strconv.Itoa(i), 0}] = &fdbStreak{}
		want.streaks["ws|other|m"+strconv.Itoa(i)+"|0"] = &fdbStreak{}
	}
	got.flapMACs = MaxFlapMACs + 5
	attr := snmp.FDBAttribution{DeviceID: "d", Epoch: "e1", Confirmed: true}
	for i := 0; i < 5; i++ {
		rows := []snmp.FDBEntry{{MAC: "02:00:00:00:00:01", IfIndex: 1 + i%2}, {MAC: "02:00:00:00:00:02", IfIndex: 3}}
		got.trackFDBMoves("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Minute), rows, true, 0)
		want.track("ws", "10.0.0.1", attr, t0.Add(time.Duration(i)*time.Minute), rows, true, 0)
	}
	if !reflect.DeepEqual(gotOut, wantOut) || !reflect.DeepEqual(flatStreaks(got), want.streaks) {
		t.Fatalf("at the bound: %+v vs %+v", gotOut, wantOut)
	}
}
