package syslog

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// PortEvent is what a switch logged about one of its ports: State up, down,
// administratively down, or err-disabled (Reason then says why).
type PortEvent struct {
	At     string `json:"at"`
	Port   string `json:"port"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// StateErrDisabled is the state of a port the switch shut to protect itself.
const StateErrDisabled = "err-disabled"

// portEventScan bounds the rows of one read, MaxPortEvents what it gives.
const (
	portEventScan = 5000
	MaxPortEvents = 200
)

// PortEvents lists what the devices at sources logged about port ("" for
// every port) in [from, to], newest first. A link and its line protocol
// change together: only the change itself is listed, once.
func (s *Store) PortEvents(ctx context.Context, ws string, sources []string, port string, from, to time.Time) ([]PortEvent, error) {
	list, err := json.Marshal(sources)
	if err != nil {
		return nil, err
	}
	var rows []Row
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT received_at, text FROM syslog_messages
			WHERE workspace_id=? AND source IN (SELECT value FROM json_each(?)) AND received_at BETWEEN ? AND ?
				AND (text LIKE '%changed state to%' OR text LIKE '%err-disable state%')
			ORDER BY id DESC LIMIT ?`, ws, string(list), timefmt.Format(from), timefmt.Format(to), portEventScan)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r Row
			if err := rs.Scan(&r.ReceivedAt, &r.Text); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		return nil, err
	}
	want := NormalizeIface(port)
	last := map[string]string{}
	var all []PortEvent
	for i := len(rows) - 1; i >= 0; i-- { // oldest first
		ev, ok := portEvent(rows[i])
		if !ok {
			continue
		}
		k := NormalizeIface(ev.Port)
		if port != "" && k != want || last[k] == ev.State {
			continue
		}
		last[k] = ev.State
		all = append(all, ev)
	}
	out := make([]PortEvent, 0, min(len(all), MaxPortEvents))
	for i := len(all) - 1; i >= 0 && len(out) < MaxPortEvents; i-- {
		out = append(out, all[i])
	}
	return out, nil
}

// Notices lists the configuration changes and restarts logged in ws in
// [from, to], newest first.
func (s *Store) Notices(ctx context.Context, ws string, from, to time.Time, limit int) ([]Row, error) {
	out := []Row{}
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT id, received_at, source, severity, text FROM syslog_messages
			WHERE workspace_id=? AND received_at BETWEEN ? AND ? AND (text LIKE '%SYS-5-CONFIG_I:%' OR text LIKE '%SYS-5-RESTART:%')
			ORDER BY id DESC LIMIT ?`, ws, timefmt.Format(from), timefmt.Format(to), limit)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r Row
			if err := rs.Scan(&r.ID, &r.ReceivedAt, &r.Source, &r.Severity, &r.Text); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rs.Err()
	})
	return out, err
}

// PortChange is a PortEvent of any switch, by the address its logs come from.
type PortChange struct {
	Source string
	PortEvent
}

// PortChanges lists what every device logged about its ports in [from, to],
// the newest first; more tells that there were more than limit lines, of which
// it read the newest.
func (s *Store) PortChanges(ctx context.Context, ws string, from, to time.Time, limit int) (out []PortChange, more bool, err error) {
	var rows []Row
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT received_at, source, text FROM syslog_messages
			WHERE workspace_id=? AND received_at BETWEEN ? AND ? AND (text LIKE '%changed state to%' OR text LIKE '%err-disable state%')
			ORDER BY id DESC LIMIT ?`, ws, timefmt.Format(from), timefmt.Format(to), limit+1)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r Row
			if err := rs.Scan(&r.ReceivedAt, &r.Source, &r.Text); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		return nil, false, err
	}
	if more = len(rows) > limit; more {
		rows = rows[:limit]
	}
	last := map[string]string{}
	for i := len(rows) - 1; i >= 0; i-- { // oldest first
		ev, ok := portEvent(rows[i])
		k := rows[i].Source + "|" + NormalizeIface(ev.Port)
		if !ok || last[k] == ev.State {
			continue
		}
		last[k] = ev.State
		out = append(out, PortChange{Source: rows[i].Source, PortEvent: ev})
	}
	slices.Reverse(out)
	return out, more, nil
}

// portEvent reads the change of a port out of a log line.
func portEvent(r Row) (PortEvent, bool) {
	ev := PortEvent{At: r.ReceivedAt}
	if l, ok := ParseLinkState(r.Text); ok {
		ev.Port, ev.State = l.Port, l.State
	} else if e, ok := ParseEvent(r.Text); ok && e.Kind == KindErrDisable {
		ev.Port, ev.State, ev.Reason = e.Port, StateErrDisabled, e.Reason
	} else {
		return ev, false
	}
	return ev, true
}
