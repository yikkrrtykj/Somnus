package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
)

// Cards are sent by several workers and retried one by one, so a later card
// could overtake an earlier one: a recovery its outage, or an outage the
// card that says the device is new. A due card therefore stays back while an
// earlier one it follows is still on its way.

// cardID names a delivery.
type cardID struct{ ws, id string }

// staysBack lists the deliveries that must not be sent yet. A card only
// ever waits for an older one, so some card can always go.
func staysBack(ctx context.Context, tx *sql.Tx) (map[cardID]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT d.workspace_id, d.id, coalesce(e.key, ''), coalesce(e.detail, ''), coalesce(d.last_error, ''),
			CASE WHEN d.event_id IS NULL THEN d.payload ELSE '' END
		FROM notification_deliveries d LEFT JOIN alert_events e ON e.workspace_id=d.workspace_id AND e.id=d.event_id
		WHERE d.state IN ('pending', 'sending') AND d.kind <> 'test' ORDER BY d.rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type alertKey struct{ ws, key string }
	type news struct {
		card   cardID // the card that tells it: its own, or the summary it was merged into
		key    alertKey
		detail map[string]string
	}
	type arrival struct {
		at int
		*Arrival
	}
	age := map[cardID]int{} // a lower number is older
	oldest := map[alertKey]int{}
	arrived := map[string][]arrival{}
	var all []news
	for rows.Next() {
		var c cardID
		var key, detail, lastErr, payload string
		if err := rows.Scan(&c.ws, &c.id, &key, &detail, &lastErr, &payload); err != nil {
			return nil, err
		}
		age[c] = len(age)
		if key == "" {
			var m Message
			if json.Unmarshal([]byte(payload), &m) == nil && m.Arrival != nil {
				arrived[c.ws] = append(arrived[c.ws], arrival{age[c], m.Arrival})
			}
			continue
		}
		n := news{card: c, key: alertKey{c.ws, key}}
		_ = json.Unmarshal([]byte(detail), &n.detail)
		if into, merged := strings.CutPrefix(lastErr, mergedPrefix); merged {
			n.card.id = into
		}
		all = append(all, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, n := range all {
		if at, ok := age[n.card]; ok {
			if old, seen := oldest[n.key]; !seen || at < old {
				oldest[n.key] = at
			}
		}
	}
	out := map[cardID]bool{}
	for _, n := range all {
		at, ok := age[n.card]
		if !ok {
			continue // its summary card is settled
		}
		if oldest[n.key] < at || slices.ContainsFunc(arrived[n.card.ws], func(a arrival) bool { return a.at < at && a.names(n.detail) }) {
			out[n.card] = true
		}
	}
	return out, nil
}

// names reports whether the card tells of the device an alert is about. One
// that leaves devices out may.
func (a *Arrival) names(detail map[string]string) bool {
	return a.More > 0 || slices.ContainsFunc(a.Devices, func(d ArrivedDevice) bool { return concerns(detail, d.ID, d.Address) })
}
