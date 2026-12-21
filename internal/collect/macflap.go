package collect

import (
	"strconv"
	"time"

	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// MAC flapping seen in the forwarding table (the second source beside the
// switch's own MACFLAP log, so a lost UDP log does not hide a loop). A MAC
// whose port changed in fdbFlapStreak consecutive reads of one switch is
// reported: a loop moves it at every read, while a phone moved to another
// seat or a client roaming between APs moves once and then stays.
const (
	fdbFlapStreak = 3
	// MaxFlapMACs bounds the MACs whose moves are followed per process.
	MaxFlapMACs = 8192
)

// MaxFlapTableEntries bounds the forwarding-table entries remembered for
// comparison, in all switches together: the FDB cache's own global bound,
// so following moves never holds more than the cache it shadows. A switch
// whose table would pass it is not followed until there is room again.
var MaxFlapTableEntries = snmp.DefaultFDBLimits().MaxEntries

// MACFlap is one MAC moving between ports of one switch read after read.
type MACFlap struct {
	MAC, VLAN    string
	PortA, PortB string // the last move: from, to
	Moves        int    // consecutive reads with a move
	Window       time.Duration
	// Quiet is how long without a further move before the flap counts as
	// over: a few reads, never less than the log rule's quiet time.
	Quiet time.Duration
}

// MACFlapSink receives the flaps of ws's switch host (the syslog tracker).
type MACFlapSink func(ws, host string, f MACFlap, at time.Time)

// SetMACFlapSink installs the receiver of forwarding-table flaps (before
// Apply).
func (e *Engine) SetMACFlapSink(s MACFlapSink) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.macFlap = s
}

type fdbMacKey struct {
	mac string
	fdb int
}

// fdbPorts is the last forwarding table of one switch: where each MAC was,
// for the device and boot epoch it was read in.
type fdbPorts struct {
	device, epoch string
	at            time.Time
	where         map[fdbMacKey]int
}

// fdbStreak is one MAC's run of consecutive reads with a move.
type fdbStreak struct {
	moves    int
	first    time.Time
	from, to int
	lastRead time.Time
}

// rememberIfNames keeps the interface names of an inventory read, so a
// flap names its ports as the switch's log would.
func (e *Engine) rememberIfNames(ws, address string, r snmp.Report) {
	sec, ok := r.Sections[snmp.CapIfMIB]
	if !ok || !sec.Usable() || len(r.Interfaces) == 0 {
		return
	}
	names := make(map[int]string, len(r.Interfaces))
	for _, itf := range r.Interfaces {
		if itf.Name != "" {
			names[itf.IfIndex] = itf.Name
		}
	}
	e.mu.Lock()
	e.ifNames[ws+"|"+address] = names
	e.mu.Unlock()
}

func (e *Engine) ifName(key string, ifIndex int) string {
	if n := e.ifNames[key][ifIndex]; n != "" {
		return n
	}
	return "ifIndex " + strconv.Itoa(ifIndex)
}

// trackFDBMoves compares a published forwarding table with the previous
// one of the switch and reports MACs that moved in fdbFlapStreak reads in
// a row. Only confirmed reads of one device and boot epoch are compared;
// a partial read only adds what it saw.
func (e *Engine) trackFDBMoves(ws, address string, attr snmp.FDBAttribution, at time.Time, entries []snmp.FDBEntry, complete bool, period time.Duration) {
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
		if prev != nil {
			e.fdbLastEntries -= len(prev.where)
		}
		prev = &fdbPorts{device: attr.DeviceID, epoch: attr.Epoch, where: map[fdbMacKey]int{}}
		e.dropStreaksLocked(key)
	}
	if period <= 0 {
		period = DefaultFDBPeriod
	}
	// The switch's streaks, by MAC: following one costs no key string and
	// a complete read scans only this switch's streaks.
	streaks := e.fdbStreaks[key]
	cur := make(map[fdbMacKey]int, len(entries))
	for _, en := range entries {
		mac := snmp.NormalizeMAC(en.MAC)
		if mac == "" || en.IfIndex <= 0 {
			continue
		}
		k := fdbMacKey{mac, en.FDBID}
		cur[k] = en.IfIndex
		was, seen := prev.where[k]
		switch {
		case !seen:
		case was == en.IfIndex:
			// Back to staying put: the run ends.
			if _, ok := streaks[k]; ok {
				delete(streaks, k)
				e.flapMACs--
			}
		default:
			s := streaks[k]
			if s == nil {
				if e.flapMACs >= MaxFlapMACs {
					continue
				}
				if streaks == nil {
					streaks = map[fdbMacKey]*fdbStreak{}
					e.fdbStreaks[key] = streaks
				}
				s = &fdbStreak{first: prev.at}
				streaks[k] = s
				e.flapMACs++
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
	held := len(prev.where)
	if complete {
		// A MAC gone from the whole table starts over when it comes back,
		// and frees its place.
		for k := range streaks {
			if _, ok := cur[k]; !ok {
				delete(streaks, k)
				e.flapMACs--
			}
		}
		prev.where = cur
	} else {
		for k, v := range cur {
			prev.where[k] = v
		}
	}
	if len(streaks) == 0 {
		delete(e.fdbStreaks, key)
	}
	prev.at = at
	if e.fdbLastEntries-held+len(prev.where) > MaxFlapTableEntries {
		// No room: this switch is not followed (its moves start over
		// once there is room).
		e.fdbLastEntries -= held
		delete(e.fdbLast, key)
		e.dropStreaksLocked(key)
		if e.counters != nil {
			e.counters["fdb_moves_table_full"]++
		}
	} else {
		e.fdbLastEntries += len(prev.where) - held
		e.fdbLast[key] = prev
	}
	e.mu.Unlock()
	for _, r := range out {
		sink(ws, r.host, r.f, at)
	}
}

func (e *Engine) dropStreaksLocked(key string) {
	e.flapMACs -= len(e.fdbStreaks[key])
	delete(e.fdbStreaks, key)
}

// forgetFDBMovesLocked drops what was followed for a switch (target gone or
// FDB capability lost).
func (e *Engine) forgetFDBMovesLocked(key string) {
	if prev := e.fdbLast[key]; prev != nil {
		e.fdbLastEntries -= len(prev.where)
	}
	delete(e.fdbLast, key)
	delete(e.ifNames, key)
	e.dropStreaksLocked(key)
}
