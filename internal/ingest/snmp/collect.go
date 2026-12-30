package snmp

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
)

// Section statuses: what one MIB section of a run proved.
const (
	SectionComplete     = "complete"      // fully read
	SectionEmpty        = "empty"         // supported (probe answered) and truly empty
	SectionUnsupported  = "unsupported"   // the probe object does not exist on the agent
	SectionTruncated    = "truncated"     // a row/step limit stopped the walk
	SectionTimeout      = "timeout"       // the run deadline or no response
	SectionError        = "error"         // another failure; rows are partial
	SectionParseError   = "parse_error"   // rows read, some could not be parsed
	SectionNotRequested = "not_requested" // not configured for this target
)

// Section is the outcome of one MIB section.
type Section struct {
	Status      string `json:"status"`
	Rows        int    `json:"rows"`
	ParseErrors int    `json:"parse_errors,omitempty"`
	Error       string `json:"error,omitempty"` // category only
}

// Usable reports a section whose rows are a full statement (complete or
// truly empty).
func (s Section) Usable() bool { return s.Status == SectionComplete || s.Status == SectionEmpty }

// System is the identity GET.
type System struct {
	SysObjectID string `json:"sys_object_id"`
	SysName     string `json:"sys_name"`
	SysDescr    string `json:"sys_descr"`
	// UptimeTicks is sysUpTime (hundredths of a second, 32-bit).
	UptimeTicks uint32 `json:"uptime_ticks"`
	// IfNumber is IF-MIB ifNumber; -1 when the agent does not report it.
	IfNumber int `json:"if_number"`
	// Serial is the vendor's own serial object, where ENTITY-MIB is not
	// read (Collector.Serial).
	Serial string `json:"serial,omitempty"`
}

// IfRow is one interface.
type IfRow struct {
	IfIndex     int    `json:"if_index"`
	Name        string `json:"name"` // ifName, else ifDescr
	Descr       string `json:"descr,omitempty"`
	Alias       string `json:"alias,omitempty"`
	Type        int    `json:"if_type"`
	AdminStatus int    `json:"admin_status,omitempty"`
	OperStatus  int    `json:"oper_status,omitempty"`
	// LagParent is the ifIndex of the aggregate the port belongs to (0: none).
	LagParent int `json:"lag_parent,omitempty"`
}

// EntityRow is one ENTITY-MIB physical entity.
type EntityRow struct {
	Index       int    `json:"index"`
	Class       int    `json:"class"`
	ContainedIn int    `json:"contained_in"`
	RelPos      int    `json:"rel_pos"`
	Name        string `json:"name,omitempty"`
	Descr       string `json:"descr,omitempty"`
	Serial      string `json:"serial,omitempty"`
	Model       string `json:"model,omitempty"`
}

// EntityAlias is one entAliasMappingTable row whose target is an ifIndex:
// the physical entity (a port) that the interface is.
type EntityAlias struct {
	Physical int `json:"physical"`
	IfIndex  int `json:"if_index"`
}

// StackMember is one CISCO-STACKWISE-MIB switch row.
type StackMember struct {
	EntPhysicalIndex int `json:"ent_physical_index"`
	Number           int `json:"number"`
	// Role: 1 master, 2 member, 3 notMember, 4 standby.
	Role  int `json:"role"`
	State int `json:"state"`
}

// LLDPNeighbor is one lldpRemTable row with its local port.
type LLDPNeighbor struct {
	LocalPortNum     int    `json:"local_port_num"`
	LocalPortID      string `json:"local_port_id,omitempty"`
	LocalPortDesc    string `json:"local_port_desc,omitempty"`
	ChassisIDSubtype int    `json:"chassis_id_subtype"`
	ChassisID        string `json:"chassis_id"` // MAC text for subtype 4, printable otherwise
	PortIDSubtype    int    `json:"port_id_subtype"`
	PortID           string `json:"port_id"`
	PortDesc         string `json:"port_desc,omitempty"`
	SysName          string `json:"sys_name,omitempty"`
}

// CDPNeighbor is one cdpCacheTable row.
type CDPNeighbor struct {
	LocalIfIndex int    `json:"local_if_index"`
	DeviceID     string `json:"device_id"`
	DevicePort   string `json:"device_port"`
	Address      string `json:"address,omitempty"`
}

// FDBEntry is one learned forwarding entry.
type FDBEntry struct {
	MAC     string `json:"mac"`
	FDBID   int    `json:"fdb_id,omitempty"` // Q-BRIDGE filtering database (VLAN on most switches)
	IfIndex int    `json:"if_index"`
}

// Report is one collection run against one target.
type Report struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	// SystemAt is when the identity GET (sysUpTime) answered: the boot
	// epoch is uptime-relative to this instant, not to Finished, which
	// moves with the length of the whole run.
	SystemAt time.Time `json:"system_at,omitempty"`
	// SystemOK is false when the identity GET failed: there is then no
	// observation at all.
	SystemOK   bool               `json:"system_ok"`
	System     System             `json:"system"`
	Sections   map[string]Section `json:"sections"`
	Interfaces []IfRow            `json:"interfaces,omitempty"`
	Entities   []EntityRow        `json:"entities,omitempty"`
	// EntityAliases maps port entities to ifIndex (ENTITY-MIB alias
	// mapping); EntityAliasStatus is its walk status (a Section status;
	// empty when ENTITY was not read).
	EntityAliases     []EntityAlias `json:"entity_aliases,omitempty"`
	EntityAliasStatus string        `json:"entity_alias_status,omitempty"`
	Stack             []StackMember `json:"stack,omitempty"`
	// StackRing is cswRingRedundant (1 true, 2 false, 0 not read). It is
	// kept out of the encoded report so ring flaps never change an
	// observation's content.
	StackRing int `json:"-"`
	// Optics are the dBm sensors (CapOptics). Readings move all the time,
	// so they are kept out of the encoded report and never change an
	// observation's content.
	Optics []OpticReading `json:"-"`
	// Hardware is nil in a run that did not read it (see hardwareEvery);
	// kept out of the encoded report like Optics.
	Hardware *Hardware `json:"-"`
	// Model is the hardware model (model.go), "" when the agent names none;
	// kept out of the encoded report like Optics.
	Model        string         `json:"-"`
	LLDP         []LLDPNeighbor `json:"lldp,omitempty"`
	LocalChassis LLDPChassis    `json:"local_chassis"`
	CDP          []CDPNeighbor  `json:"cdp,omitempty"`
	FDB          []FDBEntry     `json:"fdb,omitempty"`
	// FDBStatusMissing and FDBNotLearned count forwarding rows left out
	// because their status is absent/unreadable or not learned(3).
	FDBStatusMissing int `json:"fdb_status_missing,omitempty"`
	FDBNotLearned    int `json:"fdb_not_learned,omitempty"`
	// WAN is the wan section's evidence (nil when not requested).
	WAN *WANEvidence `json:"wan,omitempty"`
	// ARP is the IPv4 neighbor cache read when arp capability is requested.
	ARP        []ARPEntry `json:"arp,omitempty"`
	ARPInvalid int        `json:"arp_invalid,omitempty"`
	// ARPInterfaces: only the entries of these interfaces were read.
	ARPInterfaces []int `json:"arp_interfaces,omitempty"`
	// ifChange is ifTableLastChange (0: the agent does not have it).
	ifChange uint64
	Usage    Usage `json:"usage"`
	// Error is the category of the failure that ended the run early.
	Error string `json:"error,omitempty"`
}

// LLDPChassis is the agent's own LLDP chassis ID.
type LLDPChassis struct {
	Subtype int    `json:"subtype"`
	ID      string `json:"id,omitempty"`
	// Foreign is set when the ID is a MAC other than the switch's own base
	// address.
	Foreign bool `json:"foreign,omitempty"`
}

// Collector reads the configured capabilities from one session.
type Collector struct {
	// MaxFDBRows bounds the forwarding table read per run.
	MaxFDBRows int
	// MaxNeighbors bounds LLDP/CDP rows per run.
	MaxNeighbors int
	// MaxARPRows bounds the ARP table read per run.
	MaxARPRows int
	// Memo is what is known of this agent from earlier runs; nil: nothing.
	Memo *Memo
	// Hardware also reads temperatures, fans, supplies and PoE with the
	// ENTITY tables, now and then (hardwareEvery); HardwareNow in this run.
	Hardware, HardwareNow bool
	// Seats are the ifIndexes of the seat ports of this switch, and VLANs
	// the configured player VLANs: a Cisco switch that places nobody on
	// them is read VLAN by VLAN (fdb_vlan.go).
	Seats, VLANs []int
	// APs are the MACs of the access points and APVLANs the VLANs they may
	// be in: a Cisco switch is asked for each of them (fdb_ap.go).
	APs     []string
	APVLANs []int
	// ARPVLANs: only the ARP entries of the interfaces in these VLANs are
	// read, when the agent has one in each of them (Report.ARPInterfaces).
	ARPVLANs []int
	// Serial also reads the serial of a firewall whose vendor has it in an
	// object of its own (one request a run).
	Serial bool
}

// heavyRepetitions is how many rows one request asks for of the tables a
// switch is slow to answer (ENTITY-MIB and its sensors): the switch works
// one request off before it turns to anything else.
const heavyRepetitions = 10

// Collect runs the capabilities in a fixed order. The identity GET comes
// first; when it fails nothing else is attempted. A failed or truncated
// section never stops the sections after it unless the run itself is out
// of time or budget.
func (c Collector) Collect(ctx context.Context, s *Session, caps map[string]bool) (r Report) {
	r = Report{Started: time.Now(), Sections: map[string]Section{}}
	defer func() { r.Finished, r.Usage = time.Now(), s.Usage() }()
	if !c.system(ctx, s, &r, caps[CapIfMIB]) {
		return r
	}
	if c.Memo == nil {
		c.Memo = &Memo{}
	}
	c.Memo.mu.Lock()
	defer c.Memo.mu.Unlock()
	c.Memo.settle(&r)
	s.sizes, s.mem = c.Memo.sizes, &c.Memo.remembered
	if c.Serial && strings.HasPrefix(r.System.SysObjectID+".", oidHillstone.String()+".") && ctx.Err() == nil {
		if vals, err := s.Get(ctx, []OID{oidHillstoneSerial}); err == nil {
			r.System.Serial, _ = vals[oidHillstoneSerial.String()].AsString()
		}
	}
	steps := []struct {
		cap string
		fn  func(context.Context, *Session, *Report)
	}{
		{CapIfMIB, c.ifmib}, {CapLAG, c.lag}, {CapEntity, c.entity}, {CapStackWise, c.stackwise}, {CapOptics, c.optics},
		{CapLLDP, c.lldp}, {CapCDP, c.cdp}, {CapFDB, c.fdb}, {CapARP, c.arp},
		{CapWAN, func(ctx context.Context, s *Session, r *Report) {
			c.wan(ctx, s, r)
			r.Sections[CapWAN] = wanSectionStatus(r.WAN)
		}},
	}
	for _, st := range steps {
		if !caps[st.cap] {
			r.Sections[st.cap] = Section{Status: SectionNotRequested}
			continue
		}
		if err := ctx.Err(); err != nil {
			r.Sections[st.cap] = Section{Status: SectionTimeout, Error: classify(ctx, err).Category}
			continue
		}
		if err := s.budget(); err != nil {
			r.Sections[st.cap] = Section{Status: SectionError, Error: ErrBudget}
			continue
		}
		st.fn(ctx, s, &r)
	}
	// Last, so that nothing waits for it.
	if (c.Hardware || c.HardwareNow) && caps[CapEntity] && ctx.Err() == nil && s.budget() == nil {
		c.hardware(ctx, s, &r)
	}
	r.Model = model(r)
	return r
}

func failedSection(err *Error, rows int) Section {
	if err == nil {
		return Section{Status: SectionError, Rows: rows}
	}
	if err.Category == ErrTimeout || err.Category == ErrCanceled {
		return Section{Status: SectionTimeout, Rows: rows, Error: err.Category}
	}
	return Section{Status: SectionError, Rows: rows, Error: err.Category}
}

// UptimeAt is the instant sysUpTime refers to: SystemAt, or Finished for a
// report without it.
func (r Report) UptimeAt() time.Time {
	if !r.SystemAt.IsZero() {
		return r.SystemAt
	}
	return r.Finished
}

func (c Collector) system(ctx context.Context, s *Session, r *Report, interfaces bool) bool {
	oids := []OID{oidSysObjectID, oidSysUpTime, oidSysName, oidSysDescr, oidIfNumber}
	if interfaces {
		oids = append(oids, oidIfTableLastChange)
	}
	vals, err := s.Get(ctx, oids)
	if err != nil {
		r.Sections[CapSystem] = failedSection(classify(ctx, err), 0)
		r.Error = r.Sections[CapSystem].Error
		return false
	}
	r.SystemAt = time.Now()
	oid, up := vals[oidSysObjectID.String()], vals[oidSysUpTime.String()]
	if oid.Kind != KindOID || up.Kind != KindTimeTicks || up.Uint > 1<<32-1 {
		// Without sysObjectID and sysUpTime there is no identity or boot
		// evidence: no observation.
		r.Sections[CapSystem] = Section{Status: SectionParseError, ParseErrors: 1}
		r.Error = ErrProtocol
		return false
	}
	r.System.SysObjectID = oid.Text
	r.System.UptimeTicks = uint32(up.Uint)
	r.System.SysName, _ = vals[oidSysName.String()].AsString()
	r.System.SysDescr, _ = vals[oidSysDescr.String()].AsString()
	r.ifChange = vals[oidIfTableLastChange.String()].Uint
	r.System.IfNumber = -1
	if n, ok := vals[oidIfNumber.String()].AsInt(); ok && n >= 0 && n <= 1<<20 {
		r.System.IfNumber = int(n)
	}
	r.SystemOK = true
	r.Sections[CapSystem] = Section{Status: SectionComplete, Rows: 1}
	return true
}

// table walks columns and gathers them by row index. Status is the worst
// column status; rows are kept even when a later column fails.
type table struct {
	rows   map[string]map[int]Varbind // index -> column position -> value
	status string
	err    *Error
	count  int
}

func walkColumns(ctx context.Context, s *Session, maxRows int, cols ...OID) table {
	ct := walkColumnRows(ctx, s, maxRows, cols...)
	t := table{rows: map[string]map[int]Varbind{}, status: ct.status, err: ct.err}
	for pos, rows := range ct.data {
		t.add(pos, cols[pos], rows)
	}
	return t
}

// columns are walked table columns as Session.Walk returned them, each in
// walk order (strictly increasing OIDs, which Walk enforces), with the
// status of walkColumns. The large tables (FDB, ARP) are read through
// them: filing every row by its index string (a map per row) and sorting
// the indexes costs more than the parse.
type columns struct {
	cols   []OID
	data   [][]Varbind // per column position; nil past a failed column
	status string
	err    *Error
	count  int
}

func walkColumnRows(ctx context.Context, s *Session, maxRows int, cols ...OID) columns {
	ct := columns{cols: cols, data: make([][]Varbind, len(cols)), status: SectionComplete}
	empty := true
	joint := s.walkTogether(ctx, cols, maxRows)
	for pos, col := range cols {
		var res WalkResult
		if joint != nil {
			res = joint[pos]
		} else {
			res = s.Walk(ctx, col, maxRows)
		}
		ct.data[pos] = res.Rows
		ct.count += len(res.Rows)
		switch res.Status {
		case WalkComplete:
			empty = false
		case WalkEmpty:
		case WalkTruncated:
			ct.status = SectionTruncated
			empty = false
		case WalkFailed:
			fs := failedSection(res.Err, 0)
			ct.status, ct.err = fs.Status, res.Err
			return ct
		}
	}
	if empty && ct.status == SectionComplete {
		ct.status = SectionEmpty
	}
	return ct
}

// meta is the table without rows (status, error and count, for finish).
func (ct columns) meta() table { return table{status: ct.status, err: ct.err, count: ct.count} }

// each calls fn for every row index of the columns in OID order, the order
// sortedIndexes gives a table, with the value of each column at that index
// and whether the column has one (absent values are zero, as a missing
// table cell). It merges the columns, which are each in OID order. row and
// has are reused between calls.
func (ct columns) each(fn func(idx OID, row []Varbind, has []bool)) {
	n := len(ct.cols)
	next := make([]int, n)
	row, has := make([]Varbind, n), make([]bool, n)
	suffix := func(c int) OID { return ct.data[c][next[c]].OID[len(ct.cols[c]):] }
	for {
		var idx OID
		found := false
		for c := 0; c < n; c++ {
			if next[c] < len(ct.data[c]) {
				if s := suffix(c); !found || s.Compare(idx) < 0 {
					idx, found = s, true
				}
			}
		}
		if !found {
			return
		}
		for c := 0; c < n; c++ {
			row[c], has[c] = Varbind{}, false
			if next[c] < len(ct.data[c]) && suffix(c).Compare(idx) == 0 {
				row[c], has[c] = ct.data[c][next[c]], true
				next[c]++
			}
		}
		fn(idx, row, has)
	}
}

// add files the rows of column pos (walked under col) by their index.
func (t *table) add(pos int, col OID, rows []Varbind) {
	for _, v := range rows {
		idx := v.OID.Suffix(col).String()
		if t.rows[idx] == nil {
			t.rows[idx] = map[int]Varbind{}
		}
		t.rows[idx][pos] = v
	}
	t.count += len(rows)
}

func sortedIndexes[T any](m map[string]T) []string {
	// Each index is parsed once, not twice per comparison (n parses
	// instead of n log n on large FDB/ARP tables).
	type key struct {
		s string
		o OID
	}
	ks := make([]key, 0, len(m))
	for k := range m {
		o, _ := ParseOID(k)
		ks = append(ks, key{k, o})
	}
	sort.Slice(ks, func(i, j int) bool {
		if c := ks[i].o.Compare(ks[j].o); c != 0 {
			return c < 0
		}
		return ks[i].s < ks[j].s
	})
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = k.s
	}
	return out
}

func singleIndex(idx string) (int, bool) {
	n, err := strconv.ParseInt(idx, 10, 32)
	if err != nil || n <= 0 {
		return 0, false
	}
	return int(n), true
}

func intOf(v Varbind) (int, bool) {
	n, isInt := v.AsInt()
	if !isInt || n < -1<<31 || n > 1<<32-1 {
		return 0, false
	}
	return int(n), true
}

func strOf(v Varbind) string {
	s, _ := v.AsString()
	return s
}

// finish records a table's section in the report.
func finish(r *Report, name string, t table, rows, parseErrors int) {
	r.Sections[name] = sectionOf(t, rows, parseErrors)
}

// probe answers whether a section's anchor object exists. ok=false means
// the probe itself failed (the section takes that failure).
func probe(ctx context.Context, s *Session, oids ...OID) (map[string]Varbind, bool, *Error) {
	vals, err := s.Get(ctx, oids)
	if err != nil {
		return nil, false, classify(ctx, err)
	}
	for _, o := range oids {
		if !vals[o.String()].Exists() {
			return vals, false, nil
		}
	}
	return vals, true, nil
}

func (c Collector) ifmib(ctx context.Context, s *Session, r *Report) {
	if r.System.IfNumber < 0 {
		r.Sections[CapIfMIB] = Section{Status: SectionUnsupported}
		return
	}
	t := walkColumns(ctx, s, 0, oidIfAdminStatus, oidIfOperStatus, oidIfAlias)
	if t.err == nil {
		same := c.Memo.ifChange == r.ifChange
		c.Memo.ifChange = r.ifChange
		names := walkFixed(ctx, s, func(old table) bool { return same && sameRows(old, t) }, oidIfDescr, oidIfType, oidIfName)
		t.status, t.err, t.count = worst(t.status, names.status), names.err, t.count+names.count
		for idx, row := range names.rows {
			if t.rows[idx] == nil {
				t.rows[idx] = map[int]Varbind{}
			}
			for pos, v := range row {
				t.rows[idx][3+pos] = v
			}
		}
	}
	bad, svis := 0, map[int]int{}
	for _, idx := range sortedIndexes(t.rows) {
		row := t.rows[idx]
		ifIndex, ok := singleIndex(idx)
		if !ok {
			bad++
			continue
		}
		itf := IfRow{IfIndex: ifIndex, Descr: strOf(row[3]), Alias: strOf(row[2])}
		itf.Name = strOf(row[5])
		if itf.Name == "" {
			itf.Name = itf.Descr
		}
		itf.Type, _ = intOf(row[4])
		itf.AdminStatus, _ = intOf(row[0])
		itf.OperStatus, _ = intOf(row[1])
		if itf.Name == "" || len(itf.Name) > 128 {
			bad++
			continue
		}
		r.Interfaces = append(r.Interfaces, itf)
		if m := vlanInterface.FindStringSubmatch(itf.Name); m != nil {
			vlan, _ := strconv.Atoi(m[1])
			svis[vlan] = itf.IfIndex
		}
	}
	c.Memo.svis = svis
	finish(r, CapIfMIB, t, len(r.Interfaces), bad)
}

// lag resolves each port's aggregate from dot3ad, PAgP and ifStack. When
// the sources name different parents the port gets none (evidence gap).
// A member that is down is attached to nothing in those tables; the LACP
// admin key, which is its configuration, still names its aggregate (V1
// lag_ownership.py), so a broken member does not look like one taken out.
func (c Collector) lag(ctx context.Context, s *Session, r *Report) {
	isLAG := map[int]bool{}
	for _, itf := range r.Interfaces {
		isLAG[itf.IfIndex] = identity.ClassifyPort(itf.Type, itf.Name) == identity.PortLAG
	}
	t := walkColumns(ctx, s, 0, oidDot3adAttachedAggID, oidPagpGroupIfIndex)
	keys := walkColumns(ctx, s, 0, oidDot3adAggAdminKey, oidDot3adPortAdminKey)
	st := walkColumns(ctx, s, 0, oidIfStackStatus)
	if st.status != SectionComplete && st.status != SectionEmpty {
		t.status, t.err = worst(t.status, st.status), firstErr(t.err, st.err)
	}
	cands := map[int]map[int]bool{}
	add := func(port, parent int) {
		if parent <= 0 || parent == port || !isLAG[parent] {
			return
		}
		if cands[port] == nil {
			cands[port] = map[int]bool{}
		}
		cands[port][parent] = true
	}
	bad := 0
	for idx, row := range t.rows {
		port, ok := singleIndex(idx)
		if !ok {
			bad++
			continue
		}
		for _, pos := range []int{0, 1} {
			if n, ok := intOf(row[pos]); ok {
				add(port, n)
			}
		}
	}
	for idx, row := range st.rows {
		o, _ := ParseOID(idx)
		if len(o) != 2 {
			bad++
			continue
		}
		// ifStackStatus active(1): higher layer o[0] over lower layer o[1].
		if n, ok := intOf(row[0]); ok && n == 1 {
			add(int(o[1]), int(o[0]))
		}
	}
	// Only a key that exactly one aggregate has counts, and only for a port
	// no other table places. Without the keys nothing is lost: the tables
	// above stay as they are, so a device without them is not an error.
	aggOfKey, portKey := map[int]int{}, map[int]int{}
	for idx, row := range keys.rows {
		i, ok := singleIndex(idx)
		if !ok {
			continue
		}
		if k, ok := intOf(row[0]); ok && k > 0 && isLAG[i] {
			if aggOfKey[k] != 0 {
				aggOfKey[k] = -1
			} else {
				aggOfKey[k] = i
			}
		}
		if k, ok := intOf(row[1]); ok && k > 0 {
			portKey[i] = k
		}
	}
	for port, k := range portKey {
		if !isLAG[port] && len(cands[port]) == 0 {
			add(port, aggOfKey[k])
		}
	}
	resolved := 0
	for i := range r.Interfaces {
		set := cands[r.Interfaces[i].IfIndex]
		if len(set) == 1 {
			for p := range set {
				r.Interfaces[i].LagParent = p
			}
			resolved++
		} else if len(set) > 1 {
			bad++ // conflicting LAG evidence: no parent is claimed
		}
	}
	finish(r, CapLAG, t, resolved, bad)
}

func worst(a, b string) string {
	rank := map[string]int{SectionComplete: 0, SectionEmpty: 0, SectionTruncated: 1, SectionParseError: 1, SectionError: 2, SectionTimeout: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func firstErr(a, b *Error) *Error {
	if a != nil {
		return a
	}
	return b
}

func (c Collector) entity(ctx context.Context, s *Session, r *Report) {
	// The serials of the remembered chassis are asked for with the change
	// time: another box must be noticed at once, whatever the agent says
	// about changes.
	m := &c.Memo.entity
	ask := []OID{oidEntLastChangeTime}
	var chassis []string
	if held(m.at, r.SystemAt, memoHold) {
		for _, e := range m.rows {
			if e.Class == entClassChassis {
				ask, chassis = append(ask, instance(oidEntPhysicalSerial, e.Index)), append(chassis, e.Serial)
			}
		}
	}
	vals, err := s.Get(ctx, ask)
	if err != nil {
		r.Sections[CapEntity] = failedSection(classify(ctx, err), 0)
		return
	}
	last := vals[oidEntLastChangeTime.String()]
	if !last.Exists() {
		r.Sections[CapEntity] = Section{Status: SectionUnsupported}
		return
	}
	same := last.Kind == KindTimeTicks && last.Uint == m.change && len(chassis) > 0
	for i, serial := range chassis {
		same = same && strOf(vals[ask[i+1].String()]) == serial
	}
	if same {
		r.Sections[CapEntity] = m.section
		r.Entities = append([]EntityRow(nil), m.rows...)
		r.EntityAliases, r.EntityAliasStatus = append([]EntityAlias(nil), m.aliases...), m.alias
		return
	}
	m.at, c.Memo.sensors.at = time.Time{}, time.Time{}
	defer s.gentle()()
	t := walkColumns(ctx, s, 0, oidEntPhysicalDescr, oidEntPhysicalContained, oidEntPhysicalClass, oidEntPhysicalRelPos,
		oidEntPhysicalName, oidEntPhysicalSerial, oidEntPhysicalModel)
	bad := 0
	for _, idx := range sortedIndexes(t.rows) {
		row := t.rows[idx]
		n, ok := singleIndex(idx)
		cls, okc := intOf(row[2])
		if !ok || !okc {
			bad++
			continue
		}
		e := EntityRow{Index: n, Class: cls, Descr: strOf(row[0]), Name: strOf(row[4]), Serial: strOf(row[5]), Model: strOf(row[6])}
		e.ContainedIn, _ = intOf(row[1])
		e.RelPos, _ = intOf(row[3])
		r.Entities = append(r.Entities, e)
	}
	finish(r, CapEntity, t, len(r.Entities), bad)
	c.entityAliases(ctx, s, r)
	// Only a full statement is remembered; anything less is read again.
	if last.Kind == KindTimeTicks && r.Sections[CapEntity].Status == SectionComplete &&
		(r.EntityAliasStatus == SectionComplete || r.EntityAliasStatus == SectionEmpty) {
		m.at, m.change, m.section = r.SystemAt, last.Uint, r.Sections[CapEntity]
		m.rows, m.aliases, m.alias = append([]EntityRow(nil), r.Entities...), append([]EntityAlias(nil), r.EntityAliases...), r.EntityAliasStatus
	}
}

// entityAliases reads the port entity → ifIndex alias mapping (B1-R05).
// Its status is kept apart from the ENTITY section: the mapping is
// optional evidence, and without a complete one no interface is placed on
// hardware.
func (c Collector) entityAliases(ctx context.Context, s *Session, r *Report) {
	if !r.Sections[CapEntity].Usable() {
		return
	}
	t := walkColumns(ctx, s, 0, oidEntAliasMapping)
	r.EntityAliasStatus = t.status
	prefix := oidIfIndexColumn.String() + "."
	for _, idx := range sortedIndexes(t.rows) {
		o, _ := ParseOID(idx)
		v := t.rows[idx][0]
		if len(o) != 2 || v.Kind != KindOID || !strings.HasPrefix(v.Text, prefix) {
			continue // not an interface alias (other MIB targets are legal)
		}
		n, err := strconv.Atoi(strings.TrimPrefix(v.Text, prefix))
		if err != nil || n <= 0 || o[0] == 0 || o[0] > 1<<31-1 {
			if r.EntityAliasStatus == SectionComplete {
				r.EntityAliasStatus = SectionParseError
			}
			continue
		}
		r.EntityAliases = append(r.EntityAliases, EntityAlias{Physical: int(o[0]), IfIndex: n})
	}
}

func (c Collector) stackwise(ctx context.Context, s *Session, r *Report) {
	if vals, ok, err := probe(ctx, s, oidCswRingRedundant); err != nil {
		r.Sections[CapStackWise] = failedSection(err, 0)
		return
	} else if !ok {
		r.Sections[CapStackWise] = Section{Status: SectionUnsupported}
		return
	} else if ring, ok := intOf(vals[oidCswRingRedundant.String()]); ok && (ring == 1 || ring == 2) {
		r.StackRing = ring
	}
	t := walkColumns(ctx, s, 0, oidCswSwitchNumCurrent, oidCswSwitchRole, oidCswSwitchState)
	bad := 0
	for _, idx := range sortedIndexes(t.rows) {
		row := t.rows[idx]
		ent, ok := singleIndex(idx)
		num, okn := intOf(row[0])
		role, okr := intOf(row[1])
		if !ok || !okn || !okr || num <= 0 || num > 16 {
			bad++
			continue
		}
		state, _ := intOf(row[2])
		r.Stack = append(r.Stack, StackMember{EntPhysicalIndex: ent, Number: num, Role: role, State: state})
	}
	finish(r, CapStackWise, t, len(r.Stack), bad)
}

func macText(b []byte) string {
	if len(b) != 6 {
		return ""
	}
	// One allocation (the string) per MAC: every FDB and ARP row has one.
	const digits = "0123456789abcdef"
	var buf [17]byte
	for i, x := range b {
		buf[3*i], buf[3*i+1] = digits[x>>4], digits[x&0xf]
		if i < 5 {
			buf[3*i+2] = ':'
		}
	}
	return string(buf[:])
}

func (c Collector) lldp(ctx context.Context, s *Session, r *Report) {
	vals, err := s.Get(ctx, []OID{oidLldpLocChassisSubtype, oidLldpLocChassisID, oidBaseBridgeAddress})
	if err != nil {
		r.Sections[CapLLDP] = failedSection(classify(ctx, err), 0)
		return
	}
	if !vals[oidLldpLocChassisSubtype.String()].Exists() || !vals[oidLldpLocChassisID.String()].Exists() {
		r.Sections[CapLLDP] = Section{Status: SectionUnsupported}
		return
	}
	sub, _ := intOf(vals[oidLldpLocChassisSubtype.String()])
	r.LocalChassis.Subtype = sub
	if raw := vals[oidLldpLocChassisID.String()]; raw.Kind == KindOctets {
		if sub == 4 {
			r.LocalChassis.ID = macText(raw.Bytes)
			base := vals[oidBaseBridgeAddress.String()]
			r.LocalChassis.Foreign = base.Kind == KindOctets && macText(base.Bytes) != "" && macText(base.Bytes) != r.LocalChassis.ID
		} else {
			r.LocalChassis.ID = printable(raw.Bytes)
		}
	}
	rem := walkColumns(ctx, s, c.MaxNeighbors, oidLldpRemChassisSubtype, oidLldpRemChassisID, oidLldpRemPortIDSubtype,
		oidLldpRemPortID, oidLldpRemPortDesc, oidLldpRemSysName)
	loc := table{status: SectionEmpty}
	if rem.err == nil && len(rem.rows) > 0 {
		loc = walkFixed(ctx, s, func(old table) bool {
			for idx := range rem.rows {
				if o, _ := ParseOID(idx); len(o) == 3 && old.rows[strconv.Itoa(int(o[1]))] == nil {
					return false
				}
			}
			return true
		}, oidLldpLocPortIDSubtype, oidLldpLocPortID, oidLldpLocPortDesc)
	}
	status, terr := rem.status, firstErr(rem.err, loc.err)
	if loc.status != SectionComplete && loc.status != SectionEmpty {
		status = worst(status, loc.status)
	}
	bad := 0
	for _, idx := range sortedIndexes(rem.rows) {
		row := rem.rows[idx]
		o, _ := ParseOID(idx)
		// index: lldpRemTimeMark.lldpRemLocalPortNum.lldpRemIndex
		if len(o) != 3 || o[1] == 0 {
			bad++
			continue
		}
		n := LLDPNeighbor{LocalPortNum: int(o[1])}
		n.ChassisIDSubtype, _ = intOf(row[0])
		n.PortIDSubtype, _ = intOf(row[2])
		if v, ok := row[1]; ok && v.Kind == KindOctets {
			if n.ChassisIDSubtype == 4 {
				n.ChassisID = macText(v.Bytes)
			} else {
				n.ChassisID = printable(v.Bytes)
			}
		}
		if v, ok := row[3]; ok && v.Kind == KindOctets {
			if n.PortIDSubtype == 3 {
				n.PortID = macText(v.Bytes)
			} else {
				n.PortID = printable(v.Bytes)
			}
		}
		n.PortDesc, n.SysName = strOf(row[4]), strOf(row[5])
		if lp := loc.rows[strconv.Itoa(n.LocalPortNum)]; lp != nil {
			n.LocalPortID, n.LocalPortDesc = strOf(lp[1]), strOf(lp[2])
		}
		if n.ChassisID == "" || (n.PortID == "" && n.PortDesc == "") {
			bad++
			continue
		}
		r.LLDP = append(r.LLDP, n)
	}
	finish(r, CapLLDP, table{status: status, err: terr}, len(r.LLDP), bad)
}

func (c Collector) cdp(ctx context.Context, s *Session, r *Report) {
	if _, ok, err := probe(ctx, s, oidCdpGlobalRun); err != nil {
		r.Sections[CapCDP] = failedSection(err, 0)
		return
	} else if !ok {
		r.Sections[CapCDP] = Section{Status: SectionUnsupported}
		return
	}
	t := walkColumns(ctx, s, c.MaxNeighbors, oidCdpCacheAddress, oidCdpCacheDeviceID, oidCdpCacheDevicePort)
	bad := 0
	for _, idx := range sortedIndexes(t.rows) {
		row := t.rows[idx]
		o, _ := ParseOID(idx)
		if len(o) != 2 || o[0] == 0 {
			bad++
			continue
		}
		n := CDPNeighbor{LocalIfIndex: int(o[0]), DeviceID: strOf(row[1]), DevicePort: strOf(row[2])}
		if v, ok := row[0]; ok && v.Kind == KindOctets && len(v.Bytes) == 4 {
			n.Address = fmt.Sprintf("%d.%d.%d.%d", v.Bytes[0], v.Bytes[1], v.Bytes[2], v.Bytes[3])
		}
		if n.DeviceID == "" {
			bad++
			continue
		}
		r.CDP = append(r.CDP, n)
	}
	finish(r, CapCDP, t, len(r.CDP), bad)
}

// fdb reads learned entries: Q-BRIDGE first, BRIDGE when Q-BRIDGE is
// empty. Only status learned(3) entries count; bridge ports are mapped to
// ifIndex through dot1dBasePortIfIndex (unmapped ports are parse errors,
// never guessed). The seats' VLANs are read after it where it takes that,
// and the APs looked up last.
func (c Collector) fdb(ctx context.Context, s *Session, r *Report) {
	c.fdbTables(ctx, s, r)
	c.apFDB(ctx, s, r)
}

func (c Collector) fdbTables(ctx context.Context, s *Session, r *Report) {
	known := len(c.Seats) > 0 && held(c.Memo.noPlainFDB, r.SystemAt, bridgeHold)
	if known {
		r.Sections[CapFDB] = Section{Status: SectionEmpty}
	} else {
		c.plainFDB(ctx, s, r)
	}
	plain, rows := r.Sections[CapFDB], len(r.FDB)
	qbridge := slices.ContainsFunc(r.FDB, func(e FDBEntry) bool { return e.FDBID > 0 })
	if plain.Status == SectionTimeout || plain.Status == SectionTruncated || ctx.Err() != nil || s.budget() != nil || !c.needsVLANs(r, qbridge) {
		return
	}
	answered, err := c.vlanFDB(ctx, s, r)
	switch {
	case err != nil && !qbridge:
		r.Sections[CapFDB] = failedSection(err, len(r.FDB))
	case answered && rows == 0:
		// What the switch says without a VLAN (nothing, or that it cannot)
		// is not about the seats.
		if !known && len(r.FDB) > 0 {
			c.Memo.noPlainFDB = r.SystemAt
		}
		r.Sections[CapFDB] = Section{Status: SectionEmpty}
		if len(r.FDB) > 0 {
			r.Sections[CapFDB] = Section{Status: SectionComplete, Rows: len(r.FDB)}
		}
	case answered:
		plain.Rows = len(r.FDB)
		r.Sections[CapFDB] = plain
	}
}

func (c Collector) plainFDB(ctx context.Context, s *Session, r *Report) {
	m := c.Memo
	known := held(m.bridge.at, r.SystemAt, bridgeHold)
	if !known {
		if _, ok, err := probe(ctx, s, oidDot1dBaseNumPorts); err != nil {
			r.Sections[CapFDB] = failedSection(err, 0)
			return
		} else if !ok {
			r.Sections[CapFDB] = Section{Status: SectionUnsupported}
			return
		}
		if !c.bridgePorts(ctx, s, r) {
			return
		}
	}
	maxRows := c.MaxFDBRows
	qbridge := !held(m.noQBridge, r.SystemAt, memoHold)
	var q columns
	if qbridge {
		q = walkColumnRows(ctx, s, maxRows, oidDot1qTpFdbPort, oidDot1qTpFdbStatus)
	}
	if !qbridge || q.status == SectionEmpty {
		empty := qbridge
		q = walkColumnRows(ctx, s, maxRows, oidDot1dTpFdbPort, oidDot1dTpFdbStatus)
		if empty && q.status == SectionComplete {
			m.noQBridge = r.SystemAt
		}
		qbridge = false
	}
	bad, unmapped := parseFDB(q, qbridge, m.bridge.ports, r)
	if known && unmapped > 0 {
		// A port the remembered table does not have: read the table again.
		if !c.bridgePorts(ctx, s, r) {
			return
		}
		r.FDB, r.FDBStatusMissing, r.FDBNotLearned = nil, 0, 0
		bad, _ = parseFDB(q, qbridge, m.bridge.ports, r)
	}
	finish(r, CapFDB, q.meta(), len(r.FDB), bad)
}

// bridgePorts reads dot1dBasePortIfIndex into the memory; on failure it
// records the FDB section and reports false.
func (c Collector) bridgePorts(ctx context.Context, s *Session, r *Report) bool {
	m := &c.Memo.bridge
	m.at = time.Time{}
	ports := walkColumns(ctx, s, 0, oidDot1dBasePortIfIndex)
	if ports.status != SectionComplete && ports.status != SectionEmpty {
		finish(r, CapFDB, ports, 0, 0)
		return false
	}
	bridge := map[int]int{}
	for idx, row := range ports.rows {
		if bp, ok := singleIndex(idx); ok {
			if n, ok := intOf(row[0]); ok && n > 0 {
				bridge[bp] = n
			}
		}
	}
	m.at, m.ports = r.SystemAt, bridge
	return true
}

// parseFDB appends the learned entries of a walked FDB table to r.FDB and
// returns the rows that could not be parsed, and how many of those only
// lack their bridge port.
func parseFDB(q columns, qbridge bool, bridge map[int]int, r *Report) (bad, unmapped int) {
	q.each(func(o OID, row []Varbind, _ []bool) {
		var fid int
		var macPart OID
		switch {
		case qbridge && len(o) == 7:
			fid, macPart = int(o[0]), o[1:]
		case !qbridge && len(o) == 6:
			macPart = o
		default:
			bad++
			return
		}
		var mac [6]byte
		valid := true
		for i, b := range macPart {
			if b > 255 {
				valid = false
			}
			mac[i] = byte(b)
		}
		bp, okp := intOf(row[0])
		status, oks := intOf(row[1])
		if !valid || !okp {
			bad++
			return
		}
		// Only an entry whose status column says learned(3) is a learned
		// MAC (B1-R02); a missing, unreadable or other status (other,
		// invalid, self, mgmt) is never taken for one.
		if !oks {
			r.FDBStatusMissing++
			return
		}
		if status != 3 {
			r.FDBNotLearned++
			return
		}
		ifIndex, mapped := bridge[bp]
		if !mapped {
			bad++
			unmapped++
			return
		}
		r.FDB = append(r.FDB, FDBEntry{MAC: macText(mac[:]), FDBID: fid, IfIndex: ifIndex})
	})
	return bad, unmapped
}

// ParseCapabilities validates a capability list.
func ParseCapabilities(list []string) (map[string]bool, error) {
	out := map[string]bool{CapSystem: true}
	for _, c := range list {
		c = strings.TrimSpace(c)
		if !KnownCapabilities[c] {
			return nil, fmt.Errorf("unknown capability %q", c)
		}
		out[c] = true
	}
	if out[CapLAG] && !out[CapIfMIB] {
		return nil, fmt.Errorf("capability lag needs ifmib")
	}
	return out, nil
}
