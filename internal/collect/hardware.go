package collect

import (
	"time"

	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// HardwareStatus is the latest read of the parts of one switch.
type HardwareStatus struct {
	snmp.Hardware
}

// hardwareAge is how old a read may be to still count: the reads are ten
// minutes apart, and one may fail.
const hardwareAge = 25 * time.Minute

func (e *Engine) recordHardware(ws, address string, r snmp.Report) {
	if r.Hardware == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hardware[ws+"|"+address] = HardwareStatus{*r.Hardware}
}

// Hardware is the latest read of the switch at address, while it counts.
func (e *Engine) Hardware(ws, address string, now time.Time) (HardwareStatus, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.hardware[ws+"|"+address]
	return h, ok && now.Sub(h.At) < hardwareAge
}
