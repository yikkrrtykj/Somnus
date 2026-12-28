package snmp

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

// Boot epoch verdicts (COLLECTION-CONTRACT "sysUpTime 与重启"). A verdict
// is about time only: none of them implies a physical replacement, which
// only identity evidence (serial, chassis ID) can show.
const (
	EpochFirst        = "first"        // no earlier evidence for this target
	EpochSame         = "same"         // boot time unchanged within tolerance
	EpochWrapped      = "wrapped"      // 32-bit sysUpTime wrapped (497.1 days); same boot
	EpochRebooted     = "rebooted"     // booted after the previous observation
	EpochUndetermined = "undetermined" // inconsistent clocks or uptime: new epoch, flagged
)

// wrapPeriod is 2^32 hundredths of a second.
const wrapPeriod = time.Duration(1<<32) * 10 * time.Millisecond

const epochPrefix = "sb-"

// epochState is what the tracker remembers per target.
type epochState struct {
	epoch    string
	boot     time.Time // boot reference of the epoch
	lastSeen time.Time // newest observation time in this epoch
	// confirms counts consecutive reads that agree with an undetermined
	// epoch; at undeterminedConfirmReads it becomes a determined epoch.
	confirms int
}

// undeterminedConfirmReads is how many consecutive consistent reads turn an
// undetermined ("-u") epoch into a determined one. Without it a single
// inconsistent read would leave the target without boot continuity (and so
// without confirmed FDB/ARP evidence) until its next reboot.
const undeterminedConfirmReads = 3

// EpochSeed is the newest stored evidence for a target (after a restart).
type EpochSeed struct {
	Epoch      string
	ObservedAt time.Time
}

// EpochTracker derives a stable boot epoch from sysUpTime. Boot time is
// observedAt - uptime; the epoch is unchanged while the boot time stays
// within tolerance (or moves by whole 32-bit wrap periods). It is bounded:
// at most max targets are remembered.
type EpochTracker struct {
	mu  sync.Mutex
	m   map[string]epochState
	max int
	// step is by how much the clock of this server was last set.
	step time.Duration
}

// NewEpochTracker returns a tracker remembering at most max targets.
func NewEpochTracker(max int) *EpochTracker {
	return &EpochTracker{m: map[string]epochState{}, max: max}
}

// ClockSet tells that the clock of this server was set by step. Every boot
// time worked out before is off by as much: a device whose boot time seems to
// have moved by just that has not restarted.
func (t *EpochTracker) ClockSet(step time.Duration) {
	t.mu.Lock()
	t.step = step
	t.mu.Unlock()
}

// Known reports whether the tracker has state for key.
func (t *EpochTracker) Known(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.m[key]
	return ok
}

// Seed installs the stored evidence of key after a restart (read by the
// caller outside the tracker lock), so that a process restart is not
// mistaken for a reboot. It never overrides live state.
func (t *EpochTracker) Seed(key string, s EpochSeed) {
	b, ok := parseEpoch(s.Epoch)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.m[key]; exists {
		return
	}
	t.evictLocked(key)
	t.m[key] = epochState{epoch: s.Epoch, boot: b, lastSeen: s.ObservedAt}
}

func (t *EpochTracker) evictLocked(key string) {
	if _, exists := t.m[key]; !exists && len(t.m) >= t.max {
		// Bounded: forget an arbitrary entry (it will be re-seeded).
		for k := range t.m {
			delete(t.m, k)
			break
		}
	}
}

func tolerance(elapsed time.Duration) time.Duration {
	if elapsed < 0 {
		elapsed = -elapsed
	}
	// Network delay plus agent clock drift (0.1%).
	return 5*time.Second + elapsed/1000
}

func epochName(boot time.Time, undetermined bool) string {
	s := epochPrefix + strconv.FormatInt(boot.Unix(), 10)
	if undetermined {
		s += "-u"
	}
	return s
}

// parseEpoch returns the boot reference encoded in an epoch name.
func parseEpoch(s string) (time.Time, bool) {
	if !strings.HasPrefix(s, epochPrefix) {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(s, epochPrefix), "-u"), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(n, 0).UTC(), true
}

// Resolve returns the epoch for an observation of key at observedAt with
// the given sysUpTime ticks.
func (t *EpochTracker) Resolve(key string, observedAt time.Time, ticks uint32) (string, string) {
	boot := observedAt.Add(-time.Duration(ticks) * 10 * time.Millisecond)
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, ok := t.m[key]
	verdict := EpochFirst
	next := epochState{epoch: epochName(boot, false), boot: boot, lastSeen: observedAt}
	if ok {
		verdict = classifyBoot(prev, boot, observedAt)
		if verdict == EpochUndetermined && t.step != 0 && (boot.Sub(prev.boot)-t.step).Abs() <= tolerance(observedAt.Sub(boot)) {
			verdict = EpochFirst // the same boot by the right clock
		}
		switch verdict {
		case EpochSame, EpochWrapped:
			next = epochState{epoch: prev.epoch, boot: prev.boot, lastSeen: maxTime(prev.lastSeen, observedAt)}
			if strings.HasSuffix(prev.epoch, "-u") {
				if next.confirms = prev.confirms + 1; next.confirms >= undeterminedConfirmReads {
					next.epoch, next.confirms = epochName(prev.boot, false), 0
				}
			}
		case EpochUndetermined:
			next.epoch = epochName(boot, true)
		}
	}
	t.evictLocked(key)
	t.m[key] = next
	return next.epoch, verdict
}

// Forget drops a target (removed from configuration).
func (t *EpochTracker) Forget(key string) {
	t.mu.Lock()
	delete(t.m, key)
	t.mu.Unlock()
}

func classifyBoot(prev epochState, boot, observedAt time.Time) string {
	d := boot.Sub(prev.boot)
	tol := tolerance(observedAt.Sub(prev.boot))
	if d.Abs() <= tol {
		return EpochSame
	}
	if d > 0 {
		k := (d + wrapPeriod/2) / wrapPeriod
		if k >= 1 && (d-k*wrapPeriod).Abs() <= tol*time.Duration(k) {
			return EpochWrapped
		}
		// A later boot time is a reboot only if it lies after the last
		// time this epoch was seen up; otherwise the agent contradicts
		// what we observed.
		if boot.After(prev.lastSeen.Add(-tol)) {
			return EpochRebooted
		}
	}
	return EpochUndetermined
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// SameBoot reports whether a read at observedAt with sysUpTime ticks
// continues the boot epoch epoch, last seen up at lastSeen (B1-R02), without
// touching any tracker. Undetermined epochs ("-u") never prove continuity.
func SameBoot(epoch string, lastSeen, observedAt time.Time, ticks uint32) bool {
	if strings.HasSuffix(epoch, "-u") {
		return false
	}
	b, ok := parseEpoch(epoch)
	if !ok {
		return false
	}
	boot := observedAt.Add(-time.Duration(ticks) * 10 * time.Millisecond)
	switch classifyBoot(epochState{epoch: epoch, boot: b, lastSeen: lastSeen}, boot, observedAt) {
	case EpochSame, EpochWrapped:
		return true
	}
	return false
}
