package notify

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// New devices and renamed switches (V1 build_device_online_card and
// build_sysname_change_card). They are news, not problems: one card, no
// recovery, no alert event.
//
// While a site is being set up devices appear one after another, and the
// first scan of a range finds all of them. So a card waits until nothing
// new has appeared for ArrivalQuiet and then names all of them. An alert of
// a device that waits ends the wait: nobody hears that a device went down,
// or came back, before hearing that it exists.
const (
	arrivalQuiet = 5 * time.Second
	arrivalMax   = 5 * time.Minute
	arrivalEvery = 2 * time.Second
	// arrivalUnread: switches found together are read over SNMP one after
	// another. A card waits this long for one that is not read yet.
	arrivalUnread = time.Minute
	arrivalNames  = 20
	// arrivalGrace: a switch that answers Ping this soon after the start
	// was there before, whether SNMP reads it or not.
	arrivalGrace = 2 * time.Minute
)

// KindArrival is the Message kind of both cards (its delivery row is a
// firing without an event).
const KindArrival = "arrival"

// Device is a switch, a firewall or an AP of the inventory.
type Device struct {
	ID, Name, Address, Model string
	AP                       bool
	// Firewall: its name is that of the unit that answers now, so another
	// name is a failover, not a rename.
	Firewall bool
	// Offline: listed, but not up now. It has not arrived until it was up.
	Offline bool
	// Unread: a switch or firewall that answers Ping and is not in the
	// inventory yet (UnreadID). It is only reported ahead of its alerts;
	// otherwise the card waits for SNMP, which tells its name and model.
	Unread bool
}

// APID is the ID of the AP with this MAC.
func APID(mac string) string { return "ap:" + mac }

// UnreadID is the ID of an Unread device.
func UnreadID(address string) string { return "at:" + address }

// Arrival is the content of one card: new devices, or renamed ones.
type Arrival struct {
	Devices []ArrivedDevice
	// More counts the devices left out of Devices.
	More    int  `json:",omitempty"`
	Renamed bool `json:",omitempty"`
}

// ArrivedDevice is one line of the card.
type ArrivedDevice struct {
	Name    string
	Was     string `json:",omitempty"`
	Address string `json:",omitempty"`
	Model   string `json:",omitempty"`
	AP      bool   `json:",omitempty"`
	// ID finds the alerts that must not overtake the card.
	ID string `json:",omitempty"`
}

// arrivals is what one Workspace waits to report (Tick only).
type arrivals struct {
	started, checked time.Time
	known            map[string]string    // device ID to the name last reported
	since            map[string]time.Time // device ID to when it was first reported
	old              map[string]bool      // Unread devices that were there at the start
	unread           map[string]time.Time // Unread devices listed now, since when
	waiting          map[string]arriving
	offline          []Device // new, and never seen up
}

// arriving is a new or renamed device that is not reported yet.
type arriving struct {
	Device
	since   time.Time // first seen so
	changed time.Time // first seen under this name
	listed  time.Time // last seen
}

// ready: a card may name it without an alert forcing it.
func (w arriving) ready(now time.Time) bool { return !w.Unread && w.listed.Equal(now) }

// announce reports the devices of ws that are not known yet.
func (s *Service) announce(ctx context.Context, ws string, now time.Time) error {
	if s.Devices == nil {
		return nil
	}
	if a := s.arrivals[ws]; a != nil && !a.checked.IsZero() && now.Sub(a.checked) < arrivalEvery {
		return nil
	}
	a, err := s.lookForArrivals(ctx, ws, now)
	if err != nil {
		return err
	}
	var out []arriving
	var first, last time.Time
	for _, w := range a.waiting {
		if !w.ready(now) {
			continue
		}
		if len(out) == 0 || w.since.Before(first) {
			first = w.since
		}
		if w.changed.After(last) {
			last = w.changed
		}
		out = append(out, w)
	}
	quiet := now.Sub(last) >= cmp.Or(s.ArrivalQuiet, arrivalQuiet)
	for _, since := range a.unread {
		quiet = quiet && now.Sub(since) >= arrivalUnread
	}
	if len(out) == 0 || !quiet && now.Sub(first) < arrivalMax {
		return nil
	}
	return s.reportArrivals(ctx, ws, a, out, now)
}

// announceFirst reports what waits at once when trans tells of one of those
// devices, so that its card is written before the alert.
func (s *Service) announceFirst(ctx context.Context, ws string, trans []Transition, now time.Time) error {
	var about []Transition
	for _, tr := range trans {
		if tr.Kind != TransitionWithdrawn && tr.Kind != TransitionBrief && (tr.State.Detail[DetailAddress] != "" || tr.State.Detail[DetailDeviceID] != "") {
			about = append(about, tr)
		}
	}
	if s.Devices == nil || len(about) == 0 {
		return nil
	}
	a, err := s.lookForArrivals(ctx, ws, now)
	if a == nil {
		return err
	}
	var out []arriving
	found := false
	for _, w := range a.waiting {
		hit := slices.ContainsFunc(about, func(tr Transition) bool { return concerns(tr.State.Detail, w.ID, w.Address) })
		found = found || hit
		if hit || w.ready(now) {
			out = append(out, w)
		}
	}
	for _, d := range a.offline {
		for _, tr := range about {
			// It was up between two looks: an alert needs that.
			if concerns(tr.State.Detail, d.ID, d.Address) {
				found = true
				out = append(out, arriving{Device: d, since: tr.State.ProblemSince})
				break
			}
		}
	}
	if !found {
		return err
	}
	return errors.Join(err, s.reportArrivals(ctx, ws, a, out, now))
}

// concerns reports whether an alert with detail is about the device.
func concerns(detail map[string]string, id, address string) bool {
	return id != "" && detail[DetailDeviceID] == id || address != "" && detail[DetailAddress] == address
}

// arrivalsOf is what ws waits to report, read from the store the first time.
func (s *Service) arrivalsOf(ctx context.Context, ws string, now time.Time) (*arrivals, error) {
	if a := s.arrivals[ws]; a != nil {
		return a, nil
	}
	known, since, err := s.knownDevices(ctx, ws)
	if err != nil {
		return nil, err
	}
	if s.arrivals == nil {
		s.arrivals = map[string]*arrivals{}
	}
	a := &arrivals{started: now, known: known, since: since, old: map[string]bool{}, waiting: map[string]arriving{}}
	s.arrivals[ws] = a
	return a, nil
}

// withArrivals marks the failing APs that are new (Signal.Arrived).
func (s *Service) withArrivals(ctx context.Context, ws string, sigs []Signal, now time.Time) ([]Signal, error) {
	if s.Devices == nil {
		return sigs, nil
	}
	var out []Signal
	for i, sig := range sigs {
		mac := sig.Detail[DetailMAC]
		if sig.Class != ClassAP || sig.Status != StatusProblem || mac == "" {
			continue
		}
		a, err := s.arrivalsOf(ctx, ws, now)
		if err != nil {
			return sigs, err
		}
		at := now
		if _, known := a.known[APID(mac)]; known {
			at = a.since[APID(mac)]
		}
		if out == nil {
			out = slices.Clone(sigs)
		}
		out[i].Arrived = at
	}
	if out == nil {
		return sigs, nil
	}
	return out, nil
}

// lookForArrivals reads the devices of ws and brings its waiting list up to
// date. A device that is away for a moment (an AP restarts with its new
// firmware, the controller cannot be read) keeps its place. When the read
// fails the list is returned as it was, with the error.
func (s *Service) lookForArrivals(ctx context.Context, ws string, now time.Time) (*arrivals, error) {
	a, err := s.arrivalsOf(ctx, ws, now)
	if err != nil {
		return nil, err
	}
	list, err := s.Devices(ctx, ws)
	if err != nil {
		return a, err
	}
	a.checked = now
	a.offline = nil
	before := a.unread
	a.unread = map[string]time.Time{}
	waiting := map[string]arriving{}
	listed := map[string]bool{}
	read := map[string]bool{} // the addresses of the inventory
	told := map[string]Device{}
	for _, d := range list {
		if d.ID == "" {
			continue
		}
		listed[d.ID] = true
		was, known := a.known[d.ID]
		if d.Unread {
			since, had := before[d.ID]
			if !had {
				since = now
			}
			if !known {
				a.unread[d.ID] = since
			}
			if !known && now.Sub(a.started) < arrivalGrace {
				a.old[d.ID] = true
			}
			if known || a.old[d.ID] {
				continue
			}
		} else if d.Address != "" && !d.AP {
			read[d.Address] = true
			if _, ok := a.known[UnreadID(d.Address)]; ok {
				told[UnreadID(d.Address)] = d
				continue
			}
		}
		if known && (was == d.Name || d.Name == "") {
			continue
		}
		w, had := a.waiting[d.ID]
		if !had && d.Offline {
			if !known {
				a.offline = append(a.offline, d)
			}
			continue
		}
		if !had {
			w.since, w.changed = now, now
			if u, ok := a.waiting[UnreadID(d.Address)]; ok && !d.AP {
				w.since = u.since
			}
		} else if w.Name != d.Name {
			w.changed = now
		}
		w.Device, w.listed = d, now
		waiting[d.ID] = w
	}
	for id, w := range a.waiting {
		if !listed[id] && !(w.Unread && read[w.Address]) && now.Sub(w.listed) < arrivalMax {
			waiting[id] = w
		}
	}
	a.waiting = waiting
	if len(told) == 0 {
		return a, nil
	}
	return a, s.adoptUnread(ctx, ws, a, told, now)
}

// adoptUnread remembers the switches that SNMP has now read under their
// inventory ID: their card went out when only their address was known.
func (s *Service) adoptUnread(ctx context.Context, ws string, a *arrivals, told map[string]Device, now time.Time) error {
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		for id, d := range told {
			if err := rememberDevice(ctx, tx, ws, d, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM known_devices WHERE workspace_id=? AND device_id=?`, ws, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for id, d := range told {
		a.known[d.ID] = d.Name
		delete(a.known, id)
	}
	return nil
}

func rememberDevice(ctx context.Context, tx *sql.Tx, ws string, d Device, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO known_devices (workspace_id, device_id, name, known_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (workspace_id, device_id) DO UPDATE SET name=excluded.name`, ws, d.ID, clip(d.Name, 255), timefmt.Format(now))
	return err
}

func isAddress(s string) bool {
	_, err := netip.ParseAddr(s)
	return err == nil
}

// knownDevices are the devices reported so far: their names, and when.
func (s *Service) knownDevices(ctx context.Context, ws string) (map[string]string, map[string]time.Time, error) {
	out, since := map[string]string{}, map[string]time.Time{}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT device_id, name, known_at FROM known_devices WHERE workspace_id=?`, ws)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, name, at string
			if err := rows.Scan(&id, &name, &at); err != nil {
				return err
			}
			out[id] = name
			if t, err := timefmt.Parse(at); err == nil {
				since[id] = t
			}
		}
		return rows.Err()
	})
	return out, since, err
}

// reportArrivals writes the cards and remembers the devices in one
// transaction. With the category off they are only remembered: turning it
// on later does not report the whole site. A card's time is when the last
// of its devices appeared.
func (s *Service) reportArrivals(ctx context.Context, ws string, a *arrivals, changed []arriving, now time.Time) error {
	ch, err := s.Channel(ctx, ws)
	if err != nil {
		return err
	}
	sort.Slice(changed, func(i, j int) bool {
		x, y := changed[i], changed[j]
		if x.AP != y.AP {
			return y.AP
		}
		if x.Name != y.Name {
			return x.Name < y.Name
		}
		return x.ID < y.ID
	})
	var fresh, renamed Arrival
	var freshAt, renamedAt time.Time
	renamed.Renamed = true
	add := func(a *Arrival, at *time.Time, w arriving, d ArrivedDevice) {
		if w.since.After(*at) {
			*at = w.since
		}
		if len(a.Devices) == arrivalNames {
			a.More++
			return
		}
		a.Devices = append(a.Devices, d)
	}
	for _, d := range changed {
		line := ArrivedDevice{ID: d.ID, Name: clip(d.Name, 80), Address: d.Address, Model: clip(d.Model, 64), AP: d.AP}
		was, seen := a.known[d.ID]
		switch {
		case !seen:
			add(&fresh, &freshAt, d, line)
		// A name that was only the address is the device being read for
		// the first time, not a rename.
		case was != "" && !d.AP && !d.Firewall && !isAddress(was):
			line.Was = clip(was, 80)
			add(&renamed, &renamedAt, d, line)
		}
	}
	gen := s.resolveLifecycleGen(ctx, ws)
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, d := range changed {
			if err := rememberDevice(ctx, tx, ws, d.Device, now); err != nil {
				return err
			}
		}
		if !ch.Rules.Enabled[CategoryArrival] {
			return nil
		}
		for _, c := range []struct {
			a  *Arrival
			at time.Time
		}{{&fresh, freshAt}, {&renamed, renamedAt}} {
			if len(c.a.Devices) == 0 {
				continue
			}
			msg := Message{Kind: KindArrival, Workspace: ws, EventName: ch.EventName, Category: CategoryArrival, Since: c.at, At: c.at, Arrival: c.a}
			if _, _, err := s.insertMessageRow(ctx, tx, ws, "", "firing", ch, gen, msg, now, "system", 0, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, d := range changed {
		if _, seen := a.known[d.ID]; !seen {
			a.since[d.ID] = now
		}
		a.known[d.ID] = d.Name
		delete(a.waiting, d.ID)
	}
	return nil
}

// arrivalCard is V1's card for one device, and one line each for several.
func arrivalCard(m Message, t map[string]string) (title string, lines []string) {
	a, c := m.Arrival, t["colon"]
	n := len(a.Devices) + a.More
	kind := "arrival"
	if a.Renamed {
		kind = "renamed"
	}
	name := func(d ArrivedDevice) string {
		if d.Name == "" {
			return escape(d.Address)
		}
		return escape(d.Name)
	}
	if n == 1 {
		d := a.Devices[0]
		icon, label := "🖥", t["arrival_device"]
		if d.AP {
			icon, label = "📶", "AP"
		}
		lines = append(lines, icon+" "+label+c+name(d))
		if a.Renamed {
			lines = append(lines, "✏️ "+t["renamed_name"]+c+escape(d.Was)+" → "+escape(d.Name))
		}
		if d.Address != "" {
			lines = append(lines, "🌐 IP"+c+escape(d.Address))
		}
		// A new device keeps the line when its model is not known.
		if d.Model != "" || !a.Renamed {
			lines = append(lines, "🔧 "+t["arrival_model"]+c+escape(d.Model))
		}
		return t[kind], lines
	}
	for _, d := range a.Devices {
		icon, line := "🖥", name(d)
		if d.AP {
			icon = "📶"
		}
		if a.Renamed {
			line = escape(d.Was) + " → " + line
		}
		var more []string
		if d.Address != "" && d.Address != d.Name && d.Name != "" {
			more = append(more, escape(d.Address))
		}
		if d.Model != "" {
			more = append(more, escape(d.Model))
		}
		if len(more) > 0 {
			line += " (" + strings.Join(more, t["list_sep"]) + ")"
		}
		lines = append(lines, icon+" "+line)
	}
	if a.More > 0 {
		lines = append(lines, fmt.Sprintf(t["arrival_more"], a.More))
	}
	return fmt.Sprintf(t[kind+"_n"], n), lines
}
