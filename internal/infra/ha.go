package infra

import (
	"math"
	"time"
)

// Hillstone HA (V1 network_ha.py): sysHAStatus of each configured
// physical unit, job infra-fw-ha-snmp, address in target_ip, fresh for
// 180 s (three 60 s scrapes). Roles come only from sysHAStatus, never
// from ICMP; the VIP, unit reachability, HA collection quality,
// redundancy and WAN attribution are separate facts.
const (
	HAJob          = "infra-fw-ha-snmp"
	HAFreshSeconds = 180
	// HAMaster is the sysHAStatus of the active unit (haStates).
	HAMaster = 4
)

// haStates is the V1 enumeration; any other value is unknown.
var haStates = map[int]string{0: "none", 1: "init", 2: "hello", 3: "backup", 4: "master", 5: "vendor_unknown", 6: "aa_mode"}

// HAQuery is the single bounded HA request, for a Hillstone and a WatchGuard
// (watchguard.go) alike: the configuration does not say which one it is.
func HAQuery(fw *Firewall) (Query, bool) {
	addrs := firewallAddresses(fw)
	if len(addrs) == 0 {
		return Query{}, false
	}
	sel, err := selector(append([]string{"sysHAStatus"}, watchguardClusterMetrics...), "",
		[][3]string{inSet("job", []string{HAJob, WatchGuardJob}, false), inSet("target_ip", addrs, false)}, (HAFreshSeconds+60)*time.Second)
	if err != nil {
		return Query{}, false
	}
	return Query{Domain: "ha", PromQL: sel}, true
}

// Reachability is an ICMP fact of one address (from the gateway domain).
type Reachability struct {
	State    string  `json:"state"` // up, down, unknown, stale
	SampleAt *string `json:"sample_at"`
}

// HAUnit is one physical unit.
type HAUnit struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	// Role from sysHAStatus: master, backup, init, hello, none,
	// vendor_unknown, aa_mode, or unknown when not fresh / not valid; from a
	// FireCluster: watchguardRoles.
	Role string `json:"role"`
	Code *int   `json:"code"`
	// HAQuality: fresh, stale, missing, duplicate_series, invalid_value,
	// source_error; unit_unknown: the roles are known, but not which member
	// of the cluster this unit is.
	HAQuality  string  `json:"ha_quality"`
	HASampleAt *string `json:"ha_sample_at"`
	// Reachability is the unit's ICMP result; it never decides the role.
	Reachability Reachability `json:"reachability"`
}

// HAResult is the HA domain.
type HAResult struct {
	State  string `json:"state"` // ready, unconfigured, error
	Name   string `json:"name,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Source string `json:"source"`
	// VIP reachability (ICMP of the firewall VIP).
	VIP          string       `json:"vip,omitempty"`
	VIPReach     Reachability `json:"vip_reachability"`
	Units        []HAUnit     `json:"units"`
	CollectionOK bool         `json:"collection_ok"` // every unit fresh
	// Vendor is watchguard when one answered, and Members then what its
	// cluster says of each of the two; ClusterSampleAt is when.
	Vendor          string     `json:"vendor,omitempty"`
	Members         []HAMember `json:"members,omitempty"`
	ClusterSampleAt *string    `json:"cluster_sample_at,omitempty"`
	// Status: normal, standby_faulty, dual_active_suspected,
	// no_active, mode_mismatch, single_unit, unknown.
	Status string `json:"status"`
	// Redundancy: redundant, degraded, none, unknown, not_applicable.
	Redundancy string `json:"redundancy"`
	Active     string `json:"active_unit,omitempty"`
	// RoleSwitched is set when the active unit differs from the previous
	// snapshot's while both were fresh.
	RoleSwitched   bool   `json:"role_switched"`
	PreviousActive string `json:"previous_active_unit,omitempty"`
	// Notes are facts that do not change the role verdict.
	Notes []string `json:"notes"`
	// WANLines are the counted WAN lines measured on the VIP.
	WANLines []string `json:"wan_lines"`
	Error    string   `json:"error,omitempty"`
	// For HABefore: serial numbers by unit address, and of the master.
	serials map[string]string
	master  string
}

// HABefore is what earlier snapshots found out, empty at first.
type HABefore struct {
	// Active is the active unit.
	Active string
	// Serials are the serial numbers of a FireCluster by unit address, Master
	// the one in charge.
	Serials map[string]string
	Master  string
}

// after is b with what the snapshot res says.
func (b HABefore) after(res HAResult) HABefore {
	if res.Active != "" {
		b.Active = res.Active
	}
	if res.serials != nil {
		b.Serials = res.serials
	}
	if res.master != "" {
		b.Master = res.master
	}
	return b
}

// ComputeHA evaluates the cluster. reach maps an address to its ICMP fact.
func ComputeHA(fw *Firewall, series []Series, fetchErr string, reach map[string]Reachability, before HABefore, now time.Time) HAResult {
	res := HAResult{State: "ready", Source: "Hillstone sysHAStatus", Units: []HAUnit{}, Notes: []string{}, WANLines: []string{},
		Status: "unknown", Redundancy: "unknown", Error: fetchErr}
	if fw == nil {
		res.State, res.Redundancy = "unconfigured", "not_applicable"
		return res
	}
	if fetchErr != "" {
		res.State = "error"
	}
	res.Name, res.Mode, res.VIP = fw.Name, fw.HAMode, fw.VIP
	res.VIPReach = reachOf(reach, fw.VIP)
	fresh := 0
	for _, u := range fw.Units {
		unit := HAUnit{Name: u.Name, Address: u.Address, Role: "unknown", HAQuality: "missing", Reachability: reachOf(reach, u.Address)}
		switch m := pick(series, map[string]string{"__name__": "sysHAStatus", "job": HAJob, "target_ip": u.Address}); {
		case fetchErr != "":
			unit.HAQuality = "source_error"
		case len(m) > 1:
			unit.HAQuality = "duplicate_series"
		case len(m) == 1:
			last, ok := latest(m[0].Samples)
			age := now.Sub(last.At)
			switch {
			case !ok:
			case age < 0 || age > HAFreshSeconds*time.Second:
				unit.HAQuality = "stale"
			default:
				code := int(last.V)
				if float64(code) != last.V || math.IsNaN(last.V) {
					unit.HAQuality = "invalid_value"
					break
				}
				st, known := haStates[code]
				if !known {
					unit.HAQuality = "invalid_value"
					break
				}
				unit.HAQuality, unit.Role, unit.Code = "fresh", st, &code
				s := stamp(last.At)
				unit.HASampleAt = &s
				fresh++
			}
		}
		res.Units = append(res.Units, unit)
	}
	if fetchErr == "" && computeCluster(&res, fw, series, before, now) {
		return res
	}
	res.CollectionOK = fresh == len(res.Units)
	noteReach(&res, func(u HAUnit) bool { return u.HAQuality == "fresh" })
	evaluate(&res, before.Active)
	return res
}

func reachOf(reach map[string]Reachability, addr string) Reachability {
	if r, ok := reach[addr]; ok && addr != "" {
		return r
	}
	return Reachability{State: "unknown"}
}

// noteReach adds what ICMP says besides the roles. answers reports whether a
// unit itself answers SNMP.
func noteReach(res *HAResult, answers func(HAUnit) bool) {
	if res.VIPReach.State == "down" {
		// The VIP (the business path through the cluster) does not answer:
		// a separate fact that roles never mask (B2-R04).
		res.Notes = append(res.Notes, "vip_unreachable")
		up := 0
		for _, u := range res.Units {
			if u.Reachability.State == "up" {
				up++
			}
		}
		if up > 0 {
			res.Notes = append(res.Notes, "vip_down_units_up")
		}
	}
	for _, u := range res.Units {
		if u.Reachability.State == "down" && answers(u) {
			// The unit answers SNMP HA but not ICMP: ICMP is filtered or
			// its management path failed; the role stands as reported.
			res.Notes = append(res.Notes, "unit_icmp_down_ha_fresh:"+u.Name)
		}
	}
}

func evaluate(res *HAResult, previousActive string) {
	roles := map[string][]string{}
	for _, u := range res.Units {
		roles[u.Role] = append(roles[u.Role], u.Name)
	}
	masters, backups := roles["master"], roles["backup"]
	if res.Mode == "none" {
		// Without a unit there is no role to read: the VIP is the firewall.
		res.Status, res.Redundancy = "single_unit", "not_applicable"
		if len(res.Units) == 1 && res.Units[0].HAQuality != "fresh" {
			res.Status = "unknown"
		}
		return
	}
	if len(masters) > 1 {
		// Two masters is a finding even when another unit is not fresh.
		res.Status, res.Redundancy = "dual_active_suspected", "unknown"
		return
	}
	if len(roles["aa_mode"]) > 0 && res.Mode != "active_active" {
		res.Status = "mode_mismatch"
		return
	}
	if !res.CollectionOK {
		// One unit's view is missing: no verdict on the pair (a fresh
		// master alone does not prove the standby is healthy or faulty).
		if len(masters) == 1 {
			res.Active = masters[0]
		}
		return
	}
	switch res.Mode {
	case "active_active":
		if len(roles["aa_mode"]) == len(res.Units) {
			res.Status, res.Redundancy = "normal", "redundant"
		} else {
			res.Status = "mode_mismatch"
		}
		return
	}
	switch {
	case len(masters) == 0:
		res.Status, res.Redundancy = "no_active", "none"
	case len(backups) == len(res.Units)-1:
		res.Status, res.Redundancy, res.Active = "normal", "redundant", masters[0]
	default:
		res.Status, res.Redundancy, res.Active = "standby_faulty", "degraded", masters[0]
	}
	if res.Active != "" && previousActive != "" && previousActive != res.Active {
		res.RoleSwitched, res.PreviousActive = true, previousActive
	}
}
