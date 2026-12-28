// Package notify evaluates alert signals per Workspace and delivers
// notifications to Feishu (V2.0-E E3).
//
// Contract (V1 parity, alertmanager-feishu-bridge + feishu_bridge):
//   - an alert fires only after the problem persisted for the sustain
//     period of its class; one notification per firing episode
//     (deduplicated by key);
//   - a recovery is notified only after OK persisted for the recover
//     period of its class (0: at once, as V1 devices); unknown / stale
//     signals never count towards a recovery and never start a firing;
//   - classes that require it (V1 DEVICE_DOWN_REQUIRE_SEEN_UP) never start
//     an alert for a key that was never seen OK (see GateSeen);
//   - a suppressed problem (V1 root cause: an upstream device is down too)
//     never fires; it keeps its start so it fires with the original
//     outage time once the upstream recovered while it is still down;
//   - categories are isolated: infrastructure, AP ICMP, the AP controller,
//     ISP bandwidth, WAN data and device resources are separate keys from
//     separate sources;
//   - shadow mode never sends anything (deliveries are recorded only).
package notify

import (
	"maps"
	"slices"
	"sort"
	"time"
)

// Categories. Each comes from its own source and never stands for another.
const (
	CategoryInfra        = "infra"
	CategoryAPICMP       = "ap_icmp"
	CategoryAPController = "ap_controller"
	CategoryISPBandwidth = "isp_bandwidth"
	CategoryWANData      = "wan_data"
	CategoryResource     = "device_resource"
	// CategoryNetwork: network security events from device syslog
	// (cross-patched access ports, MAC flaps, err-disable, BPDU guard,
	// loopback, storm control), and DHCP pools nearly used up.
	CategoryNetwork = "network"
	// CategoryPortTraffic: a port over the limit somebody set for it.
	CategoryPortTraffic = "port_traffic"
	// CategoryArrival: new devices and renamed switches (arrivals.go). It
	// has no signals, so it is never a category of an alert event.
	CategoryArrival = "new_device"
)

// Categories lists every category in display order.
var Categories = []string{CategoryInfra, CategoryAPICMP, CategoryAPController,
	CategoryISPBandwidth, CategoryWANData, CategoryResource, CategoryPortTraffic, CategoryNetwork, CategoryArrival}

// RetiredCategories no longer exist: nothing raises, evaluates or sends
// them. Lists saved while they did stay valid, and their stored events stay
// in the history. player_ping: a player offline shows on the event screen
// only.
var RetiredCategories = []string{retiredPlayerPing}

const (
	retiredPlayerPing  = "player_ping"
	retiredPlayerClass = "player" // its class in stored cards
)

// DefaultCategories are evaluated when a Workspace names none: all of them.
var DefaultCategories = Categories

// LegacyCategories are the categories that existed before the V1-parity
// alerts were added. A saved category list with no known list was made
// when only these existed.
var LegacyCategories = []string{CategoryInfra, CategoryAPICMP, CategoryAPController}

// EffectiveCategories returns the categories evaluated for a saved list.
// cats nil means the defaults. known lists the categories that existed when
// cats was saved (nil: LegacyCategories). A default category added since
// then is on, so a new alert never stays off only because the list was
// saved before it existed; one the user turned off stays off.
func EffectiveCategories(cats, known []string) []string {
	if cats == nil {
		return append([]string(nil), DefaultCategories...)
	}
	if known == nil {
		known = LegacyCategories
	}
	on := map[string]bool{}
	for _, c := range cats {
		on[c] = true
	}
	for _, d := range DefaultCategories {
		if !slices.Contains(known, d) {
			on[d] = true
		}
	}
	out := make([]string, 0, len(on))
	for _, c := range Categories {
		if on[c] {
			out = append(out, c)
		}
	}
	return out
}

// Classes name what a signal is about; they pick the timing and the card.
// The key "class" of Signal.Detail carries it into the stored event.
const (
	ClassDevice       = "device"
	ClassISP          = "isp"
	ClassAP           = "ap"
	ClassAPController = "ap_controller"
	ClassISPBandwidth = "isp_bandwidth"
	ClassISPQuality   = "isp_quality" // loss or latency of a line that answers
	ClassWANData      = "wan_data"
	ClassCPU          = "cpu"
	ClassMemory       = "memory"
	ClassDHCPPool     = "dhcp_pool" // an address pool nearly used up
	ClassPortTraffic  = "port_traffic"
	// The monitor itself (app/selfwatch.go).
	ClassMonitorDisk  = "monitor_disk"
	ClassMonitorData  = "monitor_data"
	ClassMonitorClock = "monitor_clock"
	// Network event classes (one per V1 syslog card).
	ClassNetInterconnect = "net_interconnect" // native VLAN mismatch: cross-patched access ports
	ClassNetMACFlap      = "net_mac_flap"
	ClassNetGatewayMAC   = "net_gateway_mac"
	ClassNetErrDisable   = "net_errdisable"
	ClassNetBPDU         = "net_bpdu"
	ClassNetLoopback     = "net_loopback"
	ClassNetStorm        = "net_storm"
	// The switch's own problems, from its log (V1 had none of these).
	ClassNetDuplicateIP = "net_duplicate_ip"
	ClassNetPower       = "net_power"
	ClassNetFan         = "net_fan"
	ClassNetStack       = "net_stack"
	// An aggregate (port-channel) that lost a member or went down, from the
	// port states (V1 interconnect card).
	ClassNetLAG = "net_lag"
)

// Status of one signal at evaluation time.
type Status string

const (
	StatusOK      Status = "ok"
	StatusProblem Status = "problem"
	// StatusUnknown: no trusted current value (stale, expired, source
	// error, not attributed). Never a recovery, never a firing.
	StatusUnknown Status = "unknown"
	// StatusHold: between the recover and the alert threshold (V1
	// resource hysteresis). It never starts an alert and ends a pending
	// one; an open alert stays open and its recovery clock restarts.
	StatusHold Status = "hold"
	// StatusVoid: there is nothing to watch (a port-channel without a cable
	// so far, a port shut down on purpose). It never starts an alert, and
	// ends an open one at once without a recovery card.
	StatusVoid Status = "void"
)

// Signal is one evaluated fact of one alert key.
type Signal struct {
	Key      string
	Category string
	Subject  string
	Status   Status
	// Class picks the timing (Rules.Classes) and the card; empty uses the
	// Rules defaults.
	Class string
	// Suppressed: a problem caused by an upstream problem (V1 root cause
	// suppression). It keeps a pending alert pending without firing.
	Suppressed bool
	// Proven: the source itself is sure of the problem (ProvenLosses pings
	// in a row were lost), so classes that take its word do not wait out
	// their Sustain.
	Proven bool
	// Arrived is when the AP was first announced, now while it has not been
	// yet; zero for everything else (withArrivals, settling).
	Arrived time.Time
	// Happened is what the controller lately told of the AP, oldest first.
	Happened []Happening
	// Line is the alert key of the Internet line whose traffic this is: no
	// traffic on a line that is down is no recovery (withLineState).
	Line string
	// Detail is shown in the notification (bounded by the caller).
	Detail map[string]string
}

// Happening is what happened to an AP: Kind is one of its records on the
// events page, Text what changed ("2.4G 6 → 1").
type Happening struct {
	At         time.Time
	Kind, Text string
}

// Kinds of a Happening, the best reason for an outage first: an AP that
// restarts may also come back on another channel.
var reasons = []string{"ap_upgraded", "ap_restarted", "ap_channel"}

// reasonBefore is how long before the first lost ping its reason may be:
// pings are seconds apart, and a new channel is set before it is used.
const reasonBefore = 10 * time.Second

// withReason notes in d why the AP was away from since on, when the
// controller told of something at that time. Nothing is guessed: without a
// match d is returned as it is.
func withReason(d map[string]string, happened []Happening, since, now time.Time) map[string]string {
	for _, kind := range reasons {
		for _, h := range slices.Backward(happened) {
			if h.Kind != kind || h.At.Before(since.Add(-reasonBefore)) || h.At.After(now) {
				continue
			}
			out := maps.Clone(d)
			if out == nil {
				out = map[string]string{}
			}
			out[DetailCause], out[DetailCauseText] = kind, h.Text
			return out
		}
	}
	return d
}

// withLatestValue carries a trusted OK sample's metric values (DetailValue,
// DetailRate) into an open alert's detail, so a recovery card shows the value
// at recovery instead of the last problem value. Every other key (threshold,
// direction, address, downstream list) stays as the problem left it.
func withLatestValue(d, sample map[string]string) map[string]string {
	out := d
	for _, key := range []string{DetailValue, DetailRate, DetailLoss, DetailLatency} {
		v := sample[key]
		if v == "" || out[key] == v {
			continue
		}
		next := make(map[string]string, len(out)+1)
		for k, x := range out {
			next[k] = x
		}
		next[key] = v
		out = next
	}
	return out
}

// withMovedAPs adds a signal for the open alert of each AP that came back
// with another address: the alert is about its old one, which nobody pings
// any more, so without it the recovery would never be told.
func withMovedAPs(prev map[string]State, sigs []Signal) []Signal {
	var gone []State
	for _, st := range prev {
		if st.Phase != PhasePending && st.Detail[DetailClass] == ClassAP && st.Detail[DetailMAC] != "" {
			gone = append(gone, st)
		}
	}
	if len(gone) == 0 {
		return sigs
	}
	out := slices.Clone(sigs)
	for _, st := range gone {
		if slices.ContainsFunc(sigs, func(s Signal) bool { return s.Key == st.Key }) {
			continue
		}
		if i := slices.IndexFunc(sigs, func(s Signal) bool { return s.Class == ClassAP && s.Detail[DetailMAC] == st.Detail[DetailMAC] }); i >= 0 {
			moved := sigs[i]
			moved.Key, moved.Suppressed = st.Key, false
			out = append(out, moved)
		}
	}
	return out
}

// withLineState judges the traffic of an Internet line by the line itself.
// While its alert is open, the bandwidth alert ends without a card: the group
// knows that the line is down, and traffic over the limit once it is back is
// a new alert. Before that (its pings only just fail) the traffic that went
// away does not count as a recovery.
func withLineState(prev map[string]State, sigs []Signal) []Signal {
	failing := map[string]bool{}
	for _, sig := range sigs {
		if sig.Class == ClassISP && sig.Status == StatusProblem {
			failing[sig.Key] = true
		}
	}
	var out []Signal
	for i, sig := range sigs {
		if sig.Line == "" {
			continue
		}
		st := sig.Status
		if p := prev[sig.Line].Phase; p == PhaseFiring || p == PhaseRecovering {
			st = StatusVoid
		} else if failing[sig.Line] && st == StatusOK {
			st = StatusUnknown
		}
		if st != sig.Status {
			if out == nil {
				out = slices.Clone(sigs)
			}
			out[i].Status = st
		}
	}
	if out == nil {
		return sigs
	}
	return out
}

// Phases of a stored alert state (normal keys are not stored).
const (
	PhasePending    = "pending"
	PhaseFiring     = "firing"
	PhaseRecovering = "recovering"
)

// State is the stored evaluation state of one key.
type State struct {
	Key          string
	Category     string
	Subject      string
	Phase        string
	ProblemSince time.Time
	OKSince      *time.Time
	// UnknownSince is set while a firing key has no trusted value (or is
	// missing from the signals); it is cleared by any trusted value.
	UnknownSince *time.Time
	EventID      string
	Detail       map[string]string
	// proven: the pending outage of an AP is certain (Signal.Proven), so it
	// is recorded even when it ends too soon to be told. Not stored: a
	// restart in that half minute loses the record, never an alert.
	proven bool
}

// ProvenLosses pings lost in a row prove a wired device or an AP down. One
// or two are lost when a firewall pair changes over, spanning tree moves a
// link, or a busy switch answers late.
const ProvenLosses = 3

// ClassRule is the timing of one signal class.
type ClassRule struct {
	Sustain time.Duration
	// Proven: a proven problem (Signal.Proven) alerts before Sustain ends.
	Proven  bool
	Recover time.Duration
	// RequireSeenOK: a key never seen OK never starts an alert (GateSeen).
	RequireSeenOK bool
}

// Rules are the evaluation parameters of one Workspace.
type Rules struct {
	// Sustain / Recover apply to signals whose class has no ClassRule.
	Sustain time.Duration
	Recover time.Duration
	// Classes are the per-class timings.
	Classes map[string]ClassRule
	// Withdraw closes a firing key that stayed unknown or missing this
	// long, without a recovery notification (resolution "withdrawn").
	Withdraw time.Duration
	// Enabled categories; signals of other categories are ignored (a
	// disabled category's open alerts are withdrawn).
	Enabled map[string]bool
}

// Defaults for a signal without a class rule; DefaultClasses are V1's
// per-alert timings (alertmanager-feishu-bridge.py, feishu_bridge/*,
// docker-compose defaults).
const (
	DefaultSustain  = 10 * time.Second
	DefaultRecover  = 10 * time.Second
	DefaultWithdraw = time.Hour
	// UpstreamGrace: a problem folded under an upstream one alerts only
	// this long (counted from its last mark, so 30 to 60 s) after the
	// upstream came back: devices that lost power together may boot in any
	// order without a card each.
	UpstreamGrace = time.Minute
)

// An AP that was just adopted is given its configuration, sometimes also
// new firmware, and drops off the network meanwhile. An outage that begins
// this soon after its arrival is told only when it lasts settleSustain.
const (
	settleWindow  = 5 * time.Minute
	settleSustain = 2 * time.Minute
)

// settling reports whether a problem since then is of an AP that only just
// arrived.
func (sig Signal) settling(since time.Time) bool {
	return !sig.Arrived.IsZero() && since.Sub(sig.Arrived) < settleWindow
}

// detailFolded marks a pending problem's detail with the time (within half
// a grace) it was last folded under an upstream problem.
const detailFolded = "folded_at"

// APSustain is how long an AP is away before it is told. A new channel or
// new settings take one off the network for some twenty seconds: when the
// card is read it is back (V1 told of an AP after about forty).
const APSustain = 30 * time.Second

// DefaultClasses returns V1's timings: devices DEVICE_DOWN_FOR_SECONDS=10
// and DEVICE_RECOVER_STABLE_SECONDS=0; ISP 10 / ISP_RECOVER_STABLE 10; AP
// APSustain / RECOVER_FOR 10; ISP bandwidth
// ISP_ALERT_FOR_SECONDS=10 / ISP_ALERT_RESOLVE_SECONDS=30; WAN data
// ISP_DATA_MISSING_ALERT_SECONDS=120 (recovers when data returns); CPU
// 300 s / memory 600 s with DEVICE_RESOURCE_RECOVER_SECONDS=120. Devices,
// ISP, AP and WAN data alert only after the key was seen OK, as in V1.
// The AP controller (no V1 alert) waits two minutes: it restarts for an
// update in about one, and the APs work on without it. Devices alert sooner
// than in V1 when the outage is proven; ISP lines jitter, so those wait.
func DefaultClasses() map[string]ClassRule {
	return map[string]ClassRule{
		ClassDevice:       {Sustain: 10 * time.Second, Proven: true, Recover: 0, RequireSeenOK: true},
		ClassISP:          {Sustain: 10 * time.Second, Recover: 10 * time.Second, RequireSeenOK: true},
		ClassAP:           {Sustain: APSustain, Recover: 10 * time.Second, RequireSeenOK: true},
		ClassAPController: {Sustain: 2 * time.Minute, Recover: 10 * time.Second, RequireSeenOK: true},
		ClassISPBandwidth: {Sustain: 10 * time.Second, Recover: 30 * time.Second},
		// Judged over a minute: only trouble longer than that minute lasts.
		ClassISPQuality:   {Sustain: 65 * time.Second, Recover: 60 * time.Second, RequireSeenOK: true},
		ClassMonitorDisk:  {Sustain: 30 * time.Second, Recover: 60 * time.Second},
		ClassMonitorData:  {Sustain: 2 * time.Minute, Recover: 30 * time.Second},
		ClassMonitorClock: {Sustain: 5 * time.Minute, Recover: 60 * time.Second},
		ClassWANData:      {Sustain: 120 * time.Second, Recover: 0, RequireSeenOK: true},
		ClassCPU:          {Sustain: 300 * time.Second, Recover: 120 * time.Second},
		ClassMemory:       {Sustain: 600 * time.Second, Recover: 120 * time.Second},
		ClassDHCPPool:     {}, // read every five minutes: one reading decides
		// Counters are read every 30 s: over the limit in two readings.
		ClassPortTraffic: {Sustain: time.Minute, Recover: time.Minute},
		// Network events: the syslog tracker applies V1's correlation and
		// recovery windows itself, so the evaluator alerts and recovers at once.
		ClassNetInterconnect: {}, ClassNetMACFlap: {}, ClassNetGatewayMAC: {}, ClassNetErrDisable: {},
		ClassNetBPDU: {}, ClassNetLoopback: {}, ClassNetStorm: {},
		ClassNetDuplicateIP: {}, ClassNetPower: {}, ClassNetFan: {}, ClassNetStack: {},
		// Port states, not a log: V1 INTERCONNECT_ALERT_FOR_SECONDS=5, and
		// it recovers as soon as every member is up again.
		ClassNetLAG: {Sustain: 5 * time.Second},
	}
}

// PingClasses are the classes a Workspace's sustain / recover override
// applies to (the Ping and controller reachability alerts; the bandwidth,
// WAN data and resource alerts keep V1's own windows).
var PingClasses = []string{ClassDevice, ClassISP, ClassAP, ClassAPController}

func (r Rules) timing(class string) (time.Duration, time.Duration) {
	if c, ok := r.Classes[class]; ok && class != "" {
		return c.Sustain, c.Recover
	}
	return r.Sustain, r.Recover
}

// Transition kinds.
const (
	TransitionFiring    = "firing"
	TransitionResolved  = "resolved"
	TransitionWithdrawn = "withdrawn"
	// TransitionBrief is an outage of an AP that ended before it was told:
	// recorded, with no card.
	TransitionBrief = "brief"
)

// Transition is a change that must be persisted with its event (and, for
// firing / resolved, notified exactly once).
type Transition struct {
	Kind  string
	State State
	At    time.Time
}

// ended is when the problem was over: a recovery is only told once it has
// lasted (ClassRule.Recover), and that wait is no part of the outage.
func (tr Transition) ended() time.Time {
	if tr.Kind == TransitionResolved && tr.State.OKSince != nil {
		return *tr.State.OKSince
	}
	return tr.At
}

// Step advances the states with the signals of one evaluation. prev is not
// modified. Signals with an empty key or an unknown category are ignored.
func Step(prev map[string]State, sigs []Signal, rules Rules, now time.Time) (map[string]State, []Transition) {
	next := make(map[string]State, len(prev))
	for k, s := range prev {
		next[k] = s
	}
	var out []Transition
	seen := map[string]bool{}
	for _, sig := range sigs {
		if sig.Key == "" || !validCategory(sig.Category) || seen[sig.Key] {
			continue
		}
		if !rules.Enabled[sig.Category] {
			continue
		}
		seen[sig.Key] = true
		st, has := next[sig.Key]
		if has && st.Category != sig.Category {
			// A key never changes category; treat as a different alert.
			continue
		}
		if !has && sig.Status != StatusProblem {
			// Nothing to track (most signals of a healthy site): the
			// detail is not copied for them.
			continue
		}
		sig.Detail = withClass(sig.Detail, sig.Class)
		if !has {
			st = State{Key: sig.Key, Category: sig.Category, Subject: sig.Subject, Phase: PhasePending, ProblemSince: now, Detail: sig.Detail}
		}
		if sig.Subject != "" {
			st.Subject = sig.Subject
		}
		sustain, recover := rules.timing(sig.Class)
		if sig.Proven && rules.Classes[sig.Class].Proven {
			sustain = 0
		}
		if sig.settling(st.ProblemSince) {
			sustain = max(sustain, settleSustain)
		}
		switch st.Phase {
		case PhasePending:
			switch sig.Status {
			case StatusProblem:
				var held bool
				st.Detail, held = foldPending(st.Detail, sig, now)
				st.proven = st.proven || sig.Proven
				if !held && now.Sub(st.ProblemSince) >= sustain {
					st.Phase = PhaseFiring
					st.UnknownSince = nil
					next[sig.Key] = st
					out = append(out, Transition{Kind: TransitionFiring, State: st, At: now})
					continue
				}
				next[sig.Key] = st
			case StatusOK:
				if st.proven && sig.Class == ClassAP && st.Detail[detailFolded] == "" {
					st.Detail = withReason(st.Detail, sig.Happened, st.ProblemSince, now)
					out = append(out, Transition{Kind: TransitionBrief, State: st, At: now})
				}
				delete(next, sig.Key)
			default:
				// OK ends a pending problem; unknown does not prove the
				// problem continued, so it never completes a sustain.
				delete(next, sig.Key)
			}
		case PhaseFiring, PhaseRecovering:
			switch sig.Status {
			case StatusProblem, StatusHold:
				st.Phase, st.OKSince, st.UnknownSince = PhaseFiring, nil, nil
				if sig.Status == StatusProblem {
					st.Detail = sig.Detail
				}
				next[sig.Key] = st
			case StatusOK:
				st.UnknownSince = nil
				st.Detail = withLatestValue(st.Detail, sig.Detail)
				if st.Phase == PhaseFiring || st.OKSince == nil {
					t := now
					st.Phase, st.OKSince = PhaseRecovering, &t
				}
				if now.Sub(*st.OKSince) >= recover {
					st.Detail = withReason(st.Detail, sig.Happened, st.ProblemSince, now)
					delete(next, sig.Key)
					out = append(out, Transition{Kind: TransitionResolved, State: st, At: now})
					continue
				}
				next[sig.Key] = st
			case StatusVoid:
				delete(next, sig.Key)
				out = append(out, Transition{Kind: TransitionWithdrawn, State: st, At: now})
			default:
				// Unknown / stale: the recovery clock restarts; the alert
				// stays open.
				st = unknownTick(st, now)
				if now.Sub(*st.UnknownSince) >= rules.Withdraw {
					delete(next, sig.Key)
					out = append(out, Transition{Kind: TransitionWithdrawn, State: st, At: now})
					continue
				}
				next[sig.Key] = st
			}
		}
	}
	// Keys without a signal (removed target, disabled category): pending
	// ones are dropped; open ones count as unknown until withdrawn.
	keys := make([]string, 0, len(next))
	for k := range next {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		st := next[k]
		if st.Phase == PhasePending {
			delete(next, k)
			continue
		}
		st = unknownTick(st, now)
		if !rules.Enabled[st.Category] || now.Sub(*st.UnknownSince) >= rules.Withdraw {
			delete(next, k)
			out = append(out, Transition{Kind: TransitionWithdrawn, State: st, At: now})
			continue
		}
		next[k] = st
	}
	return next, out
}

// withClass records the signal class in the detail, so a stored event
// renders with the card of its class after a restart.
func withClass(d map[string]string, class string) map[string]string {
	if class == "" || d["class"] == class {
		return d
	}
	out := make(map[string]string, len(d)+1)
	for k, v := range d {
		out[k] = v
	}
	out["class"] = class
	return out
}

// foldPending is the new detail of a pending problem and whether an
// upstream problem holds it back, now or within the last UpstreamGrace.
// The mark is renewed every half grace, not at every evaluation: each
// change of it is a database write.
func foldPending(old map[string]string, sig Signal, now time.Time) (map[string]string, bool) {
	mark := old[detailFolded]
	at, err := time.Parse(time.RFC3339, mark)
	if sig.Suppressed && (err != nil || now.Sub(at) >= UpstreamGrace/2) {
		at, err, mark = now, nil, now.UTC().Format(time.RFC3339)
	}
	if err != nil || now.Sub(at) >= UpstreamGrace {
		return sig.Detail, false
	}
	out := make(map[string]string, len(sig.Detail)+1)
	for k, v := range sig.Detail {
		out[k] = v
	}
	out[detailFolded] = mark
	return out, true
}

// GateSeen implements V1's "seen up first" rule
// (DEVICE_DOWN_REQUIRE_SEEN_UP): every OK signal marks its key as seen in
// seen (updated in place); a problem of a class with RequireSeenOK whose
// key was never seen OK and has no open state becomes unknown, so it
// never starts an alert. A key with a state (an alert already pending or
// open, also after a restart) is never gated. sigs is not modified.
func GateSeen(prev map[string]State, sigs []Signal, rules Rules, seen map[string]bool) []Signal {
	out := make([]Signal, len(sigs))
	copy(out, sigs)
	for i, sig := range out {
		switch sig.Status {
		case StatusOK, StatusHold:
			seen[sig.Key] = true
		case StatusProblem:
			if seen[sig.Key] {
				continue
			}
			if _, open := prev[sig.Key]; open {
				continue
			}
			if c, ok := rules.Classes[sig.Class]; ok && c.RequireSeenOK {
				out[i].Status = StatusUnknown
			}
		}
	}
	return out
}

func unknownTick(st State, now time.Time) State {
	if st.Phase == PhaseRecovering {
		st.Phase = PhaseFiring
	}
	st.OKSince = nil
	if st.UnknownSince == nil {
		t := now
		st.UnknownSince = &t
	}
	return st
}

func validCategory(c string) bool {
	for _, x := range Categories {
		if x == c {
			return true
		}
	}
	return false
}
