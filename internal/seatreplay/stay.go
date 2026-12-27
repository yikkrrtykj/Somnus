package seatreplay

import (
	"slices"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
)

// foundWithin is how long after the cable went in a device is found on a seat.
const foundWithin = 10 * time.Minute

// Stays corrects when the devices of a seat came and left by what the switch
// logged of its port (sorted by time): a device is found a minute or two after
// it was plugged in, and is given up minutes after the cable was pulled.
func Stays(list []players.SeatStay, port string, changes []Change, now time.Time) []players.SeatStay {
	out := slices.Clone(list)
	lastBy := func(t time.Time) int {
		i := len(changes) - 1
		for i >= 0 && changes[i].At.After(t) {
			i--
		}
		return i
	}
	on := func(s players.SeatStay) bool {
		return s.Network == players.NetworkWired && s.PortID == port && port != ""
	}
	for i, s := range list {
		if !on(s) {
			continue
		}
		if k := lastBy(s.From); k >= 0 && changes[k].Up && s.From.Sub(changes[k].At) <= foundWithin {
			out[i].From = changes[k].At
		}
		end := s.To
		if end.IsZero() {
			end = now
		}
		k := lastBy(end)
		// Another device took its place: its cable went in before it was found.
		if k > 0 && changes[k].Up && slices.ContainsFunc(list, func(n players.SeatStay) bool {
			return on(n) && n.From.After(s.From) && !s.To.IsZero() && n.From.Sub(s.To).Abs() < time.Minute
		}) {
			k--
		}
		if k >= 0 && !changes[k].Up && changes[k].At.After(s.From) {
			out[i].To = changes[k].At
		}
	}
	return out
}

// Then is who had the seat at the moment: a cable goes before WiFi, and with
// nobody there who left last within Around before, or came first after it.
func Then(list []players.SeatStay, at time.Time) (players.SeatStay, bool) {
	best, found, away := players.SeatStay{}, false, time.Duration(0)
	for _, s := range list {
		var gap time.Duration
		switch {
		case s.From.After(at):
			gap = s.From.Sub(at) + Around // who was there before goes first
			if gap > 2*Around {
				continue
			}
		case !s.To.IsZero() && !s.To.After(at):
			if gap = at.Sub(s.To) + 1; gap > Around {
				continue
			}
		}
		if !found || gap < away || gap == away && gap == 0 && best.Network != players.NetworkWired && s.Network == players.NetworkWired {
			best, found, away = s, true, gap
		}
	}
	return best, found
}
