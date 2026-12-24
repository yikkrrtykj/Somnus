package topology

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Config is the "topology" section of a Workspace in the monitor file.
type Config struct {
	Enabled bool `json:"enabled"`
	// RefreshSeconds: structural refresh period (5-300, default 15).
	RefreshSeconds int `json:"refresh_seconds,omitempty"`
}

// Parse validates a raw "topology" section (empty: disabled).
func Parse(raw json.RawMessage) (Config, error) {
	var c Config
	if t := bytes.TrimSpace(raw); len(t) == 0 || string(t) == "null" {
		return c, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("topology: %w", err)
	}
	if dec.More() {
		return c, errors.New("topology: trailing data")
	}
	if c.RefreshSeconds == 0 {
		c.RefreshSeconds = 15
	}
	if c.RefreshSeconds < 5 || c.RefreshSeconds > 300 {
		return c, errors.New("topology: refresh_seconds out of range [5, 300]")
	}
	return c, nil
}

// PingSource is the published Ping state used as a live overlay.
type PingSource interface {
	Get(ws string) (*ping.View, bool)
}

// NodeView is a node with its live overlay.
type NodeView struct {
	Node
	// Status: worst Ping state of the device's targets (unknown when it
	// has none); never part of the change log.
	Status string `json:"status"`
	Degree int    `json:"degree"`
	// RC.4 I (V1 topology parity): StackMembers is the number of active
	// stack members of the device (inventory components, class
	// stack_member; 0 when it is not a stack). HAUnit is the configured
	// firewall HA unit whose address is one of the device's management
	// addresses, HAVIP whether one of them is the configured cluster VIP.
	// Overlays of the published view, never part of the change log.
	StackMembers int    `json:"stack_members,omitempty"`
	HAUnit       string `json:"ha_unit,omitempty"`
	HAVIP        bool   `json:"ha_vip,omitempty"`
}

// nodeRoles are the RC.4 overlays of one node (see NodeView).
type nodeRoles struct {
	stack  int
	haUnit string
	haVIP  bool
}

// rolesOf derives the stack and HA overlays of every node from its
// preloaded metadata and the infra snapshot (nil: no HA overlay).
func rolesOf(meta map[string]nodeMeta, snap *infra.Snapshot) map[string]nodeRoles {
	out := map[string]nodeRoles{}
	for dev, m := range meta {
		var r nodeRoles
		for _, c := range m.Components {
			if c.Class == "stack_member" {
				r.stack++
			}
		}
		if snap != nil {
			addrs := map[string]bool{}
			for _, a := range m.ManagementAddresses {
				addrs[a] = true
			}
			for _, u := range snap.HA.Units {
				if u.Address != "" && addrs[u.Address] {
					r.haUnit = u.Name
					break
				}
			}
			r.haVIP = snap.HA.VIP != "" && addrs[snap.HA.VIP]
		}
		if r != (nodeRoles{}) {
			out[dev] = r
		}
	}
	return out
}

// Published is one immutable topology view.
type Published struct {
	Workspace        string `json:"workspace_id"`
	Version          int64  `json:"version"`
	ConfigGeneration int64  `json:"config_generation"`
	Seq              int64  `json:"seq"`
	ComputedAt       string `json:"computed_at"`
	ValidUntil       string `json:"valid_until"`
	// StatusValidUntil: node statuses from Ping are current trusted health
	// only until this time (B3-R2-4); later they are stale.
	StatusValidUntil *string    `json:"status_valid_until,omitempty"`
	Nodes            []NodeView `json:"nodes"`
	Edges            []Edge     `json:"edges"`
	// DownEdges are the links with a port that is down at either end, by
	// the port states (read far more often than the neighbours).
	DownEdges   []string `json:"down_edges"`
	PingVersion int64    `json:"ping_version"`
	// ServerPorts: the switch edge port of each located configured server
	// (RC.4 I); a server without ARP + FDB evidence is absent.
	ServerPorts []GatewayPort `json:"server_ports"`
	// FirewallPorts: the core switch port of each firewall unit (by name; a
	// single firewall has none), found the same way.
	FirewallPorts []GatewayPort `json:"firewall_ports"`
	// ComputeMs: load, record and build wall time.
	ComputeMs float64 `json:"compute_ms"`
	// Fold is the last known cabling for alert folding (not served).
	Fold Fold `json:"-"`
	// LAGs are the aggregates of every switch for the alerts (not served;
	// the Inspector shows each port).
	LAGs []LAG `json:"-"`

	validUntil     time.Time
	statusUntil    time.Time
	byNode         map[string]int
	pingTargets    map[string][]ping.Result
	meta           map[string]nodeMeta
	full, redacted json.RawMessage
	redactKey      []byte
	// structNodes and degree are the structure the overlay decorates.
	structNodes []Node
	degree      map[string]int
	roles       map[string]nodeRoles
}

// Body returns the serialised view.
func (p *Published) Body(identityValues bool) json.RawMessage {
	if identityValues {
		return p.full
	}
	return p.redacted
}

// Expired compares the fixed validity with now.
//
// The node statuses taken from Ping expire at StatusValidUntil (B3-R2-4),
// possibly before the structure: the view as a whole is then expired.
func (p *Published) Expired(now time.Time) bool { return !now.Before(p.ValidUntilTime()) }

// ValidUntilTime is the fixed validity.
func (p *Published) ValidUntilTime() time.Time {
	if !p.statusUntil.IsZero() && p.statusUntil.Before(p.validUntil) {
		return p.statusUntil
	}
	return p.validUntil
}

// StructureValidUntil is the validity of the structure and the port states,
// which the Ping overlay does not shorten.
func (p *Published) StructureValidUntil() time.Time { return p.validUntil }

// RedactKey is the token key of the view.
func (p *Published) RedactKey() []byte { return p.redactKey }

// InspectorPort is one present port on an inspected device.
type InspectorPort struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	LAG   string `json:"lag_port_id,omitempty"`
	// B3-R06 detail (loaded at refresh; see inspector.go).
	Members     []string        `json:"lag_members,omitempty"`
	Index       *IndexWindow    `json:"if_index"`
	Component   *PortComponent  `json:"component,omitempty"`
	Bindings    []PortBinding   `json:"bindings,omitempty"`
	Operational PortOperational `json:"operational"`
	// AdminDown: shut down on the switch, so it is not expected to be up.
	AdminDown bool `json:"admin_down,omitempty"`
	// Live are the current counter values (C9): rates, error and discard
	// rates with explicit validity; null when the port was not measured.
	Live    *infra.PortMetrics `json:"live"`
	History []HistoryLink      `json:"history,omitempty"`
}

type nodeMeta struct {
	ManagementAddresses []string
	Serial              string
	ChassisID           string
	SysObjectID         string
	Ports               []InspectorPort
	Components          []DeviceComponent
	Freshness           *Freshness
	Infra               *InfraExcerpt
}

// Inspector is the unified Inspector body of one node: the node, its
// edges with both ports, preloaded read-only metadata, and its Ping targets.
type Inspector struct {
	Node                NodeView        `json:"node"`
	Edges               []Edge          `json:"edges"`
	Neighbours          []Node          `json:"neighbours"`
	Ping                []ping.Result   `json:"ping"`
	ManagementAddresses []string        `json:"management_addresses,omitempty"`
	Serial              string          `json:"serial,omitempty"`
	ChassisID           string          `json:"chassis_id,omitempty"`
	SysObjectID         string          `json:"sys_object_id,omitempty"`
	Ports               []InspectorPort `json:"ports,omitempty"`
	// Components are the active stack members / modules (serials only
	// with identity values); Freshness the latest accepted collection;
	// Infra the device's part of the B2 snapshot; History the read-only
	// history queries of the device.
	Components []DeviceComponent `json:"components"`
	Freshness  *Freshness        `json:"freshness"`
	Infra      *InfraExcerpt     `json:"infra"`
	History    []HistoryLink     `json:"history"`
	Seq        int64             `json:"seq"`
	Version    int64             `json:"version"`
	ComputedAt string            `json:"computed_at"`
	ValidUntil string            `json:"valid_until"`
}

// Inspect returns the Inspector body of a node (no I/O).
func (p *Published) Inspect(id string, identityValues bool) (json.RawMessage, bool) {
	i, ok := p.byNode[id]
	if !ok {
		return nil, false
	}
	in := Inspector{Node: p.Nodes[i], Edges: []Edge{}, Neighbours: []Node{}, Ping: p.pingTargets[id], Seq: p.Seq, Version: p.Version,
		ComputedAt: p.ComputedAt, ValidUntil: p.ValidUntil}
	if in.Ping == nil {
		in.Ping = []ping.Result{}
	}
	if m, ok := p.meta[id]; ok {
		if len(m.ManagementAddresses) > 0 {
			in.ManagementAddresses = append([]string(nil), m.ManagementAddresses...)
		}
		in.SysObjectID = m.SysObjectID
		if len(m.Ports) > 0 {
			in.Ports = append([]InspectorPort(nil), m.Ports...)
		}
		if identityValues {
			in.Serial = m.Serial
			in.ChassisID = m.ChassisID
		}
		for _, c := range m.Components {
			if !identityValues {
				c.Serial = ""
			}
			in.Components = append(in.Components, c)
		}
		in.Freshness, in.Infra = m.Freshness, m.Infra
	}
	if in.Components == nil {
		in.Components = []DeviceComponent{}
	}
	in.History = []HistoryLink{{Template: "device_scrape_up", Path: metricPath("device_scrape_up", p.Workspace, id, "")}}
	for _, t := range in.Ping {
		if !identityValues { // before it is escaped: an escaped address is not recognised
			t.Key = infra.RedactString(t.Key, p.redactKey)
		}
		in.History = append(in.History, HistoryLink{Template: "ping_history",
			Path: "/api/v2/workspaces/" + url.PathEscape(p.Workspace) + "/ping/history?" + url.Values{"target": {t.Key}, "range": {"1h"}}.Encode()})
	}
	seen := map[string]bool{}
	for _, e := range p.Edges {
		if e.A.Device != id && e.B.Device != id {
			continue
		}
		in.Edges = append(in.Edges, e)
		other := e.B.Device
		if other == id {
			other = e.A.Device
		}
		if j, ok := p.byNode[other]; ok && !seen[other] {
			seen[other] = true
			in.Neighbours = append(in.Neighbours, p.Nodes[j].Node)
		}
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, false
	}
	if !identityValues {
		if body, err = infra.Redact(body, p.redactKey); err != nil {
			return nil, false
		}
	}
	return body, true
}

type wsState struct {
	cfg  Config
	gen  int64
	cur  *Published
	ver  int64
	next time.Time
	err  string
	// red redacts the Workspace's successive views (most of a view repeats
	// from one publication to the next).
	red *infra.RedactCache
	// apPlaces: where each AP was last learned (alert folding).
	apPlaces map[string]apPlace
}

// Runtime refreshes the topology of each enabled Workspace.
type Runtime struct {
	Store    *storage.Store
	Recorder *Recorder
	Ping     PingSource
	ARP      ARPLookup
	FDB      FDBLookup
	// Infra is the B2 snapshot the Inspector excerpts (optional).
	Infra InfraSource
	// PortMetrics reads the port counters at each refresh (optional, C9).
	PortMetrics PortMetricsSource
	// PortStates are the collector's port states (optional).
	PortStates PortStateSource
	Now        func() time.Time
	Logger     *slog.Logger
	// RedactKey tokenises identity values for readers without them.
	RedactKey []byte

	mu sync.Mutex
	// overlays counts overlay-only republications (V2.0-D F03).
	overlays atomic.Int64
	ws       map[string]*wsState
	gen      int64
}

func (r *Runtime) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Apply replaces the configurations.
func (r *Runtime) Apply(cfgs map[string]Config) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ws == nil {
		r.ws = map[string]*wsState{}
	}
	r.gen++
	for ws := range r.ws {
		if c, ok := cfgs[ws]; !ok || !c.Enabled {
			delete(r.ws, ws)
			r.Recorder.Forget(ws)
		}
	}
	for ws, c := range cfgs {
		if !c.Enabled {
			continue
		}
		st := r.ws[ws]
		if st == nil {
			st = &wsState{red: &infra.RedactCache{}}
			r.ws[ws] = st
		}
		if st.cfg != c {
			st.cfg, st.gen, st.next = c, r.gen, time.Time{}
		}
	}
}

// Get returns the published view (no I/O).
func (r *Runtime) Get(ws string) (*Published, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.ws[ws]; st != nil && st.cur != nil {
		return st.cur, true
	}
	return nil, false
}

// Enabled reports whether topology is configured for ws.
func (r *Runtime) Enabled(ws string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ws[ws] != nil
}

// LastError is the last refresh error of ws ("" when none).
func (r *Runtime) LastError(ws string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.ws[ws]; st != nil {
		return st.err
	}
	return ""
}

// Refresh refreshes every Workspace that is due.
func (r *Runtime) Refresh(ctx context.Context) {
	now := r.now()
	r.mu.Lock()
	var due []string
	var overlay []string
	for ws, st := range r.ws {
		if !now.Before(st.next) {
			due = append(due, ws)
		} else if st.cur != nil {
			overlay = append(overlay, ws)
		}
	}
	r.mu.Unlock()
	sort.Strings(due)
	for _, ws := range due {
		if err := r.RefreshOne(ctx, ws); err != nil && r.Logger != nil {
			r.Logger.Warn("topology refresh failed", "workspace", ws, "error", err.Error())
		}
	}
	// Node health follows every Ping version between structural
	// refreshes (overlay only; no I/O).
	sort.Strings(overlay)
	for _, ws := range overlay {
		r.OverlayOne(ws)
	}
}

func loadNodeMeta(ctx context.Context, tx *sql.Tx, ws string, g Graph, lags map[string]string) (map[string]nodeMeta, error) {
	out := make(map[string]nodeMeta, len(g.Nodes))
	mr, err := tx.QueryContext(ctx, `SELECT device_id, address FROM management_addresses WHERE workspace_id=? AND valid_to IS NULL ORDER BY address`, ws)
	if err != nil {
		return nil, err
	}
	for mr.Next() {
		var devID, addr string
		if err := mr.Scan(&devID, &addr); err != nil {
			mr.Close()
			return nil, err
		}
		if _, ok := g.Nodes[devID]; !ok {
			continue
		}
		m := out[devID]
		m.ManagementAddresses = append(m.ManagementAddresses, addr)
		out[devID] = m
	}
	if err := mr.Close(); err != nil {
		return nil, err
	}

	evr, err := tx.QueryContext(ctx, `SELECT device_id, kind, value FROM device_evidence
		WHERE workspace_id=? AND valid_to IS NULL AND kind IN ('serial', 'chassis_id', 'sys_object_id')
		ORDER BY CASE WHEN confidence='strong' THEN 0 ELSE 1 END, valid_from DESC`, ws)
	if err != nil {
		return nil, err
	}
	for evr.Next() {
		var devID, kind, val string
		if err := evr.Scan(&devID, &kind, &val); err != nil {
			evr.Close()
			return nil, err
		}
		if _, ok := g.Nodes[devID]; !ok {
			continue
		}
		m := out[devID]
		switch kind {
		case "serial":
			if m.Serial == "" {
				m.Serial = val
			}
		case "chassis_id":
			if m.ChassisID == "" {
				m.ChassisID = val
			}
		case "sys_object_id":
			if m.SysObjectID == "" {
				m.SysObjectID = val
			}
		}
		out[devID] = m
	}
	if err := evr.Close(); err != nil {
		return nil, err
	}

	pr, err := tx.QueryContext(ctx, `SELECT device_id, id, display_name, kind, state FROM ports
		WHERE workspace_id=? AND state='present' ORDER BY name_key, id`, ws)
	if err != nil {
		return nil, err
	}
	defer pr.Close()
	for pr.Next() {
		var devID string
		var p InspectorPort
		if err := pr.Scan(&devID, &p.ID, &p.Name, &p.Kind, &p.State); err != nil {
			return nil, err
		}
		if _, ok := g.Nodes[devID]; !ok {
			continue
		}
		p.LAG = lags[p.ID]
		m := out[devID]
		m.Ports = append(m.Ports, p)
		out[devID] = m
	}
	return out, pr.Err()
}

// RefreshOne loads, records and publishes one Workspace.
func (r *Runtime) RefreshOne(ctx context.Context, ws string) error {
	r.mu.Lock()
	st := r.ws[ws]
	if st == nil {
		r.mu.Unlock()
		return nil
	}
	cfg, gen, places := st.cfg, st.gen, st.apPlaces
	var prevAttach []Edge
	if st.cur != nil {
		for _, e := range st.cur.Edges {
			if strings.HasPrefix(e.ID, attachPrefix) {
				prevAttach = append(prevAttach, e)
			}
		}
	}
	r.mu.Unlock()
	now := r.now()
	began := time.Now()
	var g Graph
	var meta map[string]nodeMeta
	var serverAddrs map[string][]string
	var swPorts map[string]SwitchPortRef
	var roles map[string]nodeRoles
	var snap *infra.Snapshot
	var foldLinks []FoldLink
	var lagMem lagLinks
	err := r.Store.Read(ctx, func(tx *sql.Tx) error {
		var err error
		var lags map[string]string
		g, lags, err = load(ctx, tx, ws, now)
		if err != nil {
			return err
		}
		if meta, err = loadNodeMeta(ctx, tx, ws, g, lags); err != nil {
			return err
		}
		if err = loadInspectorDetail(ctx, tx, ws, g, meta, lags); err != nil {
			return err
		}
		if serverAddrs, swPorts, err = loadAttachIndex(ctx, tx, ws, g, lags); err != nil {
			return err
		}
		if foldLinks, err = loadFoldLinks(ctx, tx, ws, g, now); err != nil {
			return err
		}
		lagMem, err = loadLAGLinks(ctx, tx, ws, now)
		return err
	})
	if err == nil {
		if r.Infra != nil {
			snap, _ = r.Infra(ws)
		}
		applyInfra(ws, meta, snap)
		roles = rolesOf(meta, snap)
		if r.PortMetrics != nil {
			if perr := applyPortMetrics(ctx, ws, r.PortMetrics, meta, now); perr != nil && r.Logger != nil {
				r.Logger.Warn("topology port metrics unavailable", "workspace", ws, "error", perr.Error())
			}
		}
		if r.PortStates != nil {
			applyPortStates(r.PortStates(ws, now), meta)
		}
	}
	if err == nil && r.ARP != nil && r.FDB != nil && len(serverAddrs) > 0 {
		if aerr := AttachServers(ctx, ws, g, serverAddrs, swPorts, r.ARP, r.FDB, now, prevAttach); aerr != nil && r.Logger != nil {
			r.Logger.Warn("topology server attach failed", "workspace", ws, "error", aerr.Error())
		}
	}
	var serverPorts, firewallPorts []GatewayPort
	if err == nil && snap != nil && r.ARP != nil && r.FDB != nil {
		addrs := map[string]string{}
		for _, gw := range snap.Gateways {
			if gw.Kind == "server" && gw.Address != "" {
				addrs[gw.ID] = gw.Address
			}
		}
		var lerr error
		if serverPorts, lerr = LocateGateways(ctx, ws, g, addrs, swPorts, r.ARP, r.FDB, now); lerr != nil && r.Logger != nil {
			r.Logger.Warn("topology server locate failed", "workspace", ws, "error", lerr.Error())
		}
		if firewallPorts, lerr = LocateFirewalls(ctx, ws, g, firewallAddresses(snap), swPorts, r.ARP, r.FDB, now); lerr != nil && r.Logger != nil {
			r.Logger.Warn("topology firewall locate failed", "workspace", ws, "error", lerr.Error())
		}
	}
	fence := func() bool {
		r.mu.Lock()
		cur := r.ws[ws]
		ok := cur != nil && cur.gen == gen
		r.mu.Unlock()
		return ok
	}
	var res Result
	if err == nil {
		res, err = r.Recorder.RecordFenced(ctx, ws, g, now, fence)
	}
	if errors.Is(err, ErrFenced) {
		return nil
	}
	r.mu.Lock()
	if st = r.ws[ws]; st != nil && st.gen == gen {
		st.next = now.Add(time.Duration(cfg.RefreshSeconds) * time.Second)
		st.err = ""
		if err != nil {
			st.err = err.Error()
		}
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	p := &Published{Workspace: ws, ConfigGeneration: gen, Seq: res.Seq, ComputedAt: timefmt.Format(now),
		validUntil: now.Add(3 * time.Duration(cfg.RefreshSeconds) * time.Second), byNode: map[string]int{},
		pingTargets: map[string][]ping.Result{}, meta: meta, Edges: []Edge{}, Nodes: []NodeView{}, ServerPorts: append([]GatewayPort{}, serverPorts...),
		FirewallPorts: append([]GatewayPort{}, firewallPorts...)}
	p.ValidUntil = timefmt.Format(p.validUntil)
	c := g.canonical()
	p.Edges = append(p.Edges, c.Edges...)
	p.degree = map[string]int{}
	for _, e := range c.Edges {
		p.degree[e.A.Device]++
		p.degree[e.B.Device]++
	}
	p.DownEdges = downEdges(c.Edges, meta)
	p.structNodes = c.Nodes
	p.LAGs = lagsOf(c.Nodes, meta, lagMem)
	p.roles = roles
	var pv *ping.View
	if r.Ping != nil {
		pv, _ = r.Ping.Get(ws)
	}
	p.Fold = Fold{Links: foldLinks, Switch: map[string]string{}}
	if pv != nil {
		places = locateAPs(ctx, ws, places, pv, swPorts, r.ARP, r.FDB, now)
	}
	for addr, pl := range places {
		if pl.device != "" {
			p.Fold.Switch[addr] = pl.device
		}
	}
	p.overlay(pv, now)
	p.ComputeMs = float64(time.Since(began).Microseconds()) / 1000
	r.mu.Lock()
	if st = r.ws[ws]; st == nil || st.gen != gen {
		r.mu.Unlock()
		return nil
	}
	st.ver++
	p.Version = st.ver
	st.apPlaces = places
	r.mu.Unlock()
	if err := r.seal(p); err != nil {
		return err
	}
	r.mu.Lock()
	if st = r.ws[ws]; st != nil && st.gen == gen && (st.cur == nil || st.cur.Version < p.Version) {
		st.cur = p
	}
	r.mu.Unlock()
	return nil
}

// downEdges lists the links with a port that is down, unless it was shut
// down on the switch or the cable was moved: its other end is known on
// another link that is up.
func downEdges(edges []Edge, meta map[string]nodeMeta) []string {
	down := map[string]bool{}
	for _, m := range meta {
		for _, p := range m.Ports {
			down[p.ID] = p.currentStatus() == "down" && !p.AdminDown
		}
	}
	live := map[string]bool{}
	for _, e := range edges {
		if e.Validity == EvidenceValid && !down[e.A.Port] && !down[e.B.Port] {
			live[e.A.Port], live[e.B.Port] = true, true
		}
	}
	out := []string{}
	for _, e := range edges {
		if (down[e.A.Port] || down[e.B.Port]) && !live[e.A.Port] && !live[e.B.Port] {
			out = append(out, e.ID)
		}
	}
	return out
}

// firewallAddresses: the address of each unit of a pair, or the one of a
// single firewall.
func firewallAddresses(snap *infra.Snapshot) map[string]string {
	out := map[string]string{}
	for _, u := range snap.HA.Units {
		if u.Address != "" {
			out[u.Name] = u.Address
		}
	}
	if len(snap.HA.Units) == 0 && snap.HA.VIP != "" {
		out[""] = snap.HA.VIP
	}
	return out
}

// Run refreshes on tick until ctx ends.
func (r *Runtime) Run(ctx context.Context, tick time.Duration) {
	t := time.NewTicker(tick)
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

// overlay sets the live node health of p from the Ping view pv (nil: no
// Ping): node statuses, their validity and the Ping version. Structure,
// sequence and structural validity are untouched.
func (p *Published) overlay(pv *ping.View, now time.Time) {
	p.pingTargets = map[string][]ping.Result{}
	p.PingVersion, p.statusUntil, p.StatusValidUntil = 0, time.Time{}, nil
	if pv != nil {
		p.PingVersion = pv.Version
		// Same tokens as the Ping view the overlay comes from.
		p.redactKey = pv.RedactKey()
		// Results past their validity are not current health
		// (B3-R2-4); node status validity is the earliest validity of
		// the results still current.
		// Only device targets carry node health: the others are skipped
		// before any copy or validity check (ping.ExpireResults semantics).
		var statusVU time.Time
		all := !pv.ValidUntilTime().After(now)
		for _, t := range pv.Targets {
			if t.DeviceID == "" {
				continue
			}
			if all || t.Expired(now) {
				t.State = ping.StateExpired
			}
			if t.State != ping.StateExpired && t.ValidUntil != nil {
				if vu, err := timefmt.Parse(*t.ValidUntil); err == nil && (statusVU.IsZero() || vu.Before(statusVU)) {
					statusVU = vu
				}
			}
			if t.State == ping.StateExpired {
				t.State, t.Reason = "stale", "ping_expired"
			}
			p.pingTargets[t.DeviceID] = append(p.pingTargets[t.DeviceID], t)
		}
		if !statusVU.IsZero() {
			p.statusUntil = statusVU
			vs := timefmt.Format(statusVU)
			p.StatusValidUntil = &vs
		}
	}
	rank := map[string]int{"down": 0, "degraded": 1, "stale": 2, "unknown": 3, "up": 4}
	p.Nodes = make([]NodeView, 0, len(p.structNodes))
	p.byNode = make(map[string]int, len(p.structNodes))
	for i, n := range p.structNodes {
		status := "unknown"
		for j, t := range p.pingTargets[n.ID] {
			if j == 0 || rank[t.State] < rank[status] {
				status = t.State
			}
		}
		ro := p.roles[n.ID]
		if ro.haUnit != "" {
			// Both units of a pair call themselves the same.
			n.Name = ro.haUnit
		}
		p.Nodes = append(p.Nodes, NodeView{Node: n, Status: status, Degree: p.degree[n.ID], StackMembers: ro.stack, HAUnit: ro.haUnit, HAVIP: ro.haVIP})
		p.byNode[n.ID] = i
	}
}

// OverlayOne republishes the current view of ws with the node health of
// a newer Ping version (V2.0-D F03): no database read, no change-log
// record, the structure, Seq and structural validity unchanged. It is
// dropped when a structural refresh or a configuration change published
// in the meantime, so an overlay never replaces a newer structure.
func (r *Runtime) OverlayOne(ws string) bool {
	if r.Ping == nil {
		return false
	}
	r.mu.Lock()
	st := r.ws[ws]
	if st == nil || st.cur == nil {
		r.mu.Unlock()
		return false
	}
	base, gen := st.cur, st.gen
	r.mu.Unlock()
	pv, ok := r.Ping.Get(ws)
	if !ok || pv.Version <= base.PingVersion || base.ConfigGeneration != gen {
		return false
	}
	began := time.Now()
	p := &Published{Workspace: base.Workspace, ConfigGeneration: base.ConfigGeneration, Seq: base.Seq, ComputedAt: base.ComputedAt,
		ValidUntil: base.ValidUntil, Edges: base.Edges, DownEdges: base.DownEdges, validUntil: base.validUntil, meta: base.meta,
		structNodes: base.structNodes, degree: base.degree, roles: base.roles, redactKey: base.redactKey, ServerPorts: base.ServerPorts, FirewallPorts: base.FirewallPorts, Fold: base.Fold, LAGs: base.LAGs}
	p.overlay(pv, r.now())
	p.ComputeMs = float64(time.Since(began).Microseconds()) / 1000
	r.mu.Lock()
	if st = r.ws[ws]; st == nil || st.gen != gen || st.cur != base {
		r.mu.Unlock()
		return false
	}
	st.ver++
	p.Version = st.ver
	r.mu.Unlock()
	if err := r.seal(p); err != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if st = r.ws[ws]; st == nil || st.gen != gen || st.cur != base {
		return false
	}
	st.cur = p
	r.overlays.Add(1)
	return true
}

// seal serialises p and its redacted form.
func (r *Runtime) seal(p *Published) error {
	full, err := json.Marshal(p)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if p.redactKey == nil {
		if r.RedactKey == nil {
			r.RedactKey = make([]byte, 32)
			_, _ = rand.Read(r.RedactKey)
		}
		p.redactKey = r.RedactKey
	}
	var cache *infra.RedactCache
	if st := r.ws[p.Workspace]; st != nil {
		cache = st.red
	}
	r.mu.Unlock()
	red, err := cache.Redact(full, p.redactKey)
	if err != nil {
		return err
	}
	p.full, p.redacted = full, red
	return nil
}

// Overlays counts overlay-only republications.
func (r *Runtime) Overlays() int64 { return r.overlays.Load() }
