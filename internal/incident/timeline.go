// Package incident puts together what the other parts of the monitor recorded
// about a period: one timeline whose every line says where its time comes from
// and how far off it may be, the outages that belong together, and the fault
// and day reports made of them. It measures nothing and guesses nothing: a
// sentence of a report stands for a record that is there.
package incident

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// What the time of an entry is.
const (
	AtProbe    = "probed"   // when a probe told of it
	AtReceived = "received" // when this server received a log line, not the switch's clock
	AtFound    = "found"    // when a read found it, up to the precision after it happened
	AtSet      = "set"      // when somebody did it on a page
)

// Kinds of entries of the timeline's own; the others are those of the alert
// page (new_device, moved, config_changed, restarted, ap_*).
const (
	KindAlert      = "alert"
	KindEnded      = "alert_ended"
	KindPort       = "port"
	KindLinkNew    = "link_added"
	KindLinkGone   = "link_removed"
	KindLinkOld    = "link_expired"
	KindFirewallHA = "ha_active"
	KindGap        = "gap"
)

// Entry is one line of the timeline. At may be up to PrecisionS seconds late.
type Entry struct {
	At         string `json:"at"`
	Until      string `json:"until,omitempty"` // a gap
	AtKind     string `json:"at_kind"`
	PrecisionS int    `json:"precision_s"`
	Kind       string `json:"kind"`
	// Source is what recorded it: alert, switch_log, topology, firewall,
	// inventory, port_history, controller or monitor.
	Source   string `json:"source"`
	Subject  string `json:"subject"`
	DeviceID string `json:"device_id,omitempty"`
	PortID   string `json:"port_id,omitempty"`
	Port     string `json:"port,omitempty"`
	// Seat: a player's port that was plugged in or out, as phones are after
	// every round. The timeline folds these away.
	Seat bool `json:"seat,omitempty"`
	// PeerID is the device at the other end of a link.
	PeerID   string `json:"peer_id,omitempty"`
	Category string `json:"category,omitempty"` // of an alert
	// Line: the alert is of an Internet line, not of a device.
	Line bool   `json:"line,omitempty"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	Text string `json:"text,omitempty"`
	// Ref is the alert the entry is from.
	Ref string `json:"ref,omitempty"`
	// Fault is the first alert of the group the entry's alert belongs to.
	Fault string `json:"fault,omitempty"`
}

// Reasons of a gap in the record.
const (
	GapMonitor    = "monitor_stopped"    // Prometheus went on and did not reach the monitor
	GapPrometheus = "prometheus_stopped" // nothing was recorded at all
)

// Gap is a period without a record, to PrecisionS seconds at either end. It
// is no outage of a device.
type Gap struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Reason     string `json:"reason"`
	PrecisionS int    `json:"precision_s"`
}

// Seconds is how long the gap lasted.
func (g Gap) Seconds() float64 {
	a, _ := timefmt.Parse(g.From)
	b, _ := timefmt.Parse(g.To)
	return max(0, b.Sub(a).Seconds())
}

// Step is the state of the record in one step of time that ends at At.
type Step struct {
	At time.Time
	// Up: the monitor was reached in the step.
	Up bool
}

// Gaps finds the periods without a record among the steps of [from, to]. A
// period without any step at all is not judged: it is not known whether the
// record ever began.
func Gaps(steps []Step, from, to time.Time, step time.Duration) []Gap {
	out := []Gap{}
	if len(steps) == 0 || step <= 0 {
		return out
	}
	add := func(a, b time.Time, reason string) {
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		if !b.After(a) {
			return
		}
		if n := len(out); n > 0 && out[n-1].Reason == reason && out[n-1].To == timefmt.Format(a) {
			out[n-1].To = timefmt.Format(b)
			return
		}
		out = append(out, Gap{From: timefmt.Format(a), To: timefmt.Format(b), Reason: reason, PrecisionS: int(step / time.Second)})
	}
	steps = slices.Clone(steps)
	slices.SortFunc(steps, func(a, b Step) int { return a.At.Compare(b.At) })
	last := steps[0].At.Add(-step)
	if last.Sub(from) >= step {
		add(from, last, GapPrometheus)
	}
	for _, s := range steps {
		if s.At.Sub(last) > step+step/2 {
			add(last, s.At.Add(-step), GapPrometheus)
		}
		if !s.Up {
			add(s.At.Add(-step), s.At, GapMonitor)
		}
		last = s.At
	}
	if to.Sub(last) > step+step/2 {
		add(last, to, GapPrometheus)
	}
	return out
}

// GapEntries are the gaps as lines of the timeline.
func GapEntries(gaps []Gap) []Entry {
	out := make([]Entry, 0, len(gaps))
	for _, g := range gaps {
		out = append(out, Entry{At: g.From, Until: g.To, AtKind: AtFound, PrecisionS: g.PrecisionS, Kind: KindGap, Source: "monitor", Text: g.Reason})
	}
	return out
}

// Role is one read of a firewall unit's role.
type Role struct {
	At     time.Time
	Unit   string
	Active bool
}

// Changeovers are the moments another unit was first seen active. every is
// how often the roles are read.
func Changeovers(roles []Role, every time.Duration) []Entry {
	slices.SortStableFunc(roles, func(a, b Role) int { return a.At.Compare(b.At) })
	var out []Entry
	active := ""
	for _, r := range roles {
		if !r.Active || r.Unit == active {
			continue
		}
		if active != "" {
			out = append(out, Entry{At: timefmt.Format(r.At), AtKind: AtFound, PrecisionS: int(every / time.Second), Kind: KindFirewallHA, Source: "firewall",
				Subject: r.Unit, From: active, To: r.Unit})
		}
		active = r.Unit
	}
	return out
}

// ActiveAt is the unit that was in charge at the moment at, by its last read
// before or its first shortly after; empty when none tells.
func ActiveAt(roles []Role, at time.Time) string {
	best, away := "", time.Duration(0)
	for _, r := range roles {
		if d := r.At.Sub(at).Abs(); r.Active && (best == "" || d < away) {
			best, away = r.Unit, d
		}
	}
	return best
}

// IsOutage reports whether e says that something did not answer.
func IsOutage(e notify.Event) bool {
	switch e.Category {
	case notify.CategoryAPICMP, notify.CategoryAPController:
		return true
	case notify.CategoryInfra:
		return e.Detail[notify.DetailClass] != notify.ClassWANData
	}
	return false
}

// precisionOf is how late, in seconds, the start and the end of an alert may
// be told: the period of what it reads.
func precisionOf(e notify.Event) (kind string, seconds int) {
	switch e.Category {
	case notify.CategoryInfra, notify.CategoryAPICMP:
		if strings.HasPrefix(e.Key, notify.CategoryInfra+":isp_port:") {
			return AtFound, 15 // the interface state, every ten seconds
		}
		return AtProbe, 5
	case notify.CategoryAPController:
		return AtFound, 10
	case notify.CategoryResource:
		return AtFound, 120
	case notify.CategoryPortTraffic:
		return AtFound, 35
	case notify.CategoryNetwork:
		return AtReceived, 5
	}
	return AtFound, 30
}

// AlertEntries are the start and the end of each alert within [from, to].
func AlertEntries(events []notify.Event, from, to time.Time) []Entry {
	var out []Entry
	in := func(at string) bool {
		t, err := timefmt.Parse(at)
		return err == nil && !t.Before(from) && !t.After(to)
	}
	for _, e := range events {
		kind, p := precisionOf(e)
		x := Entry{AtKind: kind, PrecisionS: p, Source: "alert", Subject: e.Subject, Category: e.Category, Line: isLine(e), DeviceID: e.Detail[notify.DetailDeviceID],
			PortID: e.Detail[notify.DetailPortID], Port: e.Detail[notify.DetailPort], Ref: e.ID}
		if in(e.ProblemSince) {
			x.At, x.Kind = e.ProblemSince, KindAlert
			out = append(out, x)
		}
		if e.ResolvedAt != nil && in(*e.ResolvedAt) {
			x.At, x.Kind = *e.ResolvedAt, KindEnded
			if e.Resolution != nil {
				x.Text = *e.Resolution
			}
			out = append(out, x)
		}
	}
	return out
}

// MaxEntries bounds one timeline.
const MaxEntries = 5000

// Timeline is what is known of a period, the newest first.
type Timeline struct {
	Start   string  `json:"start"`
	End     string  `json:"end"`
	Entries []Entry `json:"entries"`
	// Total counts all of them; Entries are the newest MaxEntries.
	Total int   `json:"total"`
	Gaps  []Gap `json:"gaps"`
	// GapsKnown: whether the record had gaps could be read.
	GapsKnown bool    `json:"gaps_known"`
	Faults    []Group `json:"faults"`
	// Missing are the sources that could not be read or gave only their
	// newest lines.
	Missing []string `json:"missing"`
}

// Assemble orders entries and marks the group of each alert.
func Assemble(from, to time.Time, entries []Entry, gaps []Gap, faults []Group) Timeline {
	of := map[string]string{}
	for _, g := range faults {
		for _, id := range g.Alerts {
			of[id] = g.ID
		}
	}
	entries = append(append([]Entry{}, entries...), GapEntries(gaps)...)
	for i := range entries {
		entries[i].Fault = of[entries[i].Ref]
	}
	slices.SortStableFunc(entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.Port, b.Port), cmp.Compare(a.Ref, b.Ref))
	})
	t := Timeline{Start: timefmt.Format(from), End: timefmt.Format(to), Entries: entries, Total: len(entries), Gaps: gaps, Faults: faults, Missing: []string{}}
	if n := len(t.Entries) - MaxEntries; n > 0 {
		// The oldest of the players' ports go first.
		slices.Reverse(t.Entries)
		t.Entries = slices.DeleteFunc(t.Entries, func(e Entry) bool {
			if e.Seat && n > 0 {
				n--
				return true
			}
			return false
		})
		slices.Reverse(t.Entries)
	}
	if len(t.Entries) > MaxEntries {
		t.Entries = t.Entries[:MaxEntries]
	}
	return t
}
