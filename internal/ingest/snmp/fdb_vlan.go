package snmp

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A Cisco IOS switch keeps one BRIDGE-MIB per VLAN. The community alone
// shows VLAN 1; another VLAN is read with the community "name@VLAN" (V1
// generate-player-targets.py does the same). Without it a stage switch,
// whose seats are not in VLAN 1, answers with an empty table.

// oidVMVlan is CISCO-VLAN-MEMBERSHIP-MIB vmVlan: the VLAN of an access
// port, by ifIndex.
var oidVMVlan = mustOID("1.3.6.1.4.1.9.9.68.1.2.2.1.2")

const ciscoEnterprise = "1.3.6.1.4.1.9."

// vlanFails is how many reads in a row a VLAN may leave unanswered before
// it is taken for one this switch does not have: it is then asked again
// only every bridgeHold.
const vlanFails = 3

// vlanMemo is what is remembered of one VLAN of an agent (Memo).
type vlanMemo struct {
	at    time.Time
	ports map[int]int
	// strange are bridge ports the table of the VLAN does not have even
	// right after it was read (the uplink on some models).
	strange map[int]bool
	sizes   map[string]int
	// seen: the VLAN answered at least once.
	seen   bool
	fails  int
	failed time.Time
	good   time.Time
}

type seatVLANMemo struct {
	at    time.Time
	seats []int
	vlans []int
}

// vlan is what is remembered of one VLAN, new if nothing is.
func (r *remembered) vlan(v int) *vlanMemo {
	m := r.vlans[v]
	if m == nil {
		m = &vlanMemo{sizes: map[string]int{}}
		if r.vlans == nil {
			r.vlans = map[int]*vlanMemo{}
		}
		r.vlans[v] = m
	}
	return m
}

// inVLAN makes the session ask for one VLAN until the returned function
// runs.
func (s *Session) inVLAN(vlan int, sizes map[string]int) (restore func()) {
	community, was := s.g.Community, s.sizes
	s.g.Community, s.sizes = community+"@"+strconv.Itoa(vlan), sizes
	return func() { s.g.Community, s.sizes = community, was }
}

// needsVLANs reports whether the seat ports have to be read VLAN by VLAN:
// the switch is a Cisco and what it answered without a VLAN places nobody
// on a seat port. A BRIDGE-MIB answer is VLAN 1 only, so it never says that
// the seats of the other VLANs are empty.
func (c Collector) needsVLANs(r *Report, qbridge bool) bool {
	if len(c.Seats) == 0 || !strings.HasPrefix(r.System.SysObjectID+".", ciscoEnterprise) {
		return false
	}
	return !qbridge || !slices.ContainsFunc(r.FDB, func(e FDBEntry) bool { return slices.Contains(c.Seats, e.IfIndex) })
}

// seatVLANs are the VLANs to read: those the switch says its seat ports are
// in, and the configured player VLANs too when it does not say it of every
// seat port.
func (c Collector) seatVLANs(ctx context.Context, s *Session, r *Report) []int {
	m := &c.Memo.seatVLANs
	if held(m.at, r.SystemAt, bridgeHold) && slices.Equal(m.seats, c.Seats) {
		return m.vlans
	}
	oids := make([]OID, 0, len(c.Seats))
	for _, i := range c.Seats {
		oids = append(oids, append(slices.Clone(oidVMVlan), uint32(i)))
	}
	got, err := s.Get(ctx, oids)
	var vlans []int
	add := func(v int) {
		if v >= 1 && v <= 4094 && !slices.Contains(vlans, v) {
			vlans = append(vlans, v)
		}
	}
	all := err == nil
	for _, o := range oids {
		n, ok := intOf(got[o.String()])
		all = all && ok && n >= 1 && n <= 4094
		if ok {
			add(n)
		}
	}
	if !all {
		for _, v := range c.VLANs {
			add(v)
		}
	}
	if err == nil {
		*m = seatVLANMemo{at: r.SystemAt, seats: slices.Clone(c.Seats), vlans: vlans}
	}
	return vlans
}

// vlanFDB adds the learned entries of the seats' VLANs to r.FDB, each with
// its VLAN. It returns the failure of a VLAN the switch is known to answer
// for: what it held is then unknown, not empty. A VLAN that never answered
// is one the switch does not have, as long as another one answers.
// answered: at least one VLAN was read.
func (c Collector) vlanFDB(ctx context.Context, s *Session, r *Report) (answered bool, failure *Error) {
	var silent *Error
	vlans, before := slices.Clone(c.seatVLANs(ctx, s, r)), len(r.FDB)
	named := len(vlans)
	// The configured player VLANs come last: they are read too when nobody
	// is found in the VLANs the switch named.
	for _, v := range c.VLANs {
		if !slices.Contains(vlans, v) {
			vlans = append(vlans, v)
		}
	}
	for i, v := range vlans {
		if i >= named && len(r.FDB) > before {
			break
		}
		m := c.Memo.vlan(v)
		if m.seen && !held(m.good, r.SystemAt, bridgeHold) {
			m.seen = false // gone from the switch
		}
		if !m.seen && m.fails >= vlanFails && held(m.failed, r.SystemAt, bridgeHold) {
			continue
		}
		restore := s.inVLAN(v, m.sizes)
		entries, err := readVLAN(ctx, s, m, v, c.MaxFDBRows, r.SystemAt)
		restore()
		if err != nil {
			m.at = time.Time{}
			m.fails++
			m.failed = r.SystemAt
			switch {
			case m.seen:
				failure = err
			case failure == nil:
				silent = err
			}
			if ctx.Err() != nil || s.budget() != nil {
				return answered, err
			}
			continue
		}
		m.fails, m.seen, m.good, answered = 0, true, r.SystemAt, true
		r.FDB = append(r.FDB, entries...)
	}
	if failure == nil && !answered {
		failure = silent
	}
	return answered, failure
}

// readVLAN reads the forwarding table of one VLAN (the session is in it).
// Its bridge ports are those of the VLAN: another VLAN may use the same
// number for another port. An entry on a port the table does not have is
// left out; it says nothing about the seats.
func readVLAN(ctx context.Context, s *Session, m *vlanMemo, vlan, maxRows int, now time.Time) ([]FDBEntry, *Error) {
	readPorts := func() *Error {
		t := walkColumns(ctx, s, 0, oidDot1dBasePortIfIndex)
		if t.status != SectionComplete && t.status != SectionEmpty {
			return orProtocol(t.err)
		}
		m.at, m.ports, m.strange = now, map[int]int{}, map[int]bool{}
		for idx, row := range t.rows {
			if bp, ok := singleIndex(idx); ok {
				if n, ok := intOf(row[0]); ok && n > 0 {
					m.ports[bp] = n
				}
			}
		}
		return nil
	}
	fresh := false
	if !held(m.at, now, bridgeHold) {
		if err := readPorts(); err != nil {
			return nil, err
		}
		fresh = true
	}
	q := walkColumnRows(ctx, s, maxRows, oidDot1dTpFdbPort, oidDot1dTpFdbStatus)
	if q.status != SectionComplete && q.status != SectionEmpty {
		return nil, orProtocol(q.err)
	}
	// Some agents leave the whole status column out.
	statuses := len(q.data) > 1 && len(q.data[1]) > 0
	type learned struct {
		mac  string
		port int
	}
	var rows []learned
	unknown := false
	q.each(func(o OID, row []Varbind, _ []bool) {
		bp, ok := intOf(row[0])
		if len(o) != 6 || !ok || bp <= 0 {
			return
		}
		// learned(3), or mgmt(5): the address port security keeps on a port.
		if st, ok := intOf(row[1]); statuses && (!ok || st != 3 && st != 5) {
			return
		}
		var mac [6]byte
		for i, b := range o {
			if b > 255 {
				return
			}
			mac[i] = byte(b)
		}
		rows = append(rows, learned{macText(mac[:]), bp})
		if _, mapped := m.ports[bp]; !mapped && !m.strange[bp] {
			unknown = true
		}
	})
	if unknown && !fresh {
		if err := readPorts(); err != nil {
			return nil, err
		}
	}
	var out []FDBEntry
	for _, l := range rows {
		ifIndex, mapped := m.ports[l.port]
		if !mapped {
			m.strange[l.port] = true
			continue
		}
		out = append(out, FDBEntry{MAC: l.mac, FDBID: vlan, IfIndex: ifIndex})
	}
	return out, nil
}

func orProtocol(err *Error) *Error {
	if err == nil {
		return &Error{ErrProtocol, "table not read whole"}
	}
	return err
}
