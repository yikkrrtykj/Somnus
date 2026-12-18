package collect

import (
	"sort"
	"strings"
	"time"

	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// StackStatus is the latest StackWise read of one target, for the Feishu
// network inspection (V1 feishu_bridge stack health). Expected is the
// largest number of ready members seen since the process started (V1's
// learned baseline), so a stack that lost a member says so even when the
// rest look healthy.
type StackStatus struct {
	Address  string
	Members  []snmp.StackMember
	Ring     int // 1 redundant, 2 not redundant, 0 unknown
	Expected int
	At       time.Time
	// Period is the target's inventory period, filled in by Stacks, so a
	// reader can tell a fresh read from one kept after the agent stopped
	// answering.
	Period time.Duration
}

// StaleAfter is how many inventory periods a kept read may age before an
// inspection stops showing it as current.
const StaleAfter = 3

// Fresh reports whether the read is recent enough to show as current: a
// target that stopped answering keeps its last read (recordStack), which
// must not keep reporting a healthy stack.
func (s StackStatus) Fresh(now time.Time) bool { return fresh(s.At, s.Period, now) }

func fresh(at time.Time, period time.Duration, now time.Time) bool {
	if period <= 0 {
		period = DefaultInventoryPeriod
	}
	return !at.IsZero() && now.Sub(at) <= StaleAfter*period
}

// stackReady is cswSwitchState ready(4).
const stackReady = 4

// recordStack keeps the run's stack read. A section that proved nothing
// (timeout, error, truncated, parse error) keeps the previous read, whose
// time then shows its age; an agent without StackWise forgets it.
func (e *Engine) recordStack(ws, address string, r snmp.Report) {
	key := ws + "|" + address
	sec, ok := r.Sections[snmp.CapStackWise]
	if !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	switch sec.Status {
	case snmp.SectionComplete, snmp.SectionEmpty:
	case snmp.SectionUnsupported, snmp.SectionNotRequested:
		delete(e.stacks, key)
		return
	default:
		return
	}
	prev := e.stacks[key]
	ready := 0
	for _, m := range r.Stack {
		if m.State == stackReady {
			ready++
		}
	}
	expected := prev.Expected
	if ready >= 2 && ready > expected {
		expected = ready
	}
	at := r.Finished
	if at.IsZero() {
		at = time.Now().UTC()
	}
	e.stacks[key] = StackStatus{Address: address, Members: append([]snmp.StackMember(nil), r.Stack...),
		Ring: r.StackRing, Expected: expected, At: at}
}

// Stacks returns the Workspace's latest stack reads, sorted by address.
func (e *Engine) Stacks(ws string) []StackStatus {
	prefix := ws + "|"
	e.mu.Lock()
	periods := map[string]time.Duration{}
	for _, t := range e.active[ws].Targets {
		periods[t.Address.String()] = t.InventoryPeriod
	}
	var out []StackStatus
	for k, s := range e.stacks {
		if strings.HasPrefix(k, prefix) {
			s.Members = append([]snmp.StackMember(nil), s.Members...)
			s.Period = periods[s.Address]
			out = append(out, s)
		}
	}
	e.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}
