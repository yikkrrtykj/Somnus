package collect

import (
	"strings"
	"time"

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
}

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
	d := devicePortOper{device: attr.DeviceID, at: r.Finished, status: make(map[string]int, len(r.Interfaces)), shut: map[string]bool{}, alias: map[string]string{}}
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
	e.portOper[ws+"|"+address] = d
	e.mu.Unlock()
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
