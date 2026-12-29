package players

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/netip"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// PingSource is the published Ping state the players domain derives from.
type PingSource interface {
	Get(ws string) (*ping.View, bool)
}

// Published is one immutable players view.
type Published struct {
	Workspace        string `json:"workspace_id"`
	Version          int64  `json:"version"`
	ConfigGeneration int64  `json:"config_generation"`
	PingVersion      int64  `json:"ping_version"`
	ComputedAt       string `json:"computed_at"`
	ValidUntil       string `json:"valid_until"`
	// ComputeMs is the derivation's wall time (FDB evidence included).
	ComputeMs float64 `json:"compute_ms"`
	// Source is the state of the player-ping data source (UX-03): ok,
	// error (the Prometheus query failed) or no_samples (the query
	// succeeded but no probed seat has a current sample).
	Source string `json:"source"`
	View

	validUntil             time.Time
	full, redacted, screen json.RawMessage
}

// Projection is the big screen projection: layout and seat status
// only, never addresses, MACs, ports or evidence.
type Projection struct {
	Version    int64            `json:"version"`
	ComputedAt string           `json:"computed_at"`
	ValidUntil string           `json:"valid_until"`
	Layout     string           `json:"layout"`
	TeamSize   int              `json:"team_size"`
	Rows       [][]int          `json:"rows"`
	Teams      []ProjectionTeam `json:"teams"`
	Counts     map[string]int   `json:"counts"`
	// Source: see Published.Source (no error text, no address).
	Source string `json:"source"`
	// Outages are the switches that are down with seats on them.
	Outages []ProjectionOutage `json:"outages,omitempty"`
}

// ProjectionOutage is a switch without an answer and the seats it took along.
// Since is the last answer of any of them.
type ProjectionOutage struct {
	Name  string `json:"name"`
	Teams []int  `json:"teams"`
	Seats int    `json:"seats"`
	Since string `json:"since,omitempty"`
}

// Causes of a seat without an answer: its switch is down, its port has no
// link (the cable is out at either end, or the device is off), or neither.
const (
	CauseSwitch = "switch"
	CauseCable  = "cable"
	CauseSilent = "silent"
)

// ProjectionTeam is one team of the projection.
type ProjectionTeam struct {
	Team  int              `json:"team"`
	Seats []ProjectionSeat `json:"seats"`
}

// ProjectionSeat is one seat of the projection.
type ProjectionSeat struct {
	Seat         int      `json:"seat"`
	Status       string   `json:"status"`
	Network      string   `json:"network,omitempty"`
	LatencyLevel string   `json:"latency_level"`
	RTTms        *float64 `json:"rtt_ms"`
	// RTTMeanMs: see SeatEntry.RTTMeanMs (RC.4 D3).
	RTTMeanMs *float64 `json:"rtt_mean_ms"`
	// Loss is the deciding entry's loss (0..1, the V1 player loss window)
	// that decided Status (VB-02: the screen shows the loss % and the
	// colour from one source); nil without a current sample.
	Loss *float64 `json:"loss"`
	// SecondPC: another PC is on the same seat's port of a spare switch.
	SecondPC bool `json:"second_pc,omitempty"`
	// Cause and Since (its last answer) of a seat that is offline.
	Cause string `json:"cause,omitempty"`
	Since string `json:"since,omitempty"`
}

func (p *Published) projection() Projection {
	out := Projection{Version: p.Version, ComputedAt: p.ComputedAt, ValidUntil: p.ValidUntil, Layout: p.Layout.ID,
		TeamSize: p.Layout.TeamSize, Rows: p.Rows, Counts: p.Counts, Source: p.Source}
	outages := map[string]*ProjectionOutage{}
	for _, t := range p.Teams {
		pt := ProjectionTeam{Team: t.Team}
		for _, s := range t.Seats {
			ps := ProjectionSeat{Seat: s.Seat, Status: s.Status, LatencyLevel: "unknown", SecondPC: s.Other != nil}
			// The entry that decided the status (V1: one entry per seat).
			for _, e := range s.Entries {
				if e.Status == s.Status {
					ps.Network, ps.LatencyLevel, ps.RTTms, ps.RTTMeanMs, ps.Loss = e.Network, e.LatencyLevel, e.RTTms, e.RTTMeanMs, e.Loss
					if s.Status == StatusOffline || s.Status == StatusOfflineExpired {
						ps.Cause = s.cause(e.Network, p.downSwitches)
						if !e.lastOK.IsZero() {
							ps.Since = timefmt.Format(e.lastOK)
						}
					}
					break
				}
			}
			if name, down := s.switchDown(p.downSwitches); down && (ps.Cause == CauseSwitch || ps.Cause == CauseCable || s.Status == StatusNotDiscovered) {
				o := outages[s.Port.Device]
				if o == nil {
					o = &ProjectionOutage{Name: name}
					outages[s.Port.Device] = o
				}
				if !slices.Contains(o.Teams, t.Team) {
					o.Teams = append(o.Teams, t.Team)
				}
				o.Seats++
				// The seat that answered last: another may have been off
				// long before its switch.
				if ps.Cause == CauseSwitch && ps.Since > o.Since {
					o.Since = ps.Since
				}
			}
			pt.Seats = append(pt.Seats, ps)
		}
		out.Teams = append(out.Teams, pt)
	}
	for _, a := range slices.Sorted(maps.Keys(outages)) {
		out.Outages = append(out.Outages, *outages[a])
	}
	return out
}

// switchDown says whether the switch of the seat's port is down, and its name.
func (s Seat) switchDown(down map[string]string) (string, bool) {
	if s.Port == nil {
		return "", false
	}
	name, ok := down[s.Port.Device]
	return name, ok
}

func (s Seat) cause(network string, down map[string]string) string {
	if network == NetworkWireless {
		return CauseSilent
	}
	// The last reading of the port: out before the switch went down.
	if s.linkDown {
		return CauseCable
	}
	if _, ok := s.switchDown(down); ok {
		return CauseSwitch
	}
	return CauseSilent
}

// Player data source states.
const (
	SourceOK        = "ok"
	SourceError     = "error"
	SourceNoSamples = "no_samples"
)

// SourceState is the player data source state of a view built from a Ping
// view whose player-ping query ended with fetchErr: error when the query
// failed; no_samples when it succeeded but every probed seat entry lacks
// a current sample (Prometheus serves only old or no data); ok otherwise,
// including a view without probed seats.
func SourceState(fetchErr string, v View) string {
	if fetchErr != "" {
		return SourceError
	}
	measured, missing := 0, 0
	for _, t := range v.Teams {
		for _, s := range t.Seats {
			for _, e := range s.Entries {
				switch {
				case e.PingKey == "":
				case e.PingState == "" || e.PingState == "stale" || e.PingState == "unknown" || e.PingState == ping.StateExpired:
					missing++
				default:
					measured++
				}
			}
		}
	}
	if measured == 0 && missing > 0 {
		return SourceNoSamples
	}
	return SourceOK
}

// ScreenBody is the serialised projection.
func (p *Published) ScreenBody() json.RawMessage { return p.screen }

// Body returns the serialised view for the reader.
func (p *Published) Body(identityValues bool) json.RawMessage {
	if identityValues {
		return p.full
	}
	return p.redacted
}

// Expired compares the fixed validity with now (a read never extends it).
func (p *Published) Expired(now time.Time) bool { return !now.Before(p.validUntil) }

// ValidUntilTime is the fixed validity.
func (p *Published) ValidUntilTime() time.Time { return p.validUntil }

type wsState struct {
	cfg        Config
	gen        int64
	cur        *Published
	ver        int64
	built      int64 // ping version built from
	pingGen    int64 // ping config generation built from
	targets    []ping.Target
	pubStatus  PublicationStatus
	pubDigest  string
	pubAttempt time.Time
	// places are the ports chosen for the seats that have several.
	places map[SeatKey]portRef
	// pubGen is the generation whose target set the file durably holds
	// (published or revoked); any other value forces a publish.
	pubGen int64
	// seen are the dynamically discovered players (by address) with the
	// time a lookup last found them, for seenGen; an incomplete discovery
	// keeps the ones it could not read (see carryDiscovered).
	seen    map[string]seenEntry
	seenGen int64
	// guests are the wireless devices of the last complete discovery and
	// wireless the MAC of every address in the wireless ranges.
	guests   []Guest
	wireless map[string]string
	// ok is the newest trusted successful probe of each probed identity
	// (okKey), for the red grace; bounded to the entries of the last
	// refresh and reset with the configuration generation (seenGen).
	ok map[string]okRec
	// red redacts the successive views (most seats repeat from one
	// refresh to the next).
	red *infra.RedactCache
}

type seenEntry struct {
	e  Entry
	at time.Time // when discovery last found it (kept for a retained entry)
	// mac is the MAC the address had when it was found: a retained entry
	// ends as soon as current ARP shows another MAC for the address.
	mac string
	// macAddrs are the addresses that MAC had then (a new lease beside the
	// old one): only another address than these means it moved.
	macAddrs []string
}

// okRec is the trusted success record of one identity: since is when a
// new MAC took the address over (samples before it are another device's;
// zero: no known takeover), last the newest successful probe after since.
type okRec struct {
	mac         string
	since, last time.Time
}

func okKey(e Entry) string {
	return e.Address + "|" + strconv.Itoa(e.Team) + "|" + strconv.Itoa(e.Seat) + "|" + e.Network
}

// trustedResults indexes the player-ping results that are a trusted
// measurement (scope ok, state up, degraded or down; never stale,
// unknown or expired, never a failed source) by okKey.
func trustedResults(results []ping.Result, srcErr string, now time.Time) map[string]ping.Result {
	out := map[string]ping.Result{}
	if srcErr != "" {
		return out
	}
	for _, r := range results {
		if r.Job != infra.PlayerPingJob || (r.Scope != "ok" && r.Scope != "") || r.Expired(now) {
			continue
		}
		switch r.State {
		case "stale", "unknown", ping.StateExpired:
			continue
		}
		out[okKey(Entry{Address: r.Address, Team: r.Team, Seat: r.Seat, Network: r.Network})] = r
	}
	return out
}

// newestOK is the newest valid successful probe of r at or after since.
func newestOK(r ping.Result, since time.Time) time.Time {
	var last time.Time
	for _, p := range r.Trend {
		if !p.Valid || !p.OK {
			continue
		}
		at, err := timefmt.Parse(p.At)
		if err != nil || at.Before(since) {
			continue
		}
		if at.After(last) {
			last = at
		}
	}
	return last
}

// observe updates the success record of identity e: a different current
// MAC for the address starts a new record (the previous device's samples
// never count); a trusted result adds its newest successful probe.
func observe(rec okRec, mac string, r ping.Result, has bool, now time.Time) okRec {
	if rec.mac != "" && mac != "" && rec.mac != mac {
		rec = okRec{since: now}
	}
	if mac != "" {
		rec.mac = mac
	}
	if has {
		if at := newestOK(r, rec.since); at.After(rec.last) && !at.After(now.Add(time.Minute)) {
			rec.last = at
		}
	}
	return rec
}

// Runtime derives the players view of each Workspace from its published
// Ping view and dynamic discovery sources; it is the Ping runtime's TargetSource for player-ping.
type Runtime struct {
	Ping            PingSource
	FDB             FDBLookup
	ARP             ARPLookup
	SeatPorts       SeatPortLookup
	Store           *storage.Store
	TargetDir       *TargetDir
	ActiveWorkspace func(context.Context, string) (bool, error)
	Now             func() time.Time
	Logger          *slog.Logger
	// Validator checks, before a file is written, that no player target is
	// occupied by another Workspace or another domain (configured or
	// custom targets, B0 device holders); nil: no occupancy check.
	Validator PlayerTargetValidator

	// commit serialises the configuration generation check with every
	// file write and seat binding write (Apply holds it too).
	commit        sync.Mutex
	mu            sync.Mutex
	ws            map[string]*wsState
	gen           int64
	pendingRevoke map[string]string
	orphanErrs    map[string]string
	// winDirty: the probe authorization windows (B3-R3) could not be
	// synchronised; every refresh retries a full synchronisation.
	winDirty bool
}

// windowSyncTimeout bounds one probe window synchronisation.
const windowSyncTimeout = 5 * time.Second

func targetAddrs(ts []ping.Target) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Address)
	}
	return out
}

// syncWindowsLocked persists the probe authorization windows of the
// offered player targets (B3-R3): ws empty synchronises every Workspace
// (closing those of removed or disabled ones), otherwise only ws, to
// addrs. The window follows the target offered to the Ping runtime,
// independent of the physical seat binding and of any sample. A failure
// leaves winDirty set (System Health: player_window_sync_pending) and the
// next refresh retries; the caller must not offer a target whose window
// was not written. Caller holds r.commit.
//
// Recovery is by re-derivation: the retry state lives in memory, and a
// restarted process re-synchronises every Workspace's windows from the
// targets it offers (none until validated) at its first Apply, closing
// any window a previous process left open.
func (r *Runtime) syncWindowsLocked(ws string, addrs []string) error {
	if r.Store == nil {
		return nil
	}
	want := map[string][]string{}
	var scope map[string]bool
	r.mu.Lock()
	if ws == "" || r.winDirty {
		for id, st := range r.ws {
			want[id] = targetAddrs(st.targets)
		}
		if ws != "" {
			want[ws] = addrs
		}
	} else {
		want[ws] = addrs
		scope = map[string]bool{ws: true}
	}
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), windowSyncTimeout)
	defer cancel()
	err := ping.SyncPlayerWindows(ctx, r.Store, want, scope, r.now())
	r.mu.Lock()
	r.winDirty = err != nil
	r.mu.Unlock()
	if err != nil && r.Logger != nil {
		r.Logger.Warn("player probe window sync failed", "error", err.Error())
	}
	return err
}

// WindowSyncPending reports whether the last probe window synchronisation
// failed (retried on every refresh).
func (r *Runtime) WindowSyncPending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.winDirty
}

// PlayerTargetValidator returns the targets free to publish and the
// dropped ones with their reason; an error means nothing was verified.
type PlayerTargetValidator interface {
	ValidatePlayerTargets(ctx context.Context, ws string, ts []ping.Target) ([]ping.Target, map[string]string, error)
}

// displayOnly reports whether a and b differ only in the stage order (team
// order and its rows) and the players per team, which are display metadata
// of the seats (seat discovery and targets never depend on them).
func displayOnly(a, b Config) bool {
	b.Order, b.Rows, b.Layout.TeamSize = a.Order, a.Rows, a.Layout.TeamSize
	return cfgEqual(a, b)
}

func cfgEqual(a, b Config) bool {
	return a.Enabled == b.Enabled && a.Layout.ID == b.Layout.ID && a.Layout.TeamSize == b.Layout.TeamSize &&
		a.FDBMaxAge == b.FDBMaxAge && a.ARPMaxAge == b.ARPMaxAge && a.OfflineGrace == b.OfflineGrace &&
		slices.Equal(a.Order, b.Order) && slices.EqualFunc(a.Rows, b.Rows, slices.Equal) && slices.Equal(a.Static, b.Static) &&
		slices.Equal(a.WiredCIDRs, b.WiredCIDRs) && slices.Equal(a.WirelessCIDRs, b.WirelessCIDRs) &&
		maps.Equal(a.MACs, b.MACs) && maps.Equal(a.SeatPorts, b.SeatPorts) && maps.Equal(a.FDBIDs, b.FDBIDs)
}

func targetsEqual(a, b []ping.Target) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key || a[i].Team != b[i].Team || a[i].Seat != b[i].Seat || a[i].Network != b[i].Network || a[i].Candidate != b[i].Candidate {
			return false
		}
	}
	return true
}

// Apply replaces the configurations while preserving published views for
// Workspaces whose players configuration did not change (B3-R06). It runs
// in the commit section: no refresh writes a file or a seat binding of a
// replaced or removed configuration once Apply returns, and removal
// failures are retained and retried (B3-R2-1).
func (r *Runtime) Apply(cfgs map[string]Config) {
	r.commit.Lock()
	defer r.commit.Unlock()
	r.mu.Lock()
	if r.ws == nil {
		r.ws = map[string]*wsState{}
	}
	if r.pendingRevoke == nil {
		r.pendingRevoke = map[string]string{}
	}
	r.gen++
	for ws := range r.ws {
		if c, ok := cfgs[ws]; !ok || !c.Enabled {
			delete(r.ws, ws)
			r.pendingRevoke[ws] = ""
		}
	}
	for ws, c := range cfgs {
		if !c.Enabled {
			continue
		}
		delete(r.pendingRevoke, ws)
		st := r.ws[ws]
		if st != nil && cfgEqual(st.cfg, c) {
			continue
		}
		if st != nil && displayOnly(st.cfg, c) {
			// RC.4 H2: only the stage order changed. Seats, identities,
			// probe targets and the red grace do not depend on it: keep
			// the generation, the view and the published targets; the
			// next refresh draws the new order.
			st.cfg = c
			continue
		}
		if st == nil {
			st = &wsState{pubStatus: PublicationStatus{State: ping.PublishDisabled}, red: &infra.RedactCache{}}
			r.ws[ws] = st
		}
		// Configuration changed: invalidate the previous view and offer
		// no target until the next refresh has validated the new set
		// (C-R02: static targets pass the same occupancy check and window
		// write as discovered ones); the file is republished under the
		// new generation (pubGen differs) even when the set is equal.
		st.cfg, st.gen, st.cur, st.built, st.pingGen = c, r.gen, nil, 0, 0
		st.guests, st.wireless = nil, nil
		st.targets = nil
		st.pubDigest = ""
	}
	r.mu.Unlock()
	r.retryRevokesLocked()
	// Disabled, removed and changed configurations: the probe windows follow
	// the targets offered now.
	r.syncWindowsLocked("", nil)
}

// retryRevokesLocked removes the files of removed Workspaces and orphan
// files; failures stay pending with their error. Caller holds r.commit.
func (r *Runtime) retryRevokesLocked() {
	if r.TargetDir == nil {
		r.mu.Lock()
		r.pendingRevoke = map[string]string{}
		r.mu.Unlock()
		return
	}
	r.mu.Lock()
	var pending, active []string
	for ws := range r.pendingRevoke {
		pending = append(pending, ws)
	}
	for ws := range r.ws {
		active = append(active, ws)
	}
	r.mu.Unlock()
	sort.Strings(pending)
	failed := map[string]string{}
	for _, ws := range pending {
		if outcome, err := r.TargetDir.Remove(ws); err != nil || outcome != ping.PublishRevoked {
			msg := outcome
			if err != nil {
				msg = err.Error()
			}
			failed[ws] = msg
			if r.Logger != nil {
				r.Logger.Warn("revoke player target file failed", "error", msg)
			}
		}
	}
	orphans := map[string]string{}
	failedNames := map[string]bool{}
	for ws := range failed {
		failedNames[filepath.Base(r.TargetDir.Path(ws))] = true
	}
	for name, err := range r.TargetDir.RevokeOrphans(active) {
		if failedNames[name] {
			continue // already pending as the removed Workspace's file
		}
		orphans[name] = err.Error()
		if r.Logger != nil {
			r.Logger.Warn("revoke orphan player target file failed", "file", name, "error", err.Error())
		}
	}
	r.mu.Lock()
	r.pendingRevoke, r.orphanErrs = failed, orphans
	r.mu.Unlock()
}

// PendingRevokes is the number of player target files whose removal failed
// and is retried on every refresh (removed Workspaces and orphans).
func (r *Runtime) PendingRevokes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pendingRevoke) + len(r.orphanErrs)
}

// PingTargets implements ping.TargetSource.
func (r *Runtime) PingTargets(ws string) []ping.Target {
	r.mu.Lock()
	st := r.ws[ws]
	var out []ping.Target
	if st != nil {
		out = append([]ping.Target(nil), st.targets...)
	}
	r.mu.Unlock()
	return out
}

// Get returns the published view (no I/O).
func (r *Runtime) Get(ws string) (*Published, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.ws[ws]
	if st == nil || st.cur == nil {
		return nil, false
	}
	return st.cur, true
}

// Enabled reports whether the Workspace has a players configuration.
func (r *Runtime) Enabled(ws string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ws[ws] != nil
}

// PublicationStatuses returns a snapshot of target file publication states.
func (r *Runtime) PublicationStatuses() map[string]PublicationStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]PublicationStatus, len(r.ws))
	for ws, st := range r.ws {
		out[ws] = st.pubStatus
	}
	return out
}

func (r *Runtime) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Refresh updates discovery targets and rebuilds Workspaces whose Ping view or targets changed.
func (r *Runtime) Refresh(ctx context.Context) {
	r.commit.Lock()
	if r.PendingRevokes() > 0 {
		r.retryRevokesLocked()
	}
	if r.WindowSyncPending() {
		r.syncWindowsLocked("", nil)
	}
	r.commit.Unlock()

	r.mu.Lock()
	type job struct {
		ws  string
		cfg Config
		gen int64
	}
	var jobs []job
	for ws, st := range r.ws {
		jobs = append(jobs, job{ws, st.cfg, st.gen})
	}
	r.mu.Unlock()
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ws < jobs[j].ws })

	for _, j := range jobs {
		now := r.now()
		began := time.Now()

		// Discovery and the view build read the same MACs' FDB evidence
		// with the same policy and time: each is looked up once per job.
		fdb := r.FDB
		if fdb != nil {
			fdb = newFDBMemo(fdb, j.ws, inventory.FDBEvidencePolicy{FDBIDs: j.cfg.FDBIDs, MaxAge: j.cfg.FDBMaxAge}, now)
		}

		// The confirmed bindings say where each seat was before a restart.
		var pins map[SeatKey]SeatPortMeta
		var pinsErr error
		if r.Store != nil {
			pins, pinsErr = loadPins(ctx, r.Store, j.ws)
		}
		// Discover active seat ports and dynamic wired/wireless player candidates.
		disc := discover(ctx, j.ws, j.cfg, r.ARP, r.SeatPorts, fdb, r.seatPlaces(j.ws, pins), now)
		r.keepSeatPlaces(j.ws, &disc)
		var prevResults []ping.Result
		var srcErr string
		if pv0, ok := r.Ping.Get(j.ws); ok {
			prevResults, srcErr = withCandidates(pv0), pv0.SourceErrors[infra.PlayerPingJob]
			if !pv0.ValidUntilTime().After(now) {
				srcErr = "ping_view_expired"
			}
		}
		r.chooseAddresses(j.ws, j.gen, j.cfg, &disc, prevResults, srcErr, now)
		r.carryDiscovered(j.ws, j.gen, j.cfg, &disc, prevResults, srcErr, now)
		if r.Store != nil {
			if pinsErr != nil {
				disc.Warnings = append(disc.Warnings, "seat_binding_lookup_failed")
				disc.PinsUnavailable = true
			}
			disc.Pins = releasedPins(pins, &disc)
		}
		nextTargets := withCandidateTargets(TargetsFromEntries(disc.Static, disc.Wired, disc.Wireless), disc.Candidates)
		nextTargets = withGuests(nextTargets, r.keepWireless(j.ws, j.gen, &disc))

		// Occupancy check of every player target before it is offered to
		// the Ping runtime or written to the file.
		var verr error
		if r.Validator != nil && len(nextTargets) > 0 {
			var dropped map[string]string
			nextTargets, dropped, verr = r.Validator.ValidatePlayerTargets(ctx, j.ws, nextTargets)
			disc.Occupied = dropped
			for _, addr := range sortedKeys(dropped) {
				disc.Warnings = append(disc.Warnings, "player_target_"+dropped[addr]+":"+addr)
			}
		}

		targetsChanged, ok := r.commitTargets(ctx, j.ws, j.gen, nextTargets, verr, now)
		if !ok {
			continue
		}

		pv, ok := r.Ping.Get(j.ws)
		if !ok {
			continue
		}

		r.mu.Lock()
		st := r.ws[j.ws]
		if st == nil || st.gen != j.gen {
			r.mu.Unlock()
			continue
		}
		// Reject stale Ping generations/versions or skip unchanged static-only refreshes.
		if pv.Version < st.built && pv.ConfigGeneration <= st.pingGen || pv.ConfigGeneration < st.pingGen {
			r.mu.Unlock()
			continue
		}
		// A display-only order or players-per-team change (Apply kept the
		// generation) is redrawn at once, without waiting for new Ping data.
		fresh := st.cur != nil && st.built == pv.Version && st.pingGen == pv.ConfigGeneration && !targetsChanged &&
			slices.Equal(st.cur.Order, j.cfg.Order) && st.cur.Layout.TeamSize == j.cfg.Layout.TeamSize
		r.mu.Unlock()
		if fresh {
			continue
		}

		// Merge discovered seat ports and seat entries into BuildWithDiscovery.
		v := BuildWithDiscovery(ctx, j.ws, j.cfg, disc, ping.ExpireResults(withCandidates(pv), pv.ValidUntilTime(), now), fdb, now)
		vu := pv.ValidUntilTime()
		if !disc.EarliestExp.IsZero() && disc.EarliestExp.Before(vu) {
			vu = disc.EarliestExp
		}

		p := &Published{
			Workspace: j.ws, ConfigGeneration: j.gen, PingVersion: pv.Version,
			ComputedAt: timefmt.Format(now), View: v, validUntil: vu, Source: SourceState(pv.SourceErrors[infra.PlayerPingJob], v),
			ComputeMs: float64(time.Since(began).Microseconds()) / 1000,
		}
		p.ValidUntil = timefmt.Format(p.validUntil)

		// Verify workspace activity / generation before persisting bindings or publishing.
		if r.ActiveWorkspace != nil {
			if active, err := r.ActiveWorkspace(ctx, j.ws); err != nil || !active {
				continue
			}
		}

		r.mu.Lock()
		st = r.ws[j.ws]
		if st == nil || st.gen != j.gen {
			r.mu.Unlock()
			continue
		}
		if curPV, ok2 := r.Ping.Get(j.ws); ok2 && (curPV.ConfigGeneration > pv.ConfigGeneration || curPV.Version > pv.Version) {
			r.mu.Unlock()
			continue
		}
		st.ver++
		p.Version = st.ver
		redCache := st.red
		r.mu.Unlock()

		full, err := json.Marshal(p)
		if err != nil {
			continue
		}
		red, err := redCache.Redact(full, pv.RedactKey())
		if err != nil {
			continue
		}
		screen, err := json.Marshal(p.projection())
		if err != nil {
			continue
		}
		p.full, p.redacted, p.screen = full, red, screen

		// Seat bindings and the published view commit under the
		// generation fence: a replaced configuration writes neither.
		r.commit.Lock()
		r.mu.Lock()
		st = r.ws[j.ws]
		okGen := st != nil && st.gen == j.gen
		r.mu.Unlock()
		if !okGen {
			r.commit.Unlock()
			continue
		}
		if r.Store != nil && !disc.PinsUnavailable {
			if err := syncSeatBindings(ctx, r.Store, j.ws, v, disc.SeatPorts, disc.SeatPortMeta, now); err != nil {
				if r.Logger != nil {
					r.Logger.Warn("sync player seat bindings failed", "workspace", j.ws, "error", err.Error())
				}
			}
		}
		r.mu.Lock()
		if st = r.ws[j.ws]; st != nil && st.gen == j.gen && (st.cur == nil || st.cur.Version < p.Version) {
			st.cur, st.built, st.pingGen = p, pv.Version, pv.ConfigGeneration
		}
		r.mu.Unlock()
		r.commit.Unlock()
	}
}

// seatPlaces is where every seat is so far: what this process chose last, or
// the confirmed binding from before it started.
func (r *Runtime) seatPlaces(ws string, pins map[SeatKey]SeatPortMeta) map[SeatKey]portRef {
	out := map[SeatKey]portRef{}
	for k, p := range pins {
		out[k] = portRef{p.DeviceID, p.PortID}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.ws[ws]; st != nil {
		maps.Copy(out, st.places)
	}
	return out
}

func (r *Runtime) keepSeatPlaces(ws string, disc *DiscoverResult) {
	places := map[SeatKey]portRef{}
	for _, k := range disc.Spares {
		if m := disc.SeatPortMeta[k]; m.PortID != "" {
			places[k] = portRef{m.DeviceID, m.PortID}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.ws[ws]; st != nil {
		st.places = places
	}
}

// releasedPins leaves out the bindings a seat may leave: one with a spare
// port, and one whose port is on a switch that is not the seat's any more (a
// spare put in its place while this process was not running). A port replaced
// within the switch still keeps its binding.
func releasedPins(pins map[SeatKey]SeatPortMeta, disc *DiscoverResult) map[SeatKey]SeatPortMeta {
	out := maps.Clone(pins)
	for _, k := range disc.Spares {
		delete(out, k)
	}
	maps.DeleteFunc(out, func(k SeatKey, p SeatPortMeta) bool {
		return disc.SeatPorts[k].Origin == SeatPortIfAlias && disc.SeatPortMeta[k].DeviceID != p.DeviceID
	})
	return out
}

// fdbMemo answers the FDB evidence of each MAC once per refresh job (one
// B0 read transaction per lookup otherwise). Only successful lookups with
// the job's Workspace, policy and time are kept; a failed one is retried.
type fdbMemo struct {
	inner FDBLookup
	ws    string
	pol   inventory.FDBEvidencePolicy
	now   time.Time
	m     map[string][]collect.FDBEvidenceLocation
}

func newFDBMemo(inner FDBLookup, ws string, pol inventory.FDBEvidencePolicy, now time.Time) *fdbMemo {
	return &fdbMemo{inner: inner, ws: ws, pol: pol, now: now, m: map[string][]collect.FDBEvidenceLocation{}}
}

func (f *fdbMemo) LookupFDBEvidence(ctx context.Context, ws, mac string, p inventory.FDBEvidencePolicy, now time.Time) ([]collect.FDBEvidenceLocation, error) {
	same := ws == f.ws && now.Equal(f.now) && p.MaxAge == f.pol.MaxAge && p.ContinuityMax == f.pol.ContinuityMax && maps.Equal(p.FDBIDs, f.pol.FDBIDs)
	if !same {
		return f.inner.LookupFDBEvidence(ctx, ws, mac, p, now)
	}
	if locs, ok := f.m[mac]; ok {
		return locs, nil
	}
	locs, err := f.inner.LookupFDBEvidence(ctx, ws, mac, p, now)
	if err == nil {
		f.m[mac] = locs
	}
	return locs, err
}

// carryDiscovered keeps players that an incomplete discovery could not
// read, and players within the red grace (V1 PLAYER_OFFLINE_GRACE_SECONDS).
//
// Incomplete discovery: a failed seat port, ARP or FDB lookup is unknown,
// not "gone": a dynamically discovered player missing from this result
// stays (no occupancy, file or window churn) while a lookup found it within
// ARPMaxAge, unless a fresh entry now holds its address or seat.
//
// Red grace: a complete discovery that no longer finds a player (a PC
// rebooting, a cable pulled) keeps it, still probed, while
// min(last trusted success, last discovery) + grace is ahead: never past
// the grace since discovery last confirmed it, so a reachable address
// alone never keeps a seat. It ends at once, without waiting, when
// another entry holds the address or the seat (new IP, IP reassigned),
// when current ARP shows another MAC for the address or its MAC appears on
// another address (device replaced, staff device on the old IP), or when
// the configuration generation changed. A player never successfully
// probed is not retained. While the player-ping source fails nothing
// ends on elapsed time (no trusted measurement), only on identity.
//
// LastOK (for the red / grey seat state) is filled for every probed entry.
func (r *Runtime) carryDiscovered(ws string, gen int64, c Config, disc *DiscoverResult, results []ping.Result, srcErr string, now time.Time) {
	maxAge := c.ARPMaxAge
	if maxAge <= 0 {
		maxAge = 5 * time.Minute
	}
	grace := c.OfflineGrace
	disc.Grace = grace
	disc.LastOK = map[string]time.Time{}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.ws[ws]
	if st == nil || st.gen != gen {
		return
	}
	prev, prevOK := st.seen, st.ok
	if st.seenGen != gen {
		prev, prevOK = nil, nil
	}
	trusted := trustedResults(results, srcErr, now)
	nextOK := map[string]okRec{}
	next := map[string]seenEntry{}
	addrs := map[string]bool{}
	seats := map[[3]string]bool{}
	// macAt: every address a MAC currently has (current ARP and
	// configured bindings): a retained player whose MAC now answers on
	// another address took that address.
	macAt := map[string][]string{}
	for a, m := range disc.MACs {
		if m != "" {
			macAt[m] = append(macAt[m], a.String())
		}
	}
	mark := func(es []Entry) {
		for _, e := range es {
			addrs[e.Address] = true
			seats[[3]string{strconv.Itoa(e.Team), strconv.Itoa(e.Seat), e.Network}] = true
		}
	}
	mark(disc.Static)
	mark(disc.Wired)
	mark(disc.Wireless)
	macOf := func(addr string) string {
		if a, err := netip.ParseAddr(addr); err == nil {
			return disc.MACs[a]
		}
		return ""
	}
	track := func(e Entry) {
		k := okKey(e)
		res, has := trusted[k]
		rec := observe(prevOK[k], macOf(e.Address), res, has, now)
		nextOK[k] = rec
		if !rec.last.IsZero() {
			disc.LastOK[e.Address] = rec.last
		}
	}
	for _, es := range [][]Entry{disc.Static, disc.Wired, disc.Wireless} {
		for _, e := range es {
			track(e)
		}
	}
	for _, es := range [][]Entry{disc.Wired, disc.Wireless} {
		for _, e := range es {
			mac := macOf(e.Address)
			next[e.Address] = seenEntry{e: e, at: now, mac: mac, macAddrs: macAt[mac]}
		}
	}
	keys := make([]string, 0, len(prev))
	for a := range prev {
		keys = append(keys, a)
	}
	sort.Strings(keys)
	add := func(p seenEntry, e Entry) {
		next[e.Address] = p
		if e.Network == NetworkWireless {
			disc.Wireless = append(disc.Wireless, e)
		} else {
			disc.Wired = append(disc.Wired, e)
		}
		if a, err := netip.ParseAddr(e.Address); err == nil && disc.MACs[a] == "" && p.mac != "" {
			disc.MACs[a] = p.mac
		}
		addrs[e.Address] = true
		seats[[3]string{strconv.Itoa(e.Team), strconv.Itoa(e.Seat), e.Network}] = true
	}
	for _, a := range keys {
		p := prev[a]
		sk := [3]string{strconv.Itoa(p.e.Team), strconv.Itoa(p.e.Seat), p.e.Network}
		if addrs[a] || seats[sk] {
			continue // another entry holds the address or the seat
		}
		// R01: contradicting identity evidence ends the old binding before
		// any retention (incomplete discovery or the red grace): the
		// address answering with another MAC, or the MAC answering on
		// another address. Absent evidence (ARP did not see the address)
		// is not a contradiction.
		cur := macOf(a)
		if cur != "" && p.mac != "" && cur != p.mac {
			disc.Revoked++
			continue // the address now belongs to another device
		}
		moved := false
		for _, other := range macAt[p.mac] {
			moved = moved || (p.mac != "" && other != a && !slices.Contains(p.macAddrs, other))
		}
		if moved {
			disc.Revoked++
			continue // the device took another address
		}
		if disc.Incomplete && now.Sub(p.at) <= maxAge {
			e := p.e
			add(p, e)
			// Keep the success record current while carried, so the red
			// grace runs from the newest success, not the last full
			// discovery.
			k := okKey(e)
			res, has := trusted[k]
			if rec := observe(prevOK[k], cur, res, has, now); has || !rec.last.IsZero() || rec.mac != "" {
				nextOK[k] = rec
				if !rec.last.IsZero() {
					disc.LastOK[e.Address] = rec.last
				}
			}
			disc.EarliestExp = minExp(disc.EarliestExp, p.at.Add(maxAge))
			disc.Carried++
			continue
		}
		// Red grace: identity was checked above; now time.
		k := okKey(p.e)
		res, has := trusted[k]
		rec := observe(prevOK[k], cur, res, has, now)
		if rec.last.IsZero() || grace <= 0 {
			continue // never successfully probed: not retained
		}
		start := rec.last
		if p.at.Before(start) {
			start = p.at
		}
		deadline := start.Add(grace)
		if srcErr == "" && !now.Before(deadline) {
			continue // past the grace: the seat turns grey
		}
		e := p.e
		e.Retained = true
		add(p, e)
		nextOK[k] = rec
		disc.LastOK[e.Address] = rec.last
		disc.EarliestExp = minExp(disc.EarliestExp, deadline)
		disc.Retained++
	}
	if disc.Carried > 0 {
		disc.Warnings = append(disc.Warnings, "discovery_incomplete_kept_previous:"+strconv.Itoa(disc.Carried))
	}
	if disc.Carried > 0 || disc.Retained > 0 {
		sortEntries(disc.Wired)
		sortEntries(disc.Wireless)
	}
	st.seen, st.seenGen, st.ok = next, gen, nextOK
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// commitTargets applies the validated target set and writes the file in one
// commit section with the generation check: a replaced or removed
// configuration never has its targets published after Apply. ok is false
// when the job is fenced or the Workspace is inactive.
func (r *Runtime) commitTargets(ctx context.Context, ws string, gen int64, targets []ping.Target, verr error, now time.Time) (changed, ok bool) {
	r.commit.Lock()
	defer r.commit.Unlock()
	r.mu.Lock()
	st := r.ws[ws]
	if st == nil || st.gen != gen {
		r.mu.Unlock()
		return false, false
	}
	r.mu.Unlock()

	if r.ActiveWorkspace != nil {
		active, err := r.ActiveWorkspace(ctx, ws)
		if err != nil {
			// Unknown is not inactive: a failed read (busy database,
			// timeout) keeps the current offer and file, records the
			// failure and lets the next refresh retry. Revoking here would
			// drop every player probe on one transient error.
			r.mu.Lock()
			if st = r.ws[ws]; st != nil && st.gen == gen {
				st.pubStatus.LastError = "active_workspace_check_failed: " + err.Error()
				st.pubStatus.LastAttemptAt = timefmt.Format(now.UTC())
			}
			r.mu.Unlock()
			return false, false
		}
		if !active {
			// Inactive: offer no target and revoke the file.
			r.mu.Lock()
			had := r.winDirty
			if st = r.ws[ws]; st != nil && st.gen == gen {
				had = had || len(st.targets) > 0
				st.targets = nil
			}
			r.mu.Unlock()
			if had {
				r.syncWindowsLocked(ws, nil)
			}
			if r.TargetDir != nil {
				r.writeFileLocked(ws, gen, nil, now)
			}
			return false, false
		}
	}
	if verr != nil {
		// Nothing verified: the previously validated set stays; the
		// failure is observable and the next refresh retries.
		r.mu.Lock()
		if st = r.ws[ws]; st != nil && st.gen == gen {
			nowStr := timefmt.Format(now.UTC())
			st.pubStatus.State, st.pubStatus.LastError, st.pubStatus.LastAttemptAt = ping.PublishNotWritten, "target validation: "+verr.Error(), nowStr
			st.pubStatus.FilePublished, st.pubStatus.DurabilityConfirmed = false, false
			st.pubGen = 0
		}
		r.mu.Unlock()
		return false, true
	}

	r.mu.Lock()
	changed = !targetsEqual(st.targets, targets)
	old := append([]ping.Target(nil), st.targets...)
	r.mu.Unlock()
	var werr error
	if changed {
		// Windows first: a target is never offered without its window
		// (a removed one may be pending for one refresh, never read).
		if werr = r.syncWindowsLocked(ws, targetAddrs(targets)); werr != nil {
			// C-R02: no new target enters the offer or the file; only the
			// previous targets that are still validated (their windows
			// were written when they were offered) stay.
			targets = keepAuthorized(old, targets)
			changed = !targetsEqual(old, targets)
		}
	}
	r.mu.Lock()
	if changed {
		st.targets = targets
	}
	need := r.TargetDir != nil && (changed || st.pubGen != gen)
	r.mu.Unlock()
	if need {
		r.writeFileLocked(ws, gen, targets, now)
	}
	if werr != nil {
		r.mu.Lock()
		if st = r.ws[ws]; st != nil && st.gen == gen {
			st.pubStatus.LastError = "window_sync_failed: " + werr.Error()
		}
		r.mu.Unlock()
	}
	return changed, true
}

// keepAuthorized is the part of the previous offer that the new validated
// set still contains (same key, address and seat).
func keepAuthorized(old, next []ping.Target) []ping.Target {
	type id struct {
		key, addr  string
		team, seat int
	}
	in := make(map[id]bool, len(next))
	for _, t := range next {
		in[id{t.Key, t.Address, t.Team, t.Seat}] = true
	}
	var out []ping.Target
	for _, t := range old {
		if in[id{t.Key, t.Address, t.Team, t.Seat}] {
			out = append(out, t)
		}
	}
	return out
}

// writeFileLocked publishes (or, for an empty set, revokes) the file and
// records the outcome. Caller holds r.commit and checked the generation.
func (r *Runtime) writeFileLocked(ws string, gen int64, targets []ping.Target, now time.Time) {
	outcome, digest, err := r.TargetDir.Publish(ws, targets)
	nowStr := timefmt.Format(now.UTC())
	settled := err == nil && (outcome == ping.PublishDone || outcome == ping.PublishRevoked)
	ps := PublicationStatus{
		State:               outcome,
		FilePublished:       outcome == ping.PublishDone && len(targets) > 0,
		DurabilityConfirmed: settled,
		TargetsCount:        len(targets),
		LastAttemptAt:       nowStr,
		FileDigest:          digest,
	}
	if err != nil {
		ps.LastError = err.Error()
		if r.Logger != nil {
			r.Logger.Warn("player target file not settled", "workspace", ws, "state", outcome, "error", err.Error())
		}
	} else {
		ps.LastSuccessAt = nowStr
	}

	r.mu.Lock()
	if st := r.ws[ws]; st != nil && st.gen == gen {
		st.pubStatus, st.pubDigest, st.pubAttempt = ps, digest, now
		st.pubGen = 0
		if settled {
			st.pubGen = gen
		}
	}
	r.mu.Unlock()
}

// Run refreshes every interval until ctx ends.
func (r *Runtime) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		r.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
