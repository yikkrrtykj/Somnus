package snmp

import (
	"sync"
	"time"
)

// Memo keeps what one agent reported and does not change between two
// reads, so that a periodic read does not walk it again: every request is
// answered by the switch's CPU, which also answers the pings sent to the
// switch. It belongs to one agent address and holds only while the agent
// keeps its identity, boot and interface count (settle).
//
//   - The ENTITY tables are walked again when entLastChangeTime moved, a
//     chassis answers with another serial or the walk is older than memoHold.
//   - The sensor list (which entities are dBm sensors, their scale and
//     precision) follows the ENTITY walk; the readings are always read.
//   - The bridge port table is walked again after bridgeHold, and at once
//     when a forwarding entry names a port it does not have.
//   - An agent that answered BRIDGE-MIB but not Q-BRIDGE, or ipNetToMedia
//     but not ipNetToPhysical, is not asked for the empty table again until
//     memoHold passed.
//   - The VLANs of the seat ports, their bridge ports, and that a switch
//     which shows its forwarding tables by VLAN has none without one.
//   - The temperatures, fans, supplies and PoE ports a switch has; what they
//     report is read every hardwareEvery.
//   - Whether the model was asked for by itself (lateModel).
//   - How many rows each table had, so the last request of a walk asks for
//     no more than that and the columns of a table share their requests.
//   - The names and types of the interfaces and of the LLDP ports, and which
//     interface belongs to which VLAN.
//
// A nil *Memo remembers nothing: every read walks everything.
type Memo struct {
	mu sync.Mutex
	remembered
	// name is what somnus-snmp keeps its own memory of the agent under; from
	// this one it then needs only what this program does itself (modelAsked).
	name string
}

type remembered struct {
	system System
	boot   time.Time

	entity struct {
		at      time.Time
		change  uint64
		rows    []EntityRow
		section Section
		aliases []EntityAlias
		alias   string
	}
	sensors struct {
		at   time.Time
		std  bool // ENTITY-SENSOR-MIB instead of the Cisco MIB
		list []sensorMeta
		// unread: dBm sensors whose scale or precision was not answered.
		unread int
	}
	bridge struct {
		at    time.Time
		ports map[int]int
	}
	// vlans and seatVLANs belong to the read VLAN by VLAN (fdb_vlan.go);
	// noPlainFDB is when the tables without a VLAN were last found empty
	// although the VLANs had entries.
	vlans                    map[int]*vlanMemo
	seatVLANs                seatVLANMemo
	aps                      apMemo // fdb_ap.go
	noPlainFDB               time.Time
	hardware                 hardwareMemo
	modelAsked               bool
	noQBridge, noPhysicalARP time.Time
	// sizes is how many rows each walked subtree had (Session.ask).
	sizes map[string]int
	// fixed are the tables whose values do not change (walkFixed); apart
	// says that the agent is asked for one column at a time (walkTogether).
	fixed map[string]fixedTable
	apart bool
	// ifChange is the Report.ifChange the interface names were read at.
	ifChange uint64
	// svis is the interface the agent has in each VLAN.
	svis map[int]int
}

const (
	memoHold   = time.Hour
	bridgeHold = 5 * time.Minute
	// memoBootSkew is how far the boot time computed from two sysUpTime
	// readings may differ within one boot (clock drift, a slow answer).
	memoBootSkew = time.Minute
)

type sensorMeta struct{ entity, scale, precision int }

// settle forgets everything unless r continues the boot, identity and
// interface count the memory was read from.
func (m *Memo) settle(r *Report) {
	boot := r.SystemAt.Add(-time.Duration(r.System.UptimeTicks) * 10 * time.Millisecond)
	was, now := m.system, r.System
	skew := boot.Sub(m.boot).Abs()
	was.UptimeTicks, now.UptimeTicks = 0, 0
	if was != now || skew > memoBootSkew {
		m.remembered = remembered{}
	}
	if m.sizes == nil {
		m.sizes, m.fixed = map[string]int{}, map[string]fixedTable{}
	}
	m.system, m.boot = now, boot
}

// held reports whether something read at t is still remembered.
func held(t, now time.Time, hold time.Duration) bool {
	age := now.Sub(t)
	return !t.IsZero() && age >= 0 && age < hold
}
