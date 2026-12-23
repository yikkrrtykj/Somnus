package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// When the site loses its Internet access no card can leave. Retrying each
// one would lose them all after half a minute and, with longer retries,
// flood the group once the line is back. InternetWatch tells the two
// apart: while it says the Internet is down nothing is sent, and when it is
// back one card per Workspace tells what happened meanwhile.

const (
	internetEvery   = 5 * time.Second
	internetTimeout = 3 * time.Second
	// internetFails rounds in a row without any answer are an outage (its
	// start is the first of them); it ended when internetSettle passed with
	// every round answered (its end is the first of those).
	internetFails  = 3
	internetSettle = 20 * time.Second
	// internetOutages bounds the finished outages kept while a Workspace
	// cannot take its report.
	internetOutages = 16
	// internetNames bounds each device list of the card.
	internetNames = 20
)

// ErrorInternetDown: the card was not sent because the Internet was down;
// the restored card covers it.
const ErrorInternetDown = "internet_down"

// Outage is one finished Internet outage.
type Outage struct{ From, To time.Time }

// InternetWatch follows whether this host reaches the Internet. A round is
// good when any target accepts a TCP connection. Until the first good round
// nothing is concluded: a host that never reaches the targets (filtered)
// keeps the ordinary delivery.
type InternetWatch struct {
	Targets []string // host:port
	// Dial opens one connection (tests replace it).
	Dial func(ctx context.Context, target string) error

	mu        sync.Mutex
	idle      bool // nobody sends: no connections are made
	seenUp    bool
	fails     int
	failSince time.Time
	down      bool
	okSince   time.Time
	outages   []Outage
}

// NewInternetWatch watches targets plus every host cards are sent to
// (blocked probes alone must never hold cards back). It returns nil when
// targets is empty or one of those hosts is reached through a proxy:
// connections made here then say nothing about the cards.
func NewInternetWatch(targets []string) *InternetWatch {
	if len(targets) == 0 {
		return nil
	}
	all := slices.Clone(targets)
	for _, host := range slices.Sorted(maps.Keys(webhookHosts)) {
		req := &http.Request{URL: &url.URL{Scheme: "https", Host: host}}
		if p, err := http.ProxyFromEnvironment(req); err != nil || p != nil {
			return nil
		}
		all = append(all, host+":443")
	}
	d := &net.Dialer{Timeout: internetTimeout}
	return &InternetWatch{Targets: all, idle: true, Dial: func(ctx context.Context, target string) error {
		c, err := d.DialContext(ctx, "tcp", target)
		if err == nil {
			_ = c.Close()
		}
		return err
	}}
}

// Run probes until ctx ends.
func (w *InternetWatch) Run(ctx context.Context) {
	t := time.NewTicker(internetEvery)
	defer t.Stop()
	for {
		if w.wanted() {
			at := time.Now()
			ok := w.probe(ctx)
			if ctx.Err() != nil {
				return
			}
			w.observe(ok, at)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *InternetWatch) wanted() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.idle
}

// use starts or stops the probing: it is needed only while cards are sent.
// Stopping forgets what was seen. A nil watch ignores it.
func (w *InternetWatch) use(on bool) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !on && !w.idle {
		w.seenUp, w.fails, w.down, w.okSince = false, 0, false, time.Time{}
	}
	w.idle = !on
}

func (w *InternetWatch) probe(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, internetTimeout)
	defer cancel()
	got := make(chan error, len(w.Targets))
	for _, t := range w.Targets {
		go func() { got <- w.Dial(ctx, t) }()
	}
	for range w.Targets {
		if <-got == nil {
			return true
		}
	}
	return false
}

func (w *InternetWatch) observe(ok bool, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !ok {
		if w.fails == 0 && !w.down {
			w.failSince = at
		}
		w.fails++
		w.okSince = time.Time{}
		w.down = w.down || w.seenUp && w.fails >= internetFails
		return
	}
	w.seenUp, w.fails = true, 0
	if !w.down {
		return
	}
	if w.okSince.IsZero() {
		w.okSince = at
	}
	if at.Sub(w.okSince) >= internetSettle {
		w.outages = append(w.outages, Outage{From: w.failSince, To: w.okSince})
		if len(w.outages) > internetOutages {
			w.outages = w.outages[1:]
		}
		w.down, w.okSince = false, time.Time{}
	}
}

// hold reports whether cards must wait; finished are the outages to report,
// oldest first (the caller confirms with reported). A nil watch never holds.
func (w *InternetWatch) hold() (down bool, finished []Outage) {
	if w == nil {
		return false, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.down, slices.Clone(w.outages)
}

// reported drops the outages that ended by upTo: every Workspace has their
// cards.
func (w *InternetWatch) reported(upTo time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.outages = slices.DeleteFunc(w.outages, func(o Outage) bool { return !o.To.After(upTo) })
}

// InternetReport is what a restored card tells besides the times.
type InternetReport struct {
	// Still are alerts of the outage that are still open; StillMore counts
	// those beyond the list. Back are alerts sent before the outage that
	// ended during it. Passed counts alerts that came and went unseen.
	Still     []string `json:"still,omitempty"`
	StillMore int      `json:"still_more,omitempty"`
	Back      []string `json:"back,omitempty"`
	BackMore  int      `json:"back_more,omitempty"`
	Passed    int      `json:"passed,omitempty"`
}

// reportOutage replaces everything ws could not send during o by one card.
// Cards of the minute before the outage count too: they were being retried
// when it was recognised.
func (s *Service) reportOutage(ctx context.Context, ws string, o Outage, now time.Time) error {
	ch, err := s.Channel(ctx, ws)
	if err != nil {
		return err
	}
	gen := s.resolveLifecycleGen(ctx, ws)
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT d.kind, e.id, e.subject, e.detail, e.resolved_at IS NULL, d.state = 'sent'
			FROM notification_deliveries d JOIN alert_events e ON e.workspace_id=d.workspace_id AND e.id=d.event_id
			WHERE d.workspace_id=? AND e.id IN (SELECT event_id FROM notification_deliveries
				WHERE workspace_id=? AND created_at >= ? AND kind IN ('firing', 'resolved') AND state IN ('pending', 'failed', 'uncertain'))
			ORDER BY e.problem_since, e.id`, ws, ws, timefmt.Format(o.From.Add(-time.Minute)))
		if err != nil {
			return err
		}
		type alert struct {
			name             string
			open, told, over bool // over: a recovery card exists
			backTold         bool
		}
		byID := map[string]*alert{}
		var order []*alert
		for rows.Next() {
			var kind, id, subject, detail string
			var open, sent bool
			if err := rows.Scan(&kind, &id, &subject, &detail, &open, &sent); err != nil {
				rows.Close()
				return err
			}
			a := byID[id]
			if a == nil {
				var d map[string]string
				_ = json.Unmarshal([]byte(detail), &d)
				if addr := d[DetailAddress]; addr != "" && addr != subject {
					subject += " (" + addr + ")"
				}
				a = &alert{name: clip(subject, 80), open: open}
				byID[id], order = a, append(order, a)
			}
			if kind == "firing" {
				a.told = sent
			} else {
				a.over, a.backTold = true, sent
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		var rep InternetReport
		add := func(list *[]string, more *int, name string) {
			if len(*list) < internetNames {
				*list = append(*list, name)
			} else {
				*more++
			}
		}
		for _, a := range order {
			switch {
			case a.open && !a.told:
				add(&rep.Still, &rep.StillMore, a.name)
			case a.over && a.told && !a.backTold:
				add(&rep.Back, &rep.BackMore, a.name)
			case !a.open && !a.told:
				rep.Passed++
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state=?, last_error=?, next_attempt_at=NULL, updated_at=?
			WHERE workspace_id=? AND state=? AND created_at >= ? AND event_id IS NOT NULL`,
			DeliveryFailed, ErrorInternetDown, timefmt.Format(now), ws, DeliveryPending, timefmt.Format(o.From.Add(-time.Minute))); err != nil {
			return err
		}
		msg := Message{Kind: KindInternet, Workspace: ws, EventName: ch.EventName, Since: o.From, At: o.To, Internet: &rep}
		_, _, err = s.insertMessageRow(ctx, tx, ws, "", "resolved", ch, gen, msg, now, "system", 0, nil)
		return err
	})
}

// KindInternet is the Message kind of the restored card (its delivery row
// is a recovery without an event).
const KindInternet = "internet"

func internetCard(m Message, t map[string]string) (title string, lines []string) {
	c := t["colon"]
	join := func(names []string, more int) string {
		out := make([]string, len(names))
		for i, n := range names {
			out[i] = escape(n)
		}
		s := strings.Join(out, t["list_sep"])
		if more > 0 {
			s += fmt.Sprintf(t["list_more"], len(names)+more)
		}
		return s
	}
	lines = append(lines,
		fmt.Sprintf("🔴 %s%s%s", t["net_from"], c, cardTime(m.Since, m.Timezone)),
		fmt.Sprintf("🟢 %s%s%s", t["net_to"], c, cardTime(m.At, m.Timezone)),
		fmt.Sprintf("⏳ %s%s%s", t["net_took"], c, cardDuration(m.At.Sub(m.Since), t)))
	r := m.Internet
	if r == nil {
		r = &InternetReport{}
	}
	if len(r.Still) > 0 {
		lines = append(lines, fmt.Sprintf("❗ %s%s%s", t["net_still"], c, join(r.Still, r.StillMore)))
	}
	if len(r.Back) > 0 {
		lines = append(lines, fmt.Sprintf("✅ %s%s%s", t["net_back"], c, join(r.Back, r.BackMore)))
	}
	if r.Passed > 0 {
		lines = append(lines, fmt.Sprintf(t["net_passed"], r.Passed))
	}
	if len(r.Still) == 0 {
		lines = append(lines, t["net_clear"])
	}
	return t["net_title"], lines
}
