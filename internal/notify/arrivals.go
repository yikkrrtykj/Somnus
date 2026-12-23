package notify

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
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
// new has appeared for ArrivalQuiet and then names all of them.
const (
	arrivalQuiet = time.Minute
	arrivalMax   = 5 * time.Minute
	arrivalEvery = 10 * time.Second
	arrivalNames = 20
)

// KindArrival is the Message kind of both cards (its delivery row is a
// firing without an event).
const KindArrival = "arrival"

// Device is a switch, a firewall or an AP of the inventory.
type Device struct {
	ID, Name, Address, Model string
	AP                       bool
}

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
}

// arrivals is what one Workspace waits to report (Tick only).
type arrivals struct {
	checked     time.Time
	known       map[string]string // device ID to the name last reported
	first, last time.Time
	waiting     map[string]string // the changes seen so far, by device ID
}

// announce reports the devices of ws that are not known yet.
func (s *Service) announce(ctx context.Context, ws string, now time.Time) error {
	if s.Devices == nil {
		return nil
	}
	if s.arrivals == nil {
		s.arrivals = map[string]*arrivals{}
	}
	a := s.arrivals[ws]
	if a == nil {
		known, err := s.knownDevices(ctx, ws)
		if err != nil {
			return err
		}
		a = &arrivals{known: known, waiting: map[string]string{}}
		s.arrivals[ws] = a
	}
	if !a.checked.IsZero() && now.Sub(a.checked) < arrivalEvery {
		return nil
	}
	list, err := s.Devices(ctx, ws)
	if err != nil {
		return err
	}
	a.checked = now
	var changed []Device
	waiting := map[string]string{}
	for _, d := range list {
		was, known := a.known[d.ID]
		if d.ID == "" || known && (was == d.Name || d.Name == "") {
			continue
		}
		changed = append(changed, d)
		waiting[d.ID] = d.Name
		if before, seen := a.waiting[d.ID]; !seen || before != d.Name {
			a.last = now
		}
	}
	if len(a.waiting) == 0 {
		a.first = now
	}
	a.waiting = waiting
	if len(changed) == 0 || now.Sub(a.last) < arrivalQuiet && now.Sub(a.first) < arrivalMax {
		return nil
	}
	if err := s.reportArrivals(ctx, ws, a.known, changed, now); err != nil {
		return err
	}
	for _, d := range changed {
		a.known[d.ID] = d.Name
	}
	a.waiting = map[string]string{}
	return nil
}

func isAddress(s string) bool {
	_, err := netip.ParseAddr(s)
	return err == nil
}

func (s *Service) knownDevices(ctx context.Context, ws string) (map[string]string, error) {
	out := map[string]string{}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT device_id, name FROM known_devices WHERE workspace_id=?`, ws)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				return err
			}
			out[id] = name
		}
		return rows.Err()
	})
	return out, err
}

// reportArrivals writes the cards and remembers the devices in one
// transaction. With the category off they are only remembered: turning it
// on later does not report the whole site.
func (s *Service) reportArrivals(ctx context.Context, ws string, known map[string]string, changed []Device, now time.Time) error {
	ch, err := s.Channel(ctx, ws)
	if err != nil {
		return err
	}
	sort.SliceStable(changed, func(i, j int) bool {
		if changed[i].AP != changed[j].AP {
			return changed[j].AP
		}
		return changed[i].Name < changed[j].Name
	})
	var fresh, renamed Arrival
	renamed.Renamed = true
	add := func(a *Arrival, d ArrivedDevice) {
		if len(a.Devices) == arrivalNames {
			a.More++
			return
		}
		a.Devices = append(a.Devices, d)
	}
	for _, d := range changed {
		line := ArrivedDevice{Name: clip(d.Name, 80), Address: d.Address, Model: clip(d.Model, 64), AP: d.AP}
		was, seen := known[d.ID]
		switch {
		case !seen:
			add(&fresh, line)
		// A name that was only the address is the device being read for
		// the first time, not a rename.
		case was != "" && !d.AP && !isAddress(was):
			line.Was = clip(was, 80)
			add(&renamed, line)
		}
	}
	gen := s.resolveLifecycleGen(ctx, ws)
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, d := range changed {
			if _, err := tx.ExecContext(ctx, `INSERT INTO known_devices (workspace_id, device_id, name, known_at) VALUES (?, ?, ?, ?)
				ON CONFLICT (workspace_id, device_id) DO UPDATE SET name=excluded.name`, ws, d.ID, clip(d.Name, 255), timefmt.Format(now)); err != nil {
				return err
			}
		}
		if !ch.Rules.Enabled[CategoryArrival] {
			return nil
		}
		for _, a := range []Arrival{fresh, renamed} {
			if len(a.Devices) == 0 {
				continue
			}
			msg := Message{Kind: KindArrival, Workspace: ws, EventName: ch.EventName, Category: CategoryArrival, Since: now, At: now, Arrival: &a}
			if _, _, err := s.insertMessageRow(ctx, tx, ws, "", "firing", ch, gen, msg, now, "system", nil); err != nil {
				return err
			}
		}
		return nil
	})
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
		if d.Model != "" {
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
