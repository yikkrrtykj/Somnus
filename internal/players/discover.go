package players

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// ARPLookup provides re-verified cached SNMP ARP entries (collect.Engine.LookupARPEvidence).
type ARPLookup interface {
	LookupARPEvidence(ctx context.Context, ws string, now time.Time) ([]collect.ARPEvidenceEntry, error)
}

// SeatPortLookup provides confirmed switch seat ports parsed from ifAlias.
type SeatPortLookup interface {
	LookupDeviceSeatPorts(ctx context.Context, ws string) ([]collect.DeviceSeatPort, error)
}

// SeatPortMeta carries durable B0 device/port identity metadata for a seat port.
type SeatPortMeta struct {
	DeviceID  string
	PortID    string
	PortName  string
	BootEpoch string
}

// DiscoverResult is the combined static + wired ARP/FDB + wireless scan input to Build.
type DiscoverResult struct {
	Static   []Entry
	Wired    []Entry
	Wireless []Entry
	// Guests are the other devices in the wireless ranges.
	Guests       []Guest
	MACs         map[netip.Addr]string
	SeatPorts    map[SeatKey]SeatPort
	SeatPortMeta map[SeatKey]SeatPortMeta
	Discovery    string
	Warnings     []string
	EarliestExp  time.Time
	// Alternates are, per discovered address, the other addresses the same
	// MAC holds in ARP (a new DHCP lease while the gateway still lists the
	// old one): same seat, not yet part of it (see chooseAddresses).
	Alternates map[string][]Entry
	// Candidates are the alternates to probe now, because the chosen
	// address does not answer.
	Candidates []Entry
	// SkippedLinkDown counts wired candidates seen only on seat ports whose
	// link is down (V1 skipped_link_down).
	SkippedLinkDown int
	// DownPorts are seat ports whose collected ifOperStatus is known and
	// not up, configured and ifAlias seat ports alike (B3-R2-1).
	DownPorts map[SeatKey]bool
	// PortLinks is what the seat ports that are up negotiated (absent when
	// the switch did not say).
	PortLinks map[SeatKey]PortLink
	// ARPObservedAt is the ARP observation time of each discovered address;
	// FDB evidence observed more than EvidenceSkewMax apart never confirms.
	ARPObservedAt map[string]time.Time
	// Pins are the confirmed wired seat bindings in force (stable device
	// and port identity); PinsUnavailable: they could not be read.
	Pins            map[SeatKey]SeatPortMeta
	PinsUnavailable bool
	// Spares are the other ports with the description of a seat (a spare
	// stage switch): by "address#ifIndex", the seat. SeatConflicts are the
	// seats with a PC on more than one of their ports, and where the PC is
	// that is not shown (spare.go).
	Spares        map[string]SeatKey
	SeatConflicts map[SeatKey]SeatPort
	// Occupied are discovered addresses the occupancy check refused (held
	// by another Workspace or domain): never probed, never bound.
	Occupied map[string]string
	// Incomplete: a seat port, ARP or FDB lookup failed, so a player
	// missing from Wired/Wireless may only be unread, not gone.
	Incomplete bool
	// Carried counts players kept from an earlier complete discovery
	// because this one was incomplete.
	Carried int
	// LastOK is, per probed address, the newest trusted successful probe of
	// its current identity (address, seat, network and MAC); absent when
	// none is known. Grace is the red grace (Config.OfflineGrace).
	LastOK map[string]time.Time
	Grace  time.Duration
	// Retained counts players kept within the red grace after discovery
	// stopped finding them.
	Retained int
	// Revoked counts earlier players dropped on contradicting identity
	// evidence (address on another MAC, MAC on another address) before
	// any retention was considered (RC.4 R01).
	Revoked int
}

// Seat port origins: an operator-configured seat port, or a candidate
// parsed from a collected ifAlias (never overrides a configured one).
const (
	SeatPortConfigured = "configured"
	SeatPortIfAlias    = "ifalias_candidate"
)

// EvidenceSkewMax bounds the distance between the ARP observation of an
// address and the FDB observation that places its MAC on a seat port.
const EvidenceSkewMax = 2 * time.Minute

// maxAddrsPerMAC bounds the addresses of one MAC that are told apart by
// probing; more than that is not a player's PC.
const maxAddrsPerMAC = 4

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func minExp(cur, cand time.Time) time.Time {
	if cand.IsZero() {
		return cur
	}
	if cur.IsZero() || cand.Before(cur) {
		return cand
	}
	return cur
}

// Discover merges static configuration with confirmed IF-MIB seat ports,
// bounded SNMP ARP+FDB wired discovery, and ARP-MAC wireless discovery.
// Static golden behaviour is unchanged when arp == nil && seats == nil.
func Discover(ctx context.Context, ws string, c Config, arp ARPLookup, seats SeatPortLookup, fdb FDBLookup, now time.Time) DiscoverResult {
	return discover(ctx, ws, c, arp, seats, fdb, nil, now)
}

// discover is Discover with the ports the seats are on so far: a seat with
// several ports stays where it is while nothing says otherwise.
func discover(ctx context.Context, ws string, c Config, arp ARPLookup, seats SeatPortLookup, fdb FDBLookup, current map[SeatKey]portRef, now time.Time) DiscoverResult {
	res := DiscoverResult{
		Static:        append([]Entry(nil), c.Static...),
		MACs:          make(map[netip.Addr]string, len(c.MACs)),
		SeatPorts:     make(map[SeatKey]SeatPort, len(c.SeatPorts)),
		SeatPortMeta:  map[SeatKey]SeatPortMeta{},
		Discovery:     "static_only",
		Warnings:      append([]string(nil), c.Warnings...),
		DownPorts:     map[SeatKey]bool{},
		PortLinks:     map[SeatKey]PortLink{},
		ARPObservedAt: map[string]time.Time{},
	}
	for k, v := range c.MACs {
		res.MACs[k] = v
	}
	portByDevIf := map[string]SeatKey{}
	// downPorts are seat ports whose collected ifOperStatus is known and not
	// up: like V1 (require_link_up), their stale MAC / ARP entries are skipped.
	downPorts := map[string]bool{}
	for k, sp := range c.SeatPorts {
		sp.Origin = SeatPortConfigured
		res.SeatPorts[k] = sp
		portByDevIf[sp.Device+"#"+strconv.Itoa(sp.IfIndex)] = k
	}
	markLink := func(k SeatKey, pk string, dsp collect.DeviceSeatPort) {
		if dsp.OperStatus != 0 && dsp.OperStatus != 1 {
			downPorts[pk] = true
			res.DownPorts[k] = true
		}
		if l, ok := portLink(dsp); ok {
			res.PortLinks[k] = l
		}
	}
	var several map[SeatKey][]collect.DeviceSeatPort
	addSeat := func(dsp collect.DeviceSeatPort) {
		k, pk := SeatKey{Team: dsp.Team, Seat: dsp.Seat}, portKey(dsp)
		res.SeatPorts[k] = SeatPort{Team: dsp.Team, Seat: dsp.Seat, Device: dsp.Address, IfIndex: dsp.IfIndex, Origin: SeatPortIfAlias}
		portByDevIf[pk] = k
		markLink(k, pk, dsp)
		res.SeatPortMeta[k] = SeatPortMeta{DeviceID: dsp.DeviceID, PortID: dsp.PortID, PortName: dsp.PortName, BootEpoch: dsp.BootEpoch}
	}
	if seats != nil {
		dspList, err := seats.LookupDeviceSeatPorts(ctx, ws)
		if err != nil {
			res.Warnings = append(res.Warnings, "seat_port_lookup_failed")
			res.Incomplete = true
		} else {
			several = severalPorts(dspList, c.SeatPorts)
			for _, dsp := range dspList {
				if cs := several[SeatKey{Team: dsp.Team, Seat: dsp.Seat}]; cs != nil {
					continue // decided once it is known where the PCs are
				}
				k := SeatKey{Team: dsp.Team, Seat: dsp.Seat}
				pk := dsp.Address + "#" + strconv.Itoa(dsp.IfIndex)
				sp := SeatPort{Team: dsp.Team, Seat: dsp.Seat, Device: dsp.Address, IfIndex: dsp.IfIndex, Origin: SeatPortIfAlias}
				if exist, dupSeat := res.SeatPorts[k]; dupSeat {
					if exist.Device == sp.Device && exist.IfIndex == sp.IfIndex {
						// The configured port is collected: same identity and
						// the same known link-down rule as an ifAlias port.
						res.SeatPortMeta[k] = SeatPortMeta{DeviceID: dsp.DeviceID, PortID: dsp.PortID, PortName: dsp.PortName, BootEpoch: dsp.BootEpoch}
						markLink(k, pk, dsp)
					} else {
						res.Warnings = append(res.Warnings, fmt.Sprintf("seat_port_conflict:%d-%d", k.Team, k.Seat))
					}
					continue
				}
				if otherSeat, dupPort := portByDevIf[pk]; dupPort && otherSeat != k {
					res.Warnings = append(res.Warnings, fmt.Sprintf("device_seat_port_conflict:%s", pk))
					continue
				}
				addSeat(dsp)
			}
		}
	}
	settle := func(pcs map[string][]pcOnPort, known bool) {
		for k, ports := range several {
			chosen, other := choosePort(ports, pcs, known, current[k])
			addSeat(ports[chosen])
			for i, p := range ports {
				if i != chosen {
					if res.Spares == nil {
						res.Spares = map[string]SeatKey{}
					}
					res.Spares[portKey(p)] = k
				}
			}
			if other >= 0 {
				if res.SeatConflicts == nil {
					res.SeatConflicts = map[SeatKey]SeatPort{}
				}
				res.SeatConflicts[k] = SeatPort{Team: k.Team, Seat: k.Seat, Device: ports[other].Address, IfIndex: ports[other].IfIndex, Origin: SeatPortIfAlias}
				res.Warnings = append(res.Warnings, fmt.Sprintf("seat_port_conflict:%d-%d", k.Team, k.Seat))
			}
		}
		sort.Strings(res.Warnings)
	}
	if arp == nil {
		settle(nil, false)
		return res
	}
	res.Discovery = "arp_fdb"
	if len(c.WirelessCIDRs) > 0 {
		res.Discovery = "arp_fdb_wireless"
	}
	arpRows, err := arp.LookupARPEvidence(ctx, ws, now)
	if err != nil {
		res.Warnings = append(res.Warnings, "arp_lookup_failed")
		res.Incomplete = true
		settle(nil, false)
		return res
	}

	// Keep only current, confirmed, complete, non-future ARP rows within ARPMaxAge.
	arpMaxAge := c.ARPMaxAge
	if arpMaxAge <= 0 {
		arpMaxAge = 5 * time.Minute
	}
	validARP := make([]collect.ARPEvidenceEntry, 0, len(arpRows))
	// ipMAC: the first MAC of each address; conflictingIP: addresses
	// claimed by more than one distinct MAC.
	ipMAC := make(map[string]string, len(arpRows))
	conflictingIP := map[string]bool{}
	// own are the gateways' own addresses in the ranges.
	own := map[string]bool{}
	for _, r := range arpRows {
		if r.Own {
			own[r.IP] = true
		}
		if !r.Confirmed || r.Incomplete || r.Truncated || r.ObservedAt.After(now.Add(time.Minute)) {
			continue
		}
		if now.Sub(r.ObservedAt) > arpMaxAge {
			continue
		}
		if _, err := netip.ParseAddr(r.IP); err != nil {
			continue
		}
		validARP = append(validARP, r)
		if m, ok := ipMAC[r.IP]; !ok {
			ipMAC[r.IP] = r.MAC
		} else if m != r.MAC {
			conflictingIP[r.IP] = true
		}
	}

	// Reject IPs claiming multiple distinct MACs, keeping deterministic order.
	ipList := make([]string, 0, len(conflictingIP))
	for ip := range conflictingIP {
		ipList = append(ipList, ip)
	}
	sort.Strings(ipList)
	for _, ip := range ipList {
		res.Warnings = append(res.Warnings, "arp_ip_conflict:"+ip)
	}

	type arpCand struct {
		ip       netip.Addr
		ipStr    string
		mac      string
		obsAt    time.Time
		wireless bool
	}
	// Deduplicate clean (ip, mac) pairs keeping freshest observation per IP.
	bestByIP := make(map[string]arpCand, len(ipMAC))
	for _, r := range validARP {
		if conflictingIP[r.IP] {
			continue
		}
		a, _ := netip.ParseAddr(r.IP)
		isW := len(c.WirelessCIDRs) > 0 && contains(c.WirelessCIDRs, a)
		if prev, ok := bestByIP[r.IP]; !ok || r.ObservedAt.After(prev.obsAt) {
			bestByIP[r.IP] = arpCand{ip: a, ipStr: r.IP, mac: r.MAC, obsAt: r.ObservedAt, wireless: isW}
		}
	}
	for ip, cand := range bestByIP {
		res.ARPObservedAt[ip] = cand.obsAt
	}

	// Track MACs having multiple wired or multiple wireless IPs.
	wiredByMAC := map[string][]arpCand{}
	wirelessByMAC := map[string][]arpCand{}
	for _, cand := range bestByIP {
		if res.MACs[cand.ip] == "" {
			res.MACs[cand.ip] = cand.mac
		}
		if cand.wireless {
			wirelessByMAC[cand.mac] = append(wirelessByMAC[cand.mac], cand)
		} else if len(c.WiredCIDRs) == 0 || contains(c.WiredCIDRs, cand.ip) {
			wiredByMAC[cand.mac] = append(wiredByMAC[cand.mac], cand)
		}
	}

	// oneAddress orders the addresses of a MAC (newest ARP first) and
	// returns the one to try first; the others are its alternates.
	alternates := map[string][]arpCand{}
	oneAddress := func(cs []arpCand) arpCand {
		sort.Slice(cs, func(i, j int) bool {
			if !cs[i].obsAt.Equal(cs[j].obsAt) {
				return cs[i].obsAt.After(cs[j].obsAt)
			}
			return cs[i].ip.Less(cs[j].ip)
		})
		if len(cs) > 1 {
			alternates[cs[0].ipStr] = cs[1:]
		}
		return cs[0]
	}
	found := func(cand arpCand, e Entry) Entry {
		e.Address = cand.ipStr
		for _, a := range alternates[cand.ipStr] {
			o := e
			o.Address = a.ipStr
			if res.Alternates == nil {
				res.Alternates = map[string][]Entry{}
			}
			res.Alternates[cand.ipStr] = append(res.Alternates[cand.ipStr], o)
		}
		return e
	}

	staticIPs := map[string]bool{}
	for _, s := range c.Static {
		staticIPs[s.Address] = true
	}

	// A configured address already covers the device: none of its other
	// addresses is discovered.
	hasStatic := func(cs []arpCand) bool {
		for _, c := range cs {
			if staticIPs[c.ipStr] {
				return true
			}
		}
		return false
	}

	// Wired discovery: unambiguous confirmed ARP in wired scope + classified FDB on a seat port.
	var wiredCands []arpCand
	var wMACKeys []string
	for mac := range wiredByMAC {
		wMACKeys = append(wMACKeys, mac)
	}
	sort.Strings(wMACKeys)
	for _, mac := range wMACKeys {
		cs := wiredByMAC[mac]
		if len(cs) > maxAddrsPerMAC {
			res.Warnings = append(res.Warnings, "wired_mac_multiple_ips:"+mac)
			continue
		}
		if !hasStatic(cs) {
			wiredCands = append(wiredCands, oneAddress(cs))
		}
	}

	pol := inventory.FDBEvidencePolicy{FDBIDs: c.FDBIDs, MaxAge: c.FDBMaxAge}
	if len(several) > 0 {
		var cands []pcCand
		for _, c := range wiredCands {
			cands = append(cands, pcCand{c.mac, c.obsAt})
		}
		// A configured address is a PC at its port as well.
		for ip := range staticIPs {
			if c, ok := bestByIP[ip]; ok && !c.wireless {
				cands = append(cands, pcCand{c.mac, c.obsAt})
			}
		}
		pcs, ok := pcsOnPorts(ctx, ws, several, cands, fdb, pol, now)
		settle(pcs, ok)
	}
	confirmedWiredMAC := map[string]SeatKey{}
	ambiguousMAC := map[string]bool{}
	if fdb != nil && len(res.SeatPorts) > 0 {
		for _, cand := range wiredCands {
			locs, err := fdb.LookupFDBEvidence(ctx, ws, cand.mac, pol, now)
			if err != nil {
				res.Warnings = append(res.Warnings, "fdb_lookup_failed")
				res.Incomplete = true
				break
			}
			confirmedSeats := map[SeatKey]time.Time{}
			suspectedSeats := map[SeatKey]time.Time{}
			confirmedOther := 0
			linkDown := false
			for _, l := range locs {
				pk := l.Address + "#" + strconv.Itoa(l.IfIndex)
				if _, spare := res.Spares[pk]; spare {
					continue
				}
				sk, onSeat := portByDevIf[pk]
				if onSeat && downPorts[pk] {
					linkDown = true
					continue
				}
				level := l.Evidence.Level
				if onSeat && level == inventory.FDBConfirmed && !stableOnSeat(l, res.SeatPortMeta[sk], cand.obsAt) {
					// Another port identity on the seat's ifIndex, or
					// ARP/FDB observed too far apart: weak evidence only.
					level = inventory.FDBSuspected
				}
				switch level {
				case inventory.FDBConfirmed:
					if onSeat {
						confirmedSeats[sk] = minExp(confirmedSeats[sk], l.ObservedAt.Add(c.FDBMaxAge))
					} else {
						confirmedOther++
					}
				case inventory.FDBSuspected:
					if onSeat {
						suspectedSeats[sk] = minExp(suspectedSeats[sk], l.ObservedAt.Add(c.FDBMaxAge))
					}
				}
			}
			if linkDown && len(confirmedSeats) == 0 && len(suspectedSeats) == 0 {
				res.SkippedLinkDown++
				continue
			}
			if len(confirmedSeats) > 1 {
				res.Warnings = append(res.Warnings, "fdb_mac_multiple_seats:"+cand.mac)
				ambiguousMAC[cand.mac] = true
				continue
			}
			if len(confirmedSeats) == 1 {
				for sk, fdbExp := range confirmedSeats {
					res.Wired = append(res.Wired, found(cand, Entry{Team: sk.Team, Seat: sk.Seat, Network: NetworkWired, Source: "arp_fdb"}))
					if confirmedOther == 0 {
						if prev, ok := confirmedWiredMAC[cand.mac]; ok && prev != sk {
							ambiguousMAC[cand.mac] = true
						} else {
							confirmedWiredMAC[cand.mac] = sk
						}
					}
					res.EarliestExp = minExp(res.EarliestExp, cand.obsAt.Add(arpMaxAge))
					res.EarliestExp = minExp(res.EarliestExp, fdbExp)
				}
				continue
			}
			if confirmedOther == 0 && len(suspectedSeats) == 1 {
				for sk, fdbExp := range suspectedSeats {
					res.Wired = append(res.Wired, found(cand, Entry{Team: sk.Team, Seat: sk.Seat, Network: NetworkWired, Source: "arp_fdb"}))
					res.EarliestExp = minExp(res.EarliestExp, cand.obsAt.Add(arpMaxAge))
					res.EarliestExp = minExp(res.EarliestExp, fdbExp)
				}
			}
		}
	}

	// Wireless discovery: ARP in WirelessCIDRs whose MAC uniquely identifies a known seat MAC.
	if len(c.WirelessCIDRs) > 0 {
		macToSeat := map[string]SeatKey{}
		addMACSeat := func(mac string, sk SeatKey) {
			if mac == "" || ambiguousMAC[mac] {
				return
			}
			if prev, ok := macToSeat[mac]; ok && prev != sk {
				ambiguousMAC[mac] = true
				delete(macToSeat, mac)
				res.Warnings = append(res.Warnings, "seat_mac_ambiguous:"+mac)
				return
			}
			macToSeat[mac] = sk
		}
		for _, se := range c.Static {
			if a, err := netip.ParseAddr(se.Address); err == nil {
				addMACSeat(res.MACs[a], SeatKey{se.Team, se.Seat})
			}
		}
		for mac, sk := range confirmedWiredMAC {
			addMACSeat(mac, sk)
		}
		var wlMACKeys []string
		for mac := range wirelessByMAC {
			wlMACKeys = append(wlMACKeys, mac)
		}
		sort.Strings(wlMACKeys)
		for _, mac := range wlMACKeys {
			cs := wirelessByMAC[mac]
			if len(cs) > maxAddrsPerMAC {
				res.Warnings = append(res.Warnings, "wireless_mac_multiple_ips:"+mac)
				continue
			}
			if hasStatic(cs) || ambiguousMAC[mac] {
				continue
			}
			cand := oneAddress(cs)
			if sk, ok := macToSeat[mac]; ok {
				res.Wireless = append(res.Wireless, found(cand, Entry{Team: sk.Team, Seat: sk.Seat, Network: NetworkWireless, Source: "wireless_scan"}))
				res.EarliestExp = minExp(res.EarliestExp, cand.obsAt.Add(arpMaxAge))
				delete(wirelessByMAC, mac)
			}
		}
		for mac, cs := range wirelessByMAC {
			for _, cand := range cs {
				if !staticIPs[cand.ipStr] && !own[cand.ipStr] {
					res.Guests = append(res.Guests, Guest{Address: cand.ipStr, MAC: mac, SeenAt: cand.obsAt})
				}
			}
		}
		res.Guests = sortGuests(res.Guests)
	}

	sortEntries(res.Wired)
	sortEntries(res.Wireless)
	return res
}

// stableOnSeat: a confirmed FDB location on the seat's address and ifIndex
// places the MAC on the seat only with a mapped stable port identity equal
// to the collected seat port's (when known), observed within
// EvidenceSkewMax of the address's ARP observation (when known).
func stableOnSeat(l collect.FDBEvidenceLocation, meta SeatPortMeta, arpAt time.Time) bool {
	if !l.PortMapped || l.DeviceID == "" || l.PortID == "" {
		return false
	}
	if meta.PortID != "" && (meta.DeviceID != l.DeviceID || meta.PortID != l.PortID) {
		return false
	}
	return arpAt.IsZero() || absDur(l.ObservedAt.Sub(arpAt)) <= EvidenceSkewMax
}
