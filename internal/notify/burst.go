package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/yikkrrtykj/somnus/internal/timefmt"
)

// Many devices failing together (a room loses power, a trunk is pulled)
// would fill the group with one card each and can run into Feishu's rate
// limit. When that is happening (BurstMin of them are failing, or may come
// back, at the same time) the cards of devices and APs wait
// BurstHold, and BurstMin or more of them are replaced by one summary card.
// A device that fails alone is told at once. The alerts themselves stay
// separate in the event list.
const (
	// BurstHold covers the spread of one failure: Ping targets are probed
	// every two seconds, each at its own moment, and read once a second.
	BurstHold = 4 * time.Second
	BurstMin  = 5
	// burstNames bounds each name list of the card.
	burstNames = 20
	burstScan  = 1000

	mergedPrefix = "merged:"
	// ErrorMerged: the alert was told by the summary card.
	ErrorMerged = "merged"
)

// Burst is the content of a summary card.
type Burst struct {
	Groups []BurstGroup `json:"groups"`
	// Downstream counts the devices already folded under the listed ones.
	Downstream int `json:"downstream,omitempty"`
	// Flaps counts the listed ones that keep dropping (flap.go).
	Flaps int `json:"flaps,omitempty"`
}

// BurstGroup is one class of a summary card.
type BurstGroup struct {
	Class string   `json:"class"`
	Count int      `json:"count"`
	Names []string `json:"names"` // the first burstNames
}

// burstClasses in card order. ISP lines and the AP controller are single
// facts the group must see on their own.
var burstClasses = []string{ClassDevice, ClassAP}

func burstable(class string) bool {
	for _, c := range burstClasses {
		if c == class {
			return true
		}
	}
	return false
}

// holds tells how long the card of each transition waits for others: until
// the end of the hold that the first of them began, when enough alerts of
// the same timing were about to follow it, else not at all. sigs are the
// signals of this evaluation, prev the states before it.
func (s *Service) holds(ws string, trans []Transition, prev map[string]State, sigs []Signal, rules Rules, now time.Time) []time.Duration {
	out := make([]time.Duration, len(trans))
	for i, tr := range trans {
		class := tr.State.Detail[DetailClass]
		if s.BurstHold <= 0 || !burstable(class) {
			continue
		}
		k := ws + "|" + tr.Kind
		if !now.Before(s.burstUntil[k]) && follow(tr, prev, sigs, rules, now) >= BurstMin {
			if s.burstUntil == nil {
				s.burstUntil = map[string]time.Time{}
			}
			s.burstUntil[k] = now.Add(s.BurstHold)
		}
		out[i] = max(0, s.burstUntil[k].Sub(now))
	}
	return out
}

// follow counts the alerts that fire, or may recover, about when tr does
// (tr itself included).
func follow(tr Transition, prev map[string]State, sigs []Signal, rules Rules, now time.Time) (n int) {
	if tr.Kind != TransitionFiring {
		for _, st := range prev {
			if st.Phase != PhasePending && burstable(st.Detail[DetailClass]) {
				n++
			}
		}
		return n
	}
	for _, sig := range sigs {
		open := prev[sig.Key].Phase == PhaseFiring || prev[sig.Key].Phase == PhaseRecovering
		since := now
		if st, ok := prev[sig.Key]; ok {
			since = st.ProblemSince
		}
		// A new AP that comes back in time is never told of: the others do
		// not wait for it.
		if sig.settling(since) && now.Sub(since) < settleSustain-BurstHold {
			continue
		}
		if sig.Status == StatusProblem && !sig.Suppressed && !open && burstable(sig.Class) && rules.Classes[sig.Class] == rules.Classes[tr.State.Detail[DetailClass]] {
			n++
		}
	}
	return n
}

type burstRow struct {
	ws, id, kind, fp string
	gen              int64
	due              bool
	created          time.Time
	msg              Message
}

// settleMerged ends the merged alerts whose summary card is settled as that
// card did (claimDue's transaction).
func settleMerged(ctx context.Context, tx *sql.Tx, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries AS d
		SET state=coalesce((SELECT c.state FROM notification_deliveries c WHERE c.workspace_id=d.workspace_id AND c.id=substr(d.last_error, ?)), 'failed'),
			last_error=?, updated_at=?
		WHERE d.state='pending' AND d.next_attempt_at IS NULL AND d.last_error LIKE ?
			AND NOT EXISTS (SELECT 1 FROM notification_deliveries c WHERE c.workspace_id=d.workspace_id AND c.id=substr(d.last_error, ?) AND c.state IN ('pending', 'sending'))`,
		len(mergedPrefix)+1, ErrorMerged, timefmt.Format(now), mergedPrefix+"%", len(mergedPrefix)+1)
	return err
}

// mergeBursts joins waiting cards into summary cards (claimDue's
// transaction, before anything is claimed).
func (s *Service) mergeBursts(ctx context.Context, tx *sql.Tx, now time.Time) error {
	if s.BurstHold <= 0 {
		return nil
	}
	nowStr := timefmt.Format(now)
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id, id, kind, lifecycle_generation, target_fingerprint, next_attempt_at <= ?, created_at, payload
		FROM notification_deliveries WHERE state='pending' AND next_attempt_at IS NOT NULL AND attempts=0 AND event_id IS NOT NULL
		ORDER BY created_at, rowid LIMIT ?`, nowStr, burstScan)
	if err != nil {
		return err
	}
	type key struct {
		ws, kind, fp string
		gen          int64
		// Cards of the same kind that say something else and leave at
		// another time: still down, and holding again after a row of drops.
		still, stable bool
	}
	waiting := map[key][]burstRow{}
	var order []key
	for rows.Next() {
		var r burstRow
		var created, payload string
		if err := rows.Scan(&r.ws, &r.id, &r.kind, &r.gen, &r.fp, &r.due, &created, &payload); err != nil {
			rows.Close()
			return err
		}
		if json.Unmarshal([]byte(payload), &r.msg) != nil || r.msg.Burst != nil || !burstable(r.msg.Detail[DetailClass]) {
			continue
		}
		if r.created, err = timefmt.Parse(created); err != nil {
			continue
		}
		k := key{r.ws, r.kind, r.fp, r.gen, r.msg.Still, r.kind == "resolved" && r.msg.Detail[DetailFlaps] != ""}
		if waiting[k] == nil {
			order = append(order, k)
		}
		waiting[k] = append(waiting[k], r)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var bursts [][]burstRow
	for _, k := range order {
		bursts = append(bursts, burstWindows(waiting[k], s.BurstHold)...)
	}
	for _, list := range bursts {
		// The first of them is due: nothing can join it any more.
		if !list[0].due || len(list) < BurstMin {
			continue
		}
		payload, err := json.Marshal(burstMessage(list))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET payload=?, updated_at=? WHERE workspace_id=? AND id=?`,
			string(payload), nowStr, list[0].ws, list[0].id); err != nil {
			return err
		}
		for _, r := range list[1:] {
			if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET next_attempt_at=NULL, last_error=?, updated_at=? WHERE workspace_id=? AND id=?`,
				mergedPrefix+list[0].id, nowStr, r.ws, r.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// burstWindows splits the waiting cards of one channel, oldest first, into
// those created within hold of the first of each window. A backlog (after a
// restart, or while the channel could not be read) holds failures that have
// nothing to do with each other.
func burstWindows(list []burstRow, hold time.Duration) [][]burstRow {
	var out [][]burstRow
	for i, start := 1, 0; i <= len(list); i++ {
		if i == len(list) || list[i].created.Sub(list[start].created) > hold {
			out = append(out, list[start:i])
			start = i
		}
	}
	return out
}

func burstMessage(list []burstRow) Message {
	m := list[0].msg
	b := &Burst{}
	for _, class := range burstClasses {
		g := BurstGroup{Class: class}
		for _, r := range list {
			if r.msg.Detail[DetailClass] != class {
				continue
			}
			g.Count++
			if len(g.Names) < burstNames {
				name := r.msg.Subject
				if a := r.msg.Detail[DetailAddress]; a != "" && a != name {
					name += " (" + a + ")"
				}
				g.Names = append(g.Names, clip(name, 80))
			}
		}
		if g.Count > 0 {
			b.Groups = append(b.Groups, g)
		}
	}
	for _, r := range list {
		var n int
		_, _ = fmt.Sscan(r.msg.Detail[DetailDownstream], &n)
		b.Downstream += n
		if r.msg.Detail[DetailFlaps] != "" {
			b.Flaps++
		}
		if r.msg.Since.Before(m.Since) {
			m.Since = r.msg.Since
		}
		if r.msg.At.After(m.At) {
			m.At = r.msg.At
		}
	}
	m.Burst = b
	m.Detail = map[string]string{DetailClass: m.Detail[DetailClass]}
	return m
}

func burstCard(m Message, lang string, t map[string]string) (title string, lines []string) {
	c, total := t["colon"], 0
	for _, g := range m.Burst.Groups {
		cc, known := classCards[lang][g.Class]
		if !known {
			continue // a card stored while a retired class existed
		}
		total += g.Count
		names := make([]string, len(g.Names))
		for i, n := range g.Names {
			names[i] = escape(n)
		}
		text := strings.Join(names, t["burst_sep"])
		if g.Count > len(names) {
			text += t["burst_more"]
		}
		lines = append(lines, fmt.Sprintf("%s %s %d%s%s", cc.icon, cc.label, g.Count, c, text))
	}
	switch {
	case m.Kind != "firing" && m.Burst.Flaps > 0:
		return fmt.Sprintf(t["burst_stable"], total), lines
	case m.Kind != "firing":
		return fmt.Sprintf(t["burst_resolved"], total), lines
	}
	lines = append(lines, fmt.Sprintf("⏳ %s%s%s", t["since"], c, cardTime(m.Since, m.Timezone)))
	if m.Burst.Downstream > 0 {
		lines = append(lines, fmt.Sprintf(t["downstream"], fmt.Sprint(m.Burst.Downstream)))
	}
	if m.Still {
		return fmt.Sprintf(t["burst_still"], total), append(lines, t["still_note"])
	}
	if m.Burst.Flaps > 0 {
		lines = append(lines, fmt.Sprintf(t["burst_flaps"], m.Burst.Flaps), t["flap_note"])
	}
	return fmt.Sprintf(t["burst_firing"], total), append(lines, t["burst_note"])
}
