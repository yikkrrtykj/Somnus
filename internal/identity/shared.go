package identity

import (
	"maps"
	"slices"
	"strings"
	"time"
)

// Two switches can report one serial or chassis ID: an agent that answers
// with a value that is not its own, or a refurbished unit with a copied
// EEPROM. By that key alone they were one device that changed its address,
// name, ports and cables with every reading. What tells them apart is that
// both answer, each at its own address and under its own name.
//
// A device that is given a new address and a new name at once looks the same
// in the first reading. It stops answering at the old address, so that
// reading waits (ActionWait) until the device is read at its old address
// again, which makes two, or has not been for GoneAfter, which makes one. It
// makes one at once when another device was found at the old address.

// GoneAfter is how long a device may go unread before another address with
// its keys is taken for its new one: two inventory periods and a margin.
const GoneAfter = 12 * time.Minute

// SharedScope is the evidence scope of a key another device owns.
func SharedScope(k Key) string { return "shared:" + k.Scope }

// family are the devices that report a strong key of the observation, and
// alone the one of them that is the only one to report some key; none for a
// stack, whose members prove what it is (components.go), and while one of
// them waits for a person's decision.
func (o Observation) family(view View) (all []string, alone string) {
	if o.IsStack() || o.Kind == KindFirewall {
		return nil, ""
	}
	ids, single := map[string]bool{}, map[string]bool{}
	known, reports := 0, map[string]int{}
	for _, k := range o.StrongKeys() {
		by := slices.Compact(slices.Sorted(slices.Values(slices.Concat(view.ByStrongKey[k], view.Shared[k]))))
		for _, id := range by {
			if len(view.StackMembers[id]) > 0 || view.Devices[id].IdentityState == "conflict" {
				return nil, ""
			}
			ids[id] = true
			reports[id]++
		}
		if len(by) > 0 {
			known++
		}
		if len(by) == 1 {
			single[by[0]] = true
		}
	}
	if len(ids) > 1 && !slices.Contains(slices.Collect(maps.Values(reports)), known) {
		return nil, "" // the serial of one and the chassis of another: for a person to decide
	}
	if len(ids) > 1 && len(single) == 1 {
		alone = slices.Collect(maps.Keys(single))[0]
	}
	return slices.Sorted(maps.Keys(ids)), alone
}

// resolveShared answers when the strong keys are not enough: several devices
// report them, or the one that does is known elsewhere by another name.
func resolveShared(o Observation, view View) (Decision, bool) {
	family, alone := o.family(view)
	if len(family) == 0 {
		return Decision{}, false
	}
	one := len(family) == 1
	attach := func(id, by string) (Decision, bool) {
		if one {
			return Decision{}, false // the ordinary rules, with their checks
		}
		d := Decision{Action: ActionAttach, DeviceID: id, IdentityState: "verified", Continuity: "strong",
			Reason: "one of several devices with the same strong evidence, told by " + by}
		if view.AddressHolder != id {
			d.ReleaseFrom = view.AddressHolder
		}
		return d, true
	}
	if alone != "" {
		return attach(alone, "what only it reports")
	}
	if slices.Contains(family, view.AddressHolder) {
		return attach(view.AddressHolder, "its address")
	}
	name := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	host := name(o.Hostname)
	var named, gone, other []string
	answered := !view.WaitingSince.IsZero() // every one, after this address was first read
	for _, id := range family {
		d := view.Devices[id]
		if host != "" && name(d.Hostname) == host || one && (host == "" || d.Hostname == "") {
			named = append(named, id)
		}
		if d.Address == "" || o.ObservedAt.Sub(d.LastSeen) > GoneAfter {
			gone = append(gone, id)
		}
		if differs(o, d) {
			other = append(other, id)
		}
		answered = answered && d.LastSeen.After(view.WaitingSince)
	}
	switch {
	case len(other) == len(family) && len(named) == 0:
		// Its other key is its own: another address, another name and
		// another serial are another device.
		return Decision{Action: ActionCreate, IdentityState: "verified", ReleaseFrom: view.AddressHolder,
			Reason: "another device that shares one piece of strong evidence and differs in the other"}, true
	case len(named) == 1:
		return attach(named[0], "its name")
	case len(gone) == 1:
		return attach(gone[0], "being read nowhere else")
	case len(gone) > 1 || answered:
		return Decision{Action: ActionCreate, IdentityState: "verified", ReleaseFrom: view.AddressHolder,
			Reason: "another device with the same strong evidence: both answer, each at its own address and by its own name"}, true
	}
	return Decision{Action: ActionWait, Candidates: family,
		Reason: "the strong evidence of a device known at another address and by another name; the next readings tell"}, true
}

// differs reports whether the device is known by another value of a key the
// observation reports too.
func differs(o Observation, d Candidate) bool {
	for _, held := range d.StrongKeys {
		for _, seen := range o.StrongKeys() {
			if held.Kind == seen.Kind && (held.Value != seen.Value || held.Scope != seen.Scope) {
				return true
			}
		}
	}
	return false
}
