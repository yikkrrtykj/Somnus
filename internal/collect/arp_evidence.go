package collect

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect/sched"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// ARPEvidenceEntry is one cached SNMP ARP entry checked against current B0 device attribution.
type ARPEvidenceEntry struct {
	Address    string    `json:"address"`
	DeviceID   string    `json:"device_id,omitempty"`
	BootEpoch  string    `json:"boot_epoch,omitempty"`
	IP         string    `json:"ip"`
	MAC        string    `json:"mac"`
	IfIndex    int       `json:"if_index"`
	ObservedAt time.Time `json:"observed_at"`
	Confirmed  bool      `json:"confirmed"`
	Incomplete bool      `json:"incomplete,omitempty"`
	Truncated  bool      `json:"truncated,omitempty"`
	// Own: the switch's own address, or one configured on it by hand
	// (static or local in the ARP table), not a device it heard.
	Own bool `json:"own,omitempty"`
}

// DeviceSeatPort is a stage switch seat port discovered from IF-MIB ifAlias ("team X-Y").
type DeviceSeatPort struct {
	Team      int    `json:"team"`
	Seat      int    `json:"seat"`
	Address   string `json:"device"`
	DeviceID  string `json:"device_id"`
	BootEpoch string `json:"boot_epoch"`
	IfIndex   int    `json:"if_index"`
	PortID    string `json:"port_id"`
	PortName  string `json:"port_name"`
	// OperStatus is the IF-MIB ifOperStatus of the port at the collection
	// (1 up; 0 not reported).
	OperStatus int `json:"oper_status,omitempty"`
	// SpeedMbps and HalfDuplex are what the port negotiated, read by the
	// seat lane while the port is up (0 / false: not known).
	SpeedMbps  int  `json:"speed_mbps,omitempty"`
	HalfDuplex bool `json:"half_duplex,omitempty"`
}

type seatDevicePorts struct {
	ws, address string
	deviceID    string
	bootEpoch   string
	updatedAt   time.Time
	ports       []DeviceSeatPort
	// linksAt is the last read of the ports' speed and duplex.
	linksAt time.Time
}

// seatAliasRe is V1 TEAM_RE (generate-player-targets.py): "team X-Y" anywhere
// in the alias, first match (re.search), case-insensitive.
var seatAliasRe = regexp.MustCompile(`(?i)team\s*0*(\d+)\s*[-_]\s*0*(\d+)`)

// parseSeatAlias returns the team and seat an ifAlias names. V2 additionally
// bounds team to 1..999 and seat to 1..99.
func parseSeatAlias(alias string) (team, seat int, ok bool) {
	m := seatAliasRe.FindStringSubmatch(alias)
	if m == nil {
		return 0, 0, false
	}
	team, err1 := strconv.Atoi(m[1])
	seat, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil || team < 1 || team > 999 || seat < 1 || seat > 99 {
		return 0, 0, false
	}
	return team, seat, true
}

func (e *Engine) runARP(ctx context.Context, info sched.RunInfo, ws string, t Target) sched.Outcome {
	s, err := e.session(ctx, ws, t)
	return e.readARP(ctx, info, ws, t, s, err, nil)
}

// readARP reads the ARP table, or its part in vlans when the rest is known.
func (e *Engine) readARP(ctx context.Context, info sched.RunInfo, ws string, t Target, s *snmp.Session, err error, vlans []int) sched.Outcome {
	if err != nil {
		return sched.Outcome{Status: sched.StatusError, ErrorCategory: snmp.Category(err)}
	}
	r := snmp.Collector{MaxARPRows: e.d.MaxARPRows, ARPVLANs: vlans, Memo: e.memo(ws, t)}.Collect(ctx, s, map[string]bool{snmp.CapSystem: true, snmp.CapARP: true})
	_ = s.Close()
	e.hook("network_done")
	out := outcomeOf(r)
	if !r.SystemOK {
		return out
	}
	sec := r.Sections[snmp.CapARP]
	if sec.Status == snmp.SectionUnsupported || sec.Status == snmp.SectionNotRequested {
		return out
	}
	sub, end, ok := e.commit(ctx, info)
	if !ok {
		out.Status, out.ErrorCategory = sched.StatusCanceled, "commit_refused"
		return out
	}
	defer end()
	e.count(e.gaps, "arp_invalid", int64(r.ARPInvalid))
	address := t.Address.String()
	attr, err := e.attribute(sub, ws, address, r)
	if err != nil {
		e.count(e.counters, "arp_attribution_errors", 1)
		out.Status, out.ErrorCategory = sched.StatusError, "attribution"
		return out
	}
	if !attr.Confirmed {
		e.count(e.gaps, "arp_unconfirmed_attribution", 1)
	}
	if !e.workspaceActive(sub, ws) {
		e.count(e.counters, "arp_publish_refused_inactive", 1)
		e.d.ARP.ForgetWorkspace(ws)
		e.forgetSeatPortsWorkspace(ws)
		out.Status, out.ErrorCategory = sched.StatusCanceled, "workspace_inactive"
		return out
	}
	res := e.d.ARP.UpdateInterfaces(ws, address, attr, r.Finished, r.ARP, sec.Usable(), r.ARPInterfaces)
	if !e.workspaceActive(sub, ws) {
		e.count(e.counters, "arp_publish_withdrawn_inactive", 1)
		e.d.ARP.ForgetWorkspace(ws)
		e.forgetSeatPortsWorkspace(ws)
		out.Status, out.ErrorCategory = sched.StatusCanceled, "workspace_inactive"
		return out
	}
	switch {
	case res.Rejected:
		e.count(e.counters, "arp_devices_rejected", 1)
	case res.Late:
		e.count(e.counters, "arp_late", 1)
	}
	if res.Truncated {
		e.count(e.gaps, "arp_truncated", 1)
	}
	return out
}

// LookupARPEvidence returns fresh cached ARP entries for ws, re-verified in one
// B0 read transaction against active workspace and current device/boot_epoch identity.
func (e *Engine) LookupARPEvidence(ctx context.Context, ws string, now time.Time) ([]ARPEvidenceEntry, error) {
	locs := e.d.ARP.SnapshotWorkspace(ws, now)
	var claims []inventory.FDBClaim
	seenAddr := map[string]bool{}
	for _, l := range locs {
		if l.Attribution == snmp.FDBConfirmed {
			k := l.Address + "|" + l.DeviceID + "|" + l.BootEpoch
			if !seenAddr[k] {
				seenAddr[k] = true
				claims = append(claims, inventory.FDBClaim{Address: l.Address, DeviceID: l.DeviceID, Epoch: l.BootEpoch})
			}
		}
	}
	active, verdicts, err := e.d.Inventory.VerifyFDBClaims(ctx, ws, snmp.ObservationSource, claims)
	if err != nil {
		return nil, err
	}
	if !active {
		e.d.ARP.ForgetWorkspace(ws)
		e.forgetSeatPortsWorkspace(ws)
		e.count(e.counters, "arp_lookup_inactive", 1)
		return nil, nil
	}
	badClaims := map[string]bool{}
	for n, verdict := range verdicts {
		if verdict != inventory.FDBClaimCurrent {
			c := claims[n]
			badClaims[c.Address+"|"+c.DeviceID+"|"+c.Epoch] = true
			e.count(e.counters, "arp_lookup_"+verdict, 1)
		}
	}
	out := make([]ARPEvidenceEntry, len(locs))
	for i, l := range locs {
		conf := l.Attribution == snmp.FDBConfirmed && !badClaims[l.Address+"|"+l.DeviceID+"|"+l.BootEpoch]
		ent := ARPEvidenceEntry{
			Address: l.Address, IP: l.IP, MAC: l.MAC, IfIndex: l.IfIndex,
			ObservedAt: l.ObservedAt, Confirmed: conf, Incomplete: l.Incomplete, Truncated: l.Truncated, Own: l.Own,
		}
		if conf {
			ent.DeviceID, ent.BootEpoch = l.DeviceID, l.BootEpoch
		}
		out[i] = ent
	}
	return out, nil
}

func (e *Engine) clearSeatPorts(ws, address string) {
	e.mu.Lock()
	delete(e.seatPorts, ws+"|"+address)
	e.mu.Unlock()
}

func (e *Engine) forgetSeatPortsWorkspace(ws string) {
	prefix := ws + "|"
	e.mu.Lock()
	for k := range e.seatPorts {
		if strings.HasPrefix(k, prefix) {
			delete(e.seatPorts, k)
		}
	}
	e.mu.Unlock()
}

// updateSeatPorts records seat ports parsed from IF-MIB ifAlias when inventory
// acceptance & B0 attribution confirm current verified device, epoch, and port mappings.
func (e *Engine) updateSeatPorts(ctx context.Context, ws, address string, r snmp.Report) {
	if !r.Sections[snmp.CapIfMIB].Usable() {
		return
	}
	attr, err := e.attribute(ctx, ws, address, r)
	if err != nil {
		// One failed database read says nothing about the switch: keep the
		// ports (LookupDeviceSeatPorts checks them against B0 at each use).
		return
	}
	if !attr.Confirmed || attr.DeviceID == "" {
		e.clearSeatPorts(ws, address)
		return
	}
	e.rememberPortOper(ws, address, attr, r)
	var found []DeviceSeatPort
	for _, itf := range r.Interfaces {
		if itf.IfIndex <= 0 {
			continue
		}
		portID := attr.Ports[itf.IfIndex]
		if portID == "" {
			continue
		}
		team, seat, ok := parseSeatAlias(itf.Alias)
		if !ok {
			continue
		}
		found = append(found, DeviceSeatPort{
			Team: team, Seat: seat, Address: address, DeviceID: attr.DeviceID,
			BootEpoch: attr.Epoch, IfIndex: itf.IfIndex, PortID: portID, PortName: itf.Name, OperStatus: itf.OperStatus,
		})
	}
	e.mu.Lock()
	var linksAt time.Time
	if old, ok := e.seatPorts[ws+"|"+address]; ok && old.deviceID == attr.DeviceID && old.bootEpoch == attr.Epoch {
		keepSeatLinks(found, old.ports)
		linksAt = old.linksAt
	}
	if len(found) == 0 {
		delete(e.seatPorts, ws+"|"+address)
	} else {
		e.seatPorts[ws+"|"+address] = seatDevicePorts{
			ws: ws, address: address, deviceID: attr.DeviceID, bootEpoch: attr.Epoch,
			updatedAt: r.Finished, ports: found, linksAt: linksAt,
		}
	}
	e.mu.Unlock()
}

// LookupDeviceSeatPorts returns discovered switch seat ports whose device
// identity, boot epoch, and port-to-ifIndex mapping are still current in B0.
func (e *Engine) LookupDeviceSeatPorts(ctx context.Context, ws string) ([]DeviceSeatPort, error) {
	e.mu.Lock()
	var cand []DeviceSeatPort
	prefix := ws + "|"
	for k, sp := range e.seatPorts {
		if strings.HasPrefix(k, prefix) {
			cand = append(cand, sp.ports...)
		}
	}
	e.mu.Unlock()
	if len(cand) == 0 {
		if active, _, err := e.d.Inventory.VerifyFDBClaims(ctx, ws, snmp.ObservationSource, nil); err != nil {
			return nil, err
		} else if !active {
			e.forgetSeatPortsWorkspace(ws)
			return nil, nil
		}
		return nil, nil
	}
	claims := make([]inventory.FDBClaim, len(cand))
	for i, sp := range cand {
		claims[i] = inventory.FDBClaim{Address: sp.Address, DeviceID: sp.DeviceID, Epoch: sp.BootEpoch, IfIndex: sp.IfIndex, PortID: sp.PortID}
	}
	active, verdicts, err := e.d.Inventory.VerifyFDBClaims(ctx, ws, snmp.ObservationSource, claims)
	if err != nil {
		return nil, err
	}
	if !active {
		e.forgetSeatPortsWorkspace(ws)
		return nil, nil
	}
	var out []DeviceSeatPort
	for i, sp := range cand {
		if verdicts[i] == inventory.FDBClaimCurrent {
			out = append(out, sp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Team != out[j].Team {
			return out[i].Team < out[j].Team
		}
		if out[i].Seat != out[j].Seat {
			return out[i].Seat < out[j].Seat
		}
		if out[i].Address != out[j].Address {
			return out[i].Address < out[j].Address
		}
		return out[i].IfIndex < out[j].IfIndex
	})
	return out, nil
}

// runSeatFDB is the seat lane of a switch (Issue #227): while inventory
// has found seat ports on it, it reads the FDB like runFDB and the seat
// ports' ifOperStatus, so a phone swapped at a seat is placed within
// SeatFDBPeriod instead of at the next FDB and inventory polls. Without
// seat ports it sends nothing.
func (e *Engine) runSeatFDB(ctx context.Context, info sched.RunInfo, ws string, t Target) sched.Outcome {
	address := t.Address.String()
	idx := e.seatIfIndexes(ws, address)
	if len(idx) == 0 {
		return sched.Outcome{Status: sched.StatusOK}
	}
	s, err := e.seatSession(ctx, t)
	if err != nil {
		return sched.Outcome{Status: sched.StatusError, ErrorCategory: snmp.Category(err)}
	}
	c := e.fdbCollector(ctx, ws, t, idx)
	r := c.Collect(ctx, s, map[string]bool{snmp.CapSystem: true, snmp.CapFDB: true})
	var oper map[int]int
	var links map[int]seatLink
	if r.SystemOK {
		oper = seatOperStatus(ctx, s, idx)
		if e.seatLinksDue(ws, address, oper, time.Now()) {
			links = seatLinks(ctx, s, idx, oper)
		}
	}
	u := s.Usage()
	_ = s.Close()
	e.hook("network_done")
	out := outcomeOf(r)
	out.Requests, out.Bytes = u.Requests, u.BytesReceived
	if !r.SystemOK {
		return out
	}
	out, attr, published := e.publishFDB(ctx, info, ws, t, r, out)
	if published {
		e.askedForAPs(ws, address, c, attr.Confirmed, r.Finished)
	}
	if published && attr.Confirmed {
		e.updateSeatOper(ws, address, attr, oper, links)
	}
	return out
}

// runSeatARP is the ARP seat lane (Issue #227): the ARP table of an ARP
// source is read every SeatARPPeriod while the Workspace has seat ports,
// so a new phone's address is known as soon as its MAC is on a seat.
func (e *Engine) runSeatARP(ctx context.Context, info sched.RunInfo, ws string, t Target) sched.Outcome {
	if !e.hasSeatPorts(ws) {
		return sched.Outcome{Status: sched.StatusOK}
	}
	s, err := e.seatSession(ctx, t)
	return e.readARP(ctx, info, ws, t, s, err, e.seatVLANs(ws, t, time.Now()))
}

// seatVLANs are the VLANs the seat lane reads the ARP entries of: those of
// the players and any other that a device on a seat port is in now. nil, the
// whole table, when that is not known of every device, a player may be
// known by address alone, or the rest of the table is not cached. The rest
// is read every ARP period (runARP).
func (e *Engine) seatVLANs(ws string, t Target, now time.Time) []int {
	if !t.SeatsByPort || len(t.PlayerVLANs) == 0 || !e.d.ARP.HasTable(ws, t.Address.String()) {
		return nil
	}
	vlans := slices.Clone(t.PlayerVLANs)
	for _, d := range e.d.FDB.SnapshotWorkspace(ws, now) {
		seats := e.seatIfIndexes(ws, d.Address)
		for _, x := range d.Entries {
			switch {
			case !slices.Contains(seats, x.IfIndex) || slices.Contains(vlans, x.FDBID):
			case x.FDBID == 0:
				return nil
			default:
				vlans = append(vlans, x.FDBID)
			}
		}
	}
	return vlans
}

func (e *Engine) seatIfIndexes(ws, address string) []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	sp, ok := e.seatPorts[ws+"|"+address]
	if !ok {
		return nil
	}
	out := make([]int, 0, len(sp.ports))
	for _, p := range sp.ports {
		out = append(out, p.IfIndex)
	}
	return out
}

func (e *Engine) hasSeatPorts(ws string) bool {
	prefix := ws + "|"
	e.mu.Lock()
	defer e.mu.Unlock()
	for k, sp := range e.seatPorts {
		if strings.HasPrefix(k, prefix) && len(sp.ports) > 0 {
			return true
		}
	}
	return false
}

var oidIfOperStatus = snmp.OID{1, 3, 6, 1, 2, 1, 2, 2, 1, 8}

// seatOperStatus GETs ifOperStatus of the seat ports; a port the agent
// does not answer for is left out (its last known status stays).
func seatOperStatus(ctx context.Context, s *snmp.Session, idx []int) map[int]int {
	oids := make([]snmp.OID, 0, len(idx))
	for _, i := range idx {
		oids = append(oids, append(append(snmp.OID(nil), oidIfOperStatus...), uint32(i)))
	}
	got, _ := s.Get(ctx, oids)
	out := make(map[int]int, len(got))
	for _, i := range idx {
		v, ok := got[append(append(snmp.OID(nil), oidIfOperStatus...), uint32(i)).String()]
		if !ok {
			continue
		}
		if n, isInt := v.AsInt(); isInt && n >= 1 && n <= 7 {
			out[i] = int(n)
		}
	}
	return out
}

var (
	oidIfHighSpeed      = snmp.OID{1, 3, 6, 1, 2, 1, 31, 1, 1, 1, 15} // Mbit/s
	oidDot3DuplexStatus = snmp.OID{1, 3, 6, 1, 2, 1, 10, 7, 2, 1, 19} // 1 unknown, 2 half, 3 full
)

// seatLink is what a seat port negotiated.
type seatLink struct {
	speedMbps  int
	halfDuplex bool
}

// seatLinksEvery is how often the speed and duplex of seat ports that
// stayed up are read again: they only change when the port comes up anew,
// which a read every SeatFDBPeriod can miss.
const seatLinksEvery = time.Minute

// seatLinksDue reports whether to read what the seat ports negotiated: a
// port came up, one that is up has no speed yet, or seatLinksEvery passed.
func (e *Engine) seatLinksDue(ws, address string, oper map[int]int, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	sp := e.seatPorts[ws+"|"+address]
	if now.Sub(sp.linksAt) >= seatLinksEvery {
		return true
	}
	for _, p := range sp.ports {
		if oper[p.IfIndex] == 1 && (p.OperStatus != 1 || p.SpeedMbps == 0) {
			return true
		}
	}
	return false
}

// seatLinks GETs the speed and duplex of the seat ports that are up (a
// port that is down has no negotiated speed). An agent without one of the
// objects leaves that value unknown.
func seatLinks(ctx context.Context, s *snmp.Session, idx []int, oper map[int]int) map[int]seatLink {
	at := func(col snmp.OID, i int) snmp.OID { return append(append(snmp.OID(nil), col...), uint32(i)) }
	var oids []snmp.OID
	for _, i := range idx {
		if oper[i] == 1 {
			oids = append(oids, at(oidIfHighSpeed, i), at(oidDot3DuplexStatus, i))
		}
	}
	if len(oids) == 0 {
		return nil
	}
	got, _ := s.Get(ctx, oids)
	out := map[int]seatLink{}
	for _, i := range idx {
		var l seatLink
		v, answered := got[at(oidIfHighSpeed, i).String()]
		if !answered {
			continue
		}
		if n, ok := v.AsInt(); ok && n > 0 && n <= 1_000_000 {
			l.speedMbps = int(n)
		}
		if n, ok := got[at(oidDot3DuplexStatus, i).String()].AsInt(); ok {
			l.halfDuplex = n == 2
		}
		out[i] = l
	}
	return out
}

// keepSeatLinks carries the negotiated speed and duplex over an inventory
// read, which does not read them, for ports that are still up.
func keepSeatLinks(ports, old []DeviceSeatPort) {
	was := make(map[string]DeviceSeatPort, len(old))
	for _, p := range old {
		was[p.PortID] = p
	}
	for i := range ports {
		if o, ok := was[ports[i].PortID]; ok && ports[i].OperStatus == 1 && o.OperStatus == 1 && o.IfIndex == ports[i].IfIndex {
			ports[i].SpeedMbps, ports[i].HalfDuplex = o.SpeedMbps, o.HalfDuplex
		}
	}
}

// updateSeatOper refreshes the recorded seat ports' ifOperStatus, only
// while they still belong to the same confirmed device and boot epoch as
// this run; a port whose index is no longer mapped in the epoch is left.
func (e *Engine) updateSeatOper(ws, address string, attr snmp.FDBAttribution, oper map[int]int, links map[int]seatLink) {
	if len(oper) == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	sp, ok := e.seatPorts[ws+"|"+address]
	if !ok || sp.deviceID != attr.DeviceID || sp.bootEpoch != attr.Epoch {
		return
	}
	ports := append([]DeviceSeatPort(nil), sp.ports...)
	for i := range ports {
		st, ok := oper[ports[i].IfIndex]
		if !ok || attr.Ports[ports[i].IfIndex] != ports[i].PortID {
			continue
		}
		ports[i].OperStatus = st
		if l, ok := links[ports[i].IfIndex]; ok {
			ports[i].SpeedMbps, ports[i].HalfDuplex = l.speedMbps, l.halfDuplex
		} else if st != 1 {
			ports[i].SpeedMbps, ports[i].HalfDuplex = 0, false
		}
	}
	sp.ports = ports
	if links != nil {
		sp.linksAt = time.Now()
	}
	e.seatPorts[ws+"|"+address] = sp
}
