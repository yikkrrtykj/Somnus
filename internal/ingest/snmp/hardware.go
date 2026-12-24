package snmp

import (
	"context"
	"sort"
	"time"
)

// The hardware of a switch: temperatures, fans and power supplies
// (CISCO-ENVMON-MIB) and power over Ethernet (POWER-ETHERNET-MIB, RFC 3621,
// with the watts per port of CISCO-POWER-ETHERNET-EXT-MIB). It is read with
// the ENTITY tables, but every hardwareEvery only and never in the first
// read of a switch, which a new device waits for. What does not change
// (which parts there are, their names and limits, which entity a port is)
// is kept in the Memo, so a read is one GET for the parts, one short column
// for the PoE ports and a GET for those that deliver power. The large
// CISCO-ENTITY-SENSOR-MIB, which switches are slow to answer, is not used.

var (
	oidEnvTempDescr   = mustOID("1.3.6.1.4.1.9.9.13.1.3.1.2")
	oidEnvTempValue   = mustOID("1.3.6.1.4.1.9.9.13.1.3.1.3")
	oidEnvTempLimit   = mustOID("1.3.6.1.4.1.9.9.13.1.3.1.4")
	oidEnvTempState   = mustOID("1.3.6.1.4.1.9.9.13.1.3.1.6")
	oidEnvFanDescr    = mustOID("1.3.6.1.4.1.9.9.13.1.4.1.2")
	oidEnvFanState    = mustOID("1.3.6.1.4.1.9.9.13.1.4.1.3")
	oidEnvSupplyDescr = mustOID("1.3.6.1.4.1.9.9.13.1.5.1.2")
	oidEnvSupplyState = mustOID("1.3.6.1.4.1.9.9.13.1.5.1.3")

	oidPoEStatus    = mustOID("1.3.6.1.2.1.105.1.1.1.6")      // pethPsePortDetectionStatus
	oidPoEMainPower = mustOID("1.3.6.1.2.1.105.1.3.1.1.2")    // pethMainPsePower, W
	oidPoEMainState = mustOID("1.3.6.1.2.1.105.1.3.1.1.3")    // pethMainPseOperStatus
	oidPoEMainUsed  = mustOID("1.3.6.1.2.1.105.1.3.1.1.4")    // pethMainPseConsumptionPower, W
	oidPoEPortUsed  = mustOID("1.3.6.1.4.1.9.9.402.1.2.1.9")  // cpeExtPsePortPwrConsumption, mW
	oidPoEPortPhys  = mustOID("1.3.6.1.4.1.9.9.402.1.2.1.11") // cpeExtPsePortEntPhyIndex
)

// States of a part (CiscoEnvMonState).
const (
	EnvNormal         = 1
	EnvWarning        = 2
	EnvCritical       = 3
	EnvShutdown       = 4
	EnvNotPresent     = 5
	EnvNotFunctioning = 6
)

// States of a PoE port (pethPsePortDetectionStatus).
const (
	PoEDisabled   = 1
	PoESearching  = 2
	PoEDelivering = 3
	PoEFault      = 4
	PoEOtherFault = 6
)

const (
	hardwareEvery = 9 * time.Minute // every second inventory run
	maxEnvRows    = 256
	maxPoEPorts   = 1024
)

// EnvPart is a temperature, a fan or a power supply. Celsius and Limit are
// set for a temperature.
type EnvPart struct {
	Name    string `json:"name"`
	State   int    `json:"state"`
	Celsius *int   `json:"celsius,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

// PoEBudget is what the supply of one stack member can give and gives, in
// watts.
type PoEBudget struct {
	Member int  `json:"member"`
	Watts  int  `json:"watts"`
	Used   int  `json:"used"`
	OK     bool `json:"ok"`
}

// PoEPort is one port that can power a device. IfIndex is 0 when the switch
// does not say which interface it is.
type PoEPort struct {
	Member  int `json:"member"`
	Number  int `json:"number"`
	IfIndex int `json:"if_index"`
	Status  int `json:"status"`
	// MilliWatts is what the device draws now; nil when not reported.
	MilliWatts *int `json:"milliwatts"`
}

// Hardware is one read of the parts of a switch.
type Hardware struct {
	At           time.Time
	Temperatures []EnvPart
	Fans         []EnvPart
	Supplies     []EnvPart
	PoE          []PoEBudget
	Ports        []PoEPort
}

// hardwareMemo is what the parts are, read once in memoHold.
type hardwareMemo struct {
	at, learned time.Time
	// seen: the switch was read before.
	seen                  bool
	temps, fans, supplies []partMeta
	members               []int
	phys                  map[[2]int]int // PoE member and port -> entPhysicalIndex
	watts                 bool           // the Cisco table with the watts per port exists
}

type partMeta struct {
	index, limit int
	name         string
}

func (c Collector) hardware(ctx context.Context, s *Session, r *Report) {
	m := &c.Memo.hardware
	if !m.seen {
		m.seen = true
		return
	}
	if held(m.at, r.SystemAt, hardwareEvery) {
		return
	}
	defer s.gentle()()
	if !held(m.learned, r.SystemAt, memoHold) && !c.learnHardware(ctx, s, r) {
		return
	}
	h := Hardware{At: r.SystemAt}
	var oids []OID
	for _, x := range m.temps {
		oids = append(oids, instance(oidEnvTempValue, x.index), instance(oidEnvTempState, x.index))
	}
	for _, x := range m.fans {
		oids = append(oids, instance(oidEnvFanState, x.index))
	}
	for _, x := range m.supplies {
		oids = append(oids, instance(oidEnvSupplyState, x.index))
	}
	for _, g := range m.members {
		oids = append(oids, instance(oidPoEMainPower, g), instance(oidPoEMainState, g), instance(oidPoEMainUsed, g))
	}
	if len(oids) == 0 {
		m.at = r.SystemAt // has none of it: asked again after memoHold
		r.Hardware = &h
		return
	}
	vals, err := s.Get(ctx, oids)
	if err != nil {
		return
	}
	read := func(col OID, i int) (int, bool) { return intOf(vals[instance(col, i).String()]) }
	for _, x := range m.temps {
		p := EnvPart{Name: x.name, Limit: x.limit}
		if v, ok := read(oidEnvTempValue, x.index); ok && v > -100 && v < 300 {
			p.Celsius = &v
		}
		p.State, _ = read(oidEnvTempState, x.index)
		h.Temperatures = append(h.Temperatures, p)
	}
	part := func(list []partMeta, col OID) (out []EnvPart) {
		for _, x := range list {
			st, _ := read(col, x.index)
			out = append(out, EnvPart{Name: x.name, State: st})
		}
		return out
	}
	h.Fans, h.Supplies = part(m.fans, oidEnvFanState), part(m.supplies, oidEnvSupplyState)
	for _, g := range m.members {
		w, ok1 := read(oidPoEMainPower, g)
		used, ok2 := read(oidPoEMainUsed, g)
		if !ok1 || !ok2 {
			m.learned = time.Time{} // a member left: read the lists again
			continue
		}
		st, _ := read(oidPoEMainState, g)
		h.PoE = append(h.PoE, PoEBudget{Member: g, Watts: w, Used: used, OK: st == 1})
	}
	if len(m.members) > 0 && !c.poePorts(ctx, s, r, &h) {
		return
	}
	m.at = r.SystemAt
	r.Hardware = &h
}

// learnHardware reads which parts there are. A failed read is repeated in
// the next run.
func (c Collector) learnHardware(ctx context.Context, s *Session, r *Report) bool {
	m := &c.Memo.hardware
	m.temps, m.fans, m.supplies, m.members, m.phys, m.watts = nil, nil, nil, nil, map[[2]int]int{}, false
	usable := func(st string) bool { return st == SectionComplete || st == SectionEmpty }
	parts := func(cols ...OID) ([]partMeta, bool) {
		t := walkColumns(ctx, s, maxEnvRows, cols...)
		var out []partMeta
		for _, idx := range sortedIndexes(t.rows) {
			if i, ok := singleIndex(idx); ok {
				x := partMeta{index: i, name: strOf(t.rows[idx][0])}
				x.limit, _ = intOf(t.rows[idx][1])
				out = append(out, x)
			}
		}
		return out, usable(t.status)
	}
	var ok bool
	if m.temps, ok = parts(oidEnvTempDescr, oidEnvTempLimit); !ok {
		return false
	}
	if m.fans, ok = parts(oidEnvFanDescr); !ok {
		return false
	}
	if m.supplies, ok = parts(oidEnvSupplyDescr); !ok {
		return false
	}
	main := walkColumns(ctx, s, maxEnvRows, oidPoEMainPower)
	if !usable(main.status) {
		return false
	}
	for _, idx := range sortedIndexes(main.rows) {
		if g, ok := singleIndex(idx); ok {
			m.members = append(m.members, g)
		}
	}
	if len(m.members) > 0 {
		phys := walkColumns(ctx, s, maxPoEPorts, oidPoEPortPhys)
		if !usable(phys.status) {
			return false
		}
		m.watts = len(phys.rows) > 0
		for idx, row := range phys.rows {
			o, _ := ParseOID(idx)
			if n, ok := intOf(row[0]); ok && n > 0 && len(o) == 2 {
				m.phys[[2]int{int(o[0]), int(o[1])}] = n
			}
		}
	}
	m.learned = r.SystemAt
	return true
}

// poePorts reads the state of every PoE port, and the watts of those that
// power something.
func (c Collector) poePorts(ctx context.Context, s *Session, r *Report, h *Hardware) bool {
	m := &c.Memo.hardware
	t := walkColumns(ctx, s, maxPoEPorts, oidPoEStatus)
	if t.status != SectionComplete && t.status != SectionEmpty {
		return false
	}
	byEntity := map[int]int{}
	for _, a := range r.EntityAliases {
		byEntity[a.Physical] = a.IfIndex
	}
	named := poeNames(r.Interfaces)
	var ask []OID
	var asked []int
	for _, idx := range sortedIndexes(t.rows) {
		o, _ := ParseOID(idx)
		st, ok := intOf(t.rows[idx][0])
		if !ok || len(o) != 2 {
			continue
		}
		p := PoEPort{Member: int(o[0]), Number: int(o[1]), Status: st}
		at := [2]int{p.Member, p.Number}
		if p.IfIndex = byEntity[m.phys[at]]; p.IfIndex == 0 {
			p.IfIndex = named[at]
		}
		if st == PoEDelivering && m.watts {
			ask = append(ask, append(append(OID{}, oidPoEPortUsed...), o...))
			asked = append(asked, len(h.Ports))
		}
		h.Ports = append(h.Ports, p)
	}
	if len(ask) == 0 {
		return true
	}
	vals, err := s.Get(ctx, ask)
	if err != nil {
		return true // the states are worth showing without the watts
	}
	for i, k := range asked {
		if v, ok := intOf(vals[ask[i].String()]); ok && v >= 0 && v < 1e6 {
			h.Ports[k].MilliWatts = &v
		}
	}
	return true
}

// poeNames finds the interface of a PoE port by its number where the switch
// does not say: port 8 of member 1 is Gi1/0/8. A number that two interfaces
// of a member share (Gi1/0/1 and Te1/0/1) is nobody's.
func poeNames(list []IfRow) map[[2]int]int {
	out, twice := map[[2]int]int{}, map[[2]int]bool{}
	for _, itf := range list {
		n := slotNumbers(itf.Name)
		at := [2]int{1, 0}
		switch {
		case len(n) == 3 && n[1] == 0:
			at = [2]int{n[0], n[2]}
		case len(n) == 2 && n[0] == 0: // Fa0/8 of a switch that does not stack
			at[1] = n[1]
		default:
			continue
		}
		if _, ok := out[at]; ok {
			twice[at] = true
		}
		out[at] = itf.IfIndex
	}
	for at := range twice {
		delete(out, at)
	}
	return out
}

// slotNumbers are the numbers of a port name: 1, 0, 8 of Gi1/0/8; nil for a
// name that has anything after them (a subinterface).
func slotNumbers(name string) []int {
	i := 0
	for i < len(name) && (name[i] < '0' || name[i] > '9') {
		i++
	}
	if i == 0 {
		return nil
	}
	out := []int{0}
	for ; i < len(name); i++ {
		switch ch := name[i]; {
		case ch >= '0' && ch <= '9':
			if out[len(out)-1] = out[len(out)-1]*10 + int(ch-'0'); out[len(out)-1] > 1e6 {
				return nil
			}
		case ch == '/':
			out = append(out, 0)
		default:
			return nil
		}
	}
	return out
}

// Worst is the most serious state of parts, for a one-line summary; a slot
// without a part is no problem.
func Worst(parts []EnvPart) int {
	list := make([]int, 0, len(parts))
	for _, p := range parts {
		if p.State != EnvNotPresent && p.State > 0 {
			list = append(list, p.State)
		}
	}
	sort.Ints(list)
	if len(list) == 0 {
		return 0
	}
	return list[len(list)-1]
}
