package collect

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// AP is an access point of a Workspace as its controller lists it.
type AP struct{ MAC, Address string }

// apSearchAge is how long one answer to "which APs, in which VLANs" is
// used: it changes when an AP is added or moved to another network.
const apSearchAge = time.Minute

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
	if ok && now.Sub(known.at) < apSearchAge {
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
