// Package seatreplay puts together what was recorded of one seat at a moment
// somebody complains about: the device that was there, every port and switch
// on its way to the core, the firewall, the Internet lines and the game
// servers, each in the minutes before, the minute itself and the minutes
// after. It compares records and guesses nothing: what was not recorded is
// nil, never zero.
package seatreplay

import (
	"slices"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

const (
	// Around is how far before and after the moment is read.
	Around = 5 * time.Minute
	// Half of the minute that counts as the moment itself: nobody knows the
	// second it lagged.
	Half = 30 * time.Second
	// Kept is how far back pings and logs reach.
	Kept = 7 * 24 * time.Hour
)

// How wrong a figure is.
const (
	Fine     = ""
	Degraded = "degraded"
	Critical = "critical"
)

// Kinds of hops.
const (
	HopPlayer   = "player"
	HopSwitch   = "switch"
	HopCore     = "core"
	HopFirewall = "firewall"
	HopLine     = "line"
	HopServer   = "server"
)

// Why a hop has no latency.
const (
	NoProbe = "no_probe" // nothing pings it
	NoData  = "no_data"  // nothing was recorded then, or it never answers pings
	Failed  = "failed"   // the record could not be read
)

// What Replay.Way is.
const (
	WayThen    = "then"
	WayNow     = "now"
	WayUnknown = "unknown"
)

// Replay is one seat at a moment.
type Replay struct {
	Team int    `json:"team"`
	Seat int    `json:"seat"`
	At   string `json:"at"`
	From string `json:"from"`
	To   string `json:"to"`
	// Device had the seat at the moment (nil: none did), Devices are all of
	// that day, the newest first.
	Device  *Device  `json:"device"`
	Devices []Device `json:"devices"`
	// Access is the port of the seat.
	Access *Port `json:"access"`
	Hops   []Hop `json:"hops"`
	// Way: the cabling is that of the moment (then), that of now because the
	// records begin later (now), or not known.
	Way      string           `json:"way"`
	Findings []Finding        `json:"findings"`
	Events   []incident.Entry `json:"events"`
	// Logs are nil for a caller who may not read them.
	Logs     []syslog.Row `json:"logs"`
	LogsMore bool         `json:"logs_more"`
	// Missing names what could not be read.
	Missing []string `json:"missing"`
}

// Device is a device on the seat and how long it was there.
type Device struct {
	IP      string `json:"ip"`
	MAC     string `json:"mac,omitempty"`
	Network string `json:"network"`
	From    string `json:"from"`
	To      string `json:"to"` // empty: still there
}

// Hop is one station of the way.
type Hop struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Address  string `json:"address,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	// Active: the firewall unit that was in charge.
	Active bool   `json:"active,omitempty"`
	Ping   *Ping  `json:"ping"`
	Reason string `json:"reason,omitempty"`
	// Ports lead on towards the core, and from the core to the firewall.
	Ports []Port `json:"ports,omitempty"`
	Rate  *Rate  `json:"rate,omitempty"`
}

// Ping is the latency and the loss of a hop.
type Ping struct {
	// Key opens its curve; empty when the caller cannot.
	Key     string      `json:"key"`
	EveryS  float64     `json:"every_s"`
	Periods [3]*Figures `json:"periods"`
	BadRTT  [3]string   `json:"bad_rtt"`
	BadLoss [3]string   `json:"bad_loss"`
	// Off are the pings that do not count, from the first to the last of each
	// run: the device was not there. Its curve leaves them out as well.
	Off []Off `json:"off,omitempty"`
}

// Off is a time a device was not on its seat or its port was down.
type Off struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Figures sum up the pings of a period.
type Figures struct {
	Probes int      `json:"probes"`
	Loss   *float64 `json:"loss"`   // 0..1
	RTTms  *float64 `json:"rtt_ms"` // the median
	MaxMs  *float64 `json:"max_ms"`
}

// Port is a switch port of the way.
type Port struct {
	DeviceID    string          `json:"device_id"`
	PortID      string          `json:"port_id"`
	Port        string          `json:"port"`
	Description string          `json:"description,omitempty"`
	Peer        string          `json:"peer,omitempty"`
	PeerPort    string          `json:"peer_port,omitempty"`
	SpeedMbps   *float64        `json:"speed_mbps"`
	EveryS      int             `json:"every_s"`
	Periods     [3]*PortFigures `json:"periods"`
	Bad         [3]string       `json:"bad"`
}

// PortFigures sum up a port over a period.
type PortFigures struct {
	Up       *bool    `json:"up"` // false: it was down at some moment
	InBPS    *float64 `json:"in_bps"`
	OutBPS   *float64 `json:"out_bps"`
	Errors   *float64 `json:"errors"`
	Discards *float64 `json:"discards"`
}

// Rate is the traffic of an Internet line.
type Rate struct {
	EveryS  int             `json:"every_s"`
	Periods [3]*RateFigures `json:"periods"`
}

// RateFigures are the mean rates of a period.
type RateFigures struct {
	InBPS  *float64 `json:"in_bps"`
	OutBPS *float64 `json:"out_bps"`
}

// Kinds of findings.
const (
	Lost     = "lost"      // nothing answered for Value seconds
	Loss     = "loss"      // the share lost
	Slow     = "slow"      // the median latency in ms
	PortDown = "port_down" // for Value seconds
	Errors   = "errors"
	Discards = "discards"
	Speed    = "speed" // Mbps
	Busy     = "busy"  // the share of the speed
)

// Finding is something that was not as it should be.
type Finding struct {
	Hop   string   `json:"hop"` // Hop.ID, empty for the port of the seat
	Kind  string   `json:"kind"`
	Bad   string   `json:"bad"`
	Port  string   `json:"port,omitempty"`
	From  string   `json:"from"`
	To    string   `json:"to"`
	Value *float64 `json:"value"`
}

// Window is the time that is looked at.
type Window struct{ From, At, To time.Time }

// NewWindow is the window around at, as far as it is over at now.
func NewWindow(at, now time.Time) Window {
	w := Window{From: at.Add(-Around), At: at, To: at.Add(Around)}
	if w.To.After(now) {
		w.To = now
	}
	return w
}

// period is which part t belongs to: 0 before the moment, 1 the moment, 2
// after it, -1 none.
func (w Window) period(t time.Time) int {
	switch {
	case t.Before(w.From) || t.After(w.To):
		return -1
	case t.Before(w.At.Add(-Half)):
		return 0
	case t.Before(w.At.Add(Half)):
		return 1
	}
	return 2
}

// bounds are the start and the end of a period.
func (w Window) bounds(p int) (time.Time, time.Time) {
	a, b := w.At.Add(-Half), w.At.Add(Half)
	if b.After(w.To) {
		b = w.To
	}
	switch p {
	case 0:
		return w.From, a
	case 1:
		return a, b
	}
	return b, w.To
}

// Span is a time from, to.
type Span struct{ From, To time.Time }

func (s Span) seconds() float64 { return s.To.Sub(s.From).Round(time.Second).Seconds() }

// inside reports whether t is in one of spans.
func inside(spans []Span, t time.Time) bool {
	return slices.ContainsFunc(spans, func(s Span) bool { return !t.Before(s.From) && !t.After(s.To) })
}

func found(hop, kind, bad, port string, s Span, value float64) Finding {
	return Finding{Hop: hop, Kind: kind, Bad: bad, Port: port, From: timefmt.Format(s.From), To: timefmt.Format(s.To), Value: &value}
}

// worse is the worse of the two.
func worse(a, b string) string {
	if a == Critical || b == Critical {
		return Critical
	}
	if a == Degraded || b == Degraded {
		return Degraded
	}
	return Fine
}

// Order puts the findings the way the page lists them: the worst first, then
// by time.
func Order(list []Finding) []Finding {
	if list == nil {
		return []Finding{}
	}
	slices.SortStableFunc(list, func(a, b Finding) int {
		if a.Bad != b.Bad {
			if a.Bad == Critical {
				return -1
			}
			return 1
		}
		x, _ := timefmt.Parse(a.From)
		y, _ := timefmt.Parse(b.From)
		return x.Compare(y)
	})
	return list
}
