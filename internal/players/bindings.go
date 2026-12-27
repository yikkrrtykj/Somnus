package players

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

type bindingKey struct {
	team    int
	seat    int
	network string
}

type bindingRow struct {
	deviceID      string
	portID        string
	portName      string
	mac           string
	ip            string
	source        string
	evidenceLevel string
	bootEpoch     string
	validFrom     string
}

// same reports whether two rows bind the same thing (validFrom aside).
func (r bindingRow) same(o bindingRow) bool {
	r.validFrom, o.validFrom = "", ""
	return r == o
}

func dbEvidenceLevel(pos string) string {
	switch pos {
	case PositionConfirmed:
		return inventory.FDBConfirmed
	case PositionSuspected:
		return inventory.FDBSuspected
	case PositionDeclared:
		return "declared"
	default:
		return inventory.FDBUnknown
	}
}

func syncSeatBindings(ctx context.Context, st *storage.Store, ws string, view View, ports map[SeatKey]SeatPort, meta map[SeatKey]SeatPortMeta, now time.Time) error {
	if st == nil {
		return nil
	}
	want := map[bindingKey]bindingRow{}
	// keep: entries whose binding in force stays as is, provided it is
	// still this entry's identity (same MAC and address).
	keep := map[bindingKey]bindingRow{}
	collectSeats := func(seats []Seat) {
		for _, s := range seats {
			sk := SeatKey{Team: s.Team, Seat: s.Seat}
			m := meta[sk]
			sp, hasPort := ports[sk]
			for _, e := range s.Entries {
				if !e.Probed {
					continue
				}
				src := e.Source
				switch src {
				case "static", "arp_fdb", "wireless_scan":
				default:
					src = "static"
				}
				bk := bindingKey{team: e.Team, seat: e.Seat, network: e.Network}
				row := bindingRow{
					deviceID:      m.DeviceID,
					portID:        m.PortID,
					portName:      m.PortName,
					mac:           e.MAC,
					ip:            e.Address,
					source:        src,
					evidenceLevel: dbEvidenceLevel(e.Position),
					bootEpoch:     m.BootEpoch,
				}
				if e.boundPort != "" {
					// The stable identity that actually confirmed the seat.
					row.deviceID, row.portID = e.boundDevice, e.boundPort
				}
				if row.portName == "" && hasPort && sp.IfIndex > 0 {
					row.portName = "ifIndex:" + strconv.Itoa(sp.IfIndex)
				}
				want[bk] = row
				if e.keepBinding {
					keep[bk] = row
				}
			}
		}
	}
	for _, t := range view.Teams {
		collectSeats(t.Seats)
	}
	collectSeats(view.Extra)

	return st.Write(ctx, func(tx *sql.Tx) error {
		var status string
		err := tx.QueryRowContext(ctx, `SELECT status FROM workspaces WHERE id=?`, ws).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && status != "active") {
			return apperr.New(apperr.CodeConflict, "workspace_inactive")
		}
		if err != nil {
			return err
		}

		cur := map[bindingKey]bindingRow{}
		rows, err := tx.QueryContext(ctx, `SELECT team, seat, network, device_id, port_id, port_name, mac, ip, source, evidence_level, boot_epoch, valid_from
			FROM player_seat_bindings WHERE workspace_id=? AND valid_to IS NULL`, ws)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k bindingKey
			var r bindingRow
			if err := rows.Scan(&k.team, &k.seat, &k.network, &r.deviceID, &r.portID, &r.portName, &r.mac, &r.ip, &r.source, &r.evidenceLevel, &r.bootEpoch, &r.validFrom); err != nil {
				rows.Close()
				return err
			}
			cur[k] = r
		}
		if err := rows.Close(); err != nil {
			return err
		}

		// A replaced port or a refresh without FDB evidence keeps the
		// binding in force, but only while the identity is unchanged:
		// another MAC or address on the seat is evidence of a change.
		for k, kr := range keep {
			if old, ok := cur[k]; ok && old.mac == kr.mac && old.ip == kr.ip {
				want[k] = old
			}
		}

		nowTS := timefmt.Format(now.UTC())
		for k, old := range cur {
			nw, ok := want[k]
			if ok && old.same(nw) {
				continue
			}
			validTo := nowTS
			if validTo < old.validFrom {
				validTo = old.validFrom
			}
			if _, err := tx.ExecContext(ctx, `UPDATE player_seat_bindings SET valid_to=?
				WHERE workspace_id=? AND team=? AND seat=? AND network=? AND valid_from=? AND valid_to IS NULL`,
				validTo, ws, k.team, k.seat, k.network, old.validFrom); err != nil {
				return err
			}
		}

		for k, nw := range want {
			old, ok := cur[k]
			if ok && old.same(nw) {
				continue
			}
			vf := nowTS
			if ok && vf <= old.validFrom {
				if parsed, perr := timefmt.Parse(old.validFrom); perr == nil {
					vf = timefmt.Format(parsed.Add(time.Nanosecond))
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO player_seat_bindings
				(workspace_id, team, seat, network, device_id, port_id, port_name, mac, ip, source, evidence_level, boot_epoch, bound_at, valid_from, valid_to)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
				ws, k.team, k.seat, k.network, nw.deviceID, nw.portID, nw.portName, nw.mac, nw.ip, nw.source, nw.evidenceLevel, nw.bootEpoch, nowTS, vf); err != nil {
				return err
			}
		}
		return nil
	})
}

// loadPins returns the confirmed wired seat bindings in force with a stable
// port identity: a later confirmation on another identity is a port
// replacement, never a silent rebind.
func loadPins(ctx context.Context, st *storage.Store, ws string) (map[SeatKey]SeatPortMeta, error) {
	rows, err := st.Reader().QueryContext(ctx, `SELECT team, seat, device_id, port_id, port_name, boot_epoch FROM player_seat_bindings
		WHERE workspace_id=? AND network=? AND valid_to IS NULL AND evidence_level=? AND port_id<>''`, ws, NetworkWired, inventory.FDBConfirmed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[SeatKey]SeatPortMeta{}
	for rows.Next() {
		var k SeatKey
		var m SeatPortMeta
		if err := rows.Scan(&k.Team, &k.Seat, &m.DeviceID, &m.PortID, &m.PortName, &m.BootEpoch); err != nil {
			return nil, err
		}
		out[k] = m
	}
	return out, rows.Err()
}

// SeatSpan is an address a seat had, and from when to when.
type SeatSpan struct {
	SeatKey
	Network, Address string
	From, To         time.Time
}

// SeatAddresses are the addresses the seats had in [from, to], also of those
// who left since, the oldest first. One that went on under a new binding (its
// port became known, a pause of less than a minute) is one span.
func SeatAddresses(ctx context.Context, st *storage.Store, ws string, from, to time.Time) ([]SeatSpan, error) {
	rows, err := st.Reader().QueryContext(ctx, `SELECT team, seat, network, ip, valid_from, coalesce(valid_to, '') FROM player_seat_bindings
		WHERE workspace_id=? AND valid_from<? AND (valid_to IS NULL OR valid_to>?) ORDER BY valid_from`, ws, timefmt.Format(to), timefmt.Format(from))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type whose struct {
		SeatKey
		network, address string
	}
	last := map[whose]int{}
	var out []SeatSpan
	for rows.Next() {
		var s SeatSpan
		var a, b string
		if err := rows.Scan(&s.Team, &s.Seat, &s.Network, &s.Address, &a, &b); err != nil {
			return nil, err
		}
		if s.From, err = timefmt.Parse(a); err != nil {
			return nil, err
		}
		s.To = to
		if b != "" {
			if s.To, err = timefmt.Parse(b); err != nil {
				return nil, err
			}
		}
		k := whose{s.SeatKey, s.Network, s.Address}
		if i, ok := last[k]; ok && s.From.Sub(out[i].To) < time.Minute {
			out[i].To = s.To
			continue
		}
		last[k] = len(out)
		out = append(out, s)
	}
	return out, rows.Err()
}

// SeatStay is a device on a seat, and from when to when (To zero: still).
// The port is where it was found, empty for WiFi and where none was proven.
type SeatStay struct {
	Network, Address, MAC      string
	DeviceID, PortID, PortName string
	From, To                   time.Time
}

// SeatStays are the devices a seat had in [from, to], the oldest first. A
// device that went on under a new binding (its port became known, a pause of
// less than a minute) is one stay.
func SeatStays(ctx context.Context, st *storage.Store, ws string, seat SeatKey, from, to time.Time) ([]SeatStay, error) {
	rows, err := st.Reader().QueryContext(ctx, `SELECT network, ip, mac, device_id, port_id, port_name, valid_from, coalesce(valid_to, '') FROM player_seat_bindings
		WHERE workspace_id=? AND team=? AND seat=? AND valid_from<=? AND (valid_to IS NULL OR valid_to>?) ORDER BY valid_from`,
		ws, seat.Team, seat.Seat, timefmt.Format(to), timefmt.Format(from))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	last := map[[2]string]int{}
	var out []SeatStay
	for rows.Next() {
		var s SeatStay
		var a, b string
		if err := rows.Scan(&s.Network, &s.Address, &s.MAC, &s.DeviceID, &s.PortID, &s.PortName, &a, &b); err != nil {
			return nil, err
		}
		if s.From, err = timefmt.Parse(a); err != nil {
			return nil, err
		}
		if b != "" {
			if s.To, err = timefmt.Parse(b); err != nil {
				return nil, err
			}
			if !s.To.After(s.From) {
				continue // replaced in the same moment
			}
		}
		k := [2]string{s.Network, s.Address}
		if i, ok := last[k]; ok && !out[i].To.IsZero() && s.From.Sub(out[i].To) < time.Minute && (out[i].MAC == s.MAC || out[i].MAC == "" || s.MAC == "") {
			o := &out[i]
			o.To = s.To
			if s.MAC != "" {
				o.MAC = s.MAC
			}
			if s.PortID != "" {
				o.DeviceID, o.PortID, o.PortName = s.DeviceID, s.PortID, s.PortName
			}
			continue
		}
		last[k] = len(out)
		out = append(out, s)
	}
	return out, rows.Err()
}

// SeatHome is the switch port the seat was last found on before at, ok false
// when it never was.
func SeatHome(ctx context.Context, st *storage.Store, ws string, seat SeatKey, at time.Time) (SeatPortMeta, bool, error) {
	var m SeatPortMeta
	err := st.Reader().QueryRowContext(ctx, `SELECT device_id, port_id, port_name FROM player_seat_bindings
		WHERE workspace_id=? AND team=? AND seat=? AND network=? AND port_id<>'' ORDER BY valid_from>?, abs(julianday(valid_from)-julianday(?)) LIMIT 1`,
		ws, seat.Team, seat.Seat, NetworkWired, timefmt.Format(at), timefmt.Format(at)).Scan(&m.DeviceID, &m.PortID, &m.PortName)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

// SeatsOn are the seats that had a device on each switch at the moment at, by
// device ID.
func SeatsOn(ctx context.Context, st *storage.Store, ws string, at time.Time) (map[string][]SeatKey, error) {
	ts := timefmt.Format(at)
	rows, err := st.Reader().QueryContext(ctx, `SELECT DISTINCT device_id, team, seat FROM player_seat_bindings
		WHERE workspace_id=? AND network=? AND device_id<>'' AND valid_from<=? AND (valid_to IS NULL OR valid_to>?) ORDER BY team, seat`, ws, NetworkWired, ts, ts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]SeatKey{}
	for rows.Next() {
		var d string
		var k SeatKey
		if err := rows.Scan(&d, &k.Team, &k.Seat); err != nil {
			return nil, err
		}
		out[d] = append(out[d], k)
	}
	return out, rows.Err()
}
