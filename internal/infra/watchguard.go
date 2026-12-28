package infra

import (
	"cmp"
	"slices"
	"strconv"
	"time"
)

// WatchGuard Firebox (Fireware). Every address of the firewall is asked for
// the module "watchguard"; a firewall of another make answers without any of
// its wg* objects and nothing here applies to it.
//
//   - CPU: wgSystemCpuUtil1 of WATCHGUARD-SYSTEM-STATISTICS-MIB, the average
//     of the last minute in 0.01 percent;
//   - memory: UCD-SNMP-MIB, in kB. What the system uses as cache is not in
//     use: memSysAvail where the agent has it, else free, buffers and cache
//     together. Free memory alone would show a full firewall and is not used;
//   - FireCluster: WATCHGUARD-CLUSTER-STATUS-MIB. Each member tells the role
//     of both, by serial number.
const (
	WatchGuardJob = "infra-fw-watchguard-snmp"
	watchguard    = "watchguard"

	// WatchGuardMaster is the role of the member in charge.
	WatchGuardMaster = 3
	watchguardBackup = 2
	watchguardWorker = 1
)

// watchguardRoles are the roles of the MIB under the names used here.
var watchguardRoles = map[int]string{0: "none", 1: "worker", 2: "backup", 3: "master", 4: "idle", 5: "waiting"}

var watchguardClusterMetrics = []string{"wgClusterEnabled", "wgFirstMemberId", "wgFirstMemberRole", "wgSecondMemberId", "wgSecondMemberRole", "sysUpTime"}

var watchguardLoadMetrics = []string{"wgSystemCpuUtil1", "memTotalReal", "memAvailReal", "memBuffer", "memCached", "memSysAvail"}

func init() {
	for _, m := range append(slices.Clone(watchguardClusterMetrics), watchguardLoadMetrics...) {
		allowedRawMetrics[m] = true
	}
}

// HAMember is one member of a FireCluster.
type HAMember struct {
	// Name is the configured unit, once it is known which one this is, else
	// "FireCluster 1" or "FireCluster 2" in the order of the serial numbers.
	Name string `json:"name"`
	Role string `json:"role"`
	Unit bool   `json:"unit"`
	// Serial stays in the program: a visitor sees no serial numbers.
	Serial string `json:"-"`
}

// clusterRead is what one address told in one read.
type clusterRead struct {
	at      time.Time
	enabled bool
	roles   map[string]int // by serial number
	booted  time.Time      // when its agent started, zero: not told
}

// master is the serial number of the member in charge, "" with none or two.
func (r clusterRead) master() string {
	found := ""
	for id, role := range r.roles {
		if role == WatchGuardMaster {
			if found != "" {
				return ""
			}
			found = id
		}
	}
	return found
}

// clusterReads are the reads of one address, oldest first.
func clusterReads(series []Series, addr string) []clusterRead {
	type member struct {
		id   string
		role *int
	}
	type raw struct {
		enabled *bool
		up      *float64
		m       [2]member
	}
	byTime := map[int64]*raw{}
	for _, s := range series {
		if s.Labels["job"] != WatchGuardJob || s.Labels["target_ip"] != addr {
			continue
		}
		name := s.Labels["__name__"]
		for _, p := range s.Samples {
			r := byTime[p.At.UnixMilli()]
			if r == nil {
				r = &raw{}
				byTime[p.At.UnixMilli()] = r
			}
			role := int(p.V)
			switch name {
			case "wgClusterEnabled":
				on := p.V == 1
				r.enabled = &on
			case "sysUpTime":
				r.up = &p.V
			case "wgFirstMemberId":
				r.m[0].id = s.Labels[name]
			case "wgSecondMemberId":
				r.m[1].id = s.Labels[name]
			case "wgFirstMemberRole":
				r.m[0].role = &role
			case "wgSecondMemberRole":
				r.m[1].role = &role
			}
		}
	}
	var out []clusterRead
	for ms, r := range byTime {
		if r.enabled == nil {
			continue
		}
		c := clusterRead{at: time.UnixMilli(ms).UTC(), enabled: *r.enabled, roles: map[string]int{}}
		if r.up != nil {
			c.booted = c.at.Add(-time.Duration(*r.up*10) * time.Millisecond)
		}
		for _, m := range r.m {
			if m.id != "" && m.role != nil {
				c.roles[m.id] = *m.role
			}
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b clusterRead) int { return a.at.Compare(b.at) })
	return out
}

// Two reads are of the same member when its agent started at the same time,
// and of two when that is well apart. The members of a cluster that got their
// power together may fall in between: then nothing is said.
const (
	sameStart  = time.Second
	otherStart = 5 * time.Second
)

// clusterUnits finds which unit has which serial number. No object says so.
// But the shared address is answered by the master, which names itself there,
// and the unit whose agent has been running as long is the same machine; the
// other member is the other unit. known is what was found before: a serial
// number does not move to another machine, so it holds while both are there.
func clusterUnits(fw *Firewall, reads map[string]clusterRead, known map[string]string) map[string]string {
	if len(fw.Units) != 2 {
		return nil
	}
	if shared, ok := reads[fw.VIP]; ok && !shared.booted.IsZero() && len(shared.roles) == 2 && shared.master() != "" {
		same, apart := -1, true
		for i, u := range fw.Units {
			r, ok := reads[u.Address]
			if !ok || r.booted.IsZero() {
				continue // the member not in charge may not answer
			}
			switch d := r.booted.Sub(shared.booted).Abs(); {
			case d <= sameStart && same < 0:
				same = i
			case d < otherStart:
				apart = false
			}
		}
		if same >= 0 && apart {
			out := map[string]string{fw.Units[same].Address: shared.master()}
			for id := range shared.roles {
				if id != shared.master() {
					out[fw.Units[1-same].Address] = id
				}
			}
			return out
		}
	}
	for _, u := range fw.Units {
		if known[u.Address] == "" {
			return nil
		}
		for _, r := range reads {
			if _, there := r.roles[known[u.Address]]; len(r.roles) == 2 && !there {
				return nil
			}
		}
	}
	return known
}

// computeCluster fills res in from what a WatchGuard told. ok is false when
// none of the addresses is one.
func computeCluster(res *HAResult, fw *Firewall, series []Series, before HABefore, now time.Time) (ok bool) {
	reads, last := map[string]clusterRead{}, map[string][]clusterRead{}
	var newest string
	for _, addr := range firewallAddresses(fw) {
		all := clusterReads(series, addr)
		if len(all) == 0 {
			continue
		}
		ok = true
		r := all[len(all)-1]
		if age := now.Sub(r.at); age < 0 || age > HAFreshSeconds*time.Second {
			continue
		}
		reads[addr], last[addr] = r, all
		if newest == "" || r.at.After(reads[newest].at) {
			newest = addr
		}
	}
	if !ok {
		return false
	}
	noteReach(res, func(u HAUnit) bool { _, told := reads[u.Address]; return told })
	res.Source, res.Vendor = "WatchGuard FireCluster", watchguard
	for i := range res.Units {
		if res.Units[i].HAQuality == "missing" {
			res.Units[i].HAQuality = "stale"
			if _, fresh := reads[res.Units[i].Address]; fresh {
				res.Units[i].HAQuality = "fresh"
			}
		}
	}
	single := res.Mode == "none"
	if newest == "" {
		res.CollectionOK = false
		return true
	}
	view := reads[newest]
	s := stamp(view.at)
	res.ClusterSampleAt = &s
	if !view.enabled {
		for i := range res.Units {
			res.Units[i].Role = "none"
		}
		if single {
			res.CollectionOK, res.Status, res.Redundancy = true, "single_unit", "not_applicable"
		} else {
			res.CollectionOK, res.Status = true, "mode_mismatch"
		}
		return true
	}
	if single {
		// One address is all that was filled in, and it is a cluster.
		res.Mode = "active_standby"
	}
	units := clusterUnits(fw, reads, before.Serials)
	name := map[string]string{}
	for _, u := range fw.Units {
		if id := units[u.Address]; id != "" {
			name[id] = u.Name
		}
	}
	ids := make([]string, 0, len(view.roles))
	for id := range view.roles {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	roles := map[int][]string{}
	for i, id := range ids {
		role := view.roles[id]
		roles[role] = append(roles[role], id)
		res.Members = append(res.Members, HAMember{Serial: id, Role: cmp.Or(watchguardRoles[role], "unknown"), Unit: name[id] != "",
			Name: cmp.Or(name[id], "FireCluster "+strconv.Itoa(i+1))})
	}
	for i := range res.Units {
		u := &res.Units[i]
		serial := units[u.Address]
		switch role, there := view.roles[serial]; {
		case serial == "":
			u.HAQuality = "unit_unknown"
		case there:
			u.HAQuality, u.HASampleAt, u.Role, u.Code = "fresh", &s, cmp.Or(watchguardRoles[role], "unknown"), &role
		default:
			u.HAQuality, u.HASampleAt, u.Role = "fresh", &s, "none" // it left the cluster
		}
	}
	res.serials, res.CollectionOK = units, len(units) == len(fw.Units)
	// After a changeover the members say the same, but were not read in the
	// same second. Two that each keep saying they are in charge do not see
	// each other.
	for _, r := range reads {
		if r.enabled && r.master() != "" && view.master() != "" && r.master() != view.master() && kept(last[newest], r.at, view.master()) {
			res.Status = "dual_active_suspected"
			return true
		}
	}
	masters := roles[WatchGuardMaster]
	working := len(roles[watchguardBackup])
	if res.Mode == "active_active" {
		working += len(roles[watchguardWorker])
	}
	switch {
	case len(masters) > 1:
		res.Status = "dual_active_suspected"
		return true
	case len(masters) == 0:
		res.Status, res.Redundancy = "no_active", "none"
		return true
	case working == 1:
		res.Status, res.Redundancy = "normal", "redundant"
	default:
		res.Status, res.Redundancy = "standby_faulty", "degraded"
	}
	res.master = masters[0]
	res.Active = name[masters[0]]
	if before.Master != "" && before.Master != masters[0] {
		res.RoleSwitched, res.PreviousActive = true, name[before.Master]
	}
	return true
}

// kept reports whether the reads told the same master already before at.
func kept(reads []clusterRead, at time.Time, master string) bool {
	return slices.ContainsFunc(reads, func(r clusterRead) bool { return r.at.Before(at) && r.master() == master })
}

// firewallAddresses are the shared address and those of the units.
func firewallAddresses(fw *Firewall) []string {
	if fw == nil {
		return nil
	}
	var out []string
	if fw.VIP != "" {
		out = append(out, fw.VIP)
	}
	for _, u := range fw.Units {
		out = append(out, u.Address)
	}
	return out
}

// watchguardLoad is the CPU and memory of a WatchGuard; ok is false when the
// address is none.
func watchguardLoad(addr string, series []Series, now time.Time) (load Value, count int, mem Value, ok bool) {
	last := map[string]Sample{}
	for _, m := range watchguardLoadMetrics {
		if ss := pick(series, map[string]string{"__name__": m, "job": WatchGuardJob, "target_ip": addr}); len(ss) == 1 {
			if p, have := latest(ss[0].Samples); have {
				last[m] = p
			}
		}
	}
	c, have := last["wgSystemCpuUtil1"]
	if !have {
		return Value{}, 0, Value{}, false
	}
	old := func(p Sample) bool { return p.At.After(now) || now.Sub(p.At) > resourceAge }
	switch {
	case old(c):
		load = Value{State: "stale", Reason: "not_fresh"}
	case !(c.V >= 0 && c.V <= 100*100):
		load = Value{State: "unknown", Reason: "cpu_invalid"}
	default:
		load, count = valueOf(c.V/100, c.At), 1
	}
	total, have := last["memTotalReal"]
	if !have {
		return load, count, Value{State: "unsupported", Reason: "not_reported_by_device"}, true
	}
	if old(total) {
		return load, count, Value{State: "stale", Reason: "not_fresh"}, true
	}
	// All of one read.
	at := func(m string) (float64, bool) { p, have := last[m]; return p.V, have && p.At.Equal(total.At) }
	free, told := at("memSysAvail")
	if !told {
		a, haveA := at("memAvailReal")
		b, haveB := at("memBuffer")
		c, haveC := at("memCached")
		free, told = a+b+c, haveA && haveB && haveC
	}
	switch {
	case !told:
		mem = Value{State: "unsupported", Reason: "not_reported_by_device"}
	case !(total.V > 0 && free >= 0 && free <= total.V):
		mem = Value{State: "unknown", Reason: "memory_samples_inconsistent"}
	default:
		mem = valueOf(1-free/total.V, total.At)
	}
	return load, count, mem, true
}
