package incident

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Version of the report template: the same records under the same version give
// the same report.
const Version = 1

// Rules a suspected cause is written by. None met: the cause is unknown.
const (
	RuleUpstream   = "upstream_down"  // the device that leads here to the core is down as well
	RulePortDown   = "port_down"      // the port at the other end went down first
	RulePortShut   = "port_shut"      // ... it was shut down on the switch
	RulePortErr    = "port_disabled"  // ... the switch disabled it to protect itself
	RuleLinePort   = "line_port_down" // the firewall's interface of the line is down
	RuleAPChannel  = "ap_channel"     // the controller told of a change of channel, a restart or an upgrade
	RuleAPRestart  = "ap_restarted"
	RuleAPUpgrade  = "ap_upgraded"
	RuleNoRecord   = "record_gap" // the record itself stopped: nothing is said about the device
	portDownBefore = 60 * time.Second
	portDownAfter  = 15 * time.Second
)

// Suspect is one suspected cause: the rule, whom it is about, and the entries
// of the timeline that meet it.
type Suspect struct {
	Rule    string `json:"rule"`
	Subject string `json:"subject"`
	By      string `json:"by,omitempty"` // the device, port or change behind it
	At      string `json:"at,omitempty"`
}

// Named is a device in a report.
type Named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Seat is a place on the stage.
type Seat struct {
	Team int `json:"team"`
	Seat int `json:"seat"`
}

// Alert is one alert of a fault.
type Alert struct {
	ID         string  `json:"id"`
	Subject    string  `json:"subject"`
	Category   string  `json:"category"`
	DeviceID   string  `json:"device_id,omitempty"`
	Address    string  `json:"address,omitempty"`
	Since      string  `json:"since"`
	OpenedAt   string  `json:"opened_at"`
	Until      string  `json:"until,omitempty"`
	Resolution string  `json:"resolution,omitempty"`
	AckedAt    string  `json:"acked_at,omitempty"`
	AtKind     string  `json:"at_kind"`
	PrecisionS int     `json:"precision_s"`
	Seconds    float64 `json:"seconds"`
}

// Probes are the pings around the start and the end of an outage.
type Probes struct {
	Subject string  `json:"subject"`
	EveryS  float64 `json:"every_s"`
	// LastOK is the last answer before, FirstLost the first lost ping of the
	// outage, Back the first answer after; "" when the record has none.
	LastOK    string `json:"last_ok,omitempty"`
	FirstLost string `json:"first_lost,omitempty"`
	Back      string `json:"back,omitempty"`
}

// Note is what somebody wrote about a fault. Nothing else fills it in.
type Note struct {
	Cause  string `json:"cause"`
	Action string `json:"action"`
	Remark string `json:"remark"`
	By     string `json:"by"`
	At     string `json:"at"`
	Rev    int    `json:"rev"`
}

// Things a fault still has open.
const (
	OpenRunning  = "running"
	OpenGap      = "gap"
	OpenCause    = "cause"
	OpenAction   = "action"
	OpenMissing  = "missing"
	OpenWithdraw = "withdrawn" // the alert ended because its target was removed, not because it answered
)

// Fault is the report of one group of alerts.
type Fault struct {
	Version int     `json:"version"`
	Fault   Group   `json:"fault"`
	Alerts  []Alert `json:"alerts"`
	// What was affected, by the cabling and the seats as they are when the
	// report is made.
	Devices  []Named   `json:"devices"`
	Seats    []Seat    `json:"seats"`
	Lines    []string  `json:"lines"`
	Probes   []Probes  `json:"probes"`
	Entries  []Entry   `json:"entries"`
	Total    int       `json:"total"`
	Gaps     []Gap     `json:"gaps"`
	Suspects []Suspect `json:"suspects"`
	Note     *Note     `json:"note"`
	Open     []string  `json:"open"`
	Missing  []string  `json:"missing"`
	Start    string    `json:"start"`
	End      string    `json:"end"`
}

// FaultInput is what a fault report is made of.
type FaultInput struct {
	Group    Group
	Events   []notify.Event // of the period
	Timeline Timeline
	Net      Net
	Seats    map[string][]Seat // by switch
	Probes   []Probes
	Note     *Note
	Now      time.Time
}

const maxReportEntries = 60

// NewFault makes the report of a group.
func NewFault(in FaultInput) Fault {
	f := Fault{Version: Version, Fault: in.Group, Alerts: []Alert{}, Devices: []Named{}, Seats: []Seat{}, Lines: []string{}, Probes: in.Probes, Entries: []Entry{},
		Gaps: []Gap{}, Suspects: []Suspect{}, Note: in.Note, Open: []string{}, Missing: in.Timeline.Missing, Start: in.Timeline.Start, End: in.Timeline.End}
	if f.Probes == nil {
		f.Probes = []Probes{}
	}
	var mine []notify.Event
	for _, e := range in.Events {
		if slices.Contains(in.Group.Alerts, e.ID) {
			mine = append(mine, e)
		}
	}
	slices.SortStableFunc(mine, func(a, b notify.Event) int {
		return cmp.Or(cmp.Compare(a.ProblemSince, b.ProblemSince), cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.ID, b.ID))
	})

	about := map[string]bool{}    // devices the alerts are about
	affected := map[string]bool{} // these and those below them
	withdrawn := false
	for _, e := range mine {
		kind, p := precisionOf(e)
		a := Alert{ID: e.ID, Subject: e.Subject, Category: e.Category, DeviceID: e.Detail[notify.DetailDeviceID], Address: e.Detail[notify.DetailAddress],
			Since: e.ProblemSince, OpenedAt: e.OpenedAt, AtKind: kind, PrecisionS: p, Seconds: max(0, until(e, in.Now).Sub(since(e)).Seconds())}
		if e.ResolvedAt != nil {
			a.Until = *e.ResolvedAt
		}
		if e.Resolution != nil {
			a.Resolution = *e.Resolution
			withdrawn = withdrawn || a.Resolution == notify.TransitionWithdrawn
		}
		if e.AckedAt != nil {
			a.AckedAt = *e.AckedAt
		}
		f.Alerts = append(f.Alerts, a)
		if e.Detail[notify.DetailClass] == notify.ClassISP || e.Category == notify.CategoryISPBandwidth || e.Category == notify.CategoryWANData {
			if !slices.Contains(f.Lines, e.Subject) {
				f.Lines = append(f.Lines, e.Subject)
			}
		}
		id := in.Net.node(e)
		if id == "" {
			continue
		}
		about[id] = true
		if !IsOutage(e) {
			continue
		}
		if name := in.Net.Name[id]; name != "" {
			affected[id] = true
		}
		for _, d := range in.Net.Below(id) {
			affected[d] = true
		}
	}
	for id := range affected {
		f.Devices = append(f.Devices, Named{ID: id, Name: in.Net.Name[id]})
		f.Seats = append(f.Seats, in.Seats[id]...)
	}
	slices.SortFunc(f.Devices, func(a, b Named) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	slices.SortFunc(f.Seats, func(a, b Seat) int { return cmp.Or(cmp.Compare(a.Team, b.Team), cmp.Compare(a.Seat, b.Seat)) })
	f.Seats = slices.Compact(f.Seats)

	// The lines of the timeline about these devices, their ports and the
	// ports they hang on, the oldest first.
	for i := len(in.Timeline.Entries) - 1; i >= 0; i-- {
		x := in.Timeline.Entries[i]
		hung := false
		for id := range about {
			hung = hung || x.PortID != "" && hangsOn(in.Net, id, x)
		}
		if x.Ref != "" && slices.Contains(in.Group.Alerts, x.Ref) || x.Ref == "" && (about[x.DeviceID] || about[x.PeerID] || hung) || x.Kind == KindGap || x.Kind == KindFirewallHA {
			f.Total++
			if len(f.Entries) < maxReportEntries {
				f.Entries = append(f.Entries, x)
			}
		}
	}
	f.Gaps = append(f.Gaps, in.Timeline.Gaps...)
	f.Suspects = append(f.Suspects, suspects(mine, in)...)

	if in.Group.Until == "" {
		f.Open = append(f.Open, OpenRunning)
	}
	if withdrawn {
		f.Open = append(f.Open, OpenWithdraw)
	}
	if len(f.Gaps) > 0 {
		f.Open = append(f.Open, OpenGap)
	}
	if len(f.Missing) > 0 || !in.Timeline.GapsKnown {
		f.Open = append(f.Open, OpenMissing)
	}
	if in.Note == nil || strings.TrimSpace(in.Note.Cause) == "" {
		f.Open = append(f.Open, OpenCause)
	}
	if in.Note == nil || strings.TrimSpace(in.Note.Action) == "" {
		f.Open = append(f.Open, OpenAction)
	}
	return f
}

// suspects applies the rules. A gap in the record at the start of the fault
// stands alone: with the record gone nothing is said about the devices.
func suspects(mine []notify.Event, in FaultInput) []Suspect {
	var out []Suspect
	start, _ := timefmt.Parse(in.Group.Since)
	for _, g := range in.Timeline.Gaps {
		a, _ := timefmt.Parse(g.From)
		b, _ := timefmt.Parse(g.To)
		if !start.Before(a.Add(-Together)) && !start.After(b.Add(Together)) {
			return []Suspect{{Rule: RuleNoRecord, Subject: in.Group.Subject, By: g.Reason, At: g.From}}
		}
	}
	for _, e := range mine {
		if !IsOutage(e) {
			continue
		}
		id := in.Net.node(e)
		// Another device of the group on the way to the core, the nearest.
		up, by := "", ""
		for _, o := range mine {
			if n := in.Net.node(o); n != "" && id != "" && IsOutage(o) && in.Net.Above(n, id) && (up == "" || in.Net.Above(up, n)) {
				up, by = n, o.Subject
			}
		}
		if up != "" {
			out = append(out, Suspect{Rule: RuleUpstream, Subject: e.Subject, By: by, At: e.ProblemSince})
			continue
		}
		if strings.HasPrefix(e.Key, notify.CategoryInfra+":isp_port:") {
			out = append(out, Suspect{Rule: RuleLinePort, Subject: e.Subject, At: e.ProblemSince})
		}
		switch c := e.Detail[notify.DetailCause]; c {
		case RuleAPChannel, RuleAPRestart, RuleAPUpgrade:
			out = append(out, Suspect{Rule: c, Subject: e.Subject, By: e.Detail[notify.DetailCauseText], At: e.ProblemSince})
		}
		if x, rule, ok := portBefore(in, id, since(e)); ok {
			out = append(out, Suspect{Rule: rule, Subject: e.Subject, By: strings.TrimSpace(x.Subject + " " + x.Port), At: x.At})
		}
	}
	return out
}

func hangsOn(n Net, id string, x Entry) bool {
	return slices.ContainsFunc(n.UpPorts[id], func(p Port) bool { return p.DeviceID == x.DeviceID && p.PortID == x.PortID })
}

// portBefore is the last word of the switch above on the port the device
// hangs on, when it went down at the time the device did.
func portBefore(in FaultInput, id string, at time.Time) (Entry, string, bool) {
	if id == "" {
		return Entry{}, "", false
	}
	for _, x := range in.Timeline.Entries { // the newest first
		if x.Kind != KindPort || !hangsOn(in.Net, id, x) {
			continue
		}
		t, err := timefmt.Parse(x.At)
		if err != nil || t.After(at.Add(portDownAfter)) || t.Before(at.Add(-portDownBefore)) {
			continue
		}
		switch x.To {
		case "down":
			return x, RulePortDown, true
		case "administratively down":
			return x, RulePortShut, true
		case "err-disabled":
			return x, RulePortErr, true
		}
		return Entry{}, "", false // it came up last
	}
	return Entry{}, "", false
}

// Line is one Internet line in a day.
type Line struct {
	Name    string  `json:"name"`
	Outages int     `json:"outages"`
	DownS   float64 `json:"down_s"`
	// The highest rates, as means of PeakOverS seconds; nil when unknown.
	PeakIn    *float64 `json:"peak_in_bps"`
	PeakOut   *float64 `json:"peak_out_bps"`
	PeakOverS int      `json:"peak_over_s"`
}

// SeatLoss is the share of its pings a seat lost.
type SeatLoss struct {
	Seat
	Loss float64 `json:"loss"`
}

// Day is the report of one day of the site's clock.
type Day struct {
	Version int    `json:"version"`
	Day     string `json:"day"`
	Zone    string `json:"zone"`
	Start   string `json:"start"`
	End     string `json:"end"`
	// Partial: the day is not over.
	Partial bool `json:"partial"`
	// Complete is the share of the day there is a record of; nil: not known.
	Complete *float64 `json:"complete"`
	Gaps     []Gap    `json:"gaps"`
	// Outages: groups that something did not answer in, their time together
	// (overlaps counted once), and the longest.
	Outages   int            `json:"outages"`
	OutageS   float64        `json:"outage_s"`
	Longest   *Group         `json:"longest"`
	Running   []Group        `json:"running"`
	Lines     []Line         `json:"lines"`
	SeatLoss  []SeatLoss     `json:"seat_loss"`
	APBrief   int            `json:"ap_brief"`
	APOutages int            `json:"ap_outages"`
	Others    map[string]int `json:"others"` // alerts of other kinds, by category
	// Unwritten are the faults without a word on what was done.
	Unwritten []Group  `json:"unwritten"`
	Missing   []string `json:"missing"`
}

// DayInput is what a day report is made of.
type DayInput struct {
	Day       string
	Zone      string
	From, To  time.Time
	Partial   bool
	Events    []notify.Event
	Net       Net
	Gaps      []Gap
	GapsKnown bool
	Lines     []Line // every line, with its peaks
	SeatLoss  []SeatLoss
	// Written are the alerts whose fault has a word on what was done.
	Written map[string]bool
	Missing []string
	Now     time.Time
}

// maxSeats is how many seats a day names.
const maxSeats = 5

// NewDay makes the report of a day.
func NewDay(in DayInput) Day {
	d := Day{Version: Version, Day: in.Day, Zone: in.Zone, Start: timefmt.Format(in.From), End: timefmt.Format(in.To), Partial: in.Partial, Gaps: append([]Gap{}, in.Gaps...),
		Running: []Group{}, Lines: append([]Line{}, in.Lines...), SeatLoss: []SeatLoss{}, Others: map[string]int{}, Unwritten: []Group{}, Missing: append([]string{}, in.Missing...)}
	if in.GapsKnown {
		lost := 0.0
		for _, g := range in.Gaps {
			lost += g.Seconds()
		}
		c := 1 - min(1, lost/max(1, in.To.Sub(in.From).Seconds()))
		d.Complete = &c
	}
	type span struct{ from, to time.Time }
	clip := func(a, b time.Time) (span, bool) {
		if a.Before(in.From) {
			a = in.From
		}
		if b.After(in.To) {
			b = in.To
		}
		return span{a, b}, b.After(a)
	}
	union := func(list []span) float64 {
		slices.SortFunc(list, func(a, b span) int { return a.from.Compare(b.from) })
		total, end := 0.0, time.Time{}
		for _, s := range list {
			if s.from.Before(end) {
				s.from = end
			}
			if s.to.After(s.from) {
				total += s.to.Sub(s.from).Seconds()
				end = s.to
			}
		}
		return total
	}
	var all []span
	lines := map[string][]span{}
	for _, e := range in.Events {
		s, ok := clip(since(e), until(e, in.Now))
		began := !since(e).Before(in.From) // else it is a fault of the day before
		if !IsOutage(e) {
			if began {
				d.Others[e.Category]++
			}
			continue
		}
		if ok {
			all = append(all, s)
		}
		switch {
		case e.Detail[notify.DetailClass] == notify.ClassISP:
			if ok {
				lines[e.Subject] = append(lines[e.Subject], s)
			}
			i := slices.IndexFunc(d.Lines, func(l Line) bool { return l.Name == e.Subject })
			if i < 0 {
				d.Lines = append(d.Lines, Line{Name: e.Subject})
				i = len(d.Lines) - 1
			}
			if began {
				d.Lines[i].Outages++
			}
		case e.Category == notify.CategoryAPICMP && began:
			if e.Detail[notify.DetailBrief] != "" {
				d.APBrief++
			} else {
				d.APOutages++
			}
		}
	}
	d.OutageS = union(all)
	for i, l := range d.Lines {
		d.Lines[i].DownS = union(lines[l.Name])
	}
	for _, g := range Groups(in.Events, in.Net, in.Now) {
		if !g.Outage {
			continue
		}
		t, _ := timefmt.Parse(g.Since)
		if !t.Before(in.From) {
			d.Outages++
		}
		if d.Longest == nil || g.Seconds > d.Longest.Seconds {
			d.Longest = &g
		}
		if g.Until == "" {
			d.Running = append(d.Running, g)
		}
		if !slices.ContainsFunc(g.Alerts, func(id string) bool { return in.Written[id] }) {
			d.Unwritten = append(d.Unwritten, g)
		}
	}
	for _, s := range in.SeatLoss {
		if s.Loss > 0 {
			d.SeatLoss = append(d.SeatLoss, s)
		}
	}
	slices.SortFunc(d.SeatLoss, func(a, b SeatLoss) int {
		return cmp.Or(cmp.Compare(b.Loss, a.Loss), cmp.Compare(a.Team, b.Team), cmp.Compare(a.Seat.Seat, b.Seat.Seat))
	})
	d.SeatLoss = d.SeatLoss[:min(len(d.SeatLoss), maxSeats)]
	return d
}

// Point is one valid ping.
type Point struct {
	At string
	OK bool
}

// Began finds the last answer before an outage that was told at since, and the
// first ping lost after it. points are in time order.
func Began(points []Point, since time.Time) (lastOK, firstLost string) {
	i := -1
	for k, p := range points {
		if t, err := timefmt.Parse(p.At); err == nil && !t.After(since) && p.OK {
			i = k
		}
	}
	if i >= 0 {
		lastOK = points[i].At
	}
	for _, p := range points[i+1:] {
		if !p.OK {
			return lastOK, p.At
		}
	}
	return lastOK, ""
}

// Back is the first answer after the last ping lost before until.
func Back(points []Point, until time.Time) string {
	i := -1
	for k, p := range points {
		if t, err := timefmt.Parse(p.At); err == nil && !t.After(until) && !p.OK {
			i = k
		}
	}
	if i < 0 {
		return ""
	}
	for _, p := range points[i+1:] {
		if p.OK {
			return p.At
		}
	}
	return ""
}
