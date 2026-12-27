package notify

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Mutes keep cards back while people work on the site. The alert is still
// evaluated and recorded. When a mute ends, an alert that is still open has
// its card sent then, so a real outage never stays untold; one that came
// and went under the mute is told by neither card.

// Mute scopes.
const (
	MuteAll      = "all"
	MuteCategory = "category" // Value: the category
	MuteDevice   = "device"   // Value: a device ID or address
	MuteAlert    = "alert"    // Value: the alert key
)

// MaxMute is the longest a mute lasts, so one that is forgotten ends.
const MaxMute = 7 * 24 * time.Hour

const maxMutes = 100

// Mute is one running mute.
type Mute struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Value     string `json:"value"`
	Label     string `json:"label"`
	Reason    string `json:"reason"`
	CreatedAt string `json:"created_at"`
	Until     string `json:"until"`
}

// MuteRequest asks for a mute of Minutes from now.
type MuteRequest struct {
	Scope   string `json:"scope"`
	Value   string `json:"value"`
	Label   string `json:"label"`
	Reason  string `json:"reason"`
	Minutes int    `json:"minutes"`
}

func (m Mute) covers(category, key string, detail map[string]string) bool {
	switch m.Scope {
	case MuteAll:
		return true
	case MuteCategory:
		return m.Value == category
	case MuteDevice:
		return m.Value != "" && (m.Value == detail[DetailDeviceID] || m.Value == detail[DetailAddress])
	case MuteAlert:
		return key != "" && m.Value == key
	}
	return false
}

func mutesTx(ctx context.Context, tx *sql.Tx, ws string, now time.Time) ([]Mute, error) {
	out := []Mute{}
	rows, err := tx.QueryContext(ctx, `SELECT id, scope, value, label, reason, created_at, until_at FROM alert_mutes
		WHERE workspace_id=? AND until_at>? ORDER BY until_at, id`, ws, timefmt.Format(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m Mute
		if err := rows.Scan(&m.ID, &m.Scope, &m.Value, &m.Label, &m.Reason, &m.CreatedAt, &m.Until); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Mutes lists the running mutes of ws, the first to end first.
func (s *Service) Mutes(ctx context.Context, ws string, now time.Time) ([]Mute, error) {
	var out []Mute
	err := s.Store.Read(ctx, func(tx *sql.Tx) (err error) {
		out, err = mutesTx(ctx, tx, ws, now)
		return err
	})
	return out, err
}

// AddMute starts a mute; one of the same scope and value is replaced.
func (s *Service) AddMute(ctx context.Context, ws, actor string, r MuteRequest, now time.Time) (Mute, error) {
	r.Value, r.Label, r.Reason = strings.TrimSpace(r.Value), clip(strings.TrimSpace(r.Label), 512), strings.TrimSpace(r.Reason)
	until := time.Duration(r.Minutes) * time.Minute
	switch {
	case r.Minutes < 1 || until > MaxMute:
		return Mute{}, apperr.New(apperr.CodeBadRequest, "minutes must be 1 to 10080")
	case r.Scope == MuteAll:
		r.Value = ""
	case r.Scope == MuteCategory && !validCategory(r.Value),
		!slices.Contains([]string{MuteCategory, MuteDevice, MuteAlert}, r.Scope),
		r.Value == "" || len(r.Value) > 256:
		return Mute{}, apperr.New(apperr.CodeBadRequest, "unknown mute scope or value")
	}
	if len(r.Reason) > 512 {
		return Mute{}, apperr.New(apperr.CodeBadRequest, "reason is too long")
	}
	if r.Label == "" {
		r.Label = r.Value
	}
	m := Mute{ID: newID("am"), Scope: r.Scope, Value: r.Value, Label: r.Label, Reason: r.Reason, CreatedAt: timefmt.Format(now), Until: timefmt.Format(now.Add(until))}
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM alert_mutes WHERE workspace_id=? AND (until_at<=? OR scope=? AND value=?)`, ws, timefmt.Format(now), m.Scope, m.Value); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM alert_mutes WHERE workspace_id=?`, ws).Scan(&n); err != nil {
			return err
		}
		if n >= maxMutes {
			return apperr.New(apperr.CodeConflict, "too many mutes are running")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO alert_mutes (workspace_id, id, scope, value, label, reason, created_by, created_at, until_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			ws, m.ID, m.Scope, m.Value, m.Label, m.Reason, actor, m.CreatedAt, m.Until)
		return err
	})
	if err == nil && s.Audit != nil {
		s.Audit(ctx, actor, ws, "alert.mute", m.ID, "success", map[string]any{"scope": m.Scope, "until": m.Until})
	}
	return m, err
}

// EndMute ends a mute now.
func (s *Service) EndMute(ctx context.Context, ws, actor, id string) error {
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM alert_mutes WHERE workspace_id=? AND id=?`, ws, id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.New(apperr.CodeNotFound, "mute not found")
		}
		return nil
	})
	if err == nil && s.Audit != nil {
		s.Audit(ctx, actor, ws, "alert.unmute", id, "success", nil)
	}
	return err
}

// muted reports whether the card of msg stays back. A recovery also does
// when its alert was never told.
func muted(ctx context.Context, tx *sql.Tx, ws, eventID, kind, key string, msg Message, now time.Time) (bool, error) {
	if asked(kind) {
		return false, nil
	}
	if kind == "resolved" && eventID != "" {
		var state string
		err := tx.QueryRowContext(ctx, `SELECT state FROM notification_deliveries WHERE workspace_id=? AND event_id=? AND kind='firing'`, ws, eventID).Scan(&state)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if state == DeliverySuppressedMuted {
			return true, nil
		}
	}
	list, err := mutesTx(ctx, tx, ws, now)
	for _, m := range list {
		if m.covers(msg.Category, key, msg.Detail) {
			return true, err
		}
	}
	return false, err
}

// tellUnmuted sends the cards of the alerts that are still open now that no
// mute covers them any more.
func (s *Service) tellUnmuted(ctx context.Context, ws string, now time.Time) error {
	type card struct {
		id, key, category string
		detail            map[string]string
	}
	var held []card
	read := func(tx *sql.Tx) error {
		held = nil
		mutes, err := mutesTx(ctx, tx, ws, now)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT d.id, e.key, e.category, e.detail FROM alert_events e
			JOIN notification_deliveries d ON d.workspace_id=e.workspace_id AND d.event_id=e.id AND d.kind='firing' AND d.state=?
			WHERE e.workspace_id=? AND e.resolved_at IS NULL`, DeliverySuppressedMuted, ws)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c card
			var detail string
			if err := rows.Scan(&c.id, &c.key, &c.category, &detail); err != nil {
				return err
			}
			c.detail = decodeDetail(detail)
			if !slices.ContainsFunc(mutes, func(m Mute) bool { return m.covers(c.category, c.key, c.detail) }) {
				held = append(held, c)
			}
		}
		return rows.Err()
	}
	if err := s.Store.Read(ctx, read); err != nil || len(held) == 0 {
		return err
	}
	at := timefmt.Format(now)
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := read(tx); err != nil {
			return err
		}
		for _, c := range held {
			// created_at is when the card began to wait: a retry counts
			// from here, not from the start of the mute.
			if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state=?, next_attempt_at=?, created_at=?, updated_at=?
				WHERE workspace_id=? AND id=? AND state=?`, DeliveryPending, at, at, at, ws, c.id, DeliverySuppressedMuted); err != nil {
				return err
			}
		}
		return nil
	})
}

// Ack records (or takes back) that somebody looks after an alert. It
// changes nothing else.
func (s *Service) Ack(ctx context.Context, ws, actor, id string, on bool, now time.Time) error {
	var at, by any
	if on {
		at, by = timefmt.Format(now), clip(actor, 128)
	}
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE alert_events SET acked_at=?, acked_by=? WHERE workspace_id=? AND id=?`, at, by, ws, id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.New(apperr.CodeNotFound, "alert not found")
		}
		return nil
	})
	if err == nil && s.Audit != nil {
		s.Audit(ctx, actor, ws, map[bool]string{true: "alert.ack", false: "alert.unack"}[on], id, "success", nil)
	}
	return err
}

// MaxBetween is how many alerts Between gives at most.
const MaxBetween = 500

// Between lists the alerts that were open at some time in [from, to],
// newest first, at most MaxBetween.
func (s *Service) Between(ctx context.Context, ws string, from, to time.Time) ([]Event, error) {
	return s.queryEvents(ctx, `WHERE e.workspace_id=? AND e.problem_since<=? AND (e.resolved_at IS NULL OR e.resolved_at>=?)
		ORDER BY e.problem_since DESC, e.rowid DESC LIMIT ?`, ws, timefmt.Format(to), timefmt.Format(from), MaxBetween)
}

// Event is one alert.
func (s *Service) Event(ctx context.Context, ws, id string) (Event, error) {
	list, err := s.queryEvents(ctx, `WHERE e.workspace_id=? AND e.id=?`, ws, id)
	if err == nil && len(list) == 0 {
		err = apperr.New(apperr.CodeNotFound, "alert not found")
	}
	if err != nil {
		return Event{}, err
	}
	return list[0], nil
}
