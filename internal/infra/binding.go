package infra

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/somnus/internal/storage"
	"github.com/yikkrrtykj/somnus/internal/timefmt"
)

// Data attribution (B2-R01). Raw Prometheus series carry no Workspace:
// a series belongs to a Workspace only through the B0 binding history —
// the windows in which one of the Workspace's devices held the scraped
// address (management_addresses) and, for an interface, in which an
// ifIndex pointed at one of its stable ports in one boot epoch
// (port_index_map). The batch queries of a refresh stay; what changes is
// that every device metric sample is checked against these windows:
//
//   - a sample is attributable to a subject only inside one segment of
//     its binding (half-open [From, To)) and outside every window in
//     which another device of any Workspace held the same address;
//   - a rate needs both samples, and every sample between them, in the
//     same segment (same device, port, ifIndex and boot epoch);
//   - a device that is not verified, is retired or in conflict binds
//     nothing; an address no device of the Workspace holds binds nothing:
//     a configured address never grants another Workspace's data.
//
// The binding is read in a short read transaction before the requests
// and again before publishing (no transaction is held across HTTP). A
// subject whose fingerprint changed in between is not published as
// current (binding_changed). As in B0, a change made and undone between
// the two reads (ABA) is not detected.
//
// Non-device targets (ISP gateways, remote probes, AP ICMP, the wireless
// controller) have no inventory identity. Their trust is a target scope:
// the configured (job, address) must be claimed by exactly one active
// Workspace, and the address must not be held by a device of another
// Workspace inside the window (target_scope.go).

// Subject is one thing whose metrics are attributed: a device (Address),
// one of its interfaces by ifIndex, or one by interface name.
type Subject struct {
	Key       string
	Address   string
	IfIndex   int
	PortNames []string
}

// Seg is one attributable window of a subject.
type Seg struct {
	From     time.Time
	To       time.Time // zero while open
	DeviceID string
	PortID   string
	IfIndex  int
	Epoch    string
}

// Key identifies the continuity domain of a segment: a rate never spans
// two keys.
func (s Seg) Key() string {
	b := make([]byte, 0, len(s.DeviceID)+len(s.PortID)+len(s.Epoch)+48)
	b = append(append(b, s.DeviceID...), '|')
	b = append(append(b, s.PortID...), '|')
	b = append(strconv.AppendInt(b, int64(s.IfIndex), 10), '|')
	b = append(append(b, s.Epoch...), '|')
	return string(s.From.UTC().AppendFormat(b, time.RFC3339Nano))
}

// sameDomain reports whether s and o are one continuity domain (equal
// Keys), field by field: the per-sample filters compare segments without
// formatting a Key for each sample.
func (s Seg) sameDomain(o Seg) bool {
	return s.DeviceID == o.DeviceID && s.PortID == o.PortID && s.IfIndex == o.IfIndex && s.Epoch == o.Epoch && s.From.Equal(o.From)
}

func (s Seg) holds(t time.Time) bool {
	return !t.Before(s.From) && (s.To.IsZero() || t.Before(s.To))
}

// Interval is another holder's window [From, To); To zero while open.
type Interval struct{ From, To time.Time }

func (iv Interval) holds(t time.Time) bool {
	return !t.Before(iv.From) && (iv.To.IsZero() || t.Before(iv.To))
}

// overlaps reports whether [From, To) intersects [a, b].
func (iv Interval) overlaps(a, b time.Time) bool {
	if b.Before(a) {
		a, b = b, a
	}
	return !iv.From.After(b) && (iv.To.IsZero() || iv.To.After(a))
}

// Binding states.
const (
	BindingBound        = "bound"
	BindingUnbound      = "unbound"       // no device of the Workspace holds the address in the window
	BindingNoPort       = "no_port"       // the device holds the address, no port maps the interface
	BindingAmbiguous    = "ambiguous"     // two ports match the interface name at once
	BindingUntrusted    = "untrusted"     // the holder is not verified, retired or in conflict
	BindingFragmented   = "fragmented"    // more windows than the bound
	BindingChanged      = "changed"       // differs between the two reads of a refresh
	BindingInactive     = "inactive_ws"   // the Workspace is not active
	BindingPortReplaced = "port_replaced" // same-name physical port replaced without explicit binding migration
)

// Binding is the resolved history of one subject in the window.
type Binding struct {
	State       string
	Segments    []Seg
	Others      []Interval
	Fingerprint string
}

// Current returns the segment holding at t.
func (b Binding) Current(t time.Time) (Seg, bool) {
	for i := len(b.Segments) - 1; i >= 0; i-- {
		if b.Segments[i].holds(t) {
			return b.Segments[i], true
		}
	}
	return Seg{}, false
}

// SegmentAt returns the key of the segment holding t, and false when the
// sample is not attributable (no segment, or another holder's window).
func (b Binding) SegmentAt(t time.Time) (Seg, bool) {
	if b.State != BindingBound {
		return Seg{}, false
	}
	for _, o := range b.Others {
		if o.holds(t) {
			return Seg{}, false
		}
	}
	return b.Current(t)
}

// HeldElsewhere reports whether another holder's window is open at t.
func (b Binding) HeldElsewhere(t time.Time) bool {
	return slices.ContainsFunc(b.Others, func(o Interval) bool { return o.holds(t) })
}

// OverlapsOther reports whether any other holder window intersects [a, c].
func (b Binding) OverlapsOther(a, c time.Time) bool {
	for _, o := range b.Others {
		if o.overlaps(a, c) {
			return true
		}
	}
	return false
}

// ValidUntil returns the earliest time after at when the segment at at ends
// or another holder's window starts (zero if open-ended).
func (b Binding) ValidUntil(at time.Time) time.Time {
	if b.State != BindingBound {
		return time.Time{}
	}
	seg, ok := b.SegmentAt(at)
	if !ok {
		return time.Time{}
	}
	out := seg.To
	for _, o := range b.Others {
		if o.From.After(at) && (out.IsZero() || o.From.Before(out)) {
			out = o.From
		}
	}
	return out
}

// Bindings is the result of one resolution.
type Bindings struct {
	// Active is false when the Workspace is not active: nothing is bound.
	Active bool
	By     map[string]Binding
	// Holders maps an address to the Workspaces whose devices held it in
	// the window (target scopes). Presence in the map distinguishes
	// "checked and held by nobody" from "never checked".
	Holders map[string][]string
}

// Get returns the binding of key (unbound when absent).
func (b Bindings) Get(key string) Binding {
	if x, ok := b.By[key]; ok {
		return x
	}
	return Binding{State: BindingUnbound}
}

// HoldersOf returns the queried holders of addr and whether addr was queried.
func (b Bindings) HoldersOf(addr string) ([]string, bool) {
	if b.Holders == nil {
		return nil, false
	}
	ws, ok := b.Holders[addr]
	return ws, ok
}

// Attributor resolves bindings for a Workspace over [from, to].
type Attributor interface {
	Resolve(ctx context.Context, ws string, subjects []Subject, addresses []string, from, to time.Time) (Bindings, error)
}

// querier is the read side of a transaction.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// stmtCache prepares each distinct query once per resolution (one read
// transaction): the per-subject reads differ only in their arguments. A
// query the Store already prepared on its read pool is bound to the
// transaction instead of parsed again; the others are noted in missing,
// for the caller to prepare once the transaction ends.
type stmtCache struct {
	tx      *sql.Tx
	store   *storage.Store
	stmts   map[string]*sql.Stmt
	missing []string
}

func (c *stmtCache) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	st, ok := c.stmts[query]
	if !ok {
		var err error
		if shared := c.shared(query); shared != nil {
			st = c.tx.StmtContext(ctx, shared)
		} else {
			if st, err = c.tx.PrepareContext(ctx, query); err != nil {
				return nil, err
			}
			c.missing = append(c.missing, query)
		}
		c.stmts[query] = st
	}
	return st.QueryContext(ctx, args...)
}

func (c *stmtCache) shared(query string) *sql.Stmt {
	if c.store == nil {
		return nil
	}
	return c.store.SharedReadStmt(query)
}

func (c *stmtCache) close() {
	for _, st := range c.stmts {
		_ = st.Close()
	}
}

// MaxBindingWindows bounds the history rows read per subject (B0-R05).
const MaxBindingWindows = 64

// StoreAttributor reads bindings from the B0 tables.
type StoreAttributor struct{ Store *storage.Store }

// Resolve reads every subject in one read transaction. addresses are the
// non-device target addresses whose holders are needed for target scopes.
func (a StoreAttributor) Resolve(ctx context.Context, ws string, subjects []Subject, addresses []string, from, to time.Time) (Bindings, error) {
	out := Bindings{By: map[string]Binding{}, Holders: map[string][]string{}}
	var missing []string
	err := a.Store.Read(ctx, func(tx *sql.Tx) error {
		var status string
		err := tx.QueryRowContext(ctx, `SELECT status FROM workspaces WHERE id=?`, ws).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if out.Active = status == "active"; !out.Active {
			return nil
		}
		q := &stmtCache{tx: tx, store: a.Store, stmts: map[string]*sql.Stmt{}}
		defer func() { missing = q.missing; q.close() }()
		subjectAddrs := make([]string, 0, len(subjects))
		for _, s := range subjects {
			subjectAddrs = append(subjectAddrs, s.Address)
		}
		devices, err := readDeviceWindowsBatch(ctx, q, ws, uniqueStrings(subjectAddrs), from, to)
		if err != nil {
			return err
		}
		for _, s := range subjects {
			b, err := resolveSubject(ctx, q, ws, s, devices[s.Address], from, to)
			if err != nil {
				return err
			}
			out.By[s.Key] = b
		}
		addrs := uniqueStrings(addresses)
		held, err := holdersBatch(ctx, q, addrs, from, to)
		if err != nil {
			return err
		}
		for _, addr := range addrs {
			out.Holders[addr] = held[addr]
		}
		return nil
	})
	// Prepared on the read pool for the next resolution (best effort: a
	// query that cannot be prepared is prepared per transaction as before).
	for _, query := range missing {
		_ = a.Store.ReadStmt(ctx, query)
	}
	return out, err
}

// deviceWindows are the windows in which devices held one address.
type deviceWindows struct {
	mine    []devWin // devices of this Workspace
	others  []Interval
	tooMany bool
}

type devWin struct {
	device              string
	from, to            time.Time // to zero while open
	identity, lifecycle string
}

func parseOpt(s sql.NullString) (time.Time, error) {
	if !s.Valid {
		return time.Time{}, nil
	}
	return timefmt.Parse(s.String)
}

// addressListJSON encodes addresses for json_each, so one statement
// covers the whole set whatever its size.
func addressListJSON(addresses []string) string {
	if addresses == nil {
		addresses = []string{}
	}
	j, _ := json.Marshal(addresses)
	return string(j)
}

// readDeviceWindowsBatch reads, for every address in one statement, the
// windows in which devices held it: per address at most
// 2*MaxBindingWindows+1 rows in valid_from order, as the per-address query
// read them.
func readDeviceWindowsBatch(ctx context.Context, tx querier, ws string, addresses []string, from, to time.Time) (map[string]deviceWindows, error) {
	out := make(map[string]deviceWindows, len(addresses))
	if len(addresses) == 0 {
		return out, nil
	}
	limit := 2*MaxBindingWindows + 1
	rows, err := tx.QueryContext(ctx, `SELECT address, workspace_id, device_id, valid_from, valid_to, identity_state, lifecycle FROM (
		SELECT m.address, m.workspace_id, m.device_id, m.valid_from, m.valid_to, d.identity_state, d.lifecycle,
			row_number() OVER (PARTITION BY m.address ORDER BY m.valid_from) AS rn
		FROM management_addresses m JOIN devices d ON d.workspace_id = m.workspace_id AND d.id = m.device_id
		WHERE m.address IN (SELECT value FROM json_each(?)) AND m.valid_from <= ? AND (m.valid_to IS NULL OR m.valid_to > ?))
		WHERE rn <= ? ORDER BY address, rn`, addressListJSON(addresses), timefmt.Format(to), timefmt.Format(from), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var addr, w, dev, f, idState, life string
		var t sql.NullString
		if err := rows.Scan(&addr, &w, &dev, &f, &t, &idState, &life); err != nil {
			return nil, err
		}
		ft, err := timefmt.Parse(f)
		if err != nil {
			return nil, err
		}
		tt, err := parseOpt(t)
		if err != nil {
			return nil, err
		}
		counts[addr]++
		dw := out[addr]
		if w == ws {
			dw.mine = append(dw.mine, devWin{device: dev, from: ft, to: tt, identity: idState, lifecycle: life})
		} else {
			dw.others = append(dw.others, Interval{From: ft, To: tt})
		}
		out[addr] = dw
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for addr, n := range counts {
		if n > 2*MaxBindingWindows {
			dw := out[addr]
			dw.tooMany = true
			out[addr] = dw
		}
	}
	return out, nil
}

// holdersBatch returns, for every address in one statement, the
// Workspaces whose devices held it in the window (sorted; truncated past
// MaxBindingWindows with an overflow marker so every Workspace sees
// another holder).
func holdersBatch(ctx context.Context, tx querier, addresses []string, from, to time.Time) (map[string][]string, error) {
	out := make(map[string][]string, len(addresses))
	if len(addresses) == 0 {
		return out, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT address, workspace_id FROM management_addresses
		WHERE address IN (SELECT value FROM json_each(?)) AND valid_from <= ? AND (valid_to IS NULL OR valid_to > ?)
		ORDER BY address, workspace_id`, addressListJSON(addresses), timefmt.Format(to), timefmt.Format(from))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var addr, w string
		if err := rows.Scan(&addr, &w); err != nil {
			return nil, err
		}
		if len(out[addr]) <= MaxBindingWindows {
			out[addr] = append(out[addr], w)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for addr, ws := range out {
		if len(ws) > MaxBindingWindows {
			ws = append(ws[:MaxBindingWindows], "\x00overflow")
			sort.Strings(ws)
			out[addr] = ws
		}
	}
	return out, nil
}

type portMeta struct {
	id      string
	kind    string
	nameKey string
	state   string
}

type portResult struct {
	segs         []Seg
	others       []Interval
	ambiguous    bool
	portReplaced bool
	tooMany      bool
}

func resolveSubject(ctx context.Context, tx querier, ws string, s Subject, dw deviceWindows, from, to time.Time) (Binding, error) {
	b := Binding{State: BindingBound}
	if dw.tooMany {
		b.State = BindingFragmented
		return finish(b, s), nil
	}
	// Other holders: every window of another Workspace, and windows of
	// other devices of this Workspace (handled below per device).
	b.Others = append(b.Others, dw.others...)
	if len(dw.mine) == 0 {
		b.State = BindingUnbound
		return finish(b, s), nil
	}
	// The device that holds the address at the end of the window decides
	// the current state; earlier holders of this Workspace become other
	// holders of the subject (their samples are never mixed in).
	last := dw.mine[len(dw.mine)-1]
	for _, d := range dw.mine {
		if d.device != last.device {
			b.Others = append(b.Others, Interval{From: d.from, To: d.to})
		}
	}
	if last.identity != "verified" || last.lifecycle == "retired" {
		b.State = BindingUntrusted
		return finish(b, s), nil
	}
	var addrWins []Seg
	for _, d := range dw.mine {
		if d.device == last.device {
			addrWins = append(addrWins, Seg{From: d.from, To: d.to, DeviceID: d.device})
		}
	}
	if s.IfIndex == 0 && len(s.PortNames) == 0 {
		b.Segments = clip(addrWins, from, to)
		return finish(b, s), nil
	}
	pr, err := portWindows(ctx, tx, ws, last.device, s, from, to)
	if err != nil {
		return b, err
	}
	b.Others = append(b.Others, pr.others...)
	switch {
	case pr.tooMany:
		b.State = BindingFragmented
		return finish(b, s), nil
	case pr.ambiguous:
		b.State = BindingAmbiguous
		return finish(b, s), nil
	case pr.portReplaced:
		b.State = BindingPortReplaced
		return finish(b, s), nil
	case len(pr.segs) == 0:
		b.State = BindingNoPort
		return finish(b, s), nil
	}
	var segs []Seg
	for _, a := range addrWins {
		for _, p := range pr.segs {
			f := later(a.From, p.From)
			t := earliestOpen(a.To, p.To)
			if t.IsZero() || f.Before(t) {
				segs = append(segs, Seg{From: f, To: t, DeviceID: a.DeviceID, PortID: p.PortID, IfIndex: p.IfIndex, Epoch: p.Epoch})
			}
		}
	}
	sort.Slice(segs, func(i, j int) bool { return segs[i].From.Before(segs[j].From) })
	b.Segments = clip(segs, from, to)
	if len(b.Segments) == 0 {
		b.State = BindingNoPort
	}
	return finish(b, s), nil
}

func retiredPhysicalTwins(ctx context.Context, tx querier, ws, device, baseKey, excludeID string) ([]string, bool, error) {
	if baseKey == "" {
		return nil, false, nil
	}
	lo := baseKey + "#retired:"
	hi := baseKey + "#retired;"
	rows, err := tx.QueryContext(ctx, `SELECT id FROM ports
		WHERE workspace_id=? AND device_id=? AND kind='physical' AND id <> ? AND name_key >= ? AND name_key < ?
		ORDER BY id LIMIT ?`, ws, device, excludeID, lo, hi, MaxBindingWindows+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, false, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return ids, len(ids) > MaxBindingWindows, nil
}

func hasActivePortBinding(ctx context.Context, tx querier, ws, portID string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT 1 FROM port_bindings WHERE workspace_id=? AND port_id=? AND valid_to IS NULL LIMIT 1`, ws, portID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	has := rows.Next()
	return has, rows.Err()
}

// checkPhysicalPortReplacement separates normal ifIndex/epoch renumbering on a
// stable port from a same-name physical port hardware replacement. A replaced
// physical port is never silently inherited: it requires an explicit active
// business binding on the new port and none left on the retired/older ports.
func checkPhysicalPortReplacement(ctx context.Context, tx querier, ws, device string, metas map[string]portMeta, extraOld []string, segs []Seg) (portResult, error) {
	if len(segs) == 0 {
		return portResult{segs: segs}, nil
	}
	sorted := append([]Seg(nil), segs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].From.Before(sorted[j].From) })
	cur := sorted[len(sorted)-1]
	curMeta := metas[cur.PortID]
	baseKey, _, isRetired := strings.Cut(curMeta.nameKey, "#retired:")
	if isRetired {
		return portResult{portReplaced: true}, nil
	}
	oldSet := map[string]bool{}
	for _, id := range extraOld {
		if id != "" && id != cur.PortID {
			oldSet[id] = true
		}
	}
	if curMeta.kind == "physical" {
		twins, tooMany, err := retiredPhysicalTwins(ctx, tx, ws, device, baseKey, cur.PortID)
		if err != nil {
			return portResult{}, err
		}
		if tooMany {
			return portResult{tooMany: true}, nil
		}
		for _, id := range twins {
			oldSet[id] = true
		}
	}
	for id, m := range metas {
		if id == cur.PortID {
			continue
		}
		mBase, _, mRet := strings.Cut(m.nameKey, "#retired:")
		if m.kind == "physical" && curMeta.kind == "physical" && (mRet && mBase == baseKey || len(extraOld) > 0) {
			oldSet[id] = true
		}
	}
	if len(oldSet) == 0 {
		return portResult{segs: sorted}, nil
	}
	// Physical port replacement occurred: never silently inherit old bindings.
	if curMeta.state != "present" {
		return portResult{portReplaced: true}, nil
	}
	migrated, err := hasActivePortBinding(ctx, tx, ws, cur.PortID)
	if err != nil {
		return portResult{}, err
	}
	if !migrated {
		return portResult{portReplaced: true}, nil
	}
	for oldID := range oldSet {
		stillOld, err := hasActivePortBinding(ctx, tx, ws, oldID)
		if err != nil {
			return portResult{}, err
		}
		if stillOld {
			return portResult{portReplaced: true}, nil
		}
	}
	var kept []Seg
	var others []Interval
	for _, sg := range sorted {
		if sg.PortID == cur.PortID {
			kept = append(kept, sg)
		} else {
			others = append(others, Interval{From: sg.From, To: sg.To})
		}
	}
	return portResult{segs: kept, others: others}, nil
}

// The windows of the ports of one device. Every restart of every switch adds
// one for each of its ports, and a refresh asks this for each port of the
// site: CROSS JOIN makes SQLite begin with the ports of the device and not with
// the windows of all.
const (
	portsByIndex = `SELECT m.port_id, m.if_index, m.boot_epoch, m.valid_from, m.valid_to, p.kind, p.name_key, p.state
		FROM ports p CROSS JOIN port_index_map m ON m.workspace_id = p.workspace_id AND m.port_id = p.id
		WHERE p.workspace_id=? AND p.device_id=? AND m.if_index=? AND p.state <> 'conflict'
		AND m.valid_from <= ? AND (m.valid_to IS NULL OR m.valid_to > ?)
		ORDER BY m.valid_from, m.port_id LIMIT ?`
	portsByName = `SELECT n.port_id, n.valid_from, n.valid_to, p.kind, p.name_key, p.state
		FROM ports p CROSS JOIN port_names n ON n.workspace_id = p.workspace_id AND n.port_id = p.id
		WHERE p.workspace_id=? AND p.device_id=? AND p.state <> 'conflict' AND lower(n.name) IN (%s)
		AND n.valid_from <= ? AND (n.valid_to IS NULL OR n.valid_to > ?) ORDER BY n.valid_from, n.port_id LIMIT ?`
)

// portWindows returns the ifIndex windows of the subject's port on device
// (by ifIndex, or by name intersected with the name windows).
func portWindows(ctx context.Context, tx querier, ws, device string, s Subject, from, to time.Time) (portResult, error) {
	lo, hi := timefmt.Format(from), timefmt.Format(to)
	read := func(query string, args ...any) ([]Seg, map[string]portMeta, bool, error) {
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, nil, false, err
		}
		defer rows.Close()
		var out []Seg
		metas := map[string]portMeta{}
		for rows.Next() {
			var port, epoch, f, kind, nameKey, state string
			var t sql.NullString
			var idx int
			if err := rows.Scan(&port, &idx, &epoch, &f, &t, &kind, &nameKey, &state); err != nil {
				return nil, nil, false, err
			}
			ft, err := timefmt.Parse(f)
			if err != nil {
				return nil, nil, false, err
			}
			tt, err := parseOpt(t)
			if err != nil {
				return nil, nil, false, err
			}
			out = append(out, Seg{From: ft, To: tt, PortID: port, IfIndex: idx, Epoch: epoch})
			metas[port] = portMeta{id: port, kind: kind, nameKey: nameKey, state: state}
		}
		return out, metas, len(out) > MaxBindingWindows, rows.Err()
	}
	if s.IfIndex > 0 {
		segs, metas, tooMany, err := read(portsByIndex, ws, device, s.IfIndex, hi, lo, MaxBindingWindows+1)
		if err != nil {
			return portResult{}, err
		}
		if tooMany {
			return portResult{tooMany: true}, nil
		}
		return checkPhysicalPortReplacement(ctx, tx, ws, device, metas, nil, segs)
	}
	var names []any
	var marks []string
	for _, n := range s.PortNames {
		names = append(names, strings.ToLower(n))
		marks = append(marks, "?")
	}
	inClause := strings.Join(marks, ",")
	args := append([]any{ws, device}, names...)
	args = append(args, hi, lo, MaxBindingWindows+1)
	nameRows, err := tx.QueryContext(ctx, fmt.Sprintf(portsByName, inClause), args...)
	if err != nil {
		return portResult{}, err
	}
	type nameWin struct {
		port     string
		from, to time.Time
	}
	var nws []nameWin
	metas := map[string]portMeta{}
	for nameRows.Next() {
		var port, f, kind, nameKey, state string
		var t sql.NullString
		if err := nameRows.Scan(&port, &f, &t, &kind, &nameKey, &state); err != nil {
			nameRows.Close()
			return portResult{}, err
		}
		ft, err := timefmt.Parse(f)
		if err != nil {
			nameRows.Close()
			return portResult{}, err
		}
		tt, err := parseOpt(t)
		if err != nil {
			nameRows.Close()
			return portResult{}, err
		}
		nws = append(nws, nameWin{port: port, from: ft, to: tt})
		metas[port] = portMeta{id: port, kind: kind, nameKey: nameKey, state: state}
	}
	nameRows.Close()
	if err := nameRows.Err(); err != nil {
		return portResult{}, err
	}
	if len(nws) > MaxBindingWindows {
		return portResult{tooMany: true}, nil
	}
	out := []Seg{}
	for _, nw := range nws {
		segs, _, tooMany, err := read(`SELECT m.port_id, m.if_index, m.boot_epoch, m.valid_from, m.valid_to, p.kind, p.name_key, p.state
			FROM port_index_map m
			JOIN ports p ON p.workspace_id = m.workspace_id AND p.id = m.port_id
			WHERE m.workspace_id=? AND m.port_id=? AND m.valid_from <= ? AND (m.valid_to IS NULL OR m.valid_to > ?)
			ORDER BY m.valid_from LIMIT ?`, ws, nw.port, hi, lo, MaxBindingWindows+1)
		if err != nil {
			return portResult{}, err
		}
		if tooMany {
			return portResult{tooMany: true}, nil
		}
		for _, sg := range segs {
			f := later(sg.From, nw.from)
			t := earliestOpen(sg.To, nw.to)
			if t.IsZero() || f.Before(t) {
				sg.From, sg.To = f, t
				out = append(out, sg)
			}
		}
		if len(out) > MaxBindingWindows {
			return portResult{tooMany: true}, nil
		}
	}
	// Two ports carrying the name at overlapping times: ambiguous.
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[i].PortID != out[j].PortID && overlap(out[i], out[j]) {
				return portResult{ambiguous: true}, nil
			}
		}
	}
	// Also check if another physical port on this device historically carried
	// the same name (even if its name window ended before from).
	var extraOld []string
	physArgs := append([]any{ws, device}, names...)
	physArgs = append(physArgs, MaxBindingWindows+1)
	physRows, err := tx.QueryContext(ctx, `SELECT DISTINCT p.id FROM port_names n
		JOIN ports p ON p.workspace_id = n.workspace_id AND p.id = n.port_id
		WHERE n.workspace_id=? AND p.device_id=? AND p.kind='physical' AND lower(n.name) IN (`+inClause+`)
		LIMIT ?`, physArgs...)
	if err != nil {
		return portResult{}, err
	}
	for physRows.Next() {
		var id string
		if err := physRows.Scan(&id); err != nil {
			physRows.Close()
			return portResult{}, err
		}
		extraOld = append(extraOld, id)
	}
	physRows.Close()
	if err := physRows.Err(); err != nil {
		return portResult{}, err
	}
	if len(extraOld) > MaxBindingWindows {
		return portResult{tooMany: true}, nil
	}
	return checkPhysicalPortReplacement(ctx, tx, ws, device, metas, extraOld, out)
}

func overlap(a, b Seg) bool {
	return (a.To.IsZero() || b.From.Before(a.To)) && (b.To.IsZero() || a.From.Before(b.To))
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// earliestOpen is the earlier end where zero means open.
func earliestOpen(a, b time.Time) time.Time {
	switch {
	case a.IsZero():
		return b
	case b.IsZero():
		return a
	case a.Before(b):
		return a
	}
	return b
}

func clip(segs []Seg, from, to time.Time) []Seg {
	var out []Seg
	for _, s := range segs {
		if !s.To.IsZero() && !s.To.After(from) || s.From.After(to) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func finish(b Binding, s Subject) Binding {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%d|%s|%s\n", s.Key, s.Address, s.IfIndex, strings.Join(s.PortNames, ","), b.State)
	for _, sg := range b.Segments {
		fmt.Fprintf(h, "seg %d|%d|%s|%s|%d|%s\n", sg.From.UnixNano(), sg.To.UnixNano(), sg.DeviceID, sg.PortID, sg.IfIndex, sg.Epoch)
	}
	others := append([]Interval(nil), b.Others...)
	sort.Slice(others, func(i, j int) bool { return others[i].From.Before(others[j].From) })
	b.Others = others
	for _, o := range others {
		fmt.Fprintf(h, "other %d|%d\n", o.From.UnixNano(), o.To.UnixNano())
	}
	b.Fingerprint = hex.EncodeToString(h.Sum(nil))
	return b
}

func uniqueStrings(xs []string) []string {
	set := map[string]bool{}
	var out []string
	for _, x := range xs {
		if x != "" && !set[x] {
			set[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

// filterCurrentAttributed keeps only the samples belonging to b's currently
// active segment at at, with no other holder anywhere in [sample.At, at].
// Series shells with empty samples are preserved so duplicate_series detection
// still triggers when multiple series exist.
func filterCurrentAttributed(series []Series, b Binding, at time.Time) ([]Series, Seg, bool) {
	out := make([]Series, 0, len(series))
	curSeg, ok := b.SegmentAt(at)
	if !ok {
		for _, s := range series {
			out = append(out, Series{Labels: s.Labels})
		}
		return out, Seg{}, false
	}
	for _, s := range series {
		c := Series{Labels: s.Labels}
		for _, x := range s.Samples {
			if sg, ok := b.SegmentAt(x.At); ok && sg.sameDomain(curSeg) && !b.OverlapsOther(x.At, at) {
				c.Samples = append(c.Samples, x)
			}
		}
		out = append(out, c)
	}
	return out, curSeg, true
}
