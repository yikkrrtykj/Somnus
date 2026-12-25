package snmp

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
)

// An AP stands in the VLAN of its own management, which a Cisco IOS switch
// shows only to the community "name@VLAN" (fdb_vlan.go). The table of that
// VLAN is not walked for a handful of APs: each MAC is asked for by itself,
// all of them in a few GETs, and only every apHold.

const (
	apHold = 5 * time.Minute
	// maxAPs and maxAPVLANs bound one search.
	maxAPs     = 256
	maxAPVLANs = 8
)

// apMemo is where the APs were found last on this agent.
type apMemo struct {
	at      time.Time
	macs    []string
	vlans   []int
	entries []FDBEntry
}

// apFDB adds the port of each AP the tables read so far do not show. What
// the last search found is added in between, so every published table has
// the APs. A search that fails leaves the rest of the report as it is.
func (c Collector) apFDB(ctx context.Context, s *Session, r *Report) {
	sec := r.Sections[CapFDB]
	if len(c.APs) == 0 || len(c.APVLANs) == 0 || !sec.Usable() && sec.Status != SectionUnsupported ||
		!strings.HasPrefix(r.System.SysObjectID+".", ciscoEnterprise) {
		return
	}
	m := &c.Memo.aps
	if !held(m.at, r.SystemAt, apHold) || !slices.Equal(m.macs, c.APs) || !slices.Equal(m.vlans, c.APVLANs) {
		last := m.entries
		*m = apMemo{at: r.SystemAt, macs: slices.Clone(c.APs), vlans: slices.Clone(c.APVLANs)}
		for i, v := range c.APVLANs {
			// The tables without a VLAN are those of VLAN 1.
			if v <= 1 || i >= maxAPVLANs {
				continue
			}
			if ctx.Err() != nil || s.budget() != nil {
				m.at = time.Time{}
				break
			}
			found, ok := c.findAPs(ctx, s, r, v)
			if !ok {
				for _, e := range last {
					if e.FDBID == v {
						found = append(found, e)
					}
				}
			}
			m.entries = append(m.entries, found...)
		}
	}
	known := map[string]bool{}
	for _, e := range r.FDB {
		known[e.MAC] = true
	}
	n := len(r.FDB)
	for _, e := range m.entries {
		if !known[e.MAC] {
			known[e.MAC] = true
			r.FDB = append(r.FDB, e)
		}
	}
	if len(r.FDB) > n {
		r.Sections[CapFDB] = Section{Status: SectionComplete, Rows: len(r.FDB)}
	}
}

// findAPs asks one VLAN for the APs that are in no table yet. ok is false
// when the VLAN did not answer; one that never does is left alone for a
// while, like in vlanFDB.
func (c Collector) findAPs(ctx context.Context, s *Session, r *Report, vlan int) (out []FDBEntry, ok bool) {
	m := c.Memo.vlan(vlan)
	if m.fails >= vlanFails && held(m.failed, r.SystemAt, bridgeHold) {
		return nil, true
	}
	shown := map[string]bool{}
	for _, e := range r.FDB {
		shown[e.MAC] = true
	}
	var ask []string
	var oids []OID
	for _, mac := range c.APs {
		if o, good := macIndex(mac); good && !shown[mac] && len(ask) < maxAPs {
			ask, oids = append(ask, mac), append(oids, append(slices.Clone(oidDot1dTpFdbPort), o...))
		}
	}
	if len(ask) == 0 {
		return nil, true
	}
	defer s.inVLAN(vlan, m.sizes)()
	got, err := s.Get(ctx, oids)
	if err != nil {
		m.fails, m.failed = m.fails+1, r.SystemAt
		return nil, false
	}
	m.fails = 0
	ports, at := map[int]int{}, map[string]int{}
	var portOIDs []OID
	for i, mac := range ask {
		bp, isInt := intOf(got[oids[i].String()])
		if !isInt || bp <= 0 {
			continue
		}
		at[mac] = bp
		if _, dup := ports[bp]; !dup {
			ports[bp] = 0
			portOIDs = append(portOIDs, append(slices.Clone(oidDot1dBasePortIfIndex), uint32(bp)))
		}
	}
	if len(at) == 0 {
		return nil, true
	}
	if got, err = s.Get(ctx, portOIDs); err != nil {
		return nil, false
	}
	for bp := range ports {
		ports[bp], _ = intOf(got[append(slices.Clone(oidDot1dBasePortIfIndex), uint32(bp)).String()])
	}
	for _, mac := range ask {
		if n := ports[at[mac]]; n > 0 {
			out = append(out, FDBEntry{MAC: mac, FDBID: vlan, IfIndex: n})
		}
	}
	return out, true
}

// macIndex is a MAC as the index of the bridge tables.
func macIndex(mac string) (OID, bool) {
	parts := strings.Split(mac, ":")
	if len(parts) != 6 {
		return nil, false
	}
	out := make(OID, 0, 6)
	for _, p := range parts {
		n, err := strconv.ParseUint(p, 16, 8)
		if err != nil {
			return nil, false
		}
		out = append(out, uint32(n))
	}
	return out, true
}
