package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// Feishu bot (V1 feishu_bridge): each active Workspace with an enabled bot
// reads its group every botPollInterval and answers "@bot <event>
// <command>" with inspection cards. It runs only when notifications may
// leave the process (notify.Service.Sending): otherwise no client is ever
// created.
const (
	botPollInterval = 5 * time.Second
	botMaxBackoff   = 5 * time.Minute
	botTickTimeout  = 30 * time.Second
)

type botState struct {
	fingerprint string
	api         feishubot.API
	poller      *feishubot.Poller
	event, lang string
	failures    int
	next        time.Time
	lastErr     string

	// Read by card presses on other goroutines (botRunner.mu).
	appID, conn      string
	chat             string
	dryRun           bool
	deleteAs         string
	loc              *time.Location // zone of the card times; nil: botRunner.loc
	lastPendingCheck time.Time
}

// botRunner holds one poller per Workspace. Its dependencies are functions
// so tests run it without a server or Feishu.
type botRunner struct {
	scopes  func(ctx context.Context) ([]string, error)
	config  func(ctx context.Context, ws string) (wsconfig.Aggregate, error)
	open    func(ws, path string, raw json.RawMessage) (string, bool, error)
	network func(ws string, now time.Time) feishubot.Network
	fiber   func(ws string, now time.Time) []feishubot.FiberDevice
	uplinks func(ws string, now time.Time) ([]feishubot.Uplink, bool)
	newAPI  func(lark bool, appID, secret string) feishubot.API
	warn    func(msg string, args ...any)
	now     func() time.Time
	loc     *time.Location // of the cards of a Workspace without a zone

	// Pending deletion: open infrastructure events, whether Ping shows an
	// address up now, the removal (or its dry run) and the long
	// connection that receives the card buttons.
	events    func(ctx context.Context, ws string) ([]notify.Event, error)
	pingState func(ws, address string, now time.Time) string
	remove    func(ctx context.Context, ws, address, deleteAs, operator, requestKey string, dryRun bool) (wsconfig.RemoveResult, error)
	startConn func(ctx context.Context, lark bool, appID, secret string, h feishubot.CardHandler)
	pending   *pendingStore
	pager     *feishubot.Pager

	mu    sync.Mutex
	bots  map[string]*botState
	conns map[string]context.CancelFunc
	ctx   context.Context
}

func (a *App) runFeishuBot(ctx context.Context) {
	timeout := a.Config.NotifySendTimeout.D()
	r := &botRunner{
		scopes: func(ctx context.Context) ([]string, error) {
			if a.Notify.Sending() != "on" {
				return nil, nil
			}
			list, err := a.Workspaces.List(ctx, nil)
			if err != nil {
				return nil, err
			}
			var out []string
			for _, ws := range list {
				if ws.Lifecycle == workspace.StateActive {
					out = append(out, ws.ID)
				}
			}
			return out, nil
		},
		config: func(ctx context.Context, ws string) (wsconfig.Aggregate, error) {
			agg, _, err := a.ConfigSvc.ActiveSealed(ctx, ws)
			return agg, err
		},
		open: func(ws, path string, raw json.RawMessage) (string, bool, error) {
			return wsconfig.OpenField(a.sealer(), ws, path, raw)
		},
		network: func(ws string, now time.Time) feishubot.Network {
			var v *ping.View
			if a.Ping != nil {
				v, _ = a.Ping.Get(ws)
			}
			var stacks []collect.StackStatus
			if a.Collection != nil {
				stacks = a.Collection.Stacks(ws)
			}
			return networkOf(v, stacks, now)
		},
		fiber: func(ws string, now time.Time) []feishubot.FiberDevice {
			var v *ping.View
			if a.Ping != nil {
				v, _ = a.Ping.Get(ws)
			}
			var optics []collect.OpticsStatus
			if a.Collection != nil {
				optics = a.Collection.Optics(ws)
			}
			return fiberOf(v, optics, now)
		},
		uplinks: func(ws string, now time.Time) ([]feishubot.Uplink, bool) {
			if a.Topology == nil {
				return nil, false
			}
			p, ok := a.Topology.Get(ws)
			if !ok || p == nil || p.Expired(now) {
				return nil, false
			}
			return uplinksOf(p.UplinkAudit()), true
		},
		newAPI: func(lark bool, appID, secret string) feishubot.API {
			return feishubot.New(lark, appID, secret, timeout)
		},
		events: func(ctx context.Context, ws string) ([]notify.Event, error) {
			if a.Notify == nil {
				return nil, nil
			}
			return a.Notify.OpenEvents(ctx, ws, notify.CategoryInfra)
		},
		pingState: func(ws, address string, now time.Time) string {
			if a.Ping == nil {
				return pingUnknown
			}
			v, ok := a.Ping.Get(ws)
			if !ok {
				return pingUnknown
			}
			return pingStateOf(v, address, now)
		},
		remove: a.removeDevice,
		startConn: func(ctx context.Context, lark bool, appID, secret string, h feishubot.CardHandler) {
			l := &feishubot.LongConn{Lark: lark, AppID: appID, Secret: secret, Handle: h, Warn: a.Logger.Warn}
			go l.Run(ctx)
		},
		pending: newPendingStore(filepath.Join(a.Config.DataDir, "feishu_pending.json")),
		pager:   feishubot.NewPager(time.Now),
		warn:    a.Logger.Warn,
		now:     time.Now,
		loc:     notify.Location(""),
		bots:    map[string]*botState{},
		conns:   map[string]context.CancelFunc{},
	}
	r.ctx = ctx
	r.pending.warn = r.warn
	tick := time.NewTicker(botPollInterval)
	defer tick.Stop()
	for {
		r.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func botFingerprint(b *wsconfig.FeishuBot, secret, event, lang string) string {
	h := sha256.New()
	for _, s := range []string{b.AppID, secret, b.Chat, boolWord(b.Lark), event, lang} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func boolWord(b bool) string {
	if b {
		return "lark"
	}
	return "feishu"
}

// tick refreshes the pollers from the applied configurations and polls
// each one that is due. A Workspace whose bot was turned off, changed or
// deactivated loses its poller; a new poller starts by skipping the
// group's history.
func (r *botRunner) tick(ctx context.Context) {
	ids, err := r.scopes(ctx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			r.warn("feishu bot: workspace list failed", "error", err.Error())
		}
		return
	}
	want := map[string]bool{}
	wantConn := map[string]func(){}
	r.mu.Lock()
	defer r.mu.Unlock()
	// keep holds on to a running bot when its configuration cannot be read
	// this tick: a transient read failure is not a decision to turn the bot
	// off, and dropping it would skip the group's messages meanwhile.
	keep := func(ws string) {
		if s := r.bots[ws]; s != nil {
			want[ws] = true
			if wantConn[s.conn] == nil {
				wantConn[s.conn] = func() {}
			}
		}
	}
	for _, ws := range ids {
		agg, err := r.config(ctx, ws)
		if err != nil {
			if !apperr.Is(err, apperr.CodeNotFound) {
				keep(ws)
			}
			continue // no applied configuration: no bot
		}
		b := agg.Notifications.FeishuBot
		if b == nil || !b.Enabled || len(wsconfig.ValidateFeishuBot(b)) > 0 {
			continue
		}
		secret, ok, err := r.open(ws, wsconfig.PathFeishuBotSecret, b.AppSecret)
		if err != nil {
			keep(ws)
			continue
		}
		if !ok {
			continue
		}
		want[ws] = true
		lang := agg.Notifications.Feishu.Language
		fp := botFingerprint(b, secret, agg.Basics.EventName, lang)
		s := r.bots[ws]
		if s == nil || s.fingerprint != fp {
			api := r.newAPI(b.Lark, b.AppID, secret)
			s = &botState{fingerprint: fp, api: api, event: agg.Basics.EventName, lang: lang,
				poller: &feishubot.Poller{API: api, Chat: b.Chat, Event: agg.Basics.EventName}}
			r.bots[ws] = s
		}
		// One long connection per app: Feishu delivers a callback to one
		// connection of the app, and the button names its Workspace.
		lark, appID := b.Lark, b.AppID
		s.appID, s.conn = appID, connKey(lark, appID, secret)
		s.dryRun, s.deleteAs = !b.DeleteApply, b.DeleteAs
		if s.loc = nil; agg.Basics.Timezone != "" {
			s.loc = notify.Location(agg.Basics.Timezone)
		}
		wantConn[s.conn] = func() {
			if r.startConn != nil && r.ctx != nil {
				c, cancel := context.WithCancel(r.ctx)
				r.conns[s.conn] = cancel
				r.startConn(c, lark, appID, secret, r.handleCard)
			}
		}
	}
	for ws := range r.bots {
		if !want[ws] {
			delete(r.bots, ws)
		}
	}
	for k, cancel := range r.conns {
		if wantConn[k] == nil {
			cancel()
			delete(r.conns, k)
		}
	}
	for k, start := range wantConn {
		if r.conns[k] == nil {
			start()
		}
	}
	keys := make([]string, 0, len(r.bots))
	for ws := range r.bots {
		keys = append(keys, ws)
	}
	sort.Strings(keys)
	for _, ws := range keys {
		if ctx.Err() != nil {
			return
		}
		s := r.bots[ws]
		r.mu.Unlock()
		r.poll(ctx, ws, s)
		r.mu.Lock()
		s.chat = s.poller.ChatID()
	}
	for _, ws := range keys {
		if ctx.Err() != nil {
			return
		}
		s := r.bots[ws]
		if s == nil {
			continue
		}
		r.mu.Unlock()
		r.checkPending(ctx, ws, s)
		r.mu.Lock()
	}
}

func connKey(lark bool, appID, secret string) string {
	h := sha256.Sum256([]byte(boolWord(lark) + "\x00" + appID + "\x00" + secret))
	return hex.EncodeToString(h[:])
}

func (r *botRunner) poll(ctx context.Context, ws string, s *botState) {
	now := r.now()
	if now.Before(s.next) {
		return
	}
	c, cancel := context.WithTimeout(ctx, botTickTimeout)
	defer cancel()
	reqs, err := s.poller.Poll(c)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		s.failures++
		back := botPollInterval << min(s.failures, 6)
		s.next = now.Add(min(back, botMaxBackoff))
		// The same failure is logged once, not every few seconds. The
		// error never holds the secret.
		if msg := err.Error(); msg != s.lastErr {
			s.lastErr = msg
			r.warn("feishu bot: reading the group failed", "workspace", ws, "error", msg)
		}
		return
	}
	if s.lastErr != "" {
		r.warn("feishu bot: reading the group works again", "workspace", ws)
	}
	s.failures, s.next, s.lastErr = 0, time.Time{}, ""
	for _, q := range reqs {
		cards := r.answer(ws, s, q, now)
		switch q.Kind {
		case feishubot.KindNetwork, feishubot.KindFiber, feishubot.KindUplink:
			// A multi-page inspection is one card with page buttons.
			cards = r.pager.Paginate(ws, s.chat, s.lang, cards)
		}
		for _, card := range cards {
			if err := s.api.Reply(c, q.MessageID, card); err != nil {
				if ctx.Err() == nil {
					r.warn("feishu bot: reply failed", "workspace", ws, "command", q.Kind, "error", err.Error())
				}
				break
			}
		}
	}
}

// answer builds the cards for one command. Commands whose data V2 does not
// collect yet say so instead of guessing.
func (r *botRunner) answer(ws string, s *botState, q feishubot.Request, now time.Time) []map[string]any {
	switch q.Kind {
	case feishubot.KindHelp:
		return []map[string]any{feishubot.HelpCard(s.lang, s.event, feishubot.Available, "")}
	case feishubot.KindNetwork:
		return feishubot.NetworkCards(r.network(ws, now), s.lang, s.event, r.zone(s))
	case feishubot.KindFiber:
		return feishubot.FiberCards(r.fiber(ws, now), s.lang, s.event)
	case feishubot.KindUplink:
		rows, ready := r.uplinks(ws, now)
		return feishubot.UplinkCards(rows, ready, s.lang, s.event)
	case feishubot.KindPending:
		if r.pending == nil {
			return []map[string]any{feishubot.TextCard(s.lang, s.event, feishubot.NotReady(s.lang))}
		}
		return feishubot.PendingCards(pendingDevices(ws, r.pending.list(ws)), s.lang, s.event, now, r.zone(s))
	default:
		return []map[string]any{feishubot.HelpCard(s.lang, s.event, feishubot.Available, feishubot.Unknown(s.lang))}
	}
}

// networkOf is the network inspection's data: every infrastructure Ping
// target the Workspace counts (ISP lines, players, APs and custom targets
// are not network devices here) and the latest StackWise reads. A result
// that is stale or out of scope is unknown, as in the alerts.
func networkOf(v *ping.View, stacks []collect.StackStatus, now time.Time) feishubot.Network {
	n := feishubot.Network{At: now}
	names := map[string]string{}
	if v != nil {
		viewValid := validAt(v.ValidUntil, now)
		for _, t := range v.Targets {
			if !t.InfraCounted || t.Group == ping.GroupISP || t.Group == ping.GroupPlayer || t.Group == ping.GroupAP || t.Origin == ping.OriginCustom {
				continue
			}
			st := feishubot.StateUnknown
			switch targetPingState(viewValid, t, now) {
			case pingDownNow:
				st = feishubot.StateDown
			case pingUpNow:
				st = feishubot.StateUp
			}
			n.Devices = append(n.Devices, feishubot.Device{Name: t.Name, Address: t.Address, State: st})
			if _, ok := names[t.Address]; !ok && t.Name != "" {
				names[t.Address] = t.Name
			}
		}
	}
	for _, s := range stacks {
		st := feishubot.Stack{Name: names[s.Address], Address: s.Address, Ring: s.Ring, Expected: s.Expected}
		if !s.Fresh(now) {
			p := s.Period
			if p <= 0 {
				p = collect.DefaultInventoryPeriod
			}
			// Past the window by at least a minute, so the card never says 0.
			st.StaleFor = max(now.Sub(s.At)-collect.StaleAfter*p, time.Minute)
		}
		for _, m := range s.Members {
			st.Members = append(st.Members, feishubot.StackMember{Number: m.Number, Role: m.Role, State: m.State})
		}
		n.Stacks = append(n.Stacks, st)
	}
	return n
}

// fiberOf is the optical power inspection's data: the latest optics read
// of every SNMP target that has one, named after its Ping target.
func fiberOf(v *ping.View, optics []collect.OpticsStatus, now time.Time) []feishubot.FiberDevice {
	names := map[string]string{}
	if v != nil {
		for _, t := range v.Targets {
			if _, ok := names[t.Address]; !ok && t.Name != "" {
				names[t.Address] = t.Name
			}
		}
	}
	var out []feishubot.FiberDevice
	for _, o := range optics {
		// A read kept after the target stopped answering is not a check.
		d := feishubot.FiberDevice{Name: names[o.Address], Address: o.Address, Failed: o.Failed || !o.Fresh(now), Reason: o.Reason}
		if d.Failed {
			out = append(out, d)
			continue
		}
		for _, p := range o.Ports {
			d.Ports = append(d.Ports, feishubot.FiberPort{Sensor: p.Sensor, DBm: p.DBm, OK: p.OK, Port: p.Port})
		}
		out = append(out, d)
	}
	return out
}

// uplinksOf converts the topology's uplink audit for the cards.
func uplinksOf(rows []topology.UplinkRow) []feishubot.Uplink {
	var out []feishubot.Uplink
	for _, r := range rows {
		out = append(out, feishubot.Uplink{Name: r.Name, Address: r.Address, Aggregate: r.Aggregate,
			Members: append([]string(nil), r.Members...), Active: append([]string(nil), r.Active...), State: r.State})
	}
	return out
}

// zone is the zone of a bot's card times: the Workspace's, like the alert
// cards. A nil s (a press of a bot that is gone) uses the default.
func (r *botRunner) zone(s *botState) *time.Location {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s != nil && s.loc != nil {
		return s.loc
	}
	return r.loc
}
