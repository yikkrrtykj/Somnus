package ping

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/fastping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// TargetSource adds targets another domain owns (B3-5 players). It is
// called by the refresh, never by a read.
type TargetSource interface {
	PingTargets(ws string) []Target
}

// Options configures the runtime.
type Options struct {
	Reader infra.Reader
	// Custom stores custom targets; nil disables custom Ping.
	Custom *CustomStore
	// NewResolver builds the resolver of a Workspace's nameservers
	// (default WireResolver).
	NewResolver func([]netip.AddrPort) Resolver
	// TargetDir is the controlled custom target directory; nil never
	// writes (production default: V1 owns custom-ping until cut-over).
	TargetDir  *TargetDir
	Players    TargetSource
	Attributor infra.Attributor
	// Answered tells a target that never answered from one that is down;
	// the answers of every refresh are recorded in it.
	Answered *infra.Answered
	// Pinger sends the dense pings the loss is read from; nil: loss is that
	// of the probes.
	Pinger          *fastping.Pinger
	ActiveWorkspace func(ctx context.Context, ws string) (bool, error)
	// ExtraClaims supplies dynamic non-configured address claims per address
	// -> set of Workspace IDs (e.g. discovered ISP gateways).
	ExtraClaims      func() map[string]map[string]bool
	HistoryRetention time.Duration
	// Store holds the persisted probe authorization windows (B3-R3): the
	// live result of a non-device target reads only samples of its current
	// window. Nil (unit tests only) keeps the unwindowed behaviour.
	Store *storage.Store
	// Interval is the refresh tick (default 2 s, the V1 infra interval).
	Interval       time.Duration
	RequestTimeout time.Duration // default 5 s
	// ValidFor is how long a published view is current (default
	// 3 x Interval, at least 10 s); it is fixed at publication and never
	// extended by a read.
	ValidFor time.Duration
	// RedactKey hides addresses from readers without identity values. The
	// same key as the other views gives an address the same token in all of
	// them, so a page can still find a line's Ping (nil: a key of its own).
	RedactKey []byte
	Now       func() time.Time
	Logger    *slog.Logger
}

// CustomView is one custom target with its resolution state.
type CustomView struct {
	CustomTarget
	DNSStatus     string   `json:"dns_status,omitempty"`
	DNSError      string   `json:"dns_error,omitempty"`
	ResolvedIPs   []string `json:"resolved_ips,omitempty"`
	ProbeIP       string   `json:"probe_ip,omitempty"`
	Generation    int64    `json:"generation,omitempty"`
	ActivatedAt   *string  `json:"activated_at,omitempty"`
	ExpiresAt     *string  `json:"expires_at,omitempty"`
	NextRefreshAt *string  `json:"next_refresh_at,omitempty"`
	// Key of the probing target in Targets (empty: not probed now).
	Key string `json:"key,omitempty"`
}

// View is one immutable published Ping state of a Workspace.
type View struct {
	Workspace         string            `json:"workspace_id"`
	Version           int64             `json:"version"`
	ConfigGeneration  int64             `json:"config_generation"`
	ComputedAt        string            `json:"computed_at"`
	ValidUntil        string            `json:"valid_until"`
	LossPct           float64           `json:"loss_pct"`
	RTTMs             float64           `json:"rtt_ms"`
	ThresholdSource   string            `json:"threshold_source"`
	Groups            []GroupSummary    `json:"groups"`
	Anomalies         []Anomaly         `json:"anomalies"`
	Targets           []Result          `json:"targets"`
	Custom            []CustomView      `json:"custom"`
	CustomEnabled     bool              `json:"custom_enabled"`
	CustomRevision    int64             `json:"custom_revision"`
	Publication       string            `json:"publication"`
	PublicationStatus PublicationStatus `json:"publication_status"`
	SourceErrors      map[string]string `json:"source_errors"`
	// ComputeMs is the refresh's wall time (Prometheus, DNS and
	// computation), measured on the monotonic clock.
	ComputeMs float64 `json:"compute_ms"`

	validUntil time.Time
	byKey      map[string]int
	// Serialised once at publication: the full body and the body for
	// readers without identity values (addresses replaced by keyed
	// digests, B2-R06), with the redacted target keys.
	full, redacted json.RawMessage
	redKeys        map[string]int
	redactKey      []byte
	attribDigests  map[string]string
	// candidates are the results of candidate targets.
	candidates []Result
}

// Candidates are the results of candidate targets (Target.Candidate).
func (v *View) Candidates() []Result { return v.candidates }

// Body returns the serialised view.
func (v *View) Body(identityValues bool) json.RawMessage {
	if identityValues {
		return v.full
	}
	return v.redacted
}

// ResolveKey maps a key as the reader sees it (redacted for readers
// without identity values) to the target key.
func (v *View) ResolveKey(key string, identityValues bool) (string, bool) {
	i, ok := v.byKey[key]
	if !identityValues {
		i, ok = v.redKeys[key]
	}
	if !ok {
		return "", false
	}
	return v.Targets[i].Key, true
}

// RedactKey is the redaction key of the view (history bodies of readers
// without identity values use the same tokens as the view).
func (v *View) RedactKey() []byte { return v.redactKey }

// RedactKey returns the Workspace redaction key of the runtime.
func (r *Runtime) RedactKey(_ string) []byte { return r.redactKey }

// AttributionDigest returns the B0 attribution fingerprint stored at publication
// for key (empty if none).
func (v *View) AttributionDigest(key string) string {
	if v == nil || v.attribDigests == nil {
		return ""
	}
	return v.attribDigests[key]
}

// TargetBody returns one target with its trend, serialised for the
// reader (a redacted reader addresses it by its redacted key).
func (v *View) TargetBody(key string, identityValues bool) (json.RawMessage, bool) {
	i, ok := v.byKey[key]
	if !identityValues {
		i, ok = v.redKeys[key]
	}
	if !ok {
		return nil, false
	}
	t := v.Targets[i]
	body, err := json.Marshal(struct {
		Result
		Trend      []Point `json:"trend"`
		ComputedAt string  `json:"computed_at"`
		ValidUntil string  `json:"valid_until"`
	}{t, t.Trend, v.ComputedAt, v.ValidUntil})
	if err != nil {
		return nil, false
	}
	if !identityValues {
		if body, err = infra.Redact(body, v.redactKey); err != nil {
			return nil, false
		}
	}
	return body, true
}

// Expired reports whether the view is past its validity at now.
func (v *View) Expired(now time.Time) bool { return !now.Before(v.validUntil) }

// Target returns one target with its trend.
func (v *View) Target(key string) (Result, bool) {
	i, ok := v.byKey[key]
	if !ok {
		return Result{}, false
	}
	return v.Targets[i], true
}

// Runtime refreshes the Ping view of every configured Workspace. Get
// never performs I/O. Lock ordering: applyMu -> st.commit -> r.mu -> st.mu
// (and st.run -> st.commit -> r.mu -> st.mu).
type Runtime struct {
	o Options

	applyMu sync.Mutex
	mu      sync.Mutex
	ws      map[string]*wsPing
	// claims: address -> Workspaces whose configured targets probe it.
	claims         map[string]map[string]bool
	pendingRevokes map[string]string // ws -> last revoke error for removed workspaces
	orphanPending  bool

	dnsSem  chan struct{}
	seq     atomic.Int64
	started time.Time

	redactKey []byte

	refreshes, failures atomic.Int64
	resolutions         atomic.Int64
	staleCommits        atomic.Int64
	revokes             atomic.Int64
	revokeFailures      atomic.Int64
	publishes           atomic.Int64
	publishFailures     atomic.Int64
}

type wsPing struct {
	run     sync.Mutex
	commit  sync.Mutex // linearises TargetDir I/O and current.Store against Apply
	mu      sync.Mutex
	cfg     Config
	gen     int64
	removed bool

	// owned by run (or st.commit during revocation)
	leases        map[string]int64     // custom id -> generation verified by this process
	reverifyAt    map[string]time.Time // custom id -> last forced re-resolution of an unleased answer
	endpointSeen  map[string]time.Time // custom id|endpoint revision -> first seen
	lastPublish   string
	lastDigest    string
	lastAttemptAt time.Time
	lastSuccessAt time.Time
	lastErr       string
	retryPending  bool

	current atomic.Pointer[View]
	// red redacts the successive views (most targets repeat from one
	// refresh to the next).
	red infra.RedactCache
}

// NewRuntime returns a runtime.
func NewRuntime(o Options) *Runtime {
	if o.Interval <= 0 {
		o.Interval = 2 * time.Second
	}
	if o.RequestTimeout <= 0 {
		o.RequestTimeout = 5 * time.Second
	}
	if o.ValidFor <= 0 {
		o.ValidFor = max(3*o.Interval, 10*time.Second)
	}
	if o.HistoryRetention <= 0 {
		o.HistoryRetention = HistoryRetention
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.NewResolver == nil {
		o.NewResolver = func(s []netip.AddrPort) Resolver { return WireResolver{Servers: s} }
	}
	key := o.RedactKey
	if len(key) == 0 {
		key = infra.NewRedactKey()
	}
	return &Runtime{o: o, ws: map[string]*wsPing{}, claims: map[string]map[string]bool{}, pendingRevokes: map[string]string{},
		dnsSem: make(chan struct{}, MaxDNSInFlight), started: o.Now().UTC(), redactKey: key}
}

// SetPlayers wires the players target source safely before starting workers.
func (r *Runtime) SetPlayers(p TargetSource) {
	r.mu.Lock()
	r.o.Players = p
	r.mu.Unlock()
}

// Apply installs a new set of Workspace configurations. A Workspace whose
// configuration changed gets a new generation: nothing computed for the
// old one is published or returned afterwards.
func (r *Runtime) Apply(cfgs []Config) {
	r.applyMu.Lock()
	defer r.applyMu.Unlock()

	type revokeItem struct {
		ws string
		st *wsPing
	}
	var toRevoke []revokeItem
	var keepPublish []string

	// Apply and the refresh's final section share st.commit (B3-R3): every
	// existing Workspace's section is held while its configuration and
	// generation change and its file is revoked, so a refresh that passed
	// its fence finishes its publication before Apply returns, and none
	// publishes the replaced configuration afterwards (also when publish
	// stays enabled and only the policy or thresholds change). Lock order:
	// applyMu -> st.commit (sorted by Workspace) -> r.mu -> st.mu.
	// r.ws only changes under applyMu, which is held.
	r.mu.Lock()
	ids := make([]string, 0, len(r.ws))
	for id := range r.ws {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	held := make([]*wsPing, 0, len(ids))
	for _, id := range ids {
		held = append(held, r.ws[id])
	}
	r.mu.Unlock()
	for _, st := range held {
		st.commit.Lock()
	}
	defer func() {
		for _, st := range held {
			st.commit.Unlock()
		}
	}()

	r.mu.Lock()
	keep := map[string]bool{}
	for _, c := range cfgs {
		keep[c.WorkspaceID] = true
		st := r.ws[c.WorkspaceID]
		if st == nil {
			// New: no refresh can reach it before r.mu is released, so
			// taking its section here keeps the lock order.
			st = &wsPing{leases: map[string]int64{}, reverifyAt: map[string]time.Time{}, endpointSeen: map[string]time.Time{}}
			st.commit.Lock()
			held = append(held, st)
			r.ws[c.WorkspaceID] = st
		}
		st.mu.Lock()
		changed := !sameConfig(st.cfg, c) || st.gen == 0
		if changed {
			st.cfg, st.gen = c, r.seq.Add(1)
			st.current.Store(nil)
		}
		if r.o.TargetDir != nil {
			if !c.Custom.Publish || !c.Custom.Enabled {
				ex, exErr := r.o.TargetDir.Exists(c.WorkspaceID)
				if ex || exErr != nil || st.lastPublish != "" || st.retryPending || r.pendingRevokes[c.WorkspaceID] != "" {
					toRevoke = append(toRevoke, revokeItem{ws: c.WorkspaceID, st: st})
				}
			} else {
				delete(r.pendingRevokes, c.WorkspaceID)
				keepPublish = append(keepPublish, c.WorkspaceID)
			}
		}
		st.mu.Unlock()
	}
	for id, st := range r.ws {
		if !keep[id] {
			st.mu.Lock()
			st.removed = true
			st.gen = r.seq.Add(1)
			st.current.Store(nil)
			hadFile := st.lastPublish != "" || st.retryPending
			st.mu.Unlock()
			delete(r.ws, id)
			r.o.Pinger.Want("ping:"+id, nil)
			if r.o.TargetDir != nil {
				ex, exErr := r.o.TargetDir.Exists(id)
				if ex || exErr != nil || hadFile || r.pendingRevokes[id] != "" {
					toRevoke = append(toRevoke, revokeItem{ws: id, st: st})
				}
			}
		}
	}
	r.claims = map[string]map[string]bool{}
	for _, c := range cfgs {
		for _, t := range c.Targets {
			if r.claims[t.Address] == nil {
				r.claims[t.Address] = map[string]bool{}
			}
			r.claims[t.Address][c.WorkspaceID] = true
		}
	}
	r.mu.Unlock()

	// File revocation runs outside r.mu under st.commit, already held.
	if r.o.TargetDir != nil {
		for _, item := range toRevoke {
			r.mu.Lock()
			curSt := r.ws[item.ws]
			var need bool
			if curSt == nil {
				need = true
			} else {
				curSt.mu.Lock()
				need = curSt.removed || !curSt.cfg.Custom.Publish || !curSt.cfg.Custom.Enabled
				curSt.mu.Unlock()
			}
			r.mu.Unlock()
			if need {
				r.revokeFileLocked(item.ws, item.st)
			}
		}
		if errs := r.o.TargetDir.RevokeOrphans(keepPublish); len(errs) > 0 {
			r.mu.Lock()
			r.orphanPending = true
			r.mu.Unlock()
			r.revokeFailures.Add(1)
		} else {
			r.mu.Lock()
			r.orphanPending = false
			r.mu.Unlock()
		}
	}
}

func (r *Runtime) revokeFileLocked(ws string, st *wsPing) (string, error) {
	if r.o.TargetDir == nil {
		return PublishDisabled, nil
	}
	out, err := r.o.TargetDir.Remove(ws)
	now := r.o.Now().UTC()
	r.mu.Lock()
	if err != nil {
		r.pendingRevokes[ws] = err.Error()
		r.revokeFailures.Add(1)
		if st != nil {
			st.mu.Lock()
			st.lastAttemptAt = now
			st.lastErr = err.Error()
			st.retryPending = true
			st.mu.Unlock()
		}
	} else {
		delete(r.pendingRevokes, ws)
		r.revokes.Add(1)
		if st != nil {
			st.mu.Lock()
			st.lastPublish = ""
			st.lastDigest = ""
			st.lastAttemptAt = now
			st.lastSuccessAt = now
			st.lastErr = ""
			st.retryPending = false
			st.mu.Unlock()
		}
	}
	r.mu.Unlock()
	if err != nil {
		r.o.Logger.Warn("custom ping target file revoke failed", "workspace", ws, "outcome", out, "error", err.Error())
	}
	return out, err
}

func (r *Runtime) reconcileRevokes() {
	if r.o.TargetDir == nil {
		return
	}
	r.applyMu.Lock()
	defer r.applyMu.Unlock()
	r.mu.Lock()
	if len(r.pendingRevokes) == 0 && !r.orphanPending {
		r.mu.Unlock()
		return
	}
	var ids []string
	var keepPublish []string
	for id, st := range r.ws {
		st.mu.Lock()
		if st.cfg.Custom.Publish && st.cfg.Custom.Enabled && !st.removed {
			keepPublish = append(keepPublish, id)
		}
		st.mu.Unlock()
	}
	for ws := range r.pendingRevokes {
		ids = append(ids, ws)
	}
	needOrphan := r.orphanPending
	r.mu.Unlock()

	for _, ws := range ids {
		r.mu.Lock()
		st := r.ws[ws]
		need := false
		if st == nil {
			need = true
		} else {
			st.mu.Lock()
			need = st.removed || !st.cfg.Custom.Publish || !st.cfg.Custom.Enabled
			st.mu.Unlock()
		}
		r.mu.Unlock()
		if !need {
			r.mu.Lock()
			delete(r.pendingRevokes, ws)
			r.mu.Unlock()
			continue
		}
		if st != nil {
			st.commit.Lock()
			r.revokeFileLocked(ws, st)
			st.commit.Unlock()
		} else {
			r.revokeFileLocked(ws, nil)
		}
	}
	if needOrphan {
		if errs := r.o.TargetDir.RevokeOrphans(keepPublish); len(errs) == 0 {
			r.mu.Lock()
			r.orphanPending = false
			r.mu.Unlock()
		}
	}
}

func sameConfig(a, b Config) bool {
	return configDigest(a) == configDigest(b)
}

func configDigest(c Config) string {
	s := c.WorkspaceID + "|" + strconv.FormatFloat(c.LossPct, 'g', -1, 64) + "|" + strconv.FormatFloat(c.RTTMs, 'g', -1, 64) + "|" + c.ThresholdSource
	for _, t := range c.Targets {
		s += "|t:" + t.ID + "," + t.Job + "," + t.Address + "," + t.Name + "," + strconv.FormatBool(t.Stage)
	}
	for _, t := range c.StageTerms {
		s += "|s:" + t
	}
	keys := make([]string, 0, len(c.Intervals))
	for k := range c.Intervals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s += "|i:" + k + "=" + c.Intervals[k].String()
	}
	for _, k := range slices.Sorted(maps.Keys(c.PingPerSecond)) {
		s += "|n:" + k + "=" + strconv.FormatFloat(c.PingPerSecond[k], 'g', -1, 64)
	}
	s += "|c:" + strconv.FormatBool(c.Custom.Enabled) + strconv.FormatBool(c.Custom.Publish)
	for _, p := range c.Custom.AllowedCIDRs {
		s += ",a" + p.String()
	}
	for _, p := range c.Custom.ReservedCIDRs {
		s += ",r" + p.String()
	}
	for _, n := range c.Custom.Nameservers {
		s += ",n" + n.String()
	}
	return s
}

// Get returns the published view for the current configuration generation (no I/O).
func (r *Runtime) Get(ws string) (*View, bool) {
	r.mu.Lock()
	st := r.ws[ws]
	r.mu.Unlock()
	if st == nil {
		return nil, false
	}
	st.mu.Lock()
	removed := st.removed
	gen := st.gen
	v := st.current.Load()
	st.mu.Unlock()
	if removed || v == nil || v.ConfigGeneration != gen {
		return nil, false
	}
	return v, true
}

// Config returns the current configuration of a Workspace.
func (r *Runtime) Config(ws string) (Config, bool) {
	r.mu.Lock()
	st := r.ws[ws]
	r.mu.Unlock()
	if st == nil {
		return Config{}, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.removed {
		return Config{}, false
	}
	return st.cfg, true
}

// ConfigGen returns the current configuration generation of ws (and active flag).
func (r *Runtime) ConfigGen(ws string) (int64, bool) {
	r.mu.Lock()
	st := r.ws[ws]
	r.mu.Unlock()
	if st == nil {
		return 0, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.removed {
		return 0, false
	}
	return st.gen, true
}

// TargetClaims returns a snapshot copy of address -> Workspace IDs configured
// or merged across Ping runtimes (including ExtraClaims when configured).
func (r *Runtime) TargetClaims() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	r.mu.Lock()
	for addr, wss := range r.claims {
		m := make(map[string]bool, len(wss))
		for w := range wss {
			m[w] = true
		}
		out[addr] = m
	}
	r.mu.Unlock()
	if r.o.ExtraClaims != nil {
		for addr, wss := range r.o.ExtraClaims() {
			if out[addr] == nil {
				out[addr] = map[string]bool{}
			}
			for w := range wss {
				out[addr][w] = true
			}
		}
	}
	return out
}

// RuntimeStats are the runtime counters (System Health).
type RuntimeStats struct {
	Workspaces      int   `json:"workspaces"`
	Refreshes       int64 `json:"refreshes"`
	Failures        int64 `json:"failures"`
	Resolutions     int64 `json:"resolutions"`
	StaleCommits    int64 `json:"stale_commits"`
	DNSInFlight     int   `json:"dns_in_flight"`
	PendingRevokes  int   `json:"pending_revokes"`
	Revokes         int64 `json:"revokes"`
	RevokeFailures  int64 `json:"revoke_failures"`
	Publishes       int64 `json:"publishes"`
	PublishFailures int64 `json:"publish_failures"`
}

// Stats returns the counters.
func (r *Runtime) Stats() RuntimeStats {
	r.mu.Lock()
	n := len(r.ws)
	pr := len(r.pendingRevokes)
	r.mu.Unlock()
	return RuntimeStats{Workspaces: n, Refreshes: r.refreshes.Load(), Failures: r.failures.Load(), Resolutions: r.resolutions.Load(),
		StaleCommits: r.staleCommits.Load(), DNSInFlight: len(r.dnsSem), PendingRevokes: pr, Revokes: r.revokes.Load(),
		RevokeFailures: r.revokeFailures.Load(), Publishes: r.publishes.Load(), PublishFailures: r.publishFailures.Load()}
}

// Run refreshes every Workspace each interval until ctx ends.
func (r *Runtime) Run(ctx context.Context) {
	t := time.NewTicker(r.o.Interval)
	defer t.Stop()
	for {
		r.RefreshAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RefreshAll refreshes every Workspace once (Workspaces in parallel).
func (r *Runtime) RefreshAll(ctx context.Context) {
	r.reconcileRevokes()
	r.mu.Lock()
	ids := make([]string, 0, len(r.ws))
	for id := range r.ws {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.Refresh(ctx, id)
		}()
	}
	wg.Wait()
}

// mayBindB0Device: the address may be that of a device read over SNMP, whose
// samples are then attributed to it. An address no device was read at (SNMP
// off, a wrong community, a member of a firewall pair), or whose device is not
// certain, still answers a ping: withoutDevice, and it is judged by who else
// holds it, like a server.
func mayBindB0Device(cat string) bool {
	return cat == CategoryLAN || cat == CategoryServer || cat == CategoryAP
}

func withoutDevice(state string) bool {
	return state == infra.BindingUnbound || state == infra.BindingUntrusted
}

// commitTimeout bounds the final commit section of a refresh.
var commitTimeout = 15 * time.Second

// Refresh recomputes one Workspace and publishes the result if its
// configuration generation and workspace status are still current.
func (r *Runtime) Refresh(ctx context.Context, ws string) {
	r.mu.Lock()
	st := r.ws[ws]
	r.mu.Unlock()
	if st == nil {
		return
	}
	if !st.run.TryLock() {
		return // a refresh is running; never queue behind it
	}
	defer st.run.Unlock()
	began := time.Now()
	st.mu.Lock()
	if st.removed {
		st.mu.Unlock()
		return
	}
	cfg, gen := st.cfg, st.gen
	st.mu.Unlock()
	r.refreshes.Add(1)
	now := r.o.Now().UTC()

	// deactivateLocked withdraws the view and the file; caller holds st.commit.
	deactivateLocked := func() {
		st.mu.Lock()
		st.current.Store(nil)
		st.mu.Unlock()
		r.o.Pinger.Want("ping:"+ws, nil)
		r.revokeFileLocked(ws, st)
		if r.o.Custom != nil {
			_, _ = r.o.Custom.CloseBlockedOrExpiredDNS(ctx, ws, nil, now)
		}
	}
	deactivate := func() {
		st.commit.Lock()
		defer st.commit.Unlock()
		deactivateLocked()
	}

	if r.o.ActiveWorkspace != nil {
		if active, err := r.o.ActiveWorkspace(ctx, ws); err == nil && !active {
			deactivate()
			return
		}
	}

	var customs []CustomTarget
	var states map[string]DNSState
	var customRev int64
	srcErr := map[string]string{}
	if cfg.Custom.Enabled && r.o.Custom != nil {
		var err error
		if customs, states, customRev, err = r.o.Custom.Load(ctx, ws); err != nil {
			srcErr["custom-ping"] = "store_unavailable"
			customs = nil
		}
	}
	targets := r.configured(cfg)
	if r.o.Players != nil {
		targets = append(targets, r.o.Players.PingTargets(ws)...)
	}

	// Earlier generations of recently rotated DNS targets (live status only).
	var prior map[string][]sampleSpan
	// Build B0 subjects & addresses for device attribution + cross-WS holder checks.
	resolveB0 := func(curCustoms []CustomTarget, curStates map[string]DNSState) (infra.Bindings, bool, []infra.Subject, []string, time.Time) {
		prior = r.priorSpans(ctx, ws, curCustoms, curStates, now)
		if r.o.Attributor == nil {
			return infra.Bindings{Active: true}, false, nil, nil, now.Add(-infra.APWindow)
		}
		var subs []infra.Subject
		var addrs []string
		for _, t := range targets {
			addrs = append(addrs, t.Address)
			if mayBindB0Device(t.Category) {
				subs = append(subs, infra.Subject{Key: t.Key, Address: t.Address})
			}
		}
		for _, c := range curCustoms {
			if c.Kind == KindIPv4 {
				addrs = append(addrs, c.Address)
			}
		}
		for _, ds := range curStates {
			if ds.IP != "" {
				addrs = append(addrs, ds.IP)
			}
		}
		for _, spans := range prior {
			for _, sp := range spans {
				addrs = append(addrs, sp.IP)
			}
		}
		winStart := now.Add(-infra.APWindow)
		b, err := r.o.Attributor.Resolve(ctx, ws, subs, addrs, winStart, now)
		if err != nil {
			srcErr["attribution"] = "unavailable"
			return infra.Bindings{Active: true}, true, subs, addrs, winStart
		}
		return b, true, subs, addrs, winStart
	}

	preBind, hasAttr, subs, addrs, winStart := resolveB0(customs, states)
	if hasAttr && srcErr["attribution"] == "" && !preBind.Active {
		deactivate()
		return
	}

	// Revalidate active DNS leases against TTL, policy, and cross-WS/B0 holders before resolving new ones.
	extra := r.extraClaimsCopy()
	if cfg.Custom.Enabled && r.o.Custom != nil && len(customs) > 0 {
		policyFor := func(stMap map[string]DNSState) *customPolicySet {
			return newCustomPolicySet(ws, cfg, targets, customs, stMap, preBind, hasAttr && srcErr["attribution"] == "")
		}
		if changed, err := r.o.Custom.CloseBlockedOrExpiredDNS(ctx, ws, policyFor, now); err == nil && changed {
			if c2, s2, rev2, err := r.o.Custom.Load(ctx, ws); err == nil {
				customs, states, customRev = c2, s2, rev2
			}
		}
	}

	// DNS: resolve due targets (bounded) under ticket + runtime ConfigGen + active-WS fence. A generation
	// changes whenever configDigest does, which covers the whole address policy.
	if cfg.Custom.Enabled && len(customs) > 0 && r.resolveDue(ctx, st, cfg, gen, targets, customs, preBind, hasAttr && srcErr["attribution"] == "") {
		if c2, s2, rev2, err := r.o.Custom.Load(ctx, ws); err == nil {
			customs, states, customRev = c2, s2, rev2
			preBind, hasAttr, subs, addrs, winStart = resolveB0(customs, states)
			if hasAttr && srcErr["attribution"] == "" && !preBind.Active {
				deactivate()
				return
			}
		}
	}

	cviews, ctargets, pubTargets := r.customTargets(st, cfg, customs, states, targets, preBind, hasAttr && srcErr["attribution"] == "", now)
	stitch(ws, ctargets, prior, preBind, hasAttr && srcErr["attribution"] == "")
	targets = append(targets, ctargets...)
	r.scope(ws, targets, extra, preBind, hasAttr, srcErr["attribution"], now)
	winPre := r.applyLiveWindows(ctx, ws, targets, now)

	rawSeries := r.fetch(ctx, targets, srcErr, now)
	filtered := filterAttributedSeries(targets, rawSeries, preBind, hasAttr && srcErr["attribution"] == "", now)
	results := Compute(Input{Targets: targets, Series: filtered, FetchErr: srcErr, LossPct: cfg.LossPct, RTTMs: cfg.RTTMs, Intervals: cfg.Intervals,
		Silent: func(job, address string) bool { return r.o.Answered.Silent(ws, job, address) }, Recent: r.o.Pinger.Loss}, now)
	r.markAnswered(ws, results)
	ownSampled := currentGenerationSampled(cfg, targets, rawSeries, preBind, hasAttr && srcErr["attribution"] == "", srcErr, now)

	// Final commit section (B3-R2-2): the configuration generation, the
	// Workspace's active state, the custom target revision (custom target
	// writes are excluded by the gate until the publication is done), the
	// post-query B0 attribution and the dynamic cross-Workspace claims are
	// all checked under st.commit, and the file and the view are written
	// under the same section; nothing is written after a single check.
	st.commit.Lock()
	defer st.commit.Unlock()
	if cfg.Custom.Enabled && r.o.Custom != nil {
		gate := r.o.Custom.Gate(ws)
		gate.RLock()
		defer gate.RUnlock()
	}
	// The section holds st.commit and the custom target gate, which block
	// Apply and every custom target change: its database and file work is
	// bounded so a stuck read cannot hold them indefinitely.
	ctx, cancelCommit := context.WithTimeout(ctx, commitTimeout)
	defer cancelCommit()
	if r.fenced(st, gen) {
		return
	}
	if r.o.ActiveWorkspace != nil {
		active, err := r.o.ActiveWorkspace(ctx, ws)
		if err != nil {
			r.failures.Add(1)
			return
		}
		if !active {
			deactivateLocked()
			return
		}
	}
	if cfg.Custom.Enabled && r.o.Custom != nil && srcErr["custom-ping"] == "" {
		if rev, err := r.o.Custom.Revision(ctx, ws); err != nil || rev != customRev {
			// A target was created, changed, disabled or deleted after
			// Load: this refresh publishes nothing; the next one does.
			r.staleCommits.Add(1)
			return
		}
	}

	// Post-fetch B0 revalidation: catch binding/holder changes or workspace deactivation during Prometheus fetch.
	validUntil := now.Add(r.o.ValidFor)
	// Per-target validity limits (B3-R2-4): binding validity of bound
	// devices and DNS TTL of custom targets.
	limits := map[string]time.Time{}
	attribDigests := map[string]string{}
	if hasAttr && srcErr["attribution"] == "" && r.o.Attributor != nil {
		// Include any newly resolved DNS IPs in addrs as well.
		for _, ct := range ctargets {
			addrs = append(addrs, ct.Address)
			for _, sp := range ct.stitched {
				addrs = append(addrs, sp.IP)
			}
		}
		postBind, err2 := r.o.Attributor.Resolve(ctx, ws, subs, addrs, winStart, now)
		if err2 != nil {
			// Nothing computed is trusted: every result degrades and no
			// custom target stays publishable (scopeOK below).
			srcErr["attribution"] = "unavailable"
			for i := range results {
				if results[i].Scope == "ok" {
					degradeResult(&results[i], "attribution_unavailable")
				}
			}
		} else if !postBind.Active {
			deactivateLocked()
			return
		} else {
			for i := range results {
				k := results[i].Key
				if mayBindB0Device(results[i].Category) && results[i].Origin != OriginCustom {
					bPre := preBind.Get(k)
					bPost := postBind.Get(k)
					if bPre.Fingerprint != bPost.Fingerprint {
						degradeResult(&results[i], "binding_changed")
					} else if bPost.State == infra.BindingBound {
						attribDigests[k] = bPost.Fingerprint
						if vu := bPost.ValidUntil(now); !vu.IsZero() {
							limits[k] = vu
						}
					}
				} else if results[i].Scope == "ok" {
					for _, a := range resultAddrs(results[i].Target) {
						h1, q1 := preBind.HoldersOf(a)
						h2, q2 := postBind.HoldersOf(a)
						if !q1 || !q2 || !sameStrings(h1, h2) || postOtherHeld(ws, h2) {
							degradeResult(&results[i], "binding_changed")
							break
						}
					}
				}
			}
		}
	}
	// Authorization windows may close or change during the query (a player
	// target revoked, a configured target removed): the window each result
	// was computed in must still be the current one.
	if r.o.Store != nil {
		winPost := r.applyLiveWindows(ctx, ws, append([]Target(nil), targets...), now)
		for i := range results {
			k := results[i].Key
			if pre, ok := winPre[k]; ok && results[i].Scope == "ok" && winPost[k] != pre {
				degradeResult(&results[i], "authorization_changed")
			}
		}
	}
	// Dynamic claims of other Workspaces may change during the query.
	extraNow := r.extraClaimsCopy()
	r.mu.Lock()
	for i := range results {
		if results[i].Scope == "ok" && results[i].Origin != OriginCustom && claimedByOther(ws, results[i].Address, r.claims, extraNow) {
			degradeResult(&results[i], "held_by_other_workspace")
		}
	}
	r.mu.Unlock()
	for _, cv := range cviews {
		if cv.Key != "" && cv.ExpiresAt != nil {
			if exp, err := timefmt.Parse(*cv.ExpiresAt); err == nil {
				if l, ok := limits[cv.Key]; !ok || exp.Before(l) {
					limits[cv.Key] = exp
				}
			}
		}
	}
	results, candidates := splitCandidates(results)
	validUntil = resultValidity(results, limits, validUntil, now)
	resultValidity(candidates, limits, validUntil, now)

	// Revalidate pubTargets against post-fetch result scopes before writing TargetDir.
	scopeOK := map[string]bool{}
	for _, res := range results {
		if res.Origin == OriginCustom && res.Scope == "ok" {
			scopeOK[res.CustomID] = true
		}
	}
	filteredPub := pubTargets[:0]
	for _, pt := range pubTargets {
		if scopeOK[pt.ID] {
			filteredPub = append(filteredPub, pt)
		}
	}
	pubTargets = filteredPub
	for i := range cviews {
		if cviews[i].Key != "" && !scopeOK[cviews[i].ID] {
			cviews[i].Key = ""
			cviews[i].DNSError = "held_by_other_workspace"
		}
	}

	groups, anomalies := Summarize(results)
	v := &View{Workspace: ws, ConfigGeneration: gen, ComputedAt: timefmt.Format(now), LossPct: cfg.LossPct, RTTMs: cfg.RTTMs,
		ThresholdSource: cfg.ThresholdSource, Groups: groups, Anomalies: anomalies, Targets: results, Custom: cviews,
		CustomEnabled: cfg.Custom.Enabled && r.o.Custom != nil, CustomRevision: customRev, SourceErrors: srcErr, candidates: candidates,
		validUntil: validUntil, byKey: map[string]int{}, attribDigests: attribDigests,
		ComputeMs: float64(time.Since(began).Microseconds()) / 1000}
	if v.Groups == nil {
		v.Groups = []GroupSummary{}
	}
	if v.Anomalies == nil {
		v.Anomalies = []Anomaly{}
	}
	if v.Custom == nil {
		v.Custom = []CustomView{}
	}
	v.ValidUntil = timefmt.Format(v.validUntil)
	for i, t := range results {
		v.byKey[t.Key] = i
	}
	if len(srcErr) > 0 {
		r.failures.Add(1)
	}

	var pubOutcome string
	var pubStatus PublicationStatus
	if srcErr["custom-ping"] != "" {
		// The custom target list could not be read, so this pass does not
		// know what should be published: leave the file as it is instead of
		// revoking every custom target until the next good read.
		if prev := st.current.Load(); prev != nil {
			pubOutcome, pubStatus = prev.Publication, prev.PublicationStatus
			pubStatus.RetryPending = true
		} else {
			pubOutcome, pubStatus = PublishNotWritten, PublicationStatus{State: PublishNotWritten}
		}
	} else {
		pubOutcome, pubStatus = r.publishOrRevokeLocked(st, cfg, ws, cviews, results, ownSampled, pubTargets, now)
	}
	v.Publication = pubOutcome
	v.PublicationStatus = pubStatus
	if r.fenced(st, gen) {
		return
	}

	v.Version = r.seq.Add(1)
	if err := r.seal(st, v); err != nil {
		r.failures.Add(1)
		return
	}
	st.current.Store(v)
	// Not the candidates: nobody said yet that they are to be pinged. What
	// never answered is left alone too, the probes will notice when it does.
	if r.o.Pinger != nil && srcErr["attribution"] == "" {
		want := map[netip.Addr]time.Duration{}
		for _, t := range results {
			if t.Scope == "ok" && t.Reason != infra.ReasonNeverAnswered {
				if a, err := netip.ParseAddr(t.Address); err == nil {
					want[a] = shorter(want[a], cfg.PingEvery(t.Job))
				}
			}
		}
		r.o.Pinger.Want("ping:"+ws, want)
	}
}

// shorter of two spacings, 0 being none.
func shorter(a, b time.Duration) time.Duration {
	if a <= 0 || b > 0 && b < a {
		return b
	}
	return a
}

// mergeHolders returns b with the holders of more added (copy).
func mergeHolders(b, more infra.Bindings) infra.Bindings {
	out := b
	out.Holders = make(map[string][]string, len(b.Holders)+len(more.Holders))
	for a, h := range b.Holders {
		out.Holders[a] = h
	}
	for a, h := range more.Holders {
		out.Holders[a] = h
	}
	return out
}

// applyLiveWindows applies the current probe authorization window (B3-R3) to
// every non-device, non-custom target still in scope: samples at or before
// the window start, or before another Workspace's window on the address
// ended, are never read (NotBefore); no open window is
// authorization_pending, another Workspace's open window is
// held_by_other_workspace, a read failure authorization_unavailable. It
// returns the decision per key (the final section compares it again).
func (r *Runtime) applyLiveWindows(ctx context.Context, ws string, ts []Target, now time.Time) map[string]string {
	if r.o.Store == nil {
		return nil
	}
	out := map[string]string{}
	own, others, err := liveWindows(ctx, r.o.Store, ws, now.Add(-liveWindowLookback))
	for i := range ts {
		t := &ts[i]
		if t.Origin == OriginCustom || t.DeviceID != "" || (t.Scope != "ok" && t.Scope != "") {
			continue
		}
		switch w, ok := own[t.Key+"\x00"+t.Address]; {
		case err != nil:
			t.Scope = "authorization_unavailable"
		case !ok:
			t.Scope = "authorization_pending"
		case others[t.Address].otherOpen:
			t.Scope = "held_by_other_workspace"
		default:
			nb := w.from.Add(-time.Nanosecond)
			if o := others[t.Address].otherTo; o.After(nb) {
				nb = o
			}
			if nb.After(t.NotBefore) {
				t.NotBefore = nb
			}
		}
		out[t.Key] = t.Scope + "|" + timefmt.Format(t.NotBefore)
	}
	return out
}

// liveWindowLookback bounds the other Workspaces' closed windows the live
// computation considers: older ones end before any live sample window.
const liveWindowLookback = time.Hour

// splitCandidates takes the candidate results out of all (all is reused).
func splitCandidates(all []Result) (results, candidates []Result) {
	results = all[:0]
	for _, r := range all {
		if r.Candidate {
			candidates = append(candidates, r)
		} else {
			results = append(results, r)
		}
	}
	return results, candidates
}

// resultValidity sets each result's ValidUntil (B3-R2-4) to the earliest
// of the view cap, its binding validity or DNS TTL and, when it has a
// sample, the newest sample time plus the target's fresh age; a rebuilt
// view never renews an old sample. The view is valid until the earliest
// limit of a result that is still valid now (a result already past its
// limit is reported stale by the computation and does not shorten the
// view), and never before now.
func resultValidity(results []Result, limits map[string]time.Time, cap, now time.Time) time.Time {
	view := cap
	for i := range results {
		vu := cap
		if l, ok := limits[results[i].Key]; ok && l.Before(vu) {
			vu = l
		}
		if results[i].SampleAt != nil && results[i].IntervalSeconds > 0 {
			if at, err := timefmt.Parse(*results[i].SampleAt); err == nil {
				if f := at.Add(infra.FreshAge(time.Duration(results[i].IntervalSeconds * float64(time.Second)))); f.Before(vu) {
					vu = f
				}
			}
		}
		if vu.Before(now) {
			vu = now
		} else if vu.Before(view) {
			view = vu
		}
		s := timefmt.Format(vu)
		results[i].ValidUntil = &s
	}
	return view
}

// fenced reports whether the Workspace was removed or reconfigured.
func (r *Runtime) fenced(st *wsPing, gen int64) bool {
	r.mu.Lock()
	st.mu.Lock()
	f := st.removed || st.gen != gen
	st.mu.Unlock()
	r.mu.Unlock()
	return f
}

// degradeResult withdraws a computed result: no state, no metrics.
func degradeResult(res *Result, why string) {
	res.Scope = why
	res.State, res.Reachability, res.Quality = "unknown", "unknown", "unknown"
	res.Reason, res.ReachabilityReason, res.QualityReason = why, why, why
	res.RTTms, res.RTTMeanMs, res.RTTMedianMs, res.RTTStddevMs, res.Loss = nil, nil, nil, nil, nil
	res.Trend = nil
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func postOtherHeld(ws string, holders []string) bool {
	for _, h := range holders {
		if h != ws {
			return true
		}
	}
	return false
}

// seal serialises the view once (full and redacted) before publication.
func (r *Runtime) seal(st *wsPing, v *View) error {
	full, err := json.Marshal(v)
	if err != nil {
		return err
	}
	red, err := st.red.Redact(full, r.redactKey)
	if err != nil {
		return err
	}
	v.full, v.redacted, v.redactKey = full, red, r.redactKey
	v.redKeys = make(map[string]int, len(v.Targets))
	for i, t := range v.Targets {
		v.redKeys[infra.RedactString(t.Key, r.redactKey)] = i
	}
	return nil
}

func (r *Runtime) configured(cfg Config) []Target {
	out := make([]Target, 0, len(cfg.Targets))
	for _, t := range cfg.Targets {
		j, _ := JobByName(t.Job)
		name := t.Name
		if name == "" {
			name = t.Address
		}
		group := j.Group
		if j.Group == GroupDistribution && (t.Stage || IsStage(name, cfg.StageTerms)) {
			group = GroupStage
		}
		out = append(out, Target{Key: t.Job + "|" + t.Address, ID: t.ID, Job: t.Job, Category: j.Category, Group: group, Name: name,
			Address: t.Address, Origin: OriginConfigured, Scope: "ok"})
	}
	return out
}

// mayBeAuto: the groups with targets nobody asked to ping (Target.Auto);
// the far ends of the tunnels are among the servers.
var mayBeAuto = map[string]bool{GroupFirewallVIP: true, GroupFirewallUnit: true, GroupISP: true, GroupWAN: true, GroupAP: true, GroupServer: true}

// markAnswered records the targets of these groups that answered.
func (r *Runtime) markAnswered(ws string, results []Result) {
	if r.o.Answered == nil {
		return
	}
	var up []infra.GatewayTarget
	for _, x := range results {
		// An answer anywhere in the window counts, not only the newest probe.
		if x.Origin == OriginConfigured && x.Answered && mayBeAuto[x.Group] {
			up = append(up, infra.GatewayTarget{Job: x.Job, Address: x.Address})
		}
	}
	if err := r.o.Answered.Mark(ws, up); err != nil && r.o.Logger != nil {
		r.o.Logger.Warn("answered ping targets not saved; retried", "workspace", ws, "error", err.Error())
	}
}

func (r *Runtime) extraClaimsCopy() map[string]map[string]bool {
	if r.o.ExtraClaims == nil {
		return nil
	}
	return r.o.ExtraClaims()
}

func claimedByOther(ws, addr string, local map[string]map[string]bool, extra map[string]map[string]bool) bool {
	for other := range local[addr] {
		if other != ws {
			return true
		}
	}
	for other := range extra[addr] {
		if other != ws {
			return true
		}
	}
	return false
}

// scope marks targets with B0 device binding / holder checks and cross-WS claims.
func (r *Runtime) scope(ws string, ts []Target, extra map[string]map[string]bool, b infra.Bindings, hasAttr bool, attrErr string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range ts {
		t := &ts[i]
		if t.Origin == OriginCustom {
			if hasAttr {
				if attrErr != "" {
					t.Scope = "attribution_unavailable"
					continue
				}
				if !b.Active {
					t.Scope = "workspace_inactive"
					continue
				}
				if holders, queried := b.HoldersOf(t.Address); !queried {
					t.Scope = "holder_unverified"
				} else if postOtherHeld(ws, holders) {
					t.Scope = "held_by_other_workspace"
				}
			}
			continue
		}
		if claimedByOther(ws, t.Address, r.claims, extra) {
			t.Scope = "held_by_other_workspace"
			continue
		}
		if !hasAttr {
			continue
		}
		if attrErr != "" {
			t.Scope = "attribution_unavailable"
			continue
		}
		if !b.Active {
			t.Scope = "workspace_inactive"
			continue
		}
		if mayBindB0Device(t.Category) {
			bd := b.Get(t.Key)
			if bd.State == infra.BindingBound {
				seg, ok := bd.SegmentAt(now)
				if ok && seg.DeviceID != "" {
					t.DeviceID = seg.DeviceID
					if seg.From.After(t.NotBefore) {
						// Use 1ns before seg.From so half-open [seg.From, seg.To) keeps samples at seg.From.
						t.NotBefore = seg.From.Add(-time.Nanosecond)
					}
					continue
				}
				t.Scope = "held_by_other_workspace"
				continue
			}
			if !withoutDevice(bd.State) {
				t.Scope = bd.State
				continue
			}
		}
		// Addresses without a device, ISPs, and players: verify no B0 device holder in another WS.
		holders, queried := b.HoldersOf(t.Address)
		if !queried {
			t.Scope = "holder_unverified"
		} else if postOtherHeld(ws, holders) {
			t.Scope = "held_by_other_workspace"
		}
	}
}

// filterAttributedSeries clones and clips Prometheus samples per target to the
// exact attributable window and excludes other-holder intervals.
func filterAttributedSeries(ts []Target, all []infra.Series, b infra.Bindings, hasAttr bool, now time.Time) []infra.Series {
	type targetIdx map[string]Target
	byKey := map[string]targetIdx{}
	customByID := map[string]Target{}
	for _, t := range ts {
		if t.Scope != "ok" {
			continue
		}
		if t.CustomID != "" {
			customByID[t.CustomID] = t
			continue
		}
		j, ok := JobByName(t.Job)
		if !ok {
			continue
		}
		k := t.Job + "|" + j.AddrLabel + "|" + t.Address
		if byKey[k] == nil {
			byKey[k] = targetIdx{}
		}
		byKey[k][t.Key] = t
	}
	out := make([]infra.Series, 0, len(all))
	// Series of a stitched DNS target (current and earlier addresses) are
	// merged into one per label set, under the current address.
	merged := map[string]*infra.Series{}
	var mergedOrder []string
	for _, s := range all {
		job := s.Labels["job"]
		var matched *Target
		if job == "custom-ping" {
			if t, ok := customByID[s.Labels["custom_id"]]; ok && slices.Contains(resultAddrs(t), s.Labels["target_ip"]) {
				matched = &t
			}
		} else if j, ok := JobByName(job); ok {
			addr := s.Labels[j.AddrLabel]
			if m := byKey[job+"|"+j.AddrLabel+"|"+addr]; len(m) == 1 {
				for _, t := range m {
					tc := t
					matched = &tc
					break
				}
			}
		}
		if matched == nil {
			out = append(out, s)
			continue
		}
		if matched.Origin != OriginCustom && (!hasAttr || matched.DeviceID == "") {
			if matched.DeviceID == "" && !matched.NotBefore.IsZero() {
				// Non-device target: only samples of its current
				// authorization window (B3-R3).
				nb := matched.NotBefore
				s = infra.Series{Labels: s.Labels, Samples: keepSamples(s.Samples, func(x infra.Sample) bool { return x.At.After(nb) })}
			}
			out = append(out, s)
			continue
		}
		bd := b.Get(matched.Key)
		var keep func(infra.Sample) bool
		if matched.Origin == OriginCustom {
			keep = func(x infra.Sample) bool {
				return attributableSample(*matched, s.Labels["target_ip"], x.At) && !(hasAttr && bd.OverlapsOther(x.At, now))
			}
		} else {
			// Bound infrastructure device target: strict B0 segment attribution at x.At.
			keep = func(x infra.Sample) bool {
				seg, ok := bd.SegmentAt(x.At)
				return ok && seg.DeviceID == matched.DeviceID && !bd.OverlapsOther(x.At, now)
			}
		}
		filtered := infra.Series{Labels: s.Labels, Samples: keepSamples(s.Samples, keep)}
		if len(matched.stitched) > 0 {
			k := matched.CustomID + "\x00" + labelsWithout(s.Labels, "target_ip")
			m := merged[k]
			if m == nil {
				lbl := maps.Clone(s.Labels)
				lbl["target_ip"] = matched.Address
				m = &infra.Series{Labels: lbl}
				merged[k] = m
				mergedOrder = append(mergedOrder, k)
			}
			m.Samples = append(m.Samples, filtered.Samples...)
			continue
		}
		out = append(out, filtered)
	}
	for _, k := range mergedOrder {
		m := merged[k]
		slices.SortStableFunc(m.Samples, func(a, b infra.Sample) int { return a.At.Compare(b.At) })
		m.Samples = slices.CompactFunc(m.Samples, func(a, b infra.Sample) bool { return a.At.Equal(b.At) })
		out = append(out, *m)
	}
	return out
}

// keepSamples returns the samples keep accepts, in order. When it accepts
// every one the input itself is returned (no copy: series samples are
// never modified after the fetch); nil when it accepts none.
func keepSamples(in []infra.Sample, keep func(infra.Sample) bool) []infra.Sample {
	for i, x := range in {
		if keep(x) {
			continue
		}
		var out []infra.Sample
		for _, y := range in[i+1:] {
			if keep(y) {
				if out == nil {
					out = make([]infra.Sample, i, len(in)-1)
					copy(out, in[:i])
				}
				out = append(out, y)
			}
		}
		if out == nil && i > 0 {
			out = append(make([]infra.Sample, 0, i), in[:i]...)
		}
		return out
	}
	if len(in) == 0 {
		return nil
	}
	return in
}

// currentGenerationSampled computes, for each stitched DNS target, whether
// its current address alone has a valid sample since its own generation
// began. Targets without stitched generations are absent: their live result
// already is their own.
func currentGenerationSampled(cfg Config, ts []Target, raw []infra.Series, b infra.Bindings, hasAttr bool, fetchErr map[string]string, now time.Time) map[string]bool {
	var own []Target
	for _, t := range ts {
		if len(t.stitched) > 0 {
			t.stitched = nil
			own = append(own, t)
		}
	}
	if len(own) == 0 {
		return nil
	}
	series := filterAttributedSeries(own, raw, b, hasAttr, now)
	out := make(map[string]bool, len(own))
	for _, res := range Compute(Input{Targets: own, Series: series, FetchErr: fetchErr, LossPct: cfg.LossPct, RTTMs: cfg.RTTMs, Intervals: cfg.Intervals}, now) {
		out[res.Key] = res.ValidSamples > 0 && res.SampleAt != nil
	}
	return out
}

// attributableSample reports whether a custom target sample at address ip
// and time at belongs to the target: after NotBefore on the current address,
// or inside one of its stitched earlier generations.
func attributableSample(t Target, ip string, at time.Time) bool {
	if ip == t.Address && at.After(t.NotBefore) {
		return true
	}
	for _, sp := range t.stitched {
		if ip == sp.IP && at.After(sp.From) && !at.After(sp.To) {
			return true
		}
	}
	return false
}

// labelsWithout is a canonical form of l without the label drop.
func labelsWithout(l map[string]string, drop string) string {
	keys := make([]string, 0, len(l))
	for k := range l {
		if k != drop {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(l[k])
		b.WriteByte(0)
	}
	return b.String()
}

// resultAddrs is the target's address and the addresses of its stitched
// earlier generations.
func resultAddrs(t Target) []string {
	out := []string{t.Address}
	for _, sp := range t.stitched {
		out = append(out, sp.IP)
	}
	return out
}

// priorSpans reads, for each enabled DNS target whose current generation
// started inside the status window, the earlier generations that lead into
// it without a gap (CustomStore.Continuity), newest first. A read error
// stitches nothing for that target.
func (r *Runtime) priorSpans(ctx context.Context, ws string, customs []CustomTarget, states map[string]DNSState, now time.Time) map[string][]sampleSpan {
	if r.o.Custom == nil {
		return nil
	}
	from := now.Add(-infra.GatewayWindow)
	var out map[string][]sampleSpan
	for _, c := range customs {
		s, ok := states[c.ID]
		if !ok || !c.Enabled || c.Kind != KindDNS || s.IP == "" || s.Generation == 0 || !s.ActivatedAt.After(from) ||
			s.Address != c.Address || s.EndpointRevision != c.EndpointRevision {
			continue
		}
		segs, err := r.o.Custom.Continuity(ctx, ws, c.ID, s.Generation, from, now)
		if err != nil || len(segs) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]sampleSpan{}
		}
		for _, sg := range segs {
			_, end := sg.Bounds()
			out[c.ID] = append(out[c.ID], sampleSpan{IP: sg.IP, From: sg.SampleStart(), To: end})
		}
	}
	return out
}

// stitch attaches to each DNS custom target its earlier generations, newest
// first, while their address has no holder in another Workspace; the first
// address that is unverified or held elsewhere ends the chain.
func stitch(ws string, ts []Target, prior map[string][]sampleSpan, b infra.Bindings, hasAttr bool) {
	for i := range ts {
		t := &ts[i]
		if t.Generation == 0 {
			continue
		}
		for _, sp := range prior[t.CustomID] {
			if hasAttr {
				if h, q := b.HoldersOf(sp.IP); !q || postOtherHeld(ws, h) {
					break
				}
			}
			t.stitched = append(t.stitched, sp)
		}
	}
}

func (r *Runtime) fetch(ctx context.Context, ts []Target, errs map[string]string, now time.Time) []infra.Series {
	byJob := map[string][]string{}
	for _, t := range ts {
		if t.Scope == "ok" {
			byJob[t.Job] = append(byJob[t.Job], resultAddrs(t)...)
		}
	}
	var out []infra.Series
	jobs := make([]string, 0, len(byJob))
	for j := range byJob {
		jobs = append(jobs, j)
	}
	sort.Strings(jobs)
	for _, job := range jobs {
		j, _ := JobByName(job)
		for _, q := range infra.ICMPQueries("ping", job, j.AddrLabel, byJob[job]) {
			qctx, cancel := context.WithTimeout(ctx, r.o.RequestTimeout)
			s, e := infra.Fetch(qctx, r.o.Reader, q, now)
			cancel()
			if e != "" {
				errs[job] = e
				continue
			}
			out = append(out, s...)
		}
	}
	return out
}

// buildCustomPolicy builds the address policy of one custom target, including
// configured targets, player targets, other custom targets and B0 device
// holders in other Workspaces. Other Workspaces' non-device static targets
// do not block an independent custom-ping (it is isolated by custom_id).
func (r *Runtime) buildCustomPolicy(ws string, cfg Config, targets []Target, customs []CustomTarget, states map[string]DNSState, b infra.Bindings, hasAttr bool, self string) AddressPolicy {
	p := policy(cfg, targets, customs, states, self)
	if hasAttr {
		for addr, wsList := range b.Holders {
			if postOtherHeld(ws, wsList) {
				if a, err := netip.ParseAddr(addr); err == nil {
					if _, already := p.Taken[a]; !already {
						p.Taken[a] = heldByOther
					}
				}
			}
		}
	}
	return p
}

// customPolicySet answers buildCustomPolicy(...).Check for every custom
// target of one pass from maps built once: taken holds configured targets and
// addresses held by other Workspaces, customAt counts enabled custom targets
// per address. A target's own address is excluded by subtracting its own
// count, so the pass no longer rebuilds the whole map once per target. It
// reads states live, so release must be called before a target's DNS state
// changes.
type customPolicySet struct {
	base     AddressPolicy
	taken    map[netip.Addr]string // address -> source
	customAt map[netip.Addr]int
	byID     map[string]CustomTarget
	states   map[string]DNSState
}

func newCustomPolicySet(ws string, cfg Config, targets []Target, customs []CustomTarget, states map[string]DNSState, b infra.Bindings, hasAttr bool) *customPolicySet {
	ps := &customPolicySet{
		base:     AddressPolicy{Allowed: cfg.Custom.AllowedCIDRs, Reserved: cfg.Custom.ReservedCIDRs},
		taken:    map[netip.Addr]string{},
		customAt: map[netip.Addr]int{},
		byID:     make(map[string]CustomTarget, len(customs)),
		states:   states,
	}
	for _, t := range targets {
		if a, err := netip.ParseAddr(t.Address); err == nil {
			ps.taken[a] = "inventory"
		}
	}
	for _, c := range customs {
		ps.byID[c.ID] = c
		if a, ok := customAddr(c, states); ok {
			ps.customAt[a]++
		}
	}
	if hasAttr {
		for addr, wsList := range b.Holders {
			if postOtherHeld(ws, wsList) {
				if a, err := netip.ParseAddr(addr); err == nil {
					if ps.taken[a] == "" {
						ps.taken[a] = heldByOther
					}
				}
			}
		}
	}
	return ps
}

// customAddr is the address an enabled custom target claims in policy. A
// check of a service claims none.
func customAddr(c CustomTarget, states map[string]DNSState) (netip.Addr, bool) {
	if !c.Enabled || c.Service() {
		return netip.Addr{}, false
	}
	addr := c.Address
	if c.Kind == KindDNS {
		addr = states[c.ID].IP
	}
	a, err := netip.ParseAddr(addr)
	return a, err == nil
}

// check is buildCustomPolicy(..., selfID).Check(a) for the check of the
// target. The source of a duplicate is "player-network" exactly when Check
// would say so.
func (ps *customPolicySet) check(a netip.Addr, selfID string) (string, string) {
	if code, src := ps.base.Check(a); code != PolicyOK {
		return code, src
	}
	n := ps.customAt[a]
	if own, ok := customAddr(ps.byID[selfID], ps.states); ok && own == a {
		n--
	}
	src := ps.taken[a]
	if src == "" && n > 0 {
		src = "inventory"
	}
	if src != "" {
		if code := ps.byID[selfID].allowed(PolicyDuplicate, src); code != PolicyOK {
			return code, "inventory"
		}
	}
	return PolicyOK, ""
}

// release drops a target's current claim before its DNS state changes.
func (ps *customPolicySet) release(id string) {
	if a, ok := customAddr(ps.byID[id], ps.states); ok {
		ps.customAt[a]--
	}
}

// policy builds the address policy of a Workspace: every probed address
// except the custom target's own is taken.
func policy(cfg Config, targets []Target, customs []CustomTarget, states map[string]DNSState, self string) AddressPolicy {
	p := AddressPolicy{Allowed: cfg.Custom.AllowedCIDRs, Reserved: cfg.Custom.ReservedCIDRs, Taken: map[netip.Addr]string{}}
	for _, t := range targets {
		if a, err := netip.ParseAddr(t.Address); err == nil {
			p.Taken[a] = t.Job
		}
	}
	for _, c := range customs {
		if c.ID == self || !c.Enabled || c.Service() {
			continue
		}
		addr := c.Address
		if c.Kind == KindDNS {
			addr = states[c.ID].IP
		}
		if a, err := netip.ParseAddr(addr); err == nil {
			p.Taken[a] = "custom-ping"
		}
	}
	return p
}

// resolveDue resolves the due DNS targets of one Workspace (at most
// MaxDNSInFlight at once, process wide). It reports whether any commit
// was applied.
func (r *Runtime) resolveDue(ctx context.Context, st *wsPing, cfg Config, gen int64, targets []Target, customs []CustomTarget, b infra.Bindings, hasAttr bool) bool {
	ws := cfg.WorkspaceID
	now := r.o.Now().UTC()
	// An answer this process has not verified (restart_pending) is
	// re-resolved now instead of at its stored refresh time, at most once
	// per minRefresh per target, so a restart does not leave a DNS target
	// unprobed for up to maxRefresh. The limit is charged only to targets
	// Due actually selected, so a target cut by the batch limit is tried on
	// the next refresh.
	forced := map[string]bool{}
	tickets, err := r.o.Custom.Due(ctx, ws, now, MaxDNSInFlight*4, func(id string, s DNSState) bool {
		if !unverifiedAnswer(s, st.leases[id], now) || now.Sub(st.reverifyAt[id]) < minRefresh {
			return false
		}
		forced[id] = true
		return true
	})
	if err != nil || len(tickets) == 0 {
		return false
	}
	for _, tk := range tickets {
		if forced[tk.TargetID] {
			st.reverifyAt[tk.TargetID] = now
		}
	}
	for i := range tickets {
		tickets[i].ConfigGen = gen
	}
	res := r.o.NewResolver(cfg.Custom.Nameservers)
	type done struct {
		tk  Ticket
		ans Answer
	}
	results := make(chan done, len(tickets))
	var wg sync.WaitGroup
	for _, tk := range tickets {
		select {
		case r.dnsSem <- struct{}{}:
		case <-ctx.Done():
			return false
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-r.dnsSem }()
			results <- done{tk, res.ResolveA(ctx, tk.Address)}
		}()
	}
	wg.Wait()
	close(results)
	applied := false
	for d := range results {
		r.resolutions.Add(1)
		latestCustoms, states, _, err := r.o.Custom.Load(ctx, ws)
		if err != nil {
			continue
		}
		// The policy covers the new candidates themselves: their B0
		// holders are resolved now (B3-R2-2); an unverifiable answer is
		// never committed.
		bd := b
		if hasAttr && r.o.Attributor != nil && len(d.ans.IPs) > 0 {
			cands := make([]string, 0, len(d.ans.IPs))
			for _, ip := range d.ans.IPs {
				cands = append(cands, ip.String())
			}
			cb, err := r.o.Attributor.Resolve(ctx, ws, nil, cands, now.Add(-infra.APWindow), now)
			if err != nil || !cb.Active {
				r.staleCommits.Add(1)
				continue
			}
			bd = mergeHolders(b, cb)
		}
		fence := func() (AddressPolicy, bool) {
			r.mu.Lock()
			curSt := r.ws[ws]
			if curSt == nil {
				r.mu.Unlock()
				return AddressPolicy{}, false
			}
			curSt.mu.Lock()
			ok := !curSt.removed && curSt.gen == d.tk.ConfigGen && curSt.cfg.Custom.Enabled
			curCfg := curSt.cfg
			curSt.mu.Unlock()
			r.mu.Unlock()
			if !ok {
				return AddressPolicy{}, false
			}
			return r.buildCustomPolicy(ws, curCfg, targets, latestCustoms, states, bd, hasAttr, d.tk.TargetID), true
		}
		pol := r.buildCustomPolicy(ws, cfg, targets, latestCustoms, states, bd, hasAttr, d.tk.TargetID)
		s, outcome, err := r.o.Custom.CommitWithFence(ctx, d.tk, d.ans, pol, fence)
		if err != nil {
			continue
		}
		if outcome != CommitApplied {
			r.staleCommits.Add(1)
			continue
		}
		applied = true
		// Only a fresh answer verifies an address: a failure that keeps a
		// still-valid previous answer (DNS_STALE) extends a lease this
		// process already holds, never grants one (restart_pending).
		if s.IP != "" && s.Generation > 0 && (s.Status == DNSOK || st.leases[d.tk.TargetID] == s.Generation) {
			st.leases[d.tk.TargetID] = s.Generation
		} else {
			delete(st.leases, d.tk.TargetID)
		}
	}
	return applied
}

// unverifiedAnswer reports a still-valid answer that this process holds no
// lease for (restart_pending): it is not probed until re-resolved.
func unverifiedAnswer(s DNSState, lease int64, now time.Time) bool {
	return s.IP != "" && (s.Status == DNSOK || s.Status == DNSStale) && s.ExpiresAt.After(now) && lease != s.Generation
}

func stampPtr(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := timefmt.Format(t)
	return &s
}

// customTargets turns stored custom targets into probe targets. A DNS
// target probes only an address this process verified (lease) and only
// while its answer is valid; after a restart it is DNS_STALE
// (restart_pending) until re-resolved. IPv4 targets are also re-checked
// against the current workspace address policy on every refresh.
func (r *Runtime) customTargets(st *wsPing, cfg Config, customs []CustomTarget, states map[string]DNSState, targets []Target, b infra.Bindings, hasAttr bool, now time.Time) ([]CustomView, []Target, []PublishTarget) {
	var views []CustomView
	var ts []Target
	var pub []PublishTarget
	live := map[string]bool{}
	var pols *customPolicySet
	for _, c := range customs {
		v := CustomView{CustomTarget: c}
		if !c.Enabled {
			delete(st.leases, c.ID)
			views = append(views, v)
			continue
		}
		ip, gen, notBefore := "", int64(0), time.Time{}
		if c.Kind == KindIPv4 {
			if pols == nil {
				pols = newCustomPolicySet(cfg.WorkspaceID, cfg, targets, customs, states, b, hasAttr)
			}
			a, err := ParseIPv4(c.Address)
			if err != nil {
				v.DNSStatus, v.DNSError = DNSPolicyBlocked, "custom_ping_invalid_address"
			} else if code, _ := pols.check(a, c.ID); code != PolicyOK {
				v.DNSStatus, v.DNSError = DNSPolicyBlocked, code
			} else {
				k := c.ID + "|" + strconv.FormatInt(c.EndpointRevision, 10)
				live[k] = true
				if _, ok := st.endpointSeen[k]; !ok {
					st.endpointSeen[k] = now
				}
				ip, notBefore = c.Address, st.endpointSeen[k]
			}
		} else {
			s, ok := states[c.ID]
			switch {
			case !ok || s.Address != c.Address || s.EndpointRevision != c.EndpointRevision:
				v.DNSStatus = DNSPending
			default:
				v.DNSStatus, v.DNSError, v.ResolvedIPs, v.Generation = s.Status, s.Error, s.IPs, s.Generation
				v.ActivatedAt, v.ExpiresAt, v.NextRefreshAt = stampPtr(s.ActivatedAt), stampPtr(s.ExpiresAt), stampPtr(s.NextRefreshAt)
				usable := s.IP != "" && (s.Status == DNSOK || s.Status == DNSStale) && s.ExpiresAt.After(now)
				if unverifiedAnswer(s, st.leases[c.ID], now) {
					v.DNSStatus, v.DNSError, usable = DNSStale, "restart_pending", false
				} else if s.IP != "" && !s.ExpiresAt.After(now) {
					v.DNSStatus, v.DNSError = DNSStale, DNSErrTTLExpired
				}
				if usable {
					ip, gen, notBefore = s.IP, s.Generation, s.ActivatedAt
				}
			}
		}
		if ip != "" {
			host := ""
			if c.Kind == KindDNS {
				host = c.Address
			}
			key := "custom:" + c.ID + ":" + strconv.FormatInt(gen, 10)
			if c.Kind == KindIPv4 {
				key = "custom:" + c.ID + ":r" + strconv.FormatInt(c.EndpointRevision, 10)
			}
			v.Key, v.ProbeIP = key, ip
			ts = append(ts, Target{Key: key, ID: c.ID, Job: "custom-ping", Category: CategoryCustom, Group: GroupCustom, Name: c.Name,
				Address: ip, Origin: OriginCustom, CustomID: c.ID, CustomGroup: c.Group, Generation: gen, NotBefore: notBefore, Scope: "ok"})
			pub = append(pub, PublishTarget{ID: c.ID, Name: c.Name, Group: c.Group, IP: ip, Revision: c.EndpointRevision, Generation: gen, Check: c.Check, Host: host})
		}
		views = append(views, v)
	}
	for k := range st.endpointSeen {
		if !live[k] {
			delete(st.endpointSeen, k)
		}
	}
	return views, ts, pub
}

// publishOrRevokeLocked reconciles TargetDir on disk with the Workspace's
// effective publication state and builds a granular PublicationStatus.
// Caller must hold st.commit.
func (r *Runtime) publishOrRevokeLocked(st *wsPing, cfg Config, ws string, cviews []CustomView, results []Result, ownSampled map[string]bool, ts []PublishTarget, now time.Time) (string, PublicationStatus) {
	hasResolved := false
	for _, cv := range cviews {
		if cv.Key != "" {
			hasResolved = true
			break
		}
	}
	byKey := make(map[string]Result, len(results))
	for _, res := range results {
		byKey[res.Key] = res
	}
	// sampled judges the current generation by its own samples: the live
	// statistics of a stitched DNS target include its earlier addresses,
	// which say nothing about whether Prometheus scrapes the new one.
	sampled := func(key string) bool {
		if own, ok := ownSampled[key]; ok {
			return own
		}
		res, ok := byKey[key]
		return ok && res.ValidSamples > 0 && res.SampleAt != nil
	}
	promConsumed := func(filePublished bool) (string, bool) {
		if !filePublished || len(ts) == 0 {
			return PromConsumedDisabled, false
		}
		sampledAny := false
		allSampled := true
		for _, cv := range cviews {
			if cv.Key == "" {
				continue
			}
			if sampled(cv.Key) {
				sampledAny = true
			} else {
				allSampled = false
			}
		}
		if sampledAny && allSampled {
			return PromConsumedConfirmed, true
		}
		return PromConsumedPending, sampledAny
	}

	if r.o.TargetDir == nil {
		pc := PromConsumedDisabled
		ns := false
		if hasResolved {
			// Publication handled externally (e.g. V1 file) - do not claim file ownership.
			pc = PromConsumedUnknown
			for _, cv := range cviews {
				if cv.Key != "" {
					if sampled(cv.Key) {
						ns = true
						break
					}
				}
			}
		}
		return PublishDisabled, PublicationStatus{
			State:                PublishDisabled,
			ResolutionAccepted:   hasResolved,
			FilePublished:        false,
			DurabilityConfirmed:  false,
			PrometheusConsumed:   pc,
			NewGenerationSampled: ns,
		}
	}

	// Revoke whenever disabled, publish=false, or zero publishable targets remain.
	if !cfg.Custom.Publish || !cfg.Custom.Enabled || len(ts) == 0 {
		ex, exErr := r.o.TargetDir.Exists(ws)
		r.mu.Lock()
		st.mu.Lock()
		hadPrev := st.lastPublish != "" || st.retryPending
		prevErr := st.lastErr
		lastAt := st.lastAttemptAt
		lastOK := st.lastSuccessAt
		st.mu.Unlock()
		pend := r.pendingRevokes[ws] != ""
		r.mu.Unlock()
		if !ex && exErr == nil && !hadPrev && !pend {
			return PublishDisabled, PublicationStatus{
				State:               PublishDisabled,
				ResolutionAccepted:  hasResolved,
				FilePublished:       false,
				DurabilityConfirmed: true,
				PrometheusConsumed:  PromConsumedDisabled,
				LastAttemptAt:       stampString(lastAt),
				LastSuccessAt:       stampString(lastOK),
				LastError:           prevErr,
			}
		}
		out, err := r.revokeFileLocked(ws, st)
		r.mu.Lock()
		st.mu.Lock()
		lastAt = st.lastAttemptAt
		lastOK = st.lastSuccessAt
		lastErr := st.lastErr
		retry := st.retryPending
		st.mu.Unlock()
		r.mu.Unlock()
		dur := err == nil && out == PublishRevoked
		stillEx, _ := r.o.TargetDir.Exists(ws)
		return out, PublicationStatus{
			State:               out,
			ResolutionAccepted:  hasResolved,
			FilePublished:       stillEx,
			DurabilityConfirmed: dur,
			PrometheusConsumed:  PromConsumedDisabled,
			RetryPending:        retry,
			LastError:           lastErr,
			LastAttemptAt:       stampString(lastAt),
			LastSuccessAt:       stampString(lastOK),
		}
	}

	body, err := FileSD(ws, ts)
	if err != nil {
		r.publishFailures.Add(1)
		r.mu.Lock()
		st.mu.Lock()
		st.lastAttemptAt = now
		st.lastErr = err.Error()
		st.retryPending = true
		lastOK := st.lastSuccessAt
		prevDigest := st.lastDigest
		st.mu.Unlock()
		r.mu.Unlock()
		ex, _ := r.o.TargetDir.Exists(ws)
		pc, ns := promConsumed(ex)
		return PublishNotWritten, PublicationStatus{
			State:                PublishNotWritten,
			ResolutionAccepted:   hasResolved,
			FilePublished:        ex,
			DurabilityConfirmed:  false,
			PrometheusConsumed:   pc,
			NewGenerationSampled: ns,
			RetryPending:         true,
			LastError:            err.Error(),
			LastAttemptAt:        timefmt.Format(now),
			LastSuccessAt:        stampString(lastOK),
			FileDigest:           prevDigest,
		}
	}

	digest := bodyDigest(body)
	ex, exErr := r.o.TargetDir.Exists(ws)
	r.mu.Lock()
	st.mu.Lock()
	same := exErr == nil && ex && string(body) == st.lastPublish && !st.retryPending
	prevDigest := st.lastDigest
	lastOK := st.lastSuccessAt
	st.mu.Unlock()
	r.mu.Unlock()

	if same {
		pc, ns := promConsumed(true)
		return PublishDone, PublicationStatus{
			State:                PublishDone,
			ResolutionAccepted:   hasResolved,
			FilePublished:        true,
			DurabilityConfirmed:  true,
			PrometheusConsumed:   pc,
			NewGenerationSampled: ns,
			RetryPending:         false,
			LastAttemptAt:        timefmt.Format(now),
			LastSuccessAt:        stampString(lastOK),
			FileDigest:           prevDigest,
		}
	}

	out, pubErr := r.o.TargetDir.Publish(ws, ts)
	r.mu.Lock()
	delete(r.pendingRevokes, ws)
	st.mu.Lock()
	st.lastAttemptAt = now
	if out == PublishDone && pubErr == nil {
		st.lastPublish = string(body)
		st.lastDigest = digest
		st.lastSuccessAt = now
		st.lastErr = ""
		st.retryPending = false
		r.publishes.Add(1)
	} else {
		if pubErr != nil {
			st.lastErr = pubErr.Error()
		}
		st.retryPending = true
		r.publishFailures.Add(1)
		if out == PublishUnconfirmed {
			st.lastPublish = string(body)
			st.lastDigest = digest
		}
	}
	errStr := st.lastErr
	retry := st.retryPending
	curDigest := st.lastDigest
	curSuccess := st.lastSuccessAt
	st.mu.Unlock()
	r.mu.Unlock()

	if pubErr != nil {
		r.o.Logger.Warn("custom ping targets not published", "workspace", ws, "outcome", out, "error", pubErr.Error())
	}
	filePub, _ := r.o.TargetDir.Exists(ws)
	pc, ns := promConsumed(filePub)
	return out, PublicationStatus{
		State:                out,
		ResolutionAccepted:   hasResolved,
		FilePublished:        filePub,
		DurabilityConfirmed:  out == PublishDone && pubErr == nil,
		PrometheusConsumed:   pc,
		NewGenerationSampled: ns,
		RetryPending:         retry,
		LastError:            errStr,
		LastAttemptAt:        timefmt.Format(now),
		LastSuccessAt:        stampString(curSuccess),
		FileDigest:           curDigest,
	}
}

func stampString(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return timefmt.Format(t)
}

// ValidUntilTime is the fixed validity of the view (derived views, such
// as players, inherit it and never extend it).
func (v *View) ValidUntilTime() time.Time { return v.validUntil }

// NewView builds a published view from computed results (tests of the
// domains that read the Ping view; production views come from Refresh).
func NewView(ws string, version, generation int64, validUntil time.Time, results []Result) *View {
	results, candidates := splitCandidates(results)
	v := &View{Workspace: ws, Version: version, ConfigGeneration: generation, Targets: results, candidates: candidates,
		SourceErrors: map[string]string{}, validUntil: validUntil, ValidUntil: timefmt.Format(validUntil), byKey: map[string]int{}}
	for i, r := range results {
		v.byKey[r.Key] = i
	}
	return v
}
