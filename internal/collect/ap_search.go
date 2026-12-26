package collect

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect/sched"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// AP is an access point of a Workspace as its controller lists it.
type AP struct{ MAC, Address string }

// apSearchAge is how long one answer to "which APs, in which VLANs" is
// used: it changes when an AP is added or moved to another network.
const apSearchAge = time.Minute

// apAsked is what a switch was asked for in its table reads since the start.
type apAsked struct {
	at          time.Time
	known       bool // the last read was put to a device
	macs, vlans map[string]bool
}

// apReadGap is the least time between two table reads of a switch for APs.
const apReadGap = 30 * time.Second

type apSearch struct {
	at    time.Time
	macs  []string
	vlans []int
}

// SetAPs installs the source of the APs (before Apply).
func (e *Engine) SetAPs(f func(ws string) []AP) { e.aps = f }

// vlanInterface: Vl101 and Vlan101 of a switch, ethernet0/2.101 of a
// firewall that is the gateway of the VLAN.
var vlanInterface = regexp.MustCompile(`(?i)^(?:vl|vlan|vlanif|vlan-interface|irb\.)\s?(\d{1,4})$|\.(\d{1,4})$`)

// apsOf are the MACs of the Workspace's APs and the VLANs to look for them
// in: that of the interface their gateway has their addresses on, and the
// player VLANs for an AP no gateway has heard of.
func (e *Engine) apsOf(ctx context.Context, ws string, playerVLANs []int, now time.Time) ([]string, []int) {
	if e.aps == nil {
		return nil, nil
	}
	e.mu.Lock()
	known, ok := e.apSearch[ws]
	e.mu.Unlock()
	age := apSearchAge
	if len(known.vlans) == 0 {
		age = apReadGap / 2 // just started: the next answer has more
	}
	if ok && now.Sub(known.at) < age {
		return known.macs, known.vlans
	}
	next := apSearch{at: now}
	where := map[string]bool{}
	for _, a := range e.aps(ws) {
		if a.MAC != "" {
			next.macs = append(next.macs, a.MAC)
			where[a.Address] = false
		}
	}
	slices.Sort(next.macs)
	next.macs = slices.Compact(next.macs)
	if len(next.macs) > 0 {
		rows, err := e.LookupARPEvidence(ctx, ws, now)
		if err != nil {
			return known.macs, known.vlans
		}
		add := func(v int) {
			if v >= 1 && v <= 4094 && !slices.Contains(next.vlans, v) {
				next.vlans = append(next.vlans, v)
			}
		}
		e.mu.Lock()
		for _, r := range rows {
			if _, ours := where[r.IP]; !ours || r.IP == "" || r.Incomplete {
				continue
			}
			if m := vlanInterface.FindStringSubmatch(e.ifNames[ws+"|"+r.Address][r.IfIndex]); m != nil {
				n, _ := strconv.Atoi(m[1] + m[2])
				add(n)
				where[r.IP] = true
			}
		}
		e.mu.Unlock()
		slices.Sort(next.vlans)
		for _, found := range where {
			if !found {
				for _, v := range playerVLANs {
					add(v)
				}
				break
			}
		}
	}
	e.mu.Lock()
	if e.apSearch == nil {
		e.apSearch = map[string]apSearch{}
	}
	e.apSearch[ws] = next
	e.mu.Unlock()
	return next.macs, next.vlans
}

func (e *Engine) askedForAPs(ws, address string, c snmp.Collector, known bool, at time.Time) {
	key := ws + "|" + address
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.apAsked == nil {
		e.apAsked = map[string]*apAsked{}
	}
	a := e.apAsked[key]
	if a == nil {
		a = &apAsked{macs: map[string]bool{}, vlans: map[string]bool{}}
		e.apAsked[key] = a
	}
	a.at, a.known = at, known
	if !known || len(c.APVLANs) == 0 {
		return
	}
	for _, m := range c.APs {
		a.macs[m] = true
	}
	for _, v := range c.APVLANs {
		a.vlans[strconv.Itoa(v)] = true
	}
}

// LookForAPs reads the table of a switch now, and not at its next turn up to
// five minutes later, when the last read could not have found an AP: after a
// start the switches are read before the controller has listed its APs and
// before anybody knows their VLANs, and the first table of a new switch comes
// before the switch is known. Every AP and VLAN is worth one such read.
func (e *Engine) LookForAPs(ctx context.Context, now time.Time) {
	if e.aps == nil {
		return
	}
	e.mu.Lock()
	active := make(map[string]Workspace, len(e.active))
	for id, w := range e.active {
		active[id] = w
	}
	e.mu.Unlock()
	for ws, w := range active {
		n := 0
		for _, t := range w.Targets {
			if t.Kind != "switch" || !t.Capabilities[snmp.CapFDB] {
				continue
			}
			macs, vlans := e.apsOf(ctx, ws, t.PlayerVLANs, now)
			if len(macs) == 0 || len(vlans) == 0 {
				break
			}
			address := t.Address.String()
			e.mu.Lock()
			a := e.apAsked[ws+"|"+address]
			due := false
			if a != nil && now.Sub(a.at) >= apReadGap {
				if a.known {
					due = slices.ContainsFunc(macs, func(m string) bool { return !a.macs[m] }) ||
						slices.ContainsFunc(vlans, func(v int) bool { return !a.vlans[strconv.Itoa(v)] })
				} else {
					due = e.portOper[ws+"|"+address].kept.After(a.at)
				}
			}
			e.mu.Unlock()
			// One after another: the reads of all switches at once would show
			// in their Ping.
			if due && e.d.Scheduler.Sooner(sched.Key{Workspace: ws, Source: SourceSNMP, Target: address, Class: ClassFDB}, time.Now().Add(time.Duration(n)*200*time.Millisecond)) {
				n++
			}
		}
	}
}
