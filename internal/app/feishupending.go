package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// Pending deletion (V1 mark_pending_delete_states / resolve_pending_delete).
// A distribution or stage switch whose infrastructure alert has been
// firing for feishubot.PendingAfter is marked pending with a random token
// and put to the group once. "保留" clears it and asks again after
// another PendingAfter; a switch that comes back clears it; "确认删除"
// removes it from the configuration (or, in the default dry run, says what
// would be removed). The marks live in a small file in the data directory
// so a restart neither forgets a "保留" nor asks again at once.

const (
	pendingScanInterval = time.Minute
	pendingAnswerWait   = 2500 * time.Millisecond // Feishu waits 3 s for a callback
	pendingRemoveWait   = 2 * time.Minute
	pendingFileMax      = 1 << 20
)

// pendingGroups are V1 DEVICE_REENROLL_JOBS (infra-dist-ping): the
// temporary switches of an event.
var pendingGroups = map[string]bool{ping.GroupDistribution: true, ping.GroupStage: true}

type pendingEntry struct {
	Key          string    `json:"key"`
	Address      string    `json:"address"`
	Name         string    `json:"name,omitempty"`
	Token        string    `json:"token,omitempty"`
	DownSince    time.Time `json:"down_since"`
	PendingSince time.Time `json:"pending_since,omitzero"`
	NotifiedAt   time.Time `json:"notified_at,omitzero"`
	SnoozedUntil time.Time `json:"snoozed_until,omitzero"`
	// DryRun is the mode the current token's card promised: a card sent
	// as a dry run never deletes, even after the setting changes (the
	// token is replaced and a new card sent instead).
	DryRun bool `json:"dry_run,omitempty"`
	// busy: a deletion of this token is running; no other press counts.
	busy bool
}

func (e *pendingEntry) pending() bool { return e.Token != "" }

// pendingStore holds the marks of every Workspace (Workspace -> alert key).
type pendingStore struct {
	path string
	mu   sync.Mutex
	ws   map[string]map[string]*pendingEntry
	// warn reports a failed save: a kept or notified mark that is not on
	// disk is lost at the next restart (nil: not reported).
	warn func(msg string, args ...any)
}

func newPendingStore(path string) *pendingStore {
	s := &pendingStore{path: path, ws: map[string]map[string]*pendingEntry{}}
	if path == "" {
		return s
	}
	f, err := os.Open(path)
	if err != nil {
		return s
	}
	defer f.Close()
	var m map[string]map[string]*pendingEntry
	// A file over pendingFileMax ends early and does not decode: it is
	// ignored like an unreadable one.
	if json.NewDecoder(io.LimitReader(f, pendingFileMax)).Decode(&m) == nil && m != nil {
		s.ws = m
	}
	return s
}

// saveLocked writes the file atomically (mu held).
// persistLocked saves the marks and reports a failure; the in-memory state
// stays authoritative until the next successful save.
func (s *pendingStore) persistLocked() {
	if err := s.saveLocked(); err != nil && s.warn != nil {
		s.warn("feishu bot: pending deletion marks not saved", "path", s.path, "error", err.Error())
	}
}

func (s *pendingStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.Marshal(s.ws)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".feishu_pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

func newToken() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// scan updates the marks of ws from its open infrastructure events and
// returns the switches that still have to be put to the group. A switch
// that is no longer firing loses its mark and its "保留".
func (s *pendingStore) scan(ws string, events []notify.Event, dryRun bool, now time.Time) (changed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.ws[ws]
	if cur == nil {
		cur = map[string]*pendingEntry{}
	}
	firing := map[string]bool{}
	for _, e := range events {
		if e.Phase != notify.PhaseFiring || !pendingGroups[e.Detail["group"]] || e.Detail["address"] == "" {
			continue
		}
		since, err := timefmt.Parse(e.ProblemSince)
		if err != nil {
			continue
		}
		firing[e.Key] = true
		p := cur[e.Key]
		if p == nil {
			p = &pendingEntry{Key: e.Key}
			cur[e.Key] = p
			changed = true
		}
		if p.Address != e.Detail["address"] || p.Name != e.Subject || !p.DownSince.Equal(since) {
			p.Address, p.Name, p.DownSince = e.Detail["address"], e.Subject, since
			changed = true
		}
		if !p.pending() && now.Sub(since) >= feishubot.PendingAfter && !now.Before(p.SnoozedUntil) {
			p.Token, p.PendingSince, p.NotifiedAt, p.SnoozedUntil, p.DryRun = newToken(), now, time.Time{}, time.Time{}, dryRun
			changed = true
		}
		// The deletion mode changed: the cards already sent promised the
		// other mode, so their buttons stop counting and a new card goes.
		if p.pending() && !p.busy && p.DryRun != dryRun {
			p.Token, p.NotifiedAt, p.DryRun = newToken(), time.Time{}, dryRun
			changed = true
		}
	}
	for k := range cur {
		if !firing[k] && !cur[k].busy {
			delete(cur, k)
			changed = true
		}
	}
	if len(cur) == 0 {
		if _, ok := s.ws[ws]; ok {
			delete(s.ws, ws)
			changed = true
		}
	} else {
		s.ws[ws] = cur
	}
	if changed {
		s.persistLocked()
	}
	return changed
}

// list returns copies of the pending switches of ws, oldest mark first.
func (s *pendingStore) list(ws string) []pendingEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []pendingEntry
	for _, p := range s.ws[ws] {
		if p.pending() {
			out = append(out, *p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].PendingSince.Equal(out[j].PendingSince) {
			return out[i].PendingSince.Before(out[j].PendingSince)
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func (s *pendingStore) markNotified(ws, key, token string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.ws[ws][key]; p != nil && p.Token == token {
		p.NotifiedAt = at
		s.persistLocked()
	}
}

// Claim results.
const (
	claimOK = iota
	claimExpired
	claimBusy
)

// claim checks a press: the switch must be pending with this token and no
// deletion of it running. A delete claim marks it running, so a "保留" or
// a second press cannot succeed while it runs; release ends that.
func (s *pendingStore) claim(ws, key, token string, del bool) (pendingEntry, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.ws[ws][key]
	if p == nil || !p.pending() || subtle.ConstantTimeCompare([]byte(p.Token), []byte(token)) != 1 {
		return pendingEntry{}, claimExpired
	}
	if p.busy {
		return pendingEntry{}, claimBusy
	}
	if del {
		p.busy = true
	}
	return *p, claimOK
}

// release ends a running deletion that did not remove the switch.
func (s *pendingStore) release(ws, key, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.ws[ws][key]; p != nil && p.Token == token {
		p.busy = false
	}
}

// settle ends the mark of a claimed switch: keep snoozes it, delete drops it.
func (s *pendingStore) settle(ws, key, token string, keep bool, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.ws[ws][key]
	if p == nil || p.Token != token {
		return
	}
	if keep {
		p.Token, p.PendingSince, p.NotifiedAt, p.SnoozedUntil, p.busy = "", time.Time{}, time.Time{}, now.Add(feishubot.PendingAfter), false
	} else {
		delete(s.ws[ws], key)
	}
	s.persistLocked()
}

func pendingDevices(ws string, list []pendingEntry) []feishubot.PendingDevice {
	out := make([]feishubot.PendingDevice, 0, len(list))
	for _, p := range list {
		out = append(out, feishubot.PendingDevice{Workspace: ws, Key: p.Key, Token: p.Token, Name: p.Name, Address: p.Address, DownSince: p.DownSince, DryRun: p.DryRun})
	}
	return out
}

// feishuGuard is the configuration guard of a Feishu "确认删除": the
// rights and audit actor of the configured V2 user, with the Feishu
// operator added to every audit entry.
type feishuGuard struct {
	auth.TxGuard
	operator string
}

func (g feishuGuard) Audit(ctx context.Context, tx *sql.Tx, ws, action, object, result string, detail map[string]any) (int64, error) {
	d := map[string]any{"via": "feishu_bot", "feishu_operator": g.operator}
	for k, v := range detail {
		d[k] = v
	}
	return g.TxGuard.Audit(ctx, tx, ws, action, object, result, d)
}

// removeDevice is the app's "确认删除": a dry run plans the change without
// writing; otherwise the configuration loses the device as user deleteAs.
func (a *App) removeDevice(ctx context.Context, ws, address, deleteAs, operator, requestKey string, dryRun bool) (wsconfig.RemoveResult, error) {
	if a.ConfigSvc == nil {
		return wsconfig.RemoveResult{}, apperr.New(apperr.CodeUnavailable, "configuration service not configured")
	}
	if dryRun {
		base, _, err := a.ConfigSvc.Active(ctx, ws)
		if err != nil {
			return wsconfig.RemoveResult{}, err
		}
		_, res, err := wsconfig.PlanRemoveDevice(base, address)
		return res, err
	}
	var id string
	err := a.Store.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM principals WHERE username=? AND kind='user' AND disabled=0`, deleteAs).Scan(&id)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return wsconfig.RemoveResult{}, apperr.Reasoned(apperr.CodeForbidden, "delete_as_unknown", "the account that deletes is not a V2 user", nil)
	}
	if err != nil {
		return wsconfig.RemoveResult{}, err
	}
	g := feishuGuard{TxGuard: a.Auth.TrustedGuard(id, auth.ActionConfigWrite).WithStates(workspace.StateActive), operator: operator}
	return a.ConfigSvc.RemoveDevice(ctx, g, ws, address, 0, requestKey)
}

// pendingFailure says in the card why a press did nothing.
func pendingFailure(err error, lang string) string {
	e := apperr.As(err)
	note := feishubot.NoteDeleteFailed
	switch {
	case e.Reason == wsconfig.ReasonDeviceNotConfigured:
		note = feishubot.NoteNotConfigured
	case e.Reason == "delete_as_unknown", e.Code == apperr.CodeForbidden:
		note = feishubot.NoteForbidden
	case e.Reason == wsconfig.ReasonPreflightFailed:
		note = feishubot.NotePreflight
	case e.Reason == wsconfig.ReasonRevisionConflict, e.Code == apperr.CodeConflict:
		note = feishubot.NoteConflict
	}
	return feishubot.PendingNote(lang, note)
}

// Current Ping states of an address.
const (
	pingUpNow   = "up"
	pingDownNow = "down"
	pingUnknown = "unknown"
)

// pingStateOf is the current Ping state of address: up or down only from a
// valid, in-scope result; a stale view, a probe error or no result at all
// is unknown, which is never proof the switch is still gone.
func pingStateOf(v *ping.View, address string, now time.Time) string {
	if v == nil || !validAt(v.ValidUntil, now) {
		return pingUnknown
	}
	out := pingUnknown
	for _, t := range v.Targets {
		if t.Address != address {
			continue
		}
		switch targetPingState(true, t, now) {
		case pingUpNow:
			return pingUpNow
		case pingDownNow:
			out = pingDownNow
		}
	}
	return out
}

// targetPingState is the current Ping state of one result of a view
// (viewValid: the view itself is still valid): up (also when degraded) or
// down only from an in-scope result that is still valid, unknown otherwise.
func targetPingState(viewValid bool, t ping.Result, now time.Time) string {
	if !viewValid || t.Scope != "ok" || t.ValidUntil == nil || !validAt(*t.ValidUntil, now) {
		return pingUnknown
	}
	switch t.State {
	case "up", "degraded":
		return pingUpNow
	case "down":
		return pingDownNow
	}
	return pingUnknown
}

// checkPending refreshes the marks of ws once a minute and puts each newly
// pending switch to the group once.
func (r *botRunner) checkPending(ctx context.Context, ws string, s *botState) {
	if r.pending == nil || r.events == nil {
		return
	}
	now := r.now()
	r.mu.Lock()
	due := now.Sub(s.lastPendingCheck) >= pendingScanInterval
	if due {
		s.lastPendingCheck = now
	}
	chat, dry := s.chat, s.dryRun
	r.mu.Unlock()
	if !due {
		return
	}
	c, cancel := context.WithTimeout(ctx, botTickTimeout)
	defer cancel()
	events, err := r.events(c, ws)
	if err != nil {
		return
	}
	r.pending.scan(ws, events, dry, now)
	if chat == "" {
		return // the group is not resolved yet; the cards wait
	}
	for _, p := range r.pending.list(ws) {
		if !p.NotifiedAt.IsZero() {
			continue
		}
		d := pendingDevices(ws, []pendingEntry{p})[0]
		if err := s.api.Send(c, chat, "", feishubot.PendingCard(d, p.DryRun, s.lang, s.event, now, r.zone(s))); err != nil {
			if ctx.Err() == nil {
				r.warn("feishu bot: sending a pending deletion card failed", "workspace", ws, "error", err.Error())
			}
			return
		}
		r.pending.markNotified(ws, p.Key, p.Token, now)
	}
}

// handlePage answers an inspection page button: only for a Workspace whose
// bot is this app.
func (r *botRunner) handlePage(a feishubot.CardAction) map[string]any {
	r.mu.Lock()
	s := r.bots[a.Value["ws"]]
	ok := s != nil && (a.AppID == "" || a.AppID == s.appID)
	lang := ""
	if s != nil {
		lang = s.lang
	}
	r.mu.Unlock()
	if !ok {
		return feishubot.PageRefused(lang)
	}
	return r.pager.Page(a, lang)
}

// handleCard answers a "保留" or "确认删除" press. The button names its
// Workspace, alert key and token; a press is acted on only when that
// Workspace's bot is this app and the token is the current one.
func (r *botRunner) handleCard(ctx context.Context, a feishubot.CardAction) map[string]any {
	action := a.Value["action"]
	if action == feishubot.ActionPage {
		return r.handlePage(a)
	}
	if action != feishubot.ActionKeep && action != feishubot.ActionDelete {
		return nil
	}
	ws, key, token := a.Value["ws"], a.Value["key"], a.Value["token"]
	r.mu.Lock()
	s := r.bots[ws]
	var lang, event, chat, deleteAs string
	var api feishubot.API
	ok := s != nil && (a.AppID == "" || a.AppID == s.appID)
	if ok {
		lang, event, chat, deleteAs, api = s.lang, s.event, s.chat, s.deleteAs, s.api
	}
	r.mu.Unlock()
	now, loc := r.now(), r.zone(s)
	expired := feishubot.PendingNote(lang, feishubot.NoteExpired)
	if !ok || r.pending == nil {
		return feishubot.PendingResponse(feishubot.OutcomeFailed, "", expired, lang, event, now, loc)
	}
	p, claimed := r.pending.claim(ws, key, token, action == feishubot.ActionDelete)
	switch claimed {
	case claimExpired:
		return feishubot.PendingResponse(feishubot.OutcomeFailed, "", expired, lang, event, now, loc)
	case claimBusy:
		return feishubot.PendingResponse(feishubot.OutcomeFailed, "", feishubot.PendingNote(lang, feishubot.NoteDeleting), lang, event, now, loc)
	}
	// The mode is the one the pressed card promised.
	dry := p.DryRun
	device := p.Name
	if device == "" || device == p.Address {
		device = p.Address
	} else {
		device += " (" + p.Address + ")"
	}
	if action == feishubot.ActionKeep {
		r.pending.settle(ws, key, token, true, now)
		r.warn("feishu bot: pending deletion kept", "workspace", ws, "address", p.Address, "operator", a.Operator)
		return feishubot.PendingResponse(feishubot.OutcomeKept, device, "", lang, event, now, loc)
	}
	// V1: a switch that is back online is never deleted, and a real
	// deletion needs current proof that it is still down.
	state := pingUnknown
	if r.pingState != nil {
		state = r.pingState(ws, p.Address, now)
	}
	switch {
	case state == pingUpNow:
		r.pending.settle(ws, key, token, true, now)
		return feishubot.PendingResponse(feishubot.OutcomeFailed, device, feishubot.PendingNote(lang, feishubot.NoteOnlineAgain, device), lang, event, now, loc)
	case state != pingDownNow && !dry:
		r.pending.release(ws, key, token)
		return feishubot.PendingResponse(feishubot.OutcomeFailed, device, feishubot.PendingNote(lang, feishubot.NoteUnconfirmed, device), lang, event, now, loc)
	}
	type result struct {
		outcome, msg string
	}
	done := make(chan result, 1)
	go func() {
		rctx := r.ctx
		if rctx == nil {
			rctx = context.Background()
		}
		c, cancel := context.WithTimeout(rctx, pendingRemoveWait)
		defer cancel()
		_, err := r.remove(c, ws, p.Address, deleteAs, a.Operator, "feishu-delete-"+token, dry)
		switch {
		case err != nil:
			r.pending.release(ws, key, token)
			r.warn("feishu bot: pending deletion failed", "workspace", ws, "address", p.Address, "error", err.Error())
			done <- result{feishubot.OutcomeFailed, pendingFailure(err, lang)}
		case dry:
			r.pending.release(ws, key, token)
			done <- result{outcome: feishubot.OutcomeDryRun}
		default:
			r.pending.settle(ws, key, token, false, r.now())
			r.warn("feishu bot: device removed from the configuration", "workspace", ws, "address", p.Address, "operator", a.Operator, "as", deleteAs)
			done <- result{outcome: feishubot.OutcomeDeleted}
		}
	}()
	wait := time.NewTimer(pendingAnswerWait)
	defer wait.Stop()
	select {
	case res := <-done:
		return feishubot.PendingResponse(res.outcome, device, res.msg, lang, event, r.now(), loc)
	case <-wait.C:
	case <-ctx.Done():
	}
	// Feishu stops waiting after 3 s: the card says it is running and the
	// result follows in the group.
	go func() {
		res := <-done
		if api == nil || chat == "" {
			return
		}
		c, cancel := context.WithTimeout(context.Background(), botTickTimeout)
		defer cancel()
		if err := api.Send(c, chat, "", feishubot.PendingResult(res.outcome, device, res.msg, lang, event, r.now(), loc)); err != nil {
			r.warn("feishu bot: sending a deletion result failed", "workspace", ws, "error", err.Error())
		}
	}()
	return feishubot.PendingResponse(feishubot.OutcomeBusy, device, "", lang, event, r.now(), loc)
}
