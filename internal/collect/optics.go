package collect

import (
	"regexp"
	"sort"
	"strings"
	"time"

	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// Port states of an optical reading's interface.
const (
	PortUnknown = 0
	PortUp      = 1
	PortDown    = 2
)

// OpticPort is one dBm sensor with the state of the port it belongs to
// (matched by interface name, as V1 did).
type OpticPort struct {
	Sensor string
	DBm    float64
	OK     bool
	Port   int
}

// OpticsStatus is the latest optical power read of one target. Failed is
// set when the last run could not read the sensors and there is no earlier
// read to show, and for a planned optics target that has no read at all
// (it may never have answered). Period is the target's inventory period,
// filled in by Optics, for Fresh.
type OpticsStatus struct {
	Address string
	Ports   []OpticPort
	At      time.Time
	Failed  bool
	Period  time.Duration
}

// Fresh reports whether the read is recent enough to show as current (see
// StackStatus.Fresh): a target that stopped answering keeps its last read.
func (s OpticsStatus) Fresh(now time.Time) bool { return fresh(s.At, s.Period, now) }

// interfaceKey is V1 _interface_key: the short interface name inside a
// sensor or interface name ("Te1/1/1 Receive Power Sensor" and
// "TenGigabitEthernet1/1/1" are both "te1/1/1").
var ifShort = []struct{ full, short string }{
	{"hundredgigabitethernet", "hu"}, {"fortygigabitethernet", "fo"}, {"twentyfivegigabitethernet", "twe"},
	{"tengigabitethernet", "te"}, {"gigabitethernet", "gi"}, {"fastethernet", "fa"},
}

var ifKeyPattern = regexp.MustCompile(`(?:hu|fo|twe|te|gi|fa|eth)\d+(?:/\d+){1,3}`)

func interfaceKey(s string) string {
	t := strings.Join(strings.Fields(strings.ToLower(s)), "")
	for _, r := range ifShort {
		t = strings.ReplaceAll(t, r.full, r.short)
	}
	return ifKeyPattern.FindString(t)
}

func (e *Engine) recordOptics(ws, address string, r snmp.Report) {
	key := ws + "|" + address
	sec, ok := r.Sections[snmp.CapOptics]
	if !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	switch sec.Status {
	case snmp.SectionComplete, snmp.SectionEmpty, snmp.SectionTruncated:
	case snmp.SectionUnsupported, snmp.SectionNotRequested:
		delete(e.optics, key)
		return
	default:
		if prev, ok := e.optics[key]; !ok || prev.Failed {
			e.optics[key] = OpticsStatus{Address: address, Failed: true, At: r.Finished}
		}
		return
	}
	ports := map[string]int{}
	if r.Sections[snmp.CapIfMIB].Usable() {
		for _, itf := range r.Interfaces {
			k := interfaceKey(itf.Name)
			if k == "" {
				k = interfaceKey(itf.Descr)
			}
			if k == "" {
				continue
			}
			switch itf.OperStatus {
			case 1:
				ports[k] = PortUp
			default:
				ports[k] = PortDown
			}
		}
	}
	st := OpticsStatus{Address: address, At: r.Finished}
	for _, o := range r.Optics {
		p := OpticPort{Sensor: o.Name, DBm: o.DBm, OK: o.OK}
		if k := interfaceKey(o.Name); k != "" {
			p.Port = ports[k]
		}
		st.Ports = append(st.Ports, p)
	}
	e.optics[key] = st
}

// Optics returns the Workspace's latest optical power reads, sorted by
// address.
func (e *Engine) Optics(ws string) []OpticsStatus {
	prefix := ws + "|"
	e.mu.Lock()
	periods := map[string]time.Duration{}
	var out []OpticsStatus
	for _, t := range e.active[ws].Targets {
		address := t.Address.String()
		periods[address] = t.InventoryPeriod
		if _, ok := e.optics[prefix+address]; !ok && t.Capabilities[snmp.CapOptics] {
			// Planned but never read: a run that fails before the optics
			// step (no session, no sysUpTime) records nothing, and the
			// inspection must still list it as not read.
			out = append(out, OpticsStatus{Address: address, Failed: true, Period: t.InventoryPeriod})
		}
	}
	for k, s := range e.optics {
		if strings.HasPrefix(k, prefix) {
			s.Ports = append([]OpticPort(nil), s.Ports...)
			s.Period = periods[s.Address]
			out = append(out, s)
		}
	}
	e.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}
