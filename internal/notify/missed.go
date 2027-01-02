package notify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yikkrrtykj/somnus/internal/timefmt"
)

// A card Feishu refuses (the webhook was replaced, the bot removed from the
// group, a wrong signature or keyword) is not sent again: it would be refused
// again. Nobody in the group notices, so System Health says it, and once
// Feishu takes cards again one card tells the alerts that are still open.
// What came and went meanwhile stays in the event list.

// sendResult is how the last card of a Workspace ended.
type sendResult struct {
	to    string // sendKey it went to; "" unknown
	code  string // "" when it arrived
	final bool   // false: it is still being tried
}

// States of Delivering.
const (
	DeliveringOK       = "ok"
	DeliveringFailed   = "failed"
	DeliveringRetrying = "retrying"
	DeliveringUntried  = "untried"
	DeliveringOff      = "off"
)

// sendKey identifies the settings a card is sent with, secrets included: it
// stays in memory and tells only whether they changed.
func sendKey(ws string, ch Channel) string {
	secret := ch.SignSecret
	if ch.Endpoint.app != nil {
		secret = ch.Endpoint.app.Secret
	}
	sum := sha256.Sum256([]byte(TargetFingerprint(ws, ch.Endpoint) + "|" + secret))
	return hex.EncodeToString(sum[:])
}

// noteChannel keeps what Evaluate read of the channel of ws and, the first
// time, how its last card before this start ended.
func (s *Service) noteChannel(ctx context.Context, ws string, ch Channel) error {
	key := ""
	if ch.Enabled {
		key = sendKey(ws, ch)
	}
	s.mu.Lock()
	_, known := s.channels[ws]
	s.mu.Unlock()
	var last *sendResult
	if !known {
		var state, code, fp string
		err := s.Store.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT state, coalesce(last_error, ''), target_fingerprint FROM notification_deliveries
				WHERE workspace_id=? AND attempts>0 AND state IN ('sent', 'failed') AND coalesce(last_error, '')<>?
				ORDER BY updated_at DESC, rowid DESC LIMIT 1`, ws, ErrorInternetDown).Scan(&state, &code, &fp)
		})
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			last = &sendResult{final: true}
			if state == DeliveryFailed {
				last.code = code
			}
			if fp == TargetFingerprint(ws, ch.Endpoint) {
				last.to = key
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.channels == nil {
		s.channels, s.results, s.missed = map[string]string{}, map[string]sendResult{}, map[string]bool{}
	}
	if !known {
		s.missed[ws] = true // looked for once
		if _, sent := s.results[ws]; last != nil && !sent {
			s.results[ws] = *last
		}
	}
	s.channels[ws] = key
	return nil
}

// noteSend keeps how one attempt at a card ended.
func (s *Service) noteSend(ws string, ch Channel, state, code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.results == nil {
		s.results = map[string]sendResult{}
	}
	if s.missed == nil {
		s.missed = map[string]bool{}
	}
	r := sendResult{to: sendKey(ws, ch), code: code, final: state != DeliveryPending}
	switch state {
	case DeliverySent:
		r.code = ""
	case DeliveryUncertain:
		return // it may have arrived
	case DeliveryFailed:
		s.missed[ws] = true
	}
	s.results[ws] = r
}

// Delivering tells how the cards of ws fare: ok, failed or retrying (with the
// error code), untried with the settings of now, or off.
func (s *Service) Delivering(ws string) (state, code string) {
	if s.off() != "" {
		return DeliveringOff, s.off()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := s.channels[ws]
	r, sent := s.results[ws]
	switch {
	case key == "":
		return DeliveringOff, ""
	case !sent || r.to != key:
		return DeliveringUntried, ""
	case r.code == "":
		return DeliveringOK, ""
	case !r.final:
		return DeliveringRetrying, r.code
	}
	return DeliveringFailed, r.code
}

// KindMissed is the Message kind of the card that tells the alerts Feishu
// refused (its delivery row is a firing one without an event).
const KindMissed = "missed"

// Bounds of the card.
const (
	missedGroups = 12
	missedNames  = 40
)

// Missed is the content of a KindMissed card.
type Missed struct {
	Count  int           `json:"count"`
	Groups []MissedGroup `json:"groups"`
}

// MissedGroup are the alerts of one title.
type MissedGroup struct {
	Title string   `json:"title"`
	Count int      `json:"count"`
	Names []string `json:"names"`
}

func (m *Missed) add(title, name string) {
	m.Count++
	i, names := -1, 0
	for j, g := range m.Groups {
		names += len(g.Names)
		if g.Title == title {
			i = j
		}
	}
	if i < 0 {
		if len(m.Groups) == missedGroups {
			return
		}
		i, m.Groups = len(m.Groups), append(m.Groups, MissedGroup{Title: title})
	}
	g := &m.Groups[i]
	g.Count++
	if names < missedNames {
		g.Names = append(g.Names, clip(name, 80))
	}
}

// tellMissed sends one card for the alerts of ws that are still open and
// whose own card failed. It waits until a card arrived, or the settings are
// not those that failed.
func (s *Service) tellMissed(ctx context.Context, ws string, now time.Time) error {
	s.mu.Lock()
	r, key := s.results[ws], s.channels[ws]
	wait := !s.missed[ws] || key == "" || s.off() != "" || r.code != "" && r.to == key
	s.mu.Unlock()
	if wait {
		return nil
	}
	ch, err := s.Channel(ctx, ws)
	if err != nil || !ch.Enabled {
		return err
	}
	gen := s.resolveLifecycleGen(ctx, ws)
	type alert struct {
		card string
		msg  Message
	}
	var later bool // some wait for the end of a mute, or whether they are over
	read := func(tx *sql.Tx) (list []alert, err error) {
		later = false
		rows, err := tx.QueryContext(ctx, `SELECT d.id, e.key, e.category, e.subject, e.detail, e.problem_since, coalesce(st.phase, ''), st.unknown_since IS NOT NULL
			FROM notification_deliveries d
			JOIN alert_events e ON e.workspace_id=d.workspace_id AND e.id=d.event_id
			LEFT JOIN alert_states st ON st.workspace_id=e.workspace_id AND st.event_id=e.id
			WHERE d.workspace_id=? AND d.kind='firing' AND d.state='failed' AND coalesce(d.last_error, '')<>?
				AND e.resolved_at IS NULL AND e.acked_at IS NULL ORDER BY e.problem_since, e.rowid`, ws, ErrorInternetDown)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			a := alert{msg: Message{Kind: "firing", Workspace: ws, At: now, Language: ch.Language, Timezone: ch.Timezone}}
			var detail, since, phase string
			var unknown bool
			if err := rows.Scan(&a.card, &a.msg.key, &a.msg.Category, &a.msg.Subject, &detail, &since, &phase, &unknown); err != nil {
				return nil, err
			}
			if phase != PhaseFiring || unknown {
				later = true
				continue
			}
			a.msg.Detail = decodeDetail(detail)
			a.msg.Since, _ = timefmt.Parse(since)
			list = append(list, a)
		}
		return list, rows.Err()
	}
	// A read first: there is nothing to write at nearly every call.
	var found int
	if err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		list, err := read(tx)
		found = len(list)
		return err
	}); err != nil {
		return err
	}
	if found > 0 {
		err = s.Store.Write(ctx, func(tx *sql.Tx) error {
			list, err := read(tx)
			if err != nil {
				return err
			}
			msg := Message{Kind: KindMissed, Workspace: ws, EventName: ch.EventName, Since: now, At: now, Missed: &Missed{}}
			var cards []string
			for _, a := range list {
				quiet, err := muted(ctx, tx, ws, "", "firing", a.msg.key, a.msg, now)
				if err != nil {
					return err
				}
				if quiet {
					later = true
					continue
				}
				name := a.msg.Subject
				if addr := a.msg.Detail[DetailAddress]; addr != "" && addr != name {
					name += " (" + addr + ")"
				}
				msg.Missed.add(cardTitle(a.msg), name)
				if a.msg.Since.Before(msg.Since) {
					msg.Since = a.msg.Since
				}
				cards = append(cards, a.card)
			}
			if len(cards) == 0 {
				return nil
			}
			id, state, err := s.insertMessageRow(ctx, tx, ws, "", "firing", ch, gen, msg, now, "system", 0, nil)
			if err != nil {
				return err
			}
			if state != DeliveryPending {
				later = true
				return nil
			}
			// They end as this card does (settleMerged).
			ids, err := json.Marshal(cards)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='pending', next_attempt_at=NULL, last_error=?, target_fingerprint=?, updated_at=?
				WHERE workspace_id=? AND id IN (SELECT value FROM json_each(?))`,
				mergedPrefix+id, TargetFingerprint(ws, ch.Endpoint), timefmt.Format(now), ws, string(ids))
			return err
		})
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	// A card that failed meanwhile is looked for again.
	if s.results[ws] == r {
		s.missed[ws] = later
	}
	s.mu.Unlock()
	return nil
}

// cardTitle is the title the card of m would have.
func cardTitle(m Message) string {
	m.Mentions = nil
	header := Card(m)["card"].(map[string]any)["header"].(map[string]any)
	return header["title"].(map[string]any)["content"].(string)
}

func missedCard(m Message, t map[string]string) (title string, lines []string) {
	c, shown := t["colon"], 0
	for _, g := range m.Missed.Groups {
		names := make([]string, len(g.Names))
		for i, n := range g.Names {
			names[i] = escape(n)
		}
		text := strings.Join(names, t["list_sep"])
		if g.Count > len(names) {
			text += fmt.Sprintf(t["list_more"], g.Count)
		}
		shown += g.Count
		lines = append(lines, escape(g.Title)+c+text)
	}
	if rest := m.Missed.Count - shown; rest > 0 {
		lines = append(lines, fmt.Sprintf(t["missed_more"], rest))
	}
	lines = append(lines, fmt.Sprintf("⏳ %s%s%s", t["missed_since"], c, cardTime(m.Since, m.Timezone)), t["missed_note"])
	return fmt.Sprintf(t["missed_title"], m.Missed.Count), lines
}
