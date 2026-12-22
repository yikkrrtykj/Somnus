package syslog

import (
	"sort"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
)

// Config is one Workspace's evaluation settings (V1 SYSLOG_* defaults).
type Config struct {
	// Kinds are the evaluated event kinds (nil: DefaultKinds).
	Kinds []string
	// GatewayMACs are the critical gateway MACs (V1 SYSLOG_GATEWAY_MACS).
	GatewayMACs []string
	// UplinkPorts are the gateway's normal uplink ports
	// (SYSLOG_GATEWAY_UPLINK_PORTS).
	UplinkPorts []string
	// FlapWindow / FlapThreshold: an ordinary MAC alerts after Threshold
	// flap messages within Window (SYSLOG_MAC_FLAP_WINDOW_SECONDS 60,
	// SYSLOG_MAC_FLAP_THRESHOLD 3).
	FlapWindow    time.Duration
	FlapThreshold int
}

// Timings shared by every Workspace.
const (
	// Correlation collapses a lower priority event under a higher one on
	// the same port (SYSLOG_CORRELATION_SECONDS 10); loopback and
	// err-disable wait this long before they alert.
	Correlation = 10 * time.Second
	// RecoverStable: a port event recovers once the port came up and no
	// event repeated for this long (SYSLOG_RECOVER_STABLE_SECONDS 120).
	RecoverStable = 120 * time.Second
	// Quiet: an event with no port-up recovery (MAC flap, storm, native
	// VLAN mismatch without a port-up message) recovers after this long
	// with no repeat. Cisco repeats a CDP native VLAN mismatch about once
	// a minute while it lasts.
	Quiet = 180 * time.Second
	// QuietDuplicateIP is Quiet for an address conflict: the switch logs
	// it only when the other device happens to send ARP.
	QuietDuplicateIP = 10 * time.Minute
	// maxUntilCleared: a power supply, fan or stack event whose recovery
	// message never came (lost, or the switch model has none) is dropped
	// after this long without a repeat. The alert is then withdrawn, not
	// reported as recovered.
	maxUntilCleared = 24 * time.Hour
	// keepRecovered: a recovered event is reported OK this long, so the
	// evaluator sees the recovery before the key disappears.
	keepRecovered = 10 * time.Minute
	// MaxActive bounds the tracked events of the whole process.
	MaxActive = 4096
	// MaxFlapThreshold is the largest FlapThreshold a Workspace may set.
	MaxFlapThreshold = 100
	// MaxMoveKeys bounds the MAC flap histories (MAC and VLAN per device)
	// of the whole process, and MaxMoveStamps the moves kept per history,
	// so a log storm cannot grow memory or the per-message work. A history
	// holds at least MaxFlapThreshold moves, so every allowed threshold
	// can be reached.
	MaxMoveKeys   = 8192
	MaxMoveStamps = 128
)

type active struct {
	ws, host        string
	key             string
	ev              Event
	gateway         bool
	normal, unusual string
	moves           int
	window          time.Duration
	// fromTable: the flap was seen in the forwarding table, not in a log;
	// quiet then follows the table's read period.
	fromTable     bool
	quiet         time.Duration
	started, last time.Time
	recovering    time.Time // port came up (zero: not recovering)
	recovered     time.Time // zero: open
	// norm is NormalizeIface(ev.Port), the key of the active in
	// Tracker.byPort (kept in step by setEventLocked).
	norm    string
	indexed bool
}

// portRef names one port of one device in a Workspace: the actives whose
// event is on it are what a link-state message or a repeat on the port
// acts on.
type portRef struct{ ws, host, port string }

type pending struct {
	ws, host string
	ev       Event
	due      time.Time
}

type recent struct {
	priority int
	at       time.Time
}

// Tracker turns parsed events into alert state. It is safe for concurrent
// use.
type Tracker struct {
	mu      sync.Mutex
	configs map[string]Config
	actives map[string]*active   // ws|key
	pending map[string]pending   // ws|host|port
	recent  map[string]recent    // ws|host|port
	moves   map[string]*moveHist // ws|host|mac|vlan
	// byPort indexes actives by Workspace, device and normalized port, so
	// a link-state message or a port event touches the actives of that
	// port instead of scanning every open event (a storm made that O(open
	// events) per line under the lock).
	byPort  map[portRef]map[*active]struct{}
	dropped int64
	// flushed is when state was last swept; a message sweeps it at most
	// once per flushEvery (Tick sweeps every second anyway), unless
	// something is due: nextDue is no later than the earliest pending
	// event or recovery deadline, so a message never acts on a port whose
	// pending event or recovery should already have been settled.
	flushed time.Time
	nextDue time.Time
}

// flushEvery bounds how often an incoming message sweeps every open event
// and move history: sweeping on each line made a log storm cost O(state)
// per line (about 0.5 ms with thousands of events) and dropped datagrams.
// Due events fire at most this much later.
const flushEvery = time.Second

// NewTracker returns an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{configs: map[string]Config{}, actives: map[string]*active{},
		pending: map[string]pending{}, recent: map[string]recent{}, moves: map[string]*moveHist{},
		byPort: map[portRef]map[*active]struct{}{}}
}

// setEventLocked sets a's event and keeps the port index in step.
func (t *Tracker) setEventLocked(a *active, ev Event) {
	norm := NormalizeIface(ev.Port)
	if a.indexed && a.norm == norm {
		a.ev = ev
		return
	}
	t.unindexLocked(a)
	a.ev, a.norm, a.indexed = ev, norm, true
	r := portRef{a.ws, a.host, norm}
	set := t.byPort[r]
	if set == nil {
		set = map[*active]struct{}{}
		t.byPort[r] = set
	}
	set[a] = struct{}{}
}

// unindexLocked removes a from the port index (an active never indexed is
// left alone).
func (t *Tracker) unindexLocked(a *active) {
	if !a.indexed {
		return
	}
	r := portRef{a.ws, a.host, a.norm}
	if set := t.byPort[r]; set != nil {
		delete(set, a)
		if len(set) == 0 {
			delete(t.byPort, r)
		}
	}
	a.indexed = false
}

// deleteActiveLocked removes the active stored under key k.
func (t *Tracker) deleteActiveLocked(k string, a *active) {
	t.unindexLocked(a)
	delete(t.actives, k)
}

// portActivesLocked returns the actives of one port of host in ws (the
// set is owned by the index: callers only change the actives' fields).
func (t *Tracker) portActivesLocked(ws, host, norm string) map[*active]struct{} {
	return t.byPort[portRef{ws, host, norm}]
}

// Configure sets a Workspace's settings (used from the next message).
func (t *Tracker) Configure(ws string, c Config) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.configs[ws] = c
}

// Forget drops everything of a Workspace (deactivated or removed).
func (t *Tracker) Forget(ws string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.configs, ws)
	for k, a := range t.actives {
		if a.ws == ws {
			t.deleteActiveLocked(k, a)
		}
	}
	for k, p := range t.pending {
		if p.ws == ws {
			delete(t.pending, k)
		}
	}
	prefix := ws + "|"
	for k := range t.recent {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			delete(t.recent, k)
		}
	}
	for k := range t.moves {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			delete(t.moves, k)
		}
	}
}

// Dropped counts events not tracked because MaxActive was reached.
func (t *Tracker) Dropped() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dropped
}

func (c Config) enabled(kind string) bool {
	kinds := c.Kinds
	if kinds == nil {
		kinds = DefaultKinds
	}
	for _, k := range kinds {
		if k == kind || k == "all" {
			return true
		}
	}
	return false
}

func (c Config) window() time.Duration {
	if c.FlapWindow <= 0 {
		return 60 * time.Second
	}
	return c.FlapWindow
}

func (c Config) threshold() int {
	if c.FlapThreshold <= 0 {
		return 3
	}
	return c.FlapThreshold
}

func portKey(ws, host, port string) string { return ws + "|" + host + "|" + NormalizeIface(port) }

// Observe evaluates one message of host (the device address) in ws.
func (t *Tracker) Observe(ws, host, text string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushSomeLocked(now)
	f := fold(text)
	if ls, ok := parseLinkState(text, f); ok {
		if ls.State == "up" {
			t.portUpLocked(ws, host, ls.Port, now)
		} else {
			t.portDownLocked(ws, host, ls.Port)
		}
		return
	}
	ev, ok := parseEvent(text, f)
	if !ok {
		return
	}
	cfg := t.configs[ws]
	if !cfg.enabled(ev.Kind) {
		return
	}
	if ev.Cleared {
		t.clearedLocked(ws, host, ev, now)
		return
	}
	switch ev.Kind {
	case KindMACFlap:
		t.flapLocked(ws, host, ev, cfg, now)
	case KindDuplicateIP:
		t.fireLocked(ws, host, ev, now, nil)
		if a := t.actives[ws+"|"+eventKey(host, ev, false)]; a != nil {
			a.quiet = QuietDuplicateIP
		}
	case KindStack:
		t.stackLocked(ws, host, ev, now)
	case KindNativeVLAN:
		t.dropPendingLowerLocked(ws, host, ev.Port, priority(ev.Kind))
		t.fireLocked(ws, host, ev, now, nil)
	case KindLoopback, KindErrDisable:
		if t.recentHigherLocked(ws, host, ev, now) {
			return
		}
		if ev.Kind == KindLoopback {
			t.dropPendingLowerLocked(ws, host, ev.Port, priority(ev.Kind))
		}
		t.queueLocked(ws, host, ev, now.Add(Correlation))
	default:
		t.fireLocked(ws, host, ev, now, nil)
	}
}

// Tick flushes due events and recoveries.
func (t *Tracker) Tick(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushLocked(now)
}

func (t *Tracker) recentHigherLocked(ws, host string, ev Event, now time.Time) bool {
	if ev.Port == "" {
		return false
	}
	r, ok := t.recent[portKey(ws, host, ev.Port)]
	return ok && now.Sub(r.at) <= Correlation && r.priority > priority(ev.Kind)
}

func (t *Tracker) dropPendingLowerLocked(ws, host, port string, prio int) {
	k := portKey(ws, host, port)
	if p, ok := t.pending[k]; ok && priority(p.ev.Kind) < prio {
		delete(t.pending, k)
	}
}

func (t *Tracker) queueLocked(ws, host string, ev Event, due time.Time) {
	k := portKey(ws, host, ev.Port)
	if p, ok := t.pending[k]; ok && priority(p.ev.Kind) >= priority(ev.Kind) {
		return
	}
	t.pending[k] = pending{ws: ws, host: host, ev: ev, due: due}
	t.dueAt(due)
}

// stackLocked: a member that left the stack alerts at once and explains the
// stack ports that go down with it; a stack port alone (a cable: the stack
// runs on without its spare path) waits Correlation for that explanation,
// and for the "up" a booting stack logs right after.
func (t *Tracker) stackLocked(ws, host string, ev Event, now time.Time) {
	left := ws + "|" + host + "|stack"
	if ev.Slot != "" {
		if a := t.actives[ws+"|"+eventKey(host, ev, false)]; a != nil && a.recovered.IsZero() {
			// Already open: down again, so a recovery wait ends now.
			t.fireLocked(ws, host, ev, now, nil)
			return
		}
		if r, ok := t.recent[left]; ok && now.Sub(r.at) <= Correlation {
			return
		}
		k := left + "|" + ev.Member + "|" + ev.Slot
		if _, ok := t.pending[k]; !ok {
			due := now.Add(Correlation)
			t.pending[k] = pending{ws: ws, host: host, ev: ev, due: due}
			t.dueAt(due)
		}
		return
	}
	t.recent[left] = recent{at: now}
	for k, p := range t.pending {
		if p.ws == ws && p.host == host && p.ev.Kind == KindStack {
			delete(t.pending, k)
		}
	}
	t.fireLocked(ws, host, ev, now, nil)
}

// clearedLocked: the switch says the part is well again. The event recovers
// once that held for RecoverStable (a supply with a loose cable logs both in
// turn).
func (t *Tracker) clearedLocked(ws, host string, ev Event, now time.Time) {
	if ev.Kind == KindStack && ev.Slot != "" {
		delete(t.pending, ws+"|"+host+"|stack|"+ev.Member+"|"+ev.Slot)
	}
	for a := range t.portActivesLocked(ws, host, "") {
		if a.recovered.IsZero() && a.recovering.IsZero() && ev.samePart(a.ev) {
			a.recovering = now
			t.dueAt(now.Add(RecoverStable))
		}
	}
}

// flapLocked is V1 MacFlapTracker.observe: an ordinary MAC alerts after
// the threshold within the window; a gateway MAC moving between its uplink
// and another port alerts at once.
func (t *Tracker) flapLocked(ws, host string, ev Event, cfg Config, now time.Time) {
	mac := NormalizeMAC(ev.MAC)
	win := cfg.window()
	mk := ws + "|" + host + "|" + mac + "|" + ev.VLAN
	h := t.moves[mk]
	if h == nil {
		if len(t.moves) >= MaxMoveKeys {
			t.dropped++
			return
		}
		h = &moveHist{ws: ws}
		t.moves[mk] = h
	}
	kept := h.stamps[:0]
	for _, s := range h.stamps {
		if now.Sub(s) < win {
			kept = append(kept, s)
		}
	}
	kept = append(kept, now)
	if len(kept) > MaxMoveStamps {
		kept = append(kept[:0], kept[len(kept)-MaxMoveStamps:]...)
	}
	h.stamps = kept
	stamps := kept
	gateway, normal, unusual := cfg.classifyFlap(mac, ev.PortA, ev.PortB)
	jump := normal != ""
	if !jump && len(stamps) < cfg.threshold() {
		return
	}
	t.fireLocked(ws, host, ev, now, &flapInfo{gateway: gateway, normal: normal, unusual: unusual, moves: len(stamps), window: win})
}

// classifyFlap reports whether mac (normalised) is one of the gateway
// MACs and, for a gateway MAC that moved between one of its uplink ports
// and one other port, which port is its normal one and which the unusual
// one (both empty otherwise; a port without a name is neither).
func (c Config) classifyFlap(mac, portA, portB string) (gateway bool, normal, unusual string) {
	for _, g := range c.GatewayMACs {
		if mac != "" && NormalizeMAC(g) == mac {
			gateway = true
		}
	}
	if !gateway {
		return false, "", ""
	}
	uplinks := map[string]bool{}
	for _, p := range c.UplinkPorts {
		if n := NormalizeIface(p); n != "" {
			uplinks[n] = true
		}
	}
	var expected, unexpected []string
	for _, p := range []string{portA, portB} {
		switch n := NormalizeIface(p); {
		case n == "":
		case uplinks[n]:
			expected = append(expected, p)
		default:
			unexpected = append(unexpected, p)
		}
	}
	if len(expected) == 1 && len(unexpected) == 1 {
		return true, expected[0], unexpected[0]
	}
	return true, "", ""
}

// ObserveTableFlap evaluates a MAC flap seen in host's forwarding table
// (the collector's MACFlap): read after read the MAC moved, so it fires at
// once under the same key as the switch's MACFLAP log, and recovers after
// quiet without a further move (never sooner than Quiet). A gateway MAC
// moving between its uplink and another port is a gateway MAC alert, as
// for the log.
func (t *Tracker) ObserveTableFlap(ws, host, mac, vlan, from, to string, moves int, window, quiet time.Duration, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushSomeLocked(now)
	cfg := t.configs[ws]
	if !cfg.enabled(KindMACFlap) {
		return
	}
	ev := Event{Kind: KindMACFlap, MAC: FormatMAC(mac), VLAN: vlan, PortA: from, PortB: to}
	gateway, normal, unusual := cfg.classifyFlap(NormalizeMAC(mac), from, to)
	t.fireLocked(ws, host, ev, now, &flapInfo{gateway: gateway, normal: normal, unusual: unusual, moves: moves, window: window})
	if a := t.actives[ws+"|"+eventKey(host, ev, gateway)]; a != nil && a.last.Equal(now) {
		a.fromTable, a.quiet = true, max(quiet, Quiet)
	}
}

// moveHist is one MAC's recent moves, kept for its Workspace's window.
type moveHist struct {
	ws     string
	stamps []time.Time
}

// flapInfo is what the MAC flap evaluation adds to an event.
type flapInfo struct {
	gateway         bool
	normal, unusual string
	moves           int
	window          time.Duration
}

func eventKey(host string, ev Event, gateway bool) string {
	switch {
	case ev.Kind == KindMACFlap && gateway:
		return "network:" + host + "|gateway_mac|" + NormalizeMAC(ev.MAC) + "|" + ev.VLAN
	case ev.Kind == KindMACFlap:
		return "network:" + host + "|mac_flap|" + NormalizeMAC(ev.MAC) + "|" + ev.VLAN
	case ev.Kind == KindDuplicateIP:
		return "network:" + host + "|" + ev.Kind + "|" + ev.IP
	case untilCleared(ev.Kind):
		return "network:" + host + "|" + ev.Kind + "|" + ev.Member + "|" + ev.Slot
	}
	return "network:" + host + "|" + ev.Kind + "|" + NormalizeIface(ev.Port)
}

func (t *Tracker) fireLocked(ws, host string, ev Event, now time.Time, flap *flapInfo) {
	gateway := flap != nil && flap.gateway
	if ev.Port != "" {
		// A repeat on the port means the problem goes on: no recovery yet.
		for a := range t.portActivesLocked(ws, host, NormalizeIface(ev.Port)) {
			if a.recovered.IsZero() {
				a.recovering = time.Time{}
			}
		}
		if p := priority(ev.Kind); p > 0 {
			t.recent[portKey(ws, host, ev.Port)] = recent{priority: p, at: now}
		}
	}
	if untilCleared(ev.Kind) {
		// The same part may be open under a message that did not number it.
		for a := range t.portActivesLocked(ws, host, "") {
			if a.recovered.IsZero() && ev.samePart(a.ev) {
				a.recovering = time.Time{}
			}
		}
	}
	key := eventKey(host, ev, gateway)
	a, ok := t.actives[ws+"|"+key]
	if !ok || !a.recovered.IsZero() {
		if !ok && len(t.actives) >= MaxActive {
			t.dropped++
			return
		}
		if ok {
			t.unindexLocked(a)
		}
		a = &active{ws: ws, host: host, key: key, started: now}
		t.actives[ws+"|"+key] = a
	}
	t.setEventLocked(a, ev)
	a.last, a.recovering = now, time.Time{}
	a.fromTable, a.quiet = false, 0
	if quietRecovery(ev.Kind) {
		t.dueAt(now.Add(Quiet))
	}
	if flap != nil {
		a.gateway, a.normal, a.unusual, a.moves, a.window = flap.gateway, flap.normal, flap.unusual, flap.moves, flap.window
	}
}

func (t *Tracker) portUpLocked(ws, host, port string, now time.Time) {
	k := portKey(ws, host, port)
	delete(t.pending, k)
	for a := range t.portActivesLocked(ws, host, NormalizeIface(port)) {
		if a.recovered.IsZero() && a.recovering.IsZero() && priority(a.ev.Kind) > 0 {
			a.recovering = now
			t.dueAt(now.Add(RecoverStable))
		}
	}
}

// portDownLocked: the port went down again, so a recovery wait started by
// an earlier "up" ends; the event stays open.
func (t *Tracker) portDownLocked(ws, host, port string) {
	for a := range t.portActivesLocked(ws, host, NormalizeIface(port)) {
		if a.recovered.IsZero() {
			a.recovering = time.Time{}
		}
	}
}

// flushSomeLocked sweeps when something is due, and otherwise at most
// once per flushEvery.
func (t *Tracker) flushSomeLocked(now time.Time) {
	due := !t.nextDue.IsZero() && !now.Before(t.nextDue)
	if !due && !t.flushed.IsZero() && !now.Before(t.flushed) && now.Sub(t.flushed) < flushEvery {
		return
	}
	t.flushLocked(now)
}

// dueAt lowers nextDue to at.
func (t *Tracker) dueAt(at time.Time) {
	if t.nextDue.IsZero() || at.Before(t.nextDue) {
		t.nextDue = at
	}
}

func (t *Tracker) flushLocked(now time.Time) {
	t.flushed, t.nextDue = now, time.Time{}
	var due []string
	for k, p := range t.pending {
		if !now.Before(p.due) {
			due = append(due, k)
		} else {
			t.dueAt(p.due)
		}
	}
	sort.Strings(due)
	for _, k := range due {
		p := t.pending[k]
		delete(t.pending, k)
		if t.recentHigherLocked(p.ws, p.host, p.ev, now) {
			continue
		}
		t.fireLocked(p.ws, p.host, p.ev, now, nil)
	}
	for k, a := range t.actives {
		switch {
		case !a.recovered.IsZero():
			if now.Sub(a.recovered) >= keepRecovered {
				t.deleteActiveLocked(k, a)
			}
		case !a.recovering.IsZero() && now.Sub(a.recovering) >= RecoverStable:
			a.recovered = now
		case quietRecovery(a.ev.Kind) && now.Sub(a.last) >= max(Quiet, a.quiet):
			a.recovered = now
		case untilCleared(a.ev.Kind) && now.Sub(a.last) >= maxUntilCleared:
			t.deleteActiveLocked(k, a)
		default:
			if !a.recovering.IsZero() {
				t.dueAt(a.recovering.Add(RecoverStable))
			}
			if quietRecovery(a.ev.Kind) {
				t.dueAt(a.last.Add(max(Quiet, a.quiet)))
			}
		}
	}
	for k, r := range t.recent {
		if now.Sub(r.at) > Correlation {
			delete(t.recent, k)
		}
	}
	for k, h := range t.moves {
		if len(h.stamps) == 0 || now.Sub(h.stamps[len(h.stamps)-1]) >= t.configs[h.ws].window() {
			delete(t.moves, k)
		}
	}
}

// quietRecovery: kinds that recover without a port-up message.
func quietRecovery(kind string) bool {
	return kind == KindMACFlap || kind == KindStorm || kind == KindNativeVLAN || kind == KindDuplicateIP
}

// Detail keys of network event signals.
const (
	DetailKind       = "kind"
	DetailPort       = "port"
	DetailReason     = "reason"
	DetailLocalVLAN  = "local_vlan"
	DetailPeerDevice = "peer_device"
	DetailPeerPort   = "peer_port"
	DetailPeerVLAN   = "peer_vlan"
	DetailMAC        = "mac"
	DetailVLAN       = "vlan"
	DetailPortA      = "port_a"
	DetailPortB      = "port_b"
	DetailNormal     = "normal_port"
	DetailUnusual    = "abnormal_port"
	DetailMoves      = "moves"
	DetailWindow     = "window_seconds"
	DetailIP         = "ip"
	DetailMember     = "member"
	DetailSlot       = "slot"
	// DetailSource is "mac_table" for a flap seen in the forwarding table.
	DetailSource = "source"
)

func (a *active) class() string {
	switch {
	case a.ev.Kind == KindMACFlap && a.gateway:
		return notify.ClassNetGatewayMAC
	case a.ev.Kind == KindMACFlap:
		return notify.ClassNetMACFlap
	case a.ev.IsBPDU():
		return notify.ClassNetBPDU
	case a.ev.Kind == KindNativeVLAN:
		return notify.ClassNetInterconnect
	case a.ev.Kind == KindErrDisable:
		return notify.ClassNetErrDisable
	case a.ev.Kind == KindLoopback:
		return notify.ClassNetLoopback
	case a.ev.Kind == KindDuplicateIP:
		return notify.ClassNetDuplicateIP
	case a.ev.Kind == KindPower:
		return notify.ClassNetPower
	case a.ev.Kind == KindFan:
		return notify.ClassNetFan
	case a.ev.Kind == KindStack:
		return notify.ClassNetStack
	}
	return notify.ClassNetStorm
}

func (a *active) detail() map[string]string {
	d := map[string]string{DetailKind: a.ev.Kind, notify.DetailAddress: a.host}
	put := func(k, v string) {
		if v != "" {
			d[k] = clip(v)
		}
	}
	put(DetailPort, a.ev.Port)
	put(DetailReason, a.ev.Reason)
	put(DetailLocalVLAN, a.ev.LocalVLAN)
	put(DetailPeerDevice, a.ev.PeerDevice)
	put(DetailPeerPort, a.ev.PeerPort)
	put(DetailPeerVLAN, a.ev.PeerVLAN)
	put(DetailMAC, a.ev.MAC)
	put(DetailVLAN, a.ev.VLAN)
	put(DetailPortA, a.ev.PortA)
	put(DetailPortB, a.ev.PortB)
	put(DetailIP, a.ev.IP)
	put(DetailMember, a.ev.Member)
	put(DetailSlot, a.ev.Slot)
	put(DetailNormal, a.normal)
	put(DetailUnusual, a.unusual)
	if a.moves > 0 {
		d[DetailMoves] = strconv.Itoa(a.moves)
		d[DetailWindow] = strconv.Itoa(int(a.window / time.Second))
	}
	if a.fromTable {
		d[DetailSource] = "mac_table"
	}
	return d
}

// clip cuts s to at most 96 bytes without splitting a UTF-8 character.
func clip(s string) string {
	if len(s) <= 96 {
		return s
	}
	n := 96
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Signals returns ws's network event signals: open events are problems,
// events recovered in the last keepRecovered are OK. name resolves a
// device address to its display name ("" keeps the address).
func (t *Tracker) Signals(ws string, now time.Time, name func(addr string) string) []notify.Signal {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushLocked(now)
	var out []notify.Signal
	for _, a := range t.actives {
		if a.ws != ws {
			continue
		}
		st := notify.StatusProblem
		if !a.recovered.IsZero() {
			st = notify.StatusOK
		}
		subject := a.host
		if name != nil {
			if n := name(a.host); n != "" {
				subject = n
			}
		}
		out = append(out, notify.Signal{Key: a.key, Category: notify.CategoryNetwork, Class: a.class(),
			Subject: clip(subject), Status: st, Detail: a.detail()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// PortCheck names an open event whose port a poll can confirm.
type PortCheck struct {
	Host string
	Port string
}

// portShut: kinds whose port stays down until the problem is gone, so the
// port's operational status confirms the recovery a lost "up" log would.
func portShut(kind string) bool {
	return kind == KindErrDisable || kind == KindBPDUGuard || kind == KindLoopback
}

// PortChecks lists, per device and port, the open port-shutting events of
// ws, sorted, for the SNMP recovery check.
func (t *Tracker) PortChecks(ws string) []PortCheck {
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := map[PortCheck]bool{}
	var out []PortCheck
	for _, a := range t.actives {
		if a.ws != ws || !a.recovered.IsZero() || !portShut(a.ev.Kind) || a.ev.Port == "" {
			continue
		}
		c := PortCheck{Host: a.host, Port: a.ev.Port}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		return out[i].Port < out[j].Port
	})
	return out
}

// ObservePortStates applies a complete port-status read of host (ifName ->
// ifOperStatus). An open port-shutting event whose port is up starts the
// same stable wait as an "up" log; a port that is down again cancels it.
// Ports the read does not name are left alone.
func (t *Tracker) ObservePortStates(ws, host string, states map[string]int, now time.Time) {
	byNorm := make(map[string]int, len(states))
	for name, st := range states {
		byNorm[NormalizeIface(name)] = st
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, a := range t.actives {
		if a.ws != ws || a.host != host || !a.recovered.IsZero() || !portShut(a.ev.Kind) {
			continue
		}
		st, ok := byNorm[NormalizeIface(a.ev.Port)]
		switch {
		case !ok:
		case st == 1 && a.recovering.IsZero():
			a.recovering = now
			t.dueAt(now.Add(RecoverStable))
		case st != 1:
			a.recovering = time.Time{}
		}
	}
}

// PortCheckWorkspaces lists, sorted, the Workspaces that have an open
// port-shutting event, so the poll visits only those.
func (t *Tracker) PortCheckWorkspaces() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for _, a := range t.actives {
		if seen[a.ws] || !a.recovered.IsZero() || !portShut(a.ev.Kind) || a.ev.Port == "" {
			continue
		}
		seen[a.ws] = true
		out = append(out, a.ws)
	}
	sort.Strings(out)
	return out
}
