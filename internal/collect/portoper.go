package collect

import (
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// PortOperMaxAge is how long the port states of an IF-MIB read count as
// current: two inventory periods and a margin, so one lost read does not
// make them unknown.
const PortOperMaxAge = 2*DefaultInventoryPeriod + 2*time.Minute

// devicePortOper is the ifOperStatus of every known port of one device.
type devicePortOper struct {
	device string
	at     time.Time
	status map[string]int    // port ID
	shut   map[string]bool   // port ID: shut down on the switch
	alias  map[string]string // port ID: its description, when it has one
	name   string            // the switch's own name
	next   map[string][]neighbour
}

// neighbour is what CDP or LLDP says is at the other end of a port.
type neighbour struct{ address, name string }

// PortOper is the state of one port as the collector last read it.
type PortOper struct {
	Status string // up or down
	Shut   bool   // shut down on the switch, on purpose
	At     time.Time
}

// rememberPortOper keeps the port states of a confirmed inventory read:
// Prometheus only scrapes the ports of the devices that carry business
// VLANs, while the collector reads every switch.
func (e *Engine) rememberPortOper(ws, address string, attr snmp.FDBAttribution, r snmp.Report) {
	d := devicePortOper{device: attr.DeviceID, at: r.Finished, status: make(map[string]int, len(r.Interfaces)), shut: map[string]bool{}, alias: map[string]string{},
		name: identity.ShortHostname(r.System.SysName), next: neighbours(attr, r)}
	for _, itf := range r.Interfaces {
		if id := attr.Ports[itf.IfIndex]; id != "" {
			d.status[id] = itf.OperStatus
			if itf.AdminStatus == 2 {
				d.shut[id] = true
			}
			if a := strings.TrimSpace(itf.Alias); a != "" {
				d.alias[id] = a
			}
		}
	}
	e.mu.Lock()
	if old, ok := e.portOper[ws+"|"+address]; ok && old.device == d.device && d.next == nil {
		d.next = old.next
	}
	e.portOper[ws+"|"+address] = d
	e.mu.Unlock()
}

// neighbours are the neighbours of a read by port ID, those of a member under
// its aggregate too; nil when neither protocol was read.
func neighbours(attr snmp.FDBAttribution, r snmp.Report) map[string][]neighbour {
	if !r.Sections[snmp.CapCDP].Usable() && !r.Sections[snmp.CapLLDP].Usable() {
		return nil
	}
	lag := map[int]int{}
	for _, itf := range r.Interfaces {
		lag[itf.IfIndex] = itf.LagParent
	}
	out := map[string][]neighbour{}
	for _, n := range snmp.Neighbors(r) {
		if n.LocalIfIndex == 0 {
			continue
		}
		for _, i := range []int{n.LocalIfIndex, lag[n.LocalIfIndex]} {
			if id := attr.Ports[i]; id != "" {
				out[id] = append(out[id], neighbour{n.RemoteAddress, identity.ShortHostname(n.RemoteName)})
			}
		}
	}
	return out
}

// PortsToSwitches are the ports of ws with a switch of the plan at the other
// end, by port ID, whether or not that switch could be read and linked.
func (e *Engine) PortsToSwitches(ws string, now time.Time) map[string]bool {
	out := map[string]bool{}
	e.mu.Lock()
	defer e.mu.Unlock()
	addresses, names := map[string]bool{}, map[string]bool{}
	for _, t := range e.active[ws].Targets {
		if t.Kind == "switch" || t.Kind == "router" {
			addresses[t.Address.String()] = true
			if d := e.portOper[ws+"|"+t.Address.String()]; d.name != "" && d.name != "switch" && d.name != "router" {
				names[d.name] = true
			}
		}
	}
	for key, d := range e.portOper {
		if !strings.HasPrefix(key, ws+"|") || now.Sub(d.at) > PortOperMaxAge {
			continue
		}
		for id, list := range d.next {
			for _, n := range list {
				if addresses[n.address] || names[n.name] {
					out[id] = true
				}
			}
		}
	}
	return out
}

// DevicePortStates returns the current port states of ws by device and
// port ID. A state other than up or down is left out.
func (e *Engine) DevicePortStates(ws string, now time.Time) map[string]map[string]PortOper {
	out := map[string]map[string]PortOper{}
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, d := range e.portOper {
		if !strings.HasPrefix(key, ws+"|") || now.Sub(d.at) > PortOperMaxAge {
			continue
		}
		ports := out[d.device]
		if ports == nil {
			ports = make(map[string]PortOper, len(d.status))
			out[d.device] = ports
		}
		for id, st := range d.status {
			p := PortOper{At: d.at, Shut: d.shut[id]}
			switch st {
			case 1:
				p.Status = "up"
			case 2:
				p.Status = "down"
			default:
				continue
			}
			if old, ok := ports[id]; !ok || old.At.Before(p.At) {
				ports[id] = p
			}
		}
	}
	return out
}
