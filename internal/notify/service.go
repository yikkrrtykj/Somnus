package notify

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yikkrrtykj/somnus/internal/storage"
	"github.com/yikkrrtykj/somnus/internal/timefmt"
)

// Channel is the resolved notification configuration of one Workspace
// (secrets already opened; never logged or returned by an API).
type Channel struct {
	// Enabled: Feishu delivery is configured and switched on.
	Enabled    bool
	Endpoint   Endpoint
	SignSecret string
	Mentions   []string
	Language   string
	EventName  string
	// Timezone is the IANA zone the card shows times in (Basics); empty
	// uses DefaultTimezone.
	Timezone string
	Rules    Rules
}

// Scope is one Workspace to evaluate.
type Scope struct {
	ID     string
	Active bool
}

// Delivery states.
const (
	DeliveryPending                 = "pending"
	DeliverySending                 = "sending"
	DeliverySent                    = "sent"
	DeliveryFailed                  = "failed"
	DeliveryUncertain               = "uncertain"
	DeliverySuppressedDisabled      = "suppressed_disabled"
	DeliverySuppressedLifecycle     = "suppressed_lifecycle"
	DeliverySuppressedTargetChanged = "suppressed_target_changed"
	DeliverySuppressedMuted         = "suppressed_muted"
)

// LifecycleInfo describes a Workspace's current lifecycle state and generation.
type LifecycleInfo struct {
	State      string
	Generation int64
}

// Service evaluates signals and delivers notifications.
//
// Delivery guarantee: a card is rather shown twice than lost. One whose
// answer never came (timeout, reset, restart while it was sent) is sent
// again: Feishu drops the second one of an app, a custom bot shows it, so
// there it is sent at most maxRepeats more times and then stays 'uncertain'.
type Service struct {
	Store *storage.Store
	// Transport posts cards; when NotificationsDisabled is
	// true it is ignored and nothing leaves the process.
	Transport Transport
	// NotificationsDisabled is the server's own stop switch
	// ("notifications_enabled": false in config.json).
	NotificationsDisabled bool
	// Held stops all deliveries of an instance running on restored data
	// until a person confirms it (Resume).
	Held atomic.Bool
	// Scopes lists the Workspaces (active ones are evaluated with
	// signals; inactive ones with none, so their alerts withdraw).
	Scopes func(ctx context.Context) ([]Scope, error)
	// Channel resolves a Workspace's configuration at use time.
	Channel func(ctx context.Context, ws string) (Channel, error)
	// Lifecycle returns the Workspace's current lifecycle state/generation.
	Lifecycle func(ctx context.Context, ws string) (LifecycleInfo, error)
	// Signals returns the current signals of an active Workspace.
	Signals func(ws string, now time.Time) []Signal
	// Devices lists the switches, firewalls and APs of an active
	// Workspace for the new device cards; nil: none are sent.
	Devices func(ctx context.Context, ws string) ([]Device, error)
	// Audit records test requests and configuration-relevant outcomes.
	Audit func(ctx context.Context, actor, ws, action, object, result string, detail map[string]any)
	// PersistHook is an optional test hook invoked inside the post-send DB
	// write transaction before commit.
	PersistHook func(ctx context.Context, ws, id, nextState string) error
	// Internet holds deliveries back while the site is offline and has one
	// card sent when it is back; nil: every card is tried at once.
	Internet *InternetWatch

	// BurstHold is how long a device or AP card waits to be joined
	// with others when many fail together (0: never joined).
	BurstHold time.Duration
	// ArrivalQuiet is how long the new device card waits for more devices
	// (0: arrivalQuiet).
	ArrivalQuiet time.Duration

	MaxAttempts   int
	RetryBase     time.Duration
	MaxAge        time.Duration
	SendTimeout   time.Duration
	WorkerID      string
	MaxConcurrent int
	LeaseDuration time.Duration

	// SeenPath keeps the seen keys over a restart ("": not kept).
	SeenPath string

	mu     sync.Mutex
	states map[string]map[string]State
	// seen: keys observed OK per Workspace since the process started, or
	// shortly before it (GateSeen, seen.go).
	seen      map[string]map[string]bool
	seenSaved time.Time
	stats     Stats
	// sends: the active Workspaces whose channel is on (assess only).
	sends map[string]bool
	// outageDone: the outage each Workspace already reported (deliver only).
	outageDone map[string]time.Time
	// arrivals: the new devices each Workspace waits to report (assess only).
	arrivals map[string]*arrivals
	// repeats counts the sends without an answer of each card on its way.
	repeats map[string]int
	// burstUntil: when the hold of each Workspace and card kind ends (assess
	// only).
	burstUntil map[string]time.Time
	// channels: the sendKey of each active Workspace ("": off); results: how
	// its last card ended; missed: there may be open alerts whose card failed
	// (missed.go).
	channels map[string]string
	results  map[string]sendResult
	missed   map[string]bool
}

// off is why this instance sends nothing whatever the Workspaces say, or "".
func (s *Service) off() string {
	switch {
	case s.NotificationsDisabled:
		return "notifications_disabled"
	case s.Held.Load():
		return "notifications_held"
	}
	return ""
}

// Sending is what the instance does with the cards of an enabled channel.
func (s *Service) Sending() string {
	switch {
	case s.NotificationsDisabled:
		return "disabled"
	case s.Held.Load():
		return "held"
	}
	return "on"
}

// Stats are process counters (System Health).
type Stats struct {
	Evaluations     int64  `json:"evaluations"`
	Fired           int64  `json:"fired"`
	Resolved        int64  `json:"resolved"`
	Withdrawn       int64  `json:"withdrawn"`
	Sent            int64  `json:"sent"`
	Failed          int64  `json:"failed"`
	Uncertain       int64  `json:"uncertain"`
	Suppressed      int64  `json:"suppressed"`
	PersistFailures int64  `json:"persist_failures"`
	LastError       string `json:"last_error,omitempty"`
}

type resolvedConfig struct {
	maxAttempts   int
	retryBase     time.Duration
	maxAge        time.Duration
	sendTimeout   time.Duration
	workerID      string
	maxConcurrent int
	lease         time.Duration
}

func (s *Service) defaults() resolvedConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.MaxAttempts <= 0 {
		s.MaxAttempts = 30 // MaxAge ends them first
	}
	if s.RetryBase <= 0 {
		s.RetryBase = 2 * time.Second
	}
	if s.MaxAge <= 0 {
		s.MaxAge = 10 * time.Minute
	}
	if s.SendTimeout <= 0 {
		s.SendTimeout = 8 * time.Second
	}
	if s.WorkerID == "" {
		s.WorkerID = newID("nw")
	}
	if s.MaxConcurrent <= 0 {
		s.MaxConcurrent = 4
	}
	if s.LeaseDuration <= 0 {
		lease := 3 * s.SendTimeout
		if lease < 30*time.Second {
			lease = 30 * time.Second
		}
		s.LeaseDuration = lease
	}
	return resolvedConfig{
		maxAttempts:   s.MaxAttempts,
		retryBase:     s.RetryBase,
		maxAge:        s.MaxAge,
		sendTimeout:   s.SendTimeout,
		workerID:      s.WorkerID,
		maxConcurrent: s.MaxConcurrent,
		lease:         s.LeaseDuration,
	}
}

// Stats returns a copy of the counters.
func (s *Service) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

const (
	// maxRepeats bounds how often a card of a custom bot is sent again
	// although an earlier send may have arrived.
	maxRepeats = 2
	// maxRetryWait bounds the growing wait between two attempts.
	maxRetryWait = 30 * time.Second
)

// retryWait is the wait after the n-th attempt.
func retryWait(base time.Duration, n int) time.Duration {
	for ; n > 1 && base < maxRetryWait; n-- {
		base *= 2
	}
	return min(base, maxRetryWait)
}

// asked reports whether somebody pressed a button for the card and waits for it.
func asked(kind string) bool { return kind == "test" || kind == kindReport }

// kindReport are the reports 2.2.8 could send; nothing sends them any more, but
// their rows are still there.
const kindReport = "report"

// again reports whether a card whose send had no answer is sent once more.
func (s *Service) again(d due, ep Endpoint) bool {
	if asked(d.kind) {
		return false // the person who asked sees the result and can ask again
	}
	if ep.once() {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.repeats == nil {
		s.repeats = map[string]int{}
	}
	s.repeats[d.id]++
	return s.repeats[d.id] <= maxRepeats
}

// interrupted settles the deliveries that match where and were being sent
// when their worker went away: they are sent again while they are young
// enough, else (and the cards somebody asked for) they are uncertain.
func (s *Service) interrupted(ctx context.Context, tx *sql.Tx, cfg resolvedConfig, now time.Time, code, where string, args ...any) (uncertain, all int64, err error) {
	const free = `, attempts=attempts+1, last_error=coalesce(nullif(last_error, ''), ?), claimed_by=NULL, claimed_at=NULL, lease_until=NULL, updated_at=?
		WHERE state='sending' AND `
	at := timefmt.Format(now)
	res, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='pending', next_attempt_at=?`+free+where+` AND kind NOT IN ('test', 'report') AND created_at > ? AND attempts+1 < ?`,
		append(append([]any{at, code, at}, args...), timefmt.Format(now.Add(-cfg.maxAge)), cfg.maxAttempts)...)
	if err != nil {
		return 0, 0, err
	}
	again, _ := res.RowsAffected()
	if res, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='uncertain', next_attempt_at=NULL`+free+where, append([]any{code, at}, args...)...); err != nil {
		return 0, 0, err
	}
	uncertain, _ = res.RowsAffected()
	return uncertain, uncertain + again, nil
}

// RecoverInFlight settles the deliveries an earlier worker (crash/restart)
// was sending (interrupted) and returns how many there were. Cards of a
// retired category that still wait are dropped.
func (s *Service) RecoverInFlight(ctx context.Context, now time.Time) (int64, error) {
	if now.IsZero() {
		now = time.Now()
	}
	cfg := s.defaults()
	var recovered, uncertain int64
	err := s.Store.Write(ctx, func(tx *sql.Tx) (err error) {
		if uncertain, recovered, err = s.interrupted(ctx, tx, cfg, now, "interrupted_in_flight", `(claimed_by IS NULL OR claimed_by <> ?)`, cfg.workerID); err != nil {
			return err
		}
		return dropRetired(ctx, tx, now)
	})
	if err == nil && recovered > 0 {
		s.mu.Lock()
		s.stats.Uncertain += uncertain
		s.stats.LastError = "interrupted_in_flight"
		s.mu.Unlock()
	}
	return recovered, err
}

// dropRetired ends the waiting cards of retired categories. A summary card
// that names other devices too goes out without them (burstCard).
func dropRetired(ctx context.Context, tx *sql.Tx, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries AS d SET state=?, next_attempt_at=NULL, updated_at=?
		WHERE d.state=? AND d.next_attempt_at IS NOT NULL
			AND EXISTS (SELECT 1 FROM alert_events e WHERE e.workspace_id=d.workspace_id AND e.id=d.event_id AND e.category=?)
			AND NOT EXISTS (SELECT 1 FROM json_each(d.payload, '$.Burst.groups') g WHERE json_extract(g.value, '$.class') <> ?)`,
		DeliverySuppressedDisabled, timefmt.Format(now), DeliveryPending, retiredPlayerPing, retiredPlayerClass)
	return err
}

// Run evaluates every interval until ctx ends, and delivers beside it: while
// Feishu does not answer, the alerts go on being evaluated in time.
func (s *Service) Run(ctx context.Context, interval time.Duration, onErr func(error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	report := func(err error) {
		if err != nil && ctx.Err() == nil && onErr != nil {
			onErr(err)
		}
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	one := make(chan struct{}, 1)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			scopes, err := s.assess(ctx, time.Now())
			report(err)
			select {
			case one <- struct{}{}:
				wg.Go(func() {
					defer func() { <-one }()
					report(s.deliver(ctx, scopes, time.Now()))
				})
			default: // the last round is still sending
			}
		}
	}
}

// Tick evaluates every Workspace, then delivers due notifications.
func (s *Service) Tick(ctx context.Context, now time.Time) error {
	scopes, err := s.assess(ctx, now)
	return errors.Join(err, s.deliver(ctx, scopes, now))
}

// assess evaluates every Workspace and lists them.
func (s *Service) assess(ctx context.Context, now time.Time) ([]Scope, error) {
	s.defaults()
	scopes, err := s.Scopes(ctx)
	if err != nil {
		return nil, err
	}
	var errs []error
	s.sends = map[string]bool{}
	for _, sc := range scopes {
		if err := s.Evaluate(ctx, sc, now); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", sc.ID, err))
		}
		if !sc.Active {
			delete(s.arrivals, sc.ID)
		} else if err := s.announce(ctx, sc.ID, now); err != nil {
			errs = append(errs, fmt.Errorf("%s: new devices: %w", sc.ID, err))
		}
		if sc.Active {
			if err := s.tellUnmuted(ctx, sc.ID, now); err != nil {
				errs = append(errs, fmt.Errorf("%s: end of a mute: %w", sc.ID, err))
			}
		}
	}
	s.Internet.use(len(s.sends) > 0 && s.Sending() == "on")
	// The seen keys are stored while the internet is down too: a restart
	// during an outage still knows which devices were up.
	if err := s.keepSeen(now); err != nil {
		errs = append(errs, fmt.Errorf("seen devices not stored: %w", err))
	}
	return scopes, errors.Join(errs...)
}

// deliver reports the finished outages of the Internet and sends the due
// cards. Only one runs at a time. Without scopes (they could not be read)
// there is nobody to report to, and it waits.
func (s *Service) deliver(ctx context.Context, scopes []Scope, now time.Time) error {
	if scopes == nil {
		return nil
	}
	var errs []error
	offline, finished := s.Internet.hold()
	// A Workspace whose report cannot be written yet keeps its cards of the
	// outage and is tried again at the next tick; the others go on.
	held := map[string]bool{}
	done := len(finished)
	for _, sc := range scopes {
		if !sc.Active {
			continue
		}
		for i, o := range finished {
			if !o.To.After(s.outageDone[sc.ID]) {
				continue
			}
			if err := s.reportOutage(ctx, sc.ID, o, now); err != nil {
				errs = append(errs, fmt.Errorf("%s: internet outage report: %w", sc.ID, err))
				held[sc.ID], done = true, min(done, i)
				break
			}
			if s.outageDone == nil {
				s.outageDone = map[string]time.Time{}
			}
			s.outageDone[sc.ID] = o.To
		}
	}
	if done > 0 {
		s.Internet.reported(finished[done-1].To)
	}
	if offline {
		return errors.Join(errs...)
	}
	for _, sc := range scopes {
		if sc.Active && !held[sc.ID] {
			if err := s.tellMissed(ctx, sc.ID, now); err != nil {
				errs = append(errs, fmt.Errorf("%s: alerts whose card failed: %w", sc.ID, err))
			}
		}
	}
	if err := s.dispatch(ctx, now, held); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// keepSeen stores the seen keys every seenSaveInterval.
func (s *Service) keepSeen(now time.Time) error {
	s.mu.Lock()
	if s.SeenPath == "" || s.seen == nil || now.Sub(s.seenSaved) < seenSaveInterval {
		s.mu.Unlock()
		return nil
	}
	s.seenSaved = now
	all := make(map[string][]string, len(s.seen))
	for ws, keys := range s.seen {
		xs := make([]string, 0, len(keys))
		for k := range keys {
			xs = append(xs, k)
		}
		all[ws] = xs
	}
	s.mu.Unlock()
	return saveSeen(s.SeenPath, all, now)
}

func (s *Service) resolveLifecycleGen(ctx context.Context, ws string) int64 {
	if s.Lifecycle == nil {
		return 0
	}
	if lc, err := s.Lifecycle(ctx, ws); err == nil && lc.Generation > 0 {
		return lc.Generation
	}
	return 0
}

// Evaluate runs one evaluation of a Workspace and persists the result.
func (s *Service) Evaluate(ctx context.Context, sc Scope, now time.Time) error {
	s.defaults()
	ch, err := s.Channel(ctx, sc.ID)
	if err != nil {
		return err
	}
	if sc.Active && ch.Enabled && s.sends != nil {
		s.sends[sc.ID] = true
	}
	if sc.Active {
		if err := s.noteChannel(ctx, sc.ID, ch); err != nil {
			return err
		}
	}
	var sigs []Signal
	if sc.Active && s.Signals != nil {
		sigs = s.Signals(sc.ID, now)
	}
	prev, err := s.load(ctx, sc.ID)
	if err != nil {
		return err
	}
	sigs = withLineState(prev, s.gateSeen(sc.ID, prev, withMovedAPs(prev, sigs), ch.Rules, now))
	// Not knowing which APs are new, all are told as the others are.
	sigs, arrivalsErr := s.withArrivals(ctx, sc.ID, sigs, now)
	next, trans := Step(prev, sigs, ch.Rules, now)
	changed := changedStates(prev, next)
	if len(changed) == 0 && len(trans) == 0 {
		s.mu.Lock()
		s.stats.Evaluations++
		s.mu.Unlock()
		return arrivalsErr
	}
	// Without the card of a new device its alerts still go out.
	announced := errors.Join(arrivalsErr, s.announceFirst(ctx, sc.ID, trans, now))
	var lifecycleGen int64
	if len(trans) > 0 {
		lifecycleGen = s.resolveLifecycleGen(ctx, sc.ID)
	}
	hold := s.holds(sc.ID, trans, prev, sigs, ch.Rules, now)
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		for i, tr := range trans {
			if err := s.persistTransition(ctx, tx, sc.ID, ch, lifecycleGen, tr, next, hold[i]); err != nil {
				return err
			}
		}
		for _, key := range changed {
			st, ok := next[key]
			if !ok {
				if _, err := tx.ExecContext(ctx, `DELETE FROM alert_states WHERE workspace_id=? AND key=?`, sc.ID, key); err != nil {
					return err
				}
				continue
			}
			if err := upsertState(ctx, tx, sc.ID, st, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// The cache is dropped: the next evaluation reloads the durable
		// state, so a failed write never loses or repeats a transition.
		s.mu.Lock()
		delete(s.states, sc.ID)
		s.stats.LastError = "persist"
		s.mu.Unlock()
		return errors.Join(err, announced)
	}
	s.mu.Lock()
	if s.states == nil {
		s.states = map[string]map[string]State{}
	}
	s.states[sc.ID] = next
	s.stats.Evaluations++
	for _, tr := range trans {
		switch tr.Kind {
		case TransitionFiring:
			s.stats.Fired++
		case TransitionResolved:
			s.stats.Resolved++
		case TransitionWithdrawn:
			s.stats.Withdrawn++
		}
	}
	s.mu.Unlock()
	if announced != nil {
		return fmt.Errorf("new devices: %w", announced)
	}
	return nil
}

// persistTransition writes the event change and, for firing / resolved,
// exactly one delivery (unique per event and kind).
func (s *Service) persistTransition(ctx context.Context, tx *sql.Tx, ws string, ch Channel, lifecycleGen int64, tr Transition, next map[string]State, hold time.Duration) error {
	st := tr.State
	at := timefmt.Format(tr.At)
	detail, _ := json.Marshal(boundDetail(st.Detail))
	switch tr.Kind {
	case TransitionFiring:
		id := newID("ae")
		var row flap
		if flappable(st.Detail[DetailClass]) {
			f, ok, err := flapping(ctx, tx, ws, st.Key, tr.At)
			if err != nil {
				return err
			}
			if ok {
				row = f
				st.Detail = f.detail(st.Detail)
				detail, _ = json.Marshal(boundDetail(st.Detail))
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, ws, id, st.Key, st.Category, clip(st.Subject, 512), string(detail), timefmt.Format(st.ProblemSince), at); err != nil {
			return err
		}
		st.EventID = id
		next[st.Key] = st
		if err := s.insertDelivery(ctx, tx, ws, id, "firing", ch, lifecycleGen, st, tr.At, tr.At, hold); err != nil || row.waiting == "" {
			return err
		}
		return foldFlap(ctx, tx, ws, row.waiting, id, tr.At)
	case TransitionBrief:
		detail, _ := json.Marshal(boundDetail(withDetailKey(st.Detail, DetailBrief, "1")))
		_, err := tx.ExecContext(ctx, `INSERT INTO alert_events (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'recovered')`, ws, newID("ae"), st.Key, st.Category, clip(st.Subject, 512), string(detail), timefmt.Format(st.ProblemSince), at, at)
		if err != nil {
			return err
		}
		return flapAgain(ctx, tx, ws, st.Key, tr.At)
	case TransitionResolved, TransitionWithdrawn:
		resolution := "recovered"
		if tr.Kind == TransitionWithdrawn {
			resolution = "withdrawn"
		}
		if st.EventID == "" {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE alert_events SET resolved_at=?, resolution=? WHERE workspace_id=? AND id=? AND resolved_at IS NULL`,
			timefmt.Format(tr.ended()), resolution, ws, st.EventID); err != nil {
			return err
		}
		if tr.Kind == TransitionResolved {
			// The signals know nothing of the row of drops: it is with the event.
			row, err := storedFlap(ctx, tx, ws, st.EventID)
			if err != nil {
				return err
			}
			if st.Detail[DetailCause] != "" {
				if row.drops > 0 {
					detail, _ = json.Marshal(boundDetail(row.detail(st.Detail)))
				}
				if _, err := tx.ExecContext(ctx, `UPDATE alert_events SET detail=? WHERE workspace_id=? AND id=?`, string(detail), ws, st.EventID); err != nil {
					return err
				}
			}
			if row.drops > 0 {
				row.down += tr.ended().Sub(st.ProblemSince)
				st.Detail, hold = row.detail(st.Detail), flapStable
			}
			return s.insertDelivery(ctx, tx, ws, st.EventID, "resolved", ch, lifecycleGen, st, tr.ended(), tr.At, hold)
		}
	}
	return nil
}

func withDetailKey(d map[string]string, key, value string) map[string]string {
	out := make(map[string]string, len(d)+1)
	maps.Copy(out, d)
	out[key] = value
	return out
}

// insertDelivery stores the card of what happened at told, to be sent from at.
func (s *Service) insertDelivery(ctx context.Context, tx *sql.Tx, ws, eventID, kind string, ch Channel, lifecycleGen int64, st State, told, at time.Time, hold time.Duration) error {
	msg := Message{Kind: kind, Workspace: ws, EventName: ch.EventName, Category: st.Category, Subject: st.Subject,
		Since: st.ProblemSince, At: told, Detail: boundDetail(st.Detail)}
	msg.key = st.Key
	_, _, err := s.insertMessageRow(ctx, tx, ws, eventID, kind, ch, lifecycleGen, msg, at, "system", hold, nil)
	return err
}

func (s *Service) insertMessageRow(ctx context.Context, tx *sql.Tx, ws, eventID, kind string, ch Channel, lifecycleGen int64, msg Message, at time.Time, actor string, hold time.Duration, claimCfg *resolvedConfig) (id, state string, err error) {
	payload, err := json.Marshal(msg)
	if err != nil {
		return "", "", err
	}
	state = DeliveryPending
	switch {
	case s.off() != "" || !ch.Enabled:
		state = DeliverySuppressedDisabled
	default:
		quiet, err := muted(ctx, tx, ws, eventID, kind, msg.key, msg, at)
		if err != nil {
			return "", "", err
		}
		if quiet {
			state = DeliverySuppressedMuted
		}
	}
	var ev any
	if eventID != "" {
		ev = eventID
	}
	nowStr := timefmt.Format(at)
	var next, claimedBy, claimedAt, leaseUntil, lastErr any
	if state == DeliveryPending && claimCfg != nil {
		state = DeliverySending
		claimedBy = claimCfg.workerID
		claimedAt = nowStr
		leaseUntil = timefmt.Format(at.Add(claimCfg.lease))
	} else if state == DeliveryPending {
		next = timefmt.Format(at.Add(hold))
	}
	if off := s.off(); off != "" && state == DeliverySuppressedDisabled {
		lastErr = off
	}
	fp := TargetFingerprint(ws, ch.Endpoint)
	id = newID("nd")
	_, err = tx.ExecContext(ctx, `INSERT INTO notification_deliveries
		(workspace_id, id, event_id, kind, channel, state, lifecycle_generation, target_fingerprint, claimed_by, claimed_at, lease_until, next_attempt_at, last_error, payload, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'feishu', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		ws, id, ev, kind, state, lifecycleGen, fp, claimedBy, claimedAt, leaseUntil, next, lastErr, string(payload), actor, nowStr, nowStr)
	return id, state, err
}

type due struct {
	ws, id, kind, targetFingerprint string
	attempts                        int
	lifecycleGen                    int64
	created                         time.Time
	msg                             Message
}

func (s *Service) claimDue(ctx context.Context, cfg resolvedConfig, now time.Time, held map[string]bool) ([]due, error) {
	nowStr := timefmt.Format(now)
	leaseUntil := timefmt.Format(now.Add(cfg.lease))
	skip, err := json.Marshal(slices.Sorted(maps.Keys(held)))
	if err != nil {
		return nil, err
	}
	if len(held) == 0 {
		skip = []byte("[]")
	}
	var claimed []due
	var expired int64
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		expired, _, err = s.interrupted(ctx, tx, cfg, now, "lease_expired", `lease_until IS NOT NULL AND lease_until <= ?`, nowStr)
		if err != nil {
			return err
		}
		for _, step := range []func(context.Context, *sql.Tx, time.Time) error{settleMerged, s.remindStuck, s.mergeBursts} {
			if err := step(ctx, tx, now); err != nil {
				return err
			}
		}
		back, err := staysBack(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT workspace_id, id, kind, attempts, lifecycle_generation, target_fingerprint, created_at, payload
			FROM notification_deliveries
			WHERE state=? AND next_attempt_at <= ? AND workspace_id NOT IN (SELECT value FROM json_each(?))
			ORDER BY next_attempt_at, rowid`, DeliveryPending, nowStr, string(skip))
		if err != nil {
			return err
		}
		var candidates []due
		for len(candidates) < 32 && rows.Next() {
			var d due
			var created, payload string
			if err := rows.Scan(&d.ws, &d.id, &d.kind, &d.attempts, &d.lifecycleGen, &d.targetFingerprint, &created, &payload); err != nil {
				rows.Close()
				return err
			}
			if back[cardID{d.ws, d.id}] {
				continue
			}
			d.created, _ = timefmt.Parse(created)
			_ = json.Unmarshal([]byte(payload), &d.msg)
			candidates = append(candidates, d)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, d := range candidates {
			res, err := tx.ExecContext(ctx, `UPDATE notification_deliveries
				SET state=?, claimed_by=?, claimed_at=?, lease_until=?, updated_at=?
				WHERE workspace_id=? AND id=? AND state=?`,
				DeliverySending, cfg.workerID, nowStr, leaseUntil, nowStr, d.ws, d.id, DeliveryPending)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				claimed = append(claimed, d)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if expired > 0 {
		s.mu.Lock()
		s.stats.Uncertain += expired
		s.stats.LastError = "lease_expired"
		s.mu.Unlock()
	}
	return claimed, nil
}

// dispatch is Dispatch without the deliveries of the held Workspaces.
func (s *Service) dispatch(ctx context.Context, now time.Time, held map[string]bool) error {
	if now.IsZero() {
		now = time.Now()
	}
	cfg := s.defaults()
	list, err := s.claimDue(ctx, cfg, now, held)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	workers := cfg.maxConcurrent
	if workers > len(list) {
		workers = len(list)
	}
	ch := make(chan due, len(list))
	for _, d := range list {
		ch <- d
	}
	close(ch)
	var errsMu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for d := range ch {
				if _, derr := s.deliverClaimed(ctx, cfg, d, now); derr != nil {
					errsMu.Lock()
					errs = append(errs, derr)
					errsMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (s *Service) checkLifecycleFence(ctx context.Context, d due) (string, bool) {
	if s.Lifecycle == nil {
		return "", true
	}
	lc, err := s.Lifecycle(ctx, d.ws)
	if err != nil {
		return "lifecycle_unavailable", false
	}
	if d.lifecycleGen > 0 && lc.Generation != d.lifecycleGen {
		return "lifecycle_changed", false
	}
	if !asked(d.kind) && lc.State != "active" {
		return "lifecycle_" + lc.State, false
	}
	if asked(d.kind) && (lc.State == "archived" || lc.State == "deleted" || lc.State == "template") {
		return "lifecycle_" + lc.State, false
	}
	return "", true
}

// deliverClaimed executes pre-send fencing, optionally posts via Transport,
// and persists the settled/retry outcome under the worker's claim lease.
func (s *Service) deliverClaimed(ctx context.Context, cfg resolvedConfig, d due, now time.Time) (string, error) {
	state, code := DeliveryPending, ""
	var next any
	suppressed := false
	attempts := d.attempts
	// retryLater keeps the delivery pending when its channel or lifecycle
	// cannot be read right now (busy store, shutdown): a read failure is
	// not a decision that the channel is off. It still ends within MaxAge.
	retryLater := func(c string) {
		code = c
		if now.Sub(d.created) < cfg.maxAge {
			state = DeliveryPending
			next = timefmt.Format(now.Add(cfg.retryBase))
		} else {
			state = DeliveryFailed
		}
	}

	switch {
	case s.off() != "":
		state, code, suppressed = DeliverySuppressedDisabled, s.off(), true
	case ctx.Err() != nil:
		retryLater("channel_unavailable")
	default:
		if lcode, ok := s.checkLifecycleFence(ctx, d); !ok {
			if lcode == "lifecycle_unavailable" {
				retryLater(lcode)
				break
			}
			state, code, suppressed = DeliverySuppressedLifecycle, lcode, true
			break
		}
		ch, err := s.Channel(ctx, d.ws)
		if err != nil {
			retryLater("channel_unavailable")
			break
		}
		if !ch.Enabled {
			state, suppressed = DeliverySuppressedDisabled, true
			break
		}
		if d.targetFingerprint != "" && TargetFingerprint(d.ws, ch.Endpoint) != d.targetFingerprint {
			state, code, suppressed = DeliverySuppressedTargetChanged, "target_changed", true
			break
		}
		msg := d.msg
		msg.Mentions, msg.Language, msg.EventName, msg.Timezone = ch.Mentions, ch.Language, ch.EventName, ch.Timezone
		sendCtx, cancel := context.WithTimeout(ctx, cfg.sendTimeout)
		ep := ch.Endpoint
		ep.id = d.id
		perr := s.Transport.Post(sendCtx, ep, ch.SignSecret, Card(msg))
		cancel()
		attempts++
		var de *DeliveryError
		switch {
		case perr == nil:
			state = DeliverySent
		case errors.As(perr, &de):
			code = de.Code
			switch {
			case de.Uncertain && !s.again(d, ep):
				state = DeliveryUncertain
			case (de.Retry || de.Uncertain) && attempts < cfg.maxAttempts && now.Sub(d.created) < cfg.maxAge:
				state = DeliveryPending
				next = timefmt.Format(now.Add(retryWait(cfg.retryBase, attempts)))
			default:
				state = DeliveryFailed
			}
		default:
			code, state = "error", DeliveryFailed
		}
		s.noteSend(d.ws, ch, state, code)
	}

	var lastErr any
	if code != "" {
		lastErr = clip(code, 128)
	}
	var persistErr error
	for attempt := 0; attempt < 3; attempt++ {
		wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		persistErr = s.Store.Write(wctx, func(tx *sql.Tx) error {
			if s.PersistHook != nil {
				if herr := s.PersistHook(wctx, d.ws, d.id, state); herr != nil {
					return herr
				}
			}
			res, err := tx.ExecContext(wctx, `UPDATE notification_deliveries
				SET state=?, attempts=?, next_attempt_at=?, last_error=?, claimed_by=NULL, claimed_at=NULL, lease_until=NULL, updated_at=?
				WHERE workspace_id=? AND id=? AND state=? AND claimed_by=?`,
				state, attempts, next, lastErr, timefmt.Format(now), d.ws, d.id, DeliverySending, cfg.workerID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return errors.New("delivery_claim_lost")
			}
			return nil
		})
		cancel()
		if persistErr == nil {
			break
		}
		if attempt < 2 {
			time.Sleep(25 * time.Millisecond)
		}
	}
	if persistErr != nil {
		s.mu.Lock()
		s.stats.PersistFailures++
		s.stats.LastError = "persist_after_send"
		s.mu.Unlock()
		return DeliverySending, persistErr
	}

	s.mu.Lock()
	if state != DeliveryPending {
		delete(s.repeats, d.id)
	}
	switch {
	case state == DeliverySent:
		s.stats.Sent++
	case state == DeliveryFailed:
		s.stats.Failed++
		s.stats.LastError = code
	case state == DeliveryUncertain:
		s.stats.Uncertain++
		s.stats.LastError = code
	case suppressed:
		s.stats.Suppressed++
	}
	s.mu.Unlock()
	return state, nil
}

// Test records a test notification requested by actor and attempts it at
// once under an exclusive sending claim so concurrent Dispatch cannot race it.
// With notifications disabled it is recorded suppressed and never sent.
func (s *Service) Test(ctx context.Context, ws, actor string, now time.Time) (Delivery, error) {
	if now.IsZero() {
		now = time.Now()
	}
	cfg := s.defaults()
	ch, err := s.Channel(ctx, ws)
	if err != nil {
		return Delivery{}, err
	}
	lifecycleGen := s.resolveLifecycleGen(ctx, ws)
	msg := Message{Kind: "test", Workspace: ws, EventName: ch.EventName, Category: CategoryInfra, Since: now, At: now}
	var id, initialState string
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		var werr error
		id, initialState, werr = s.insertMessageRow(ctx, tx, ws, "", "test", ch, lifecycleGen, msg, now, actor, 0, &cfg)
		return werr
	})
	if err != nil {
		return Delivery{}, err
	}
	if initialState == DeliverySending {
		item := due{
			ws:                ws,
			id:                id,
			kind:              "test",
			targetFingerprint: TargetFingerprint(ws, ch.Endpoint),
			lifecycleGen:      lifecycleGen,
			created:           now,
			msg:               msg,
		}
		if _, err := s.deliverClaimed(ctx, cfg, item, now); err != nil {
			return Delivery{}, err
		}
	}
	d, err := s.delivery(ctx, ws, id)
	if err != nil {
		return Delivery{}, err
	}
	if s.Audit != nil {
		// The request is audited as success when it was recorded and not
		// failed/uncertain/stuck (sent, or suppressed); delivery state is in detail.
		result := "success"
		switch d.State {
		case DeliveryFailed, DeliveryPending, DeliverySending, DeliveryUncertain:
			result = "failure"
		}
		s.Audit(ctx, actor, ws, "notification.test", id, result, map[string]any{"state": d.State, "error": d.LastError})
	}
	return d, nil
}

// Delivery is the API view of one delivery (no payload secrets: the
// payload never contains any).
type Delivery struct {
	ID          string  `json:"id"`
	EventID     *string `json:"event_id"`
	Kind        string  `json:"kind"`
	Channel     string  `json:"channel"`
	State       string  `json:"state"`
	Attempts    int     `json:"attempts"`
	NextAttempt *string `json:"next_attempt_at"`
	LastError   *string `json:"last_error"`
	CreatedBy   string  `json:"created_by"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
	payload     []byte
}

func (s *Service) delivery(ctx context.Context, ws, id string) (Delivery, error) {
	var d Delivery
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, event_id, kind, channel, state, attempts, next_attempt_at, last_error, created_by, created_at, updated_at, payload
			FROM notification_deliveries WHERE workspace_id=? AND id=?`, ws, id).Scan(&d.ID, &d.EventID, &d.Kind, &d.Channel, &d.State, &d.Attempts,
			&d.NextAttempt, &d.LastError, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt, &d.payload)
	})
	return d, err
}

// Deliveries lists the newest deliveries of ws (limit 1-500).
func (s *Service) Deliveries(ctx context.Context, ws string, limit int) ([]Delivery, error) {
	limit = clampLimit(limit)
	out := []Delivery{}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, event_id, kind, channel, state, attempts, next_attempt_at, last_error, created_by, created_at, updated_at
			FROM notification_deliveries WHERE workspace_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?`, ws, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Delivery
			if err := rows.Scan(&d.ID, &d.EventID, &d.Kind, &d.Channel, &d.State, &d.Attempts, &d.NextAttempt, &d.LastError, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// Event is the API view of one alert event.
type Event struct {
	ID           string            `json:"id"`
	Key          string            `json:"key"`
	Category     string            `json:"category"`
	Subject      string            `json:"subject"`
	Detail       map[string]string `json:"detail"`
	ProblemSince string            `json:"problem_since"`
	OpenedAt     string            `json:"opened_at"`
	ResolvedAt   *string           `json:"resolved_at"`
	Resolution   *string           `json:"resolution"`
	// Phase is the current evaluation phase of an open event.
	Phase string `json:"phase,omitempty"`
	// AckedAt: somebody looks after it.
	AckedAt *string `json:"acked_at"`
	// Delivery is the state of the alert's card ("" without one).
	Delivery string `json:"delivery"`
}

// Events lists the newest events of ws (open first).
func (s *Service) Events(ctx context.Context, ws string, limit int) ([]Event, error) {
	return s.queryEvents(ctx, `WHERE e.workspace_id=? ORDER BY (e.resolved_at IS NULL) DESC, e.opened_at DESC, e.rowid DESC LIMIT ?`, ws, clampLimit(limit))
}

// OpenEvents lists every open event of one category of ws, oldest problem
// first (the Feishu pending-deletion scan reads the firing ones).
func (s *Service) OpenEvents(ctx context.Context, ws, category string) ([]Event, error) {
	return s.queryEvents(ctx, `WHERE e.workspace_id=? AND e.category=? AND e.resolved_at IS NULL ORDER BY e.problem_since, e.rowid`, ws, category)
}

// queryEvents lists events with their phase, filtered and ordered by where
// (a fixed clause with placeholders for args).
func (s *Service) queryEvents(ctx context.Context, where string, args ...any) ([]Event, error) {
	out := []Event{}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT e.id, e.key, e.category, e.subject, e.detail, e.problem_since, e.opened_at, e.resolved_at, e.resolution, coalesce(s.phase, ''), e.acked_at,
				coalesce((SELECT d.state FROM notification_deliveries d WHERE d.workspace_id=e.workspace_id AND d.event_id=e.id AND d.kind='firing'), '')
			FROM alert_events e LEFT JOIN alert_states s ON s.workspace_id=e.workspace_id AND s.event_id=e.id
			`+where, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Event
			var detail string
			if err := rows.Scan(&e.ID, &e.Key, &e.Category, &e.Subject, &detail, &e.ProblemSince, &e.OpenedAt, &e.ResolvedAt, &e.Resolution, &e.Phase, &e.AckedAt, &e.Delivery); err != nil {
				return err
			}
			e.Detail = decodeDetail(detail)
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// OpenKeys lists the keys of a category that have a pending or open alert,
// as of the last evaluation.
func (s *Service) OpenKeys(ws, category string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k, st := range s.states[ws] {
		if st.Category == category {
			out = append(out, k)
		}
	}
	return out
}

func decodeDetail(s string) (d map[string]string) {
	_ = json.Unmarshal([]byte(s), &d)
	return d
}

// Prune keeps the newest maxRows resolved events and settled deliveries of
// ws (open events and pending/sending deliveries are never pruned, nor is a
// summary card whose merged alerts have not taken over its result yet).
func (s *Service) Prune(ctx context.Context, ws string, maxRows int) (int64, error) {
	var n int64
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM alert_events WHERE workspace_id=? AND resolved_at IS NOT NULL AND rowid NOT IN
			(SELECT rowid FROM alert_events WHERE workspace_id=? ORDER BY opened_at DESC LIMIT ?)`, ws, ws, maxRows)
		if err != nil {
			return err
		}
		a, _ := r.RowsAffected()
		r, err = tx.ExecContext(ctx, `DELETE FROM notification_deliveries WHERE workspace_id=? AND state NOT IN ('pending', 'sending') AND rowid NOT IN
			(SELECT rowid FROM notification_deliveries WHERE workspace_id=? ORDER BY created_at DESC LIMIT ?)
			AND id NOT IN (SELECT substr(last_error, ?) FROM notification_deliveries WHERE workspace_id=? AND state='pending' AND last_error LIKE ?)`,
			ws, ws, maxRows, len(mergedPrefix)+1, ws, mergedPrefix+"%")
		if err != nil {
			return err
		}
		b, _ := r.RowsAffected()
		n = a + b
		return nil
	})
	return n, err
}

func clampLimit(n int) int {
	if n <= 0 || n > 500 {
		return 100
	}
	return n
}

// load returns the cached states of ws, reading them on first use.
func (s *Service) load(ctx context.Context, ws string) (map[string]State, error) {
	s.mu.Lock()
	if st, ok := s.states[ws]; ok {
		s.mu.Unlock()
		return st, nil
	}
	s.mu.Unlock()
	out := map[string]State{}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT s.key, s.category, s.subject, s.phase, s.problem_since, s.ok_since, s.unknown_since, coalesce(s.event_id, ''), coalesce(e.detail, '{}')
			FROM alert_states s LEFT JOIN alert_events e ON e.workspace_id=s.workspace_id AND e.id=s.event_id WHERE s.workspace_id=?`, ws)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var st State
			var since string
			var ok, unk *string
			var detail string
			if err := rows.Scan(&st.Key, &st.Category, &st.Subject, &st.Phase, &since, &ok, &unk, &st.EventID, &detail); err != nil {
				return err
			}
			st.ProblemSince, _ = timefmt.Parse(since)
			st.OKSince, st.UnknownSince = parsePtr(ok), parsePtr(unk)
			_ = json.Unmarshal([]byte(detail), &st.Detail)
			out[st.Key] = st
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.states == nil {
		s.states = map[string]map[string]State{}
	}
	s.states[ws] = out
	s.mu.Unlock()
	return out, nil
}

func (s *Service) gateSeen(ws string, prev map[string]State, sigs []Signal, rules Rules, now time.Time) []Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen, s.seenSaved = loadSeen(s.SeenPath, now), now
	}
	m := s.seen[ws]
	if m == nil {
		m = map[string]bool{}
		s.seen[ws] = m
	}
	return GateSeen(prev, sigs, rules, m)
}

func upsertState(ctx context.Context, tx *sql.Tx, ws string, st State, now time.Time) error {
	var ev any
	if st.EventID != "" {
		ev = st.EventID
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO alert_states (workspace_id, key, category, subject, phase, problem_since, ok_since, unknown_since, event_id, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id, key) DO UPDATE SET subject=excluded.subject, phase=excluded.phase, problem_since=excluded.problem_since,
			ok_since=excluded.ok_since, unknown_since=excluded.unknown_since, event_id=excluded.event_id, updated_at=excluded.updated_at`,
		ws, st.Key, st.Category, clip(st.Subject, 512), st.Phase, timefmt.Format(st.ProblemSince), fmtPtr(st.OKSince), fmtPtr(st.UnknownSince), ev, timefmt.Format(now))
	return err
}

// changedStates lists keys whose stored row must change (sorted).
func changedStates(prev, next map[string]State) []string {
	var out []string
	for k, n := range next {
		p, ok := prev[k]
		if !ok || p.Phase != n.Phase || !p.ProblemSince.Equal(n.ProblemSince) || !eqPtr(p.OKSince, n.OKSince) ||
			!eqPtr(p.UnknownSince, n.UnknownSince) || p.EventID != n.EventID || p.Subject != n.Subject || p.proven != n.proven ||
			p.Detail[detailFolded] != n.Detail[detailFolded] {
			out = append(out, k)
		}
	}
	for k := range prev {
		if _, ok := next[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func eqPtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func fmtPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return timefmt.Format(*t)
}

func parsePtr(s *string) *time.Time {
	if s == nil {
		return nil
	}
	t, err := timefmt.Parse(*s)
	if err != nil {
		return nil
	}
	return &t
}

// boundDetail keeps at most 12 entries of at most 128 bytes.
func boundDetail(d map[string]string) map[string]string {
	if len(d) == 0 {
		return map[string]string{}
	}
	keys := make([]string, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := map[string]string{}
	for _, k := range keys {
		if len(out) == 12 {
			break
		}
		out[clip(k, 32)] = clip(d[k], 128)
	}
	return out
}

// clip cuts s to at most n bytes without splitting a UTF-8 character
// (a split one would be stored and shown as U+FFFD in Chinese text).
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func newID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}
