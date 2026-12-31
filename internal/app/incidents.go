package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/somnus/internal/apperr"
	"github.com/yikkrrtykj/somnus/internal/auth"
	"github.com/yikkrrtykj/somnus/internal/collect"
	"github.com/yikkrrtykj/somnus/internal/fastping"
	"github.com/yikkrrtykj/somnus/internal/httpapi"
	"github.com/yikkrrtykj/somnus/internal/incident"
	"github.com/yikkrrtykj/somnus/internal/infra"
	"github.com/yikkrrtykj/somnus/internal/ingest/prom"
	"github.com/yikkrrtykj/somnus/internal/legacy"
	"github.com/yikkrrtykj/somnus/internal/notify"
	"github.com/yikkrrtykj/somnus/internal/ping"
	"github.com/yikkrrtykj/somnus/internal/players"
	"github.com/yikkrrtykj/somnus/internal/syslog"
	"github.com/yikkrrtykj/somnus/internal/timefmt"
	"github.com/yikkrrtykj/somnus/internal/topology"
)

// incidents reads what the other parts stored for the timeline and the
// reports. It asks no device: everything is in the database, in Prometheus or
// in the published views already.
type incidents struct {
	app    *App
	Reader infra.RangeReader
	Store  incident.Store
}

// How far around a fault its report looks, and for how long at most.
const (
	aroundFault = 5 * time.Minute
	longestRead = 48 * time.Hour
	// probedAlerts bounds the outages of a fault whose pings are read.
	probedAlerts = 8
	// aroundProbe is how far around the start and the end of an outage.
	aroundProbe = 2 * time.Minute
	// packedAlerts bounds the outages whose stored probes are packed.
	packedAlerts = 20
)

func (x *incidents) source(ws string) (*topology.Published, bool) {
	if x.app.Topology == nil {
		return nil, false
	}
	return x.app.Topology.Get(ws)
}

func (x *incidents) net(ctx context.Context, ws string) incident.Net {
	pub, ok := x.source(ws)
	if !ok {
		pub = &topology.Published{}
	}
	var aps []httpapi.AP
	if x.app.Ports != nil {
		if list, err := x.app.Ports.APs(ctx, ws); err == nil {
			aps = list.APs
		}
	}
	return cabling(pub, aps)
}

// cabling is what hangs on what as it is known now, the links of devices that
// are down included.
func cabling(pub *topology.Published, aps []httpapi.AP) incident.Net {
	n := incident.Net{Name: map[string]string{}, Up: map[string]string{}, UpPorts: map[string][]incident.Port{}, Switch: map[string]string{}}
	adj := map[string][]string{}
	join := func(a, b string) {
		if a != "" && b != "" && a != b {
			adj[a] = append(adj[a], b)
			adj[b] = append(adj[b], a)
		}
	}
	for _, e := range pub.Edges {
		join(e.A.Device, e.B.Device)
	}
	for _, l := range pub.Fold.Links {
		if l.LastA && l.LastB {
			join(l.A, l.B)
		}
	}
	var queue []string
	for _, d := range pub.Nodes {
		n.Name[d.ID] = d.Name
		if d.Role == "core" {
			n.Up[d.ID] = ""
			queue = append(queue, d.ID)
		}
	}
	slices.Sort(queue)
	for ; len(queue) > 0; queue = queue[1:] {
		next := slices.Compact(slices.Sorted(slices.Values(adj[queue[0]])))
		for _, d := range next {
			if _, seen := n.Up[d]; !seen {
				n.Up[d] = queue[0]
				queue = append(queue, d)
			}
		}
	}
	for _, e := range pub.Edges {
		for _, p := range [][2]topology.End{{e.A, e.B}, {e.B, e.A}} {
			if up := n.Up[p[0].Device]; up != "" && up == p[1].Device && p[1].Port != "" {
				n.UpPorts[p[0].Device] = append(n.UpPorts[p[0].Device], incident.Port{DeviceID: up, PortID: p[1].Port, Name: p[1].PortName})
			}
		}
	}
	for address, sw := range pub.Fold.Switch {
		n.Switch[address] = sw
	}
	for _, a := range aps {
		if a.PortID != "" && a.Address != "" {
			n.Switch[a.Address] = a.DeviceID
			n.UpPorts[incident.APNode(a.Address)] = []incident.Port{{DeviceID: a.DeviceID, PortID: a.PortID, Name: a.Port}}
		}
	}
	return n
}

// period is everything read for a period.
type period struct {
	line   incident.Timeline
	events []notify.Event
	net    incident.Net
}

func (x *incidents) read(ctx context.Context, ws string, from, to time.Time) (period, error) {
	now := time.Now()
	p := period{net: x.net(ctx, ws)}
	var missing []string
	miss := func(what string, err error) {
		missing = append(missing, what)
		if err != nil {
			x.app.Logger.Debug("timeline source not read", "workspace", ws, "source", what, "error", err.Error())
		}
	}
	var err error
	if p.events, err = x.app.Notify.Between(ctx, ws, from, to); err != nil {
		return p, err
	}
	if len(p.events) == notify.MaxBetween {
		miss("alerts_cut", nil)
	}
	entries := incident.AlertEntries(p.events, from, to)
	if x.app.Ports == nil {
		miss("records", nil)
	} else {
		list, err := x.app.Ports.SiteRecords(ctx, ws, from, to)
		if err != nil {
			miss("records", err)
		}
		kinds := map[string]int{}
		cut := false
		for _, r := range list {
			kinds[r.Kind]++
			cut = cut || kinds[r.Kind] == maxRecords
			entries = append(entries, recordEntry(r))
		}
		if cut {
			miss("records_cut", nil)
		}
	}
	ports, cut, err := x.portEntries(ctx, ws, from, to)
	if err != nil {
		miss("switch_log", err)
	}
	if cut {
		miss("switch_log_cut", nil)
	}
	links, cut, err := topology.LinkChanges(ctx, x.app.Store, ws, from, to, 1000)
	if err != nil {
		miss("topology", err)
	}
	if cut {
		miss("topology_cut", nil)
	}
	entries = append(entries, ports...)
	for _, l := range links {
		entries = append(entries, linkEntry(l))
	}
	roles, err := x.changeovers(ctx, ws, from, to)
	if err != nil {
		miss("firewall", err)
	}
	entries = append(entries, roles...)
	gaps, known, err := x.gaps(ctx, from, to)
	if err != nil {
		miss("record_gaps", err)
	}
	p.line = incident.Assemble(from, to, entries, gaps, incident.Groups(p.events, p.net, now))
	p.line.GapsKnown = known
	p.line.Missing = append(p.line.Missing, missing...)
	return p, nil
}

func recordEntry(r httpapi.SiteRecord) incident.Entry {
	e := incident.Entry{At: r.At, AtKind: incident.AtFound, PrecisionS: 60, Kind: r.Kind, Source: "inventory", Subject: r.Subject, DeviceID: r.DeviceID, PortID: r.PortID, From: r.From, To: r.To, Text: r.Text}
	switch r.Kind {
	case "moved":
		e.Source = "port_history"
	case "config_changed", "restarted":
		e.Source, e.AtKind, e.PrecisionS = "switch_log", incident.AtReceived, 1
	case "ap_channel", "ap_restarted", "ap_upgraded":
		e.Source, e.PrecisionS = "controller", 10
	}
	return e
}

// linkEvery is how often the graph is recorded at most; a removed link was
// gone for as long as its evidence lasted (minutes) before that.
const linkEvery = 15

func linkEntry(l topology.LinkChange) incident.Entry {
	name := func(who string, p topology.End) string { return strings.TrimSpace(who + " " + p.PortName) }
	e := incident.Entry{At: l.At, AtKind: incident.AtFound, Source: "topology", Subject: l.AName, DeviceID: l.A.Device, PortID: l.A.Port, PeerID: l.B.Device,
		From: name(l.AName, l.A), To: name(l.BName, l.B)}
	switch l.Op {
	case topology.LinkAdded:
		e.Kind, e.PrecisionS = incident.KindLinkNew, 5*60+linkEvery
	case topology.LinkRemoved:
		e.Kind, e.PrecisionS = incident.KindLinkGone, 15*60+linkEvery
	default:
		e.Kind, e.PrecisionS = incident.KindLinkOld, 15*60+linkEvery
	}
	return e
}

func (x *incidents) portEntries(ctx context.Context, ws string, from, to time.Time) ([]incident.Entry, bool, error) {
	if x.app.Syslog == nil {
		return nil, false, nil
	}
	list, more, err := x.app.Syslog.Store.PortChanges(ctx, ws, from, to, 10000)
	if err != nil {
		return nil, false, err
	}
	type where struct{ id, name string }
	at := map[string]where{}
	ids := map[string]string{}
	var seat map[string]bool
	if pub, ok := x.source(ws); ok {
		for _, n := range pub.Nodes {
			name, addresses, _ := pub.Device(n.ID)
			for _, a := range addresses {
				at[a] = where{n.ID, name}
			}
		}
		loads := pub.PortLoads()
		for _, l := range loads {
			ids[l.DeviceID+"|"+syslog.NormalizeIface(l.Port)] = l.PortID
		}
		var alias map[string]string
		if x.app.Collection != nil {
			alias = x.app.Collection.PortAliases(ws)
		}
		var teams []players.Team
		if x.app.Players != nil {
			if v, ok := x.app.Players.Get(ws); ok {
				teams = v.Teams
			}
		}
		seat = seatPorts(loads, alias, teams)
	}
	out := make([]incident.Entry, 0, len(list))
	for _, c := range list {
		w := at[c.Source]
		id := ids[w.id+"|"+syslog.NormalizeIface(c.Port)]
		out = append(out, incident.Entry{At: c.At, AtKind: incident.AtReceived, PrecisionS: 1, Kind: incident.KindPort, Source: "switch_log", Subject: cmp.Or(w.name, c.Source),
			DeviceID: w.id, PortID: id, Port: c.Port, To: c.State, Text: c.Reason, Seat: seat[id] && plugged(c.State)})
	}
	return out, more, nil
}

// plugged: a cable was put in or pulled, nothing the switch or a person did.
func plugged(state string) bool { return state == "up" || state == "down" }

// seatPorts are the ports of the players: those a seat uses, and those whose
// description names one, which a seat without a PC does not tell.
func seatPorts(loads []topology.PortLoad, alias map[string]string, teams []players.Team) map[string]bool {
	used := map[string]bool{}
	for _, t := range teams {
		for _, s := range t.Seats {
			for _, p := range []*players.SeatPort{s.Port, s.Other} {
				if p != nil {
					used[p.Device+"|"+strconv.Itoa(p.IfIndex)] = true
				}
			}
		}
	}
	out := map[string]bool{}
	for _, l := range loads {
		if l.PortID == "" || l.PeerID != "" {
			continue
		}
		_, _, named := collect.ParseSeatAlias(alias[l.PortID])
		out[l.PortID] = named || l.Index != nil && used[l.Address+"|"+strconv.Itoa(l.Index.IfIndex)]
	}
	return out
}

// haEvery is how often the roles of the firewall units are read.
const haEvery = 60 * time.Second

func (x *incidents) changeovers(ctx context.Context, ws string, from, to time.Time) ([]incident.Entry, error) {
	roles, err := x.roles(ctx, ws, from, to)
	return incident.Changeovers(roles, max(haEvery, haStep(from, to))), err
}

// haStep is finer than the reads: looked at once a minute as well, a
// changeover would be told up to two minutes late, and at another time with
// every period that is asked for.
func haStep(from, to time.Time) time.Duration {
	return max(haEvery/4, to.Sub(from)/5000).Truncate(time.Second)
}

// roles are the reads of the roles of the firewall units.
func (x *incidents) roles(ctx context.Context, ws string, from, to time.Time) ([]incident.Role, error) {
	if x.app.Infra == nil || x.Reader == nil {
		return nil, nil
	}
	v, ok := x.app.Infra.Get(ws, true)
	if !ok || v.Snapshot == nil || len(v.Snapshot.HA.Units) < 2 && len(v.Snapshot.HA.Members) < 2 {
		return nil, nil
	}
	unit := map[string]string{}
	var addresses []string
	for _, u := range v.Snapshot.HA.Units {
		if a, err := netip.ParseAddr(u.Address); err == nil {
			unit[a.String()] = u.Name
			addresses = append(addresses, regexp.QuoteMeta(a.String()))
		}
	}
	if len(addresses) == 0 {
		return x.clusterRoles(ctx, v.Snapshot.HA, from, to)
	}
	series, err := x.Reader.QueryRange(ctx, fmt.Sprintf(`sysHAStatus{job=%q,target_ip=~%q}`, infra.HAJob, strings.Join(addresses, "|")), from, to, haStep(from, to))
	if err != nil {
		return nil, err
	}
	if len(series) == 0 {
		return x.clusterRoles(ctx, v.Snapshot.HA, from, to)
	}
	var roles []incident.Role
	for _, s := range series {
		for _, p := range s.Samples {
			roles = append(roles, incident.Role{At: time.UnixMilli(int64(p.T * 1000)), Unit: unit[s.Labels["target_ip"]], Active: p.V == infra.HAMaster})
		}
	}
	return roles, nil
}

// clusterRoles are the roles of the members of a WatchGuard cluster. Every
// address of it tells both, each at another second: at any moment only one is
// listened to, the shared one before the others, or a changeover would seem to
// go back and forth until all were read again.
func (x *incidents) clusterRoles(ctx context.Context, ha infra.HAResult, from, to time.Time) ([]incident.Role, error) {
	var addresses, quoted []string
	for _, a := range append([]string{ha.VIP}, haAddresses(ha)...) {
		if p, err := netip.ParseAddr(a); err == nil && !slices.Contains(addresses, p.String()) {
			addresses = append(addresses, p.String())
			quoted = append(quoted, regexp.QuoteMeta(p.String()))
		}
	}
	if len(addresses) == 0 {
		return nil, nil
	}
	of := fmt.Sprintf(`{job=%q,target_ip=~%q}`, infra.WatchGuardJob, strings.Join(quoted, "|"))
	member := func(which string) string {
		return fmt.Sprintf(`wg%[1]sMemberId%[2]s * on(target_ip) group_left() (wg%[1]sMemberRole%[2]s == bool %[3]d)`, which, of, infra.WatchGuardMaster)
	}
	series, err := x.Reader.QueryRange(ctx, member("First")+" or "+member("Second"), from, to, haStep(from, to))
	if err != nil {
		return nil, err
	}
	serials := map[string]bool{}
	serial := func(s prom.RawSeries) string {
		return cmp.Or(s.Labels["wgFirstMemberId"], s.Labels["wgSecondMemberId"])
	}
	first := map[float64]int{} // the address listened to
	for _, s := range series {
		serials[serial(s)] = true
		at := slices.Index(addresses, s.Labels["target_ip"])
		for _, p := range s.Samples {
			if have, ok := first[p.T]; !ok || at < have {
				first[p.T] = at
			}
		}
	}
	delete(serials, "")
	name := map[string]string{}
	for i, id := range slices.Sorted(maps.Keys(serials)) {
		name[id] = "FireCluster " + strconv.Itoa(i+1)
	}
	for _, m := range ha.Members {
		name[m.Serial] = m.Name
	}
	var roles []incident.Role
	for _, s := range series {
		at := slices.Index(addresses, s.Labels["target_ip"])
		for _, p := range s.Samples {
			if id := serial(s); id != "" && first[p.T] == at {
				roles = append(roles, incident.Role{At: time.UnixMilli(int64(p.T * 1000)), Unit: name[id], Active: p.V == 1})
			}
		}
	}
	return roles, nil
}

func haAddresses(ha infra.HAResult) []string {
	out := make([]string, 0, len(ha.Units))
	for _, u := range ha.Units {
		out = append(out, u.Address)
	}
	return out
}

// gaps finds when the monitor or Prometheus did not run: Prometheus reads the
// monitor every two seconds, and that is recorded like everything else.
func (x *incidents) gaps(ctx context.Context, from, to time.Time) ([]incident.Gap, bool, error) {
	if x.Reader == nil {
		return []incident.Gap{}, false, nil
	}
	step := time.Duration(max(15, int(to.Sub(from)/time.Second+2879)/2880)) * time.Second
	if to.Sub(from) < 2*step {
		return []incident.Gap{}, false, nil
	}
	series, err := x.Reader.QueryRange(ctx, fmt.Sprintf(`sum(sum_over_time(up{job=~"%s|%s"}[%ds]))`, fastping.JobName, legacy.PingJob, int(step/time.Second)), from.Add(step), to, step)
	if err != nil {
		return []incident.Gap{}, false, err
	}
	var steps []incident.Step
	for _, s := range series {
		for _, p := range s.Samples {
			steps = append(steps, incident.Step{At: time.UnixMilli(int64(p.T * 1000)), Up: p.V > 0})
		}
	}
	return incident.Gaps(steps, from, to, step), len(steps) > 0, nil
}

func (x *incidents) Timeline(ctx context.Context, ws string, from, to time.Time) (incident.Timeline, error) {
	p, err := x.read(ctx, ws, from, to)
	return p.line, err
}

// seats are the seats that had a device on each switch when the fault began:
// a report is mostly written when the players have left.
func (x *incidents) seats(ctx context.Context, ws string, at time.Time) (map[string][]incident.Seat, error) {
	out := map[string][]incident.Seat{}
	if x.app.Players == nil {
		return out, nil
	}
	on, err := players.SeatsOn(ctx, x.app.Store, ws, at)
	for d, list := range on {
		for _, k := range list {
			out[d] = append(out[d], incident.Seat{Team: k.Team, Seat: k.Seat})
		}
	}
	return out, err
}

// pingKey is the Ping target of an outage, "" when a ping did not tell it.
func pingKey(e notify.Event) string {
	if !incident.IsOutage(e) || e.Category == notify.CategoryAPController || strings.HasPrefix(e.Key, notify.CategoryInfra+":isp_port:") {
		return ""
	}
	_, key, _ := strings.Cut(e.Key, ":")
	return key
}

func (x *incidents) history(ctx context.Context, ws, key string, from, to time.Time) ([]ping.RawPoint, error) {
	if x.app.Ping == nil || x.app.History == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "ping history is not enabled")
	}
	v, ok := x.app.Ping.Get(ws)
	if !ok {
		return nil, apperr.New(apperr.CodeUnavailable, "ping view is not ready")
	}
	cfg, _ := x.app.Ping.Config(ws)
	res, err := x.app.History.Read(ctx, ws, v, ping.HistoryRequest{Keys: []string{key}, Start: from, End: to}, func(job string) time.Duration { return infra.JobInterval(job, cfg.Intervals) })
	if err != nil {
		return nil, err
	}
	var out []ping.RawPoint
	for _, s := range res.Series {
		for _, seg := range s.Segments {
			out = append(out, seg.Points...)
		}
	}
	return out, nil
}

// probes tells when each outage of a fault began and ended by the pings.
func (x *incidents) probes(ctx context.Context, ws string, events []notify.Event, now time.Time) (out []incident.Probes, failed error) {
	for _, e := range events {
		key := pingKey(e)
		if key == "" {
			continue
		}
		if len(out) == probedAlerts {
			break
		}
		since, _ := timefmt.Parse(e.ProblemSince)
		p := incident.Probes{Subject: e.Subject}
		if x.app.Ping == nil {
			return out, apperr.New(apperr.CodeUnavailable, "ping is not enabled")
		}
		cfg, _ := x.app.Ping.Config(ws)
		job, _, _ := strings.Cut(key, "|")
		p.EveryS = infra.JobInterval(job, cfg.Intervals).Seconds()
		points, err := x.history(ctx, ws, key, since.Add(-aroundProbe), earliest(since.Add(aroundProbe), now))
		if err != nil {
			failed = err
			continue
		}
		p.LastOK, p.FirstLost = incident.Began(points2(points), since)
		if e.ResolvedAt != nil && (e.Resolution == nil || *e.Resolution != notify.TransitionWithdrawn) {
			until, _ := timefmt.Parse(*e.ResolvedAt)
			if points, err = x.history(ctx, ws, key, until.Add(-aroundProbe), earliest(until.Add(time.Minute), now)); err != nil {
				failed = err
			} else {
				p.Back = incident.Back(points2(points), until)
			}
		}
		out = append(out, p)
	}
	return out, failed
}

func points2(in []ping.RawPoint) []incident.Point {
	out := make([]incident.Point, 0, len(in))
	for _, p := range in {
		if p.Valid {
			out = append(out, incident.Point{At: p.At, OK: p.OK})
		}
	}
	return out
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func (x *incidents) zone(ctx context.Context, ws string) (string, *time.Location) {
	zone := ""
	if x.app.ConfigSvc != nil {
		if agg, _, err := x.app.ConfigSvc.Active(ctx, ws); err == nil {
			zone = agg.Basics.Timezone
		}
	}
	return cmp.Or(zone, notify.DefaultTimezone), notify.Location(zone)
}

// event is the name of the event.
func (x *incidents) event(ctx context.Context, ws string) string {
	if x.app.ConfigSvc != nil {
		if agg, _, err := x.app.ConfigSvc.Active(ctx, ws); err == nil {
			return agg.Basics.EventName
		}
	}
	return ""
}

// drawn is how many devices and how many lines of a fault have a chart.
const drawn = 2

// curves are the pings of the devices of a fault that fell first, and the
// traffic of its lines. What cannot be read has no chart.
func (x *incidents) curves(ctx context.Context, ws string, events []notify.Event, from, to time.Time) []incident.Curve {
	var out []incident.Curve
	seen := map[string]bool{}
	for _, e := range events {
		key := pingKey(e)
		if key == "" || seen[key] || x.app.Ping == nil {
			continue
		}
		if len(seen) == drawn {
			break
		}
		seen[key] = true
		// Probes one by one are read for an hour at most.
		end := earliest(to, from.Add(ping.MaxRawSpan))
		// Every step has a ping, so that only what was lost leaves a hole.
		job, _, _ := strings.Cut(key, "|")
		cfg, _ := x.app.Ping.Config(ws)
		c := incident.NewCurve(e.Subject, "ms", 1, from, end, infra.JobInterval(job, cfg.Intervals)*3/2+time.Second)
		points, err := x.history(ctx, ws, key, from, end)
		if err != nil {
			x.app.Logger.Debug("fault course not read", "workspace", ws, "error", err.Error())
			continue
		}
		for _, p := range points {
			if at, err := timefmt.Parse(p.At); err == nil && p.Valid && p.OK && p.RTTms != nil {
				c.Add(0, at, *p.RTTms)
			}
		}
		out = append(out, c)
	}
	var names []string
	for _, e := range events {
		if e.Detail[notify.DetailClass] == notify.ClassISP || e.Category == notify.CategoryISPBandwidth {
			names = append(names, e.Subject)
		}
	}
	if len(names) > 0 {
		lines, err := x.lines(ctx, ws, from, to, names...)
		if err != nil {
			x.app.Logger.Debug("fault traffic not read", "workspace", ws, "error", err.Error())
		}
		for _, l := range lines[:min(len(lines), drawn)] {
			out = append(out, l.Traffic)
		}
	}
	return out
}

// Fault reports on the fault an alert belongs to.
func (x *incidents) Fault(ctx context.Context, ws, id string) (incident.Saved, incident.Body, []incident.Note, error) {
	fail := func(err error) (incident.Saved, incident.Body, []incident.Note, error) {
		return incident.Saved{}, incident.Body{}, nil, err
	}
	e, err := x.app.Notify.Event(ctx, ws, id)
	if err != nil {
		return fail(err)
	}
	now := time.Now()
	since, _ := timefmt.Parse(e.ProblemSince)
	until := now
	if e.ResolvedAt != nil {
		until, _ = timefmt.Parse(*e.ResolvedAt)
	}
	from := since.Add(-aroundFault)
	to := earliest(earliest(until.Add(aroundFault), now), since.Add(longestRead))
	p, err := x.read(ctx, ws, from, to)
	if err != nil {
		return fail(err)
	}
	i := slices.IndexFunc(p.line.Faults, func(g incident.Group) bool { return slices.Contains(g.Alerts, id) })
	if i < 0 { // more alerts than one read gives
		p.line.Faults = append(p.line.Faults, incident.Groups([]notify.Event{e}, p.net, now)...)
		p.events = append(p.events, e)
		i = len(p.line.Faults) - 1
	}
	g := p.line.Faults[i]
	notes, err := x.Store.Notes(ctx, ws, g.Alerts)
	if err != nil {
		return fail(err)
	}
	var mine []notify.Event
	for _, o := range p.events {
		if slices.Contains(g.Alerts, o.ID) {
			mine = append(mine, o)
		}
	}
	slices.SortStableFunc(mine, func(a, b notify.Event) int { return cmp.Compare(a.ProblemSince, b.ProblemSince) })
	probes, perr := x.probes(ctx, ws, mine, now)
	if perr != nil {
		x.app.Logger.Debug("fault pings not read", "workspace", ws, "error", perr.Error())
		p.line.Missing = append(p.line.Missing, "probes")
	}
	began, _ := timefmt.Parse(g.Since)
	seats, err := x.seats(ctx, ws, began)
	if err != nil {
		x.app.Logger.Debug("fault seats not read", "workspace", ws, "error", err.Error())
		p.line.Missing = append(p.line.Missing, "fault_seats")
	}
	in := incident.FaultInput{Group: g, Events: p.events, Timeline: p.line, Net: p.net, Seats: seats, Probes: probes, Now: now, Event: x.event(ctx, ws)}
	if len(notes) > 0 {
		in.Note = &notes[0]
	}
	in.Curves = x.curves(ctx, ws, mine, from, to)
	_, loc := x.zone(ctx, ws)
	b, err := incident.NewBody(incident.NewFault(in), loc)
	return incident.Saved{Kind: incident.KindFault, Ref: g.ID, Subject: g.Subject}, b, notes, err
}

// WriteNote keeps what somebody wrote about the fault of an alert, under its
// first alert.
func (x *incidents) WriteNote(ctx context.Context, ws, id string, by auth.Principal, w incident.Written) (incident.Note, error) {
	head, _, _, err := x.Fault(ctx, ws, id)
	if err != nil {
		return incident.Note{}, err
	}
	n, err := x.Store.Write(ctx, ws, head.Ref, cmp.Or(by.Username, by.ID), w, time.Now())
	if err == nil {
		x.audit(ctx, by.ID, ws, "incident.note", head.Ref, map[string]any{"rev": n.Rev})
	}
	return n, err
}

func (x *incidents) audit(ctx context.Context, by, ws, action, object string, detail map[string]any) {
	if err := x.app.Auth.Audit(ctx, by, ws, action, object, "success", detail); err != nil {
		x.app.Logger.Warn("incident audit failed", "error", err.Error())
	}
}

// Day reports on a day (YYYY-MM-DD) of the site's clock.
func (x *incidents) Day(ctx context.Context, ws, day string) (incident.Saved, incident.Body, error) {
	fail := func(err error) (incident.Saved, incident.Body, error) {
		return incident.Saved{}, incident.Body{}, err
	}
	zone, loc := x.zone(ctx, ws)
	from, err := time.ParseInLocation(time.DateOnly, day, loc)
	now := time.Now()
	if err != nil || from.After(now.Add(-2*time.Minute)) || now.Sub(from) > 30*24*time.Hour {
		return fail(apperr.Reasoned(apperr.CodeBadRequest, "report_day", "day must be a past day or today, at most 30 days ago", nil))
	}
	in := incident.DayInput{Day: day, Zone: zone, From: from, To: from.AddDate(0, 0, 1), Now: now, Net: x.net(ctx, ws)}
	if in.To.After(now) {
		in.To, in.Partial = now, true
	}
	miss := func(what string, err error) {
		in.Missing = append(in.Missing, what)
		if err != nil {
			x.app.Logger.Debug("day report source not read", "workspace", ws, "source", what, "error", err.Error())
		}
	}
	if in.Events, err = x.app.Notify.Between(ctx, ws, in.From, in.To); err != nil {
		return fail(err)
	}
	if len(in.Events) == notify.MaxBetween {
		miss("alerts_cut", nil)
	}
	// What the database has first: it is not lost with a history that answers
	// slowly.
	if in.Written, err = x.Store.WithAction(ctx, ws); err != nil {
		miss("notes", err)
	}
	in.Event = x.event(ctx, ws)
	if in.Gaps, in.GapsKnown, err = x.gaps(ctx, in.From, in.To); err != nil {
		miss("record_gaps", err)
	}
	if in.Lines, err = x.lines(ctx, ws, in.From, in.To); err != nil {
		what := "wan"
		if slices.ContainsFunc(in.Lines, func(l incident.Line) bool { return l.PeakIn != nil || l.PeakOut != nil }) {
			what = "wan_part"
		}
		miss(what, err)
	}
	if in.SeatLoss, err = x.seatLoss(ctx, ws, in.From, in.To); err != nil {
		miss("seats", err)
	}
	b, err := incident.NewBody(incident.NewDay(in), loc)
	return incident.Saved{Kind: incident.KindDaily, Ref: day, Subject: day}, b, err
}

// lines are the Internet lines, or those of only, with their rates. A part of
// the time that could not be read is an error beside what was read.
func (x *incidents) lines(ctx context.Context, ws string, from, to time.Time, only ...string) ([]incident.Line, error) {
	if x.app.Infra == nil {
		return nil, nil
	}
	v, ok := x.app.Infra.Get(ws, true)
	if !ok || v.Snapshot == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "infrastructure view is not ready")
	}
	var out []incident.Line
	var ids []string
	for _, l := range v.Snapshot.WAN.Lines {
		if name := cmp.Or(l.Name, l.ID); l.Counted() && (len(only) == 0 || slices.Contains(only, name)) {
			ids = append(ids, l.ID)
			out = append(out, incident.Line{Name: name, Traffic: incident.NewCurve(name, "bps", 2, from, to, 30*time.Second)})
		}
	}
	means := make([][2]mean, len(ids))
	defer func() {
		for i := range out {
			out[i].MeanIn, out[i].MeanOut = means[i][0].value(), means[i][1].value()
		}
	}()
	var failed error
	const part = 6 * time.Hour
	for i := 0; i < len(ids); i += infra.WANHistoryMaxLines {
		some := ids[i:min(len(ids), i+infra.WANHistoryMaxLines)]
		for a := from; to.Sub(a) >= time.Minute; a = a.Add(part) {
			raw, err := x.app.Infra.WANHistory(ctx, ws, infra.WANHistoryRequest{LineIDs: some, Start: a, End: earliest(a.Add(part), to)}, true)
			if err != nil {
				return out, err
			}
			var res infra.WANHistoryResult
			if err := json.Unmarshal(raw, &res); err != nil {
				return out, err
			}
			for k, l := range res.Lines {
				o := &out[i+k]
				if l.Error != "" {
					failed = fmt.Errorf("traffic of a line: %s", l.Error)
				}
				o.PeakOverS = max(o.PeakOverS, res.PeakWindowSeconds)
				for _, p := range l.Points {
					in, sent := p.Peak()
					o.PeakIn, o.PeakOut = higher(o.PeakIn, in), higher(o.PeakOut, sent)
					at, err := timefmt.Parse(p.T)
					for way, v := range [][2]*float64{{p.InBPS, in}, {p.OutBPS, sent}} {
						if v[0] != nil && err == nil {
							means[i+k][way].add(*v[0])
							o.Traffic.Add(way, at, *v[1])
						}
					}
				}
			}
		}
	}
	return out, failed
}

type mean struct {
	sum float64
	n   int
}

func (m *mean) add(v float64) { m.sum, m.n = m.sum+v, m.n+1 }
func (m mean) value() *float64 {
	if m.n == 0 {
		return nil
	}
	v := m.sum / float64(m.n)
	return &v
}

func higher(a, b *float64) *float64 {
	if a == nil || b != nil && *b > *a {
		return b
	}
	return a
}

// off is the share lost from which a minute counts as a PC that is off, and
// playedMinutes how many other minutes a seat needs to be told of.
const (
	off           = 0.99
	playedMinutes = 5
)

// played are the minutes a PC or a phone was connected, with the share lost in
// each: not those it was off in, and not the ones beside them.
func played(samples []prom.Sample) []prom.Sample {
	const minute = 60
	gone := func(i, by int) bool {
		k := i + by
		if k < 0 || k >= len(samples) {
			return false
		}
		return !(samples[k].V < off) || math.Abs(samples[k].T-samples[i].T) > 1.5*minute
	}
	var out []prom.Sample
	for i, p := range samples {
		if p.V >= 0 && p.V < off && !gone(i, -1) && !gone(i, 1) {
			out = append(out, p)
		}
	}
	return out
}

// lossByMinute is one series to an address, also on the day of an update that
// gave its counters another name or label. A minute with ten seconds in it that nothing
// at all was answered in reads 1 or more: the cable was out, or the switch was
// off, for a part of it.
func lossByMinute(addresses []string) string {
	over := func(window string) string {
		sum := func(now, old string) string {
			return fmt.Sprintf(`sum by (target_ip) (increase({__name__=~"%s|%s",job=~"%s|%s",target_ip=~%q}[%s]))`,
				now, old, fastping.JobName, legacy.PingJob, strings.Join(addresses, "|"), window)
		}
		return sum(fastping.MetricLostSeconds, legacy.PingLostSeconds) + " / " + sum(fastping.MetricSeconds, legacy.PingSeconds)
	}
	return over("1m") + " + (max_over_time((" + over("10s") + ")[1m:5s]) >= bool " + strconv.FormatFloat(off, 'g', -1, 64) + ")"
}

// lossRead is how many addresses the loss is read of at once: a day of ten
// takes Prometheus a quarter of a second, and a query may take two.
const lossRead = 10

// seatLoss is the loss of each seat over the minutes it was connected, by the
// addresses it had at the time: when the day is over the players have left.
func (x *incidents) seatLoss(ctx context.Context, ws string, from, to time.Time) ([]incident.SeatLoss, error) {
	if x.app.Players == nil || x.Reader == nil || to.Sub(from) < 2*time.Minute {
		return nil, nil
	}
	spans, err := players.SeatAddresses(ctx, x.app.Store, ws, from, to)
	if err != nil {
		return nil, err
	}
	// A cable goes before WiFi where a phone has both.
	slices.SortStableFunc(spans, func(a, b players.SeatSpan) int {
		return cmp.Compare(a.Network, b.Network) // wired, wireless
	})
	of := map[string][]prom.Sample{}
	var addresses []string
	for _, s := range spans {
		if a, err := netip.ParseAddr(s.Address); err == nil && !slices.Contains(addresses, a.String()) {
			addresses = append(addresses, a.String())
		}
	}
	for some := range slices.Chunk(addresses, lossRead) {
		for i := range some {
			some[i] = regexp.QuoteMeta(some[i])
		}
		series, err := x.Reader.QueryRange(ctx, lossByMinute(some), from.Add(time.Minute), to, time.Minute)
		if err != nil {
			return nil, err
		}
		for _, s := range series {
			of[s.Labels["target_ip"]] = played(s.Samples)
		}
	}
	return seatMeans(spans, of), nil
}

// seatMeans is the mean loss of each seat over its minutes, those of the first
// of its addresses where several have one.
func seatMeans(spans []players.SeatSpan, of map[string][]prom.Sample) []incident.SeatLoss {
	minutes := map[incident.Seat]map[float64]float64{}
	var seats []incident.Seat
	unix := func(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }
	for _, s := range spans {
		seat := incident.Seat{Team: s.Team, Seat: s.Seat}
		if minutes[seat] == nil {
			minutes[seat] = map[float64]float64{}
			seats = append(seats, seat)
		}
		for _, p := range of[s.Address] {
			// The minute that ends at T, whole.
			if _, ok := minutes[seat][p.T]; !ok && p.T-60 >= unix(s.From) && p.T <= unix(s.To) {
				minutes[seat][p.T] = p.V
			}
		}
	}
	var out []incident.SeatLoss
	for _, seat := range seats {
		sum := 0.0
		for _, t := range slices.Sorted(maps.Keys(minutes[seat])) { // the same sum each time
			sum += minutes[seat][t]
		}
		if n := len(minutes[seat]); n >= playedMinutes {
			out = append(out, incident.SeatLoss{Seat: seat, Loss: sum / float64(n)})
		}
	}
	return out
}

// Save keeps a report as it is now.
func (x *incidents) Save(ctx context.Context, ws string, by auth.Principal, kind, ref string) (incident.Saved, error) {
	var head incident.Saved
	var b incident.Body
	var err error
	switch kind {
	case incident.KindFault:
		head, b, _, err = x.Fault(ctx, ws, ref)
	case incident.KindDaily:
		head, b, err = x.Day(ctx, ws, ref)
	default:
		err = apperr.New(apperr.CodeBadRequest, "kind must be fault or daily")
	}
	if err != nil {
		return head, err
	}
	if head, err = x.Store.Save(ctx, ws, cmp.Or(by.Username, by.ID), head, b, false, time.Now()); err == nil {
		x.audit(ctx, by.ID, ws, "report.save", head.ID, map[string]any{"kind": head.Kind, "ref": head.Ref, "rev": head.Rev})
	}
	return head, err
}

func (x *incidents) Saved(ctx context.Context, ws string) ([]incident.Saved, error) {
	return x.Store.List(ctx, ws)
}

func (x *incidents) Report(ctx context.Context, ws, id string) (incident.Saved, incident.Body, error) {
	return x.Store.Get(ctx, ws, id)
}

// Package is the evidence of a period as a file.
func (x *incidents) Package(ctx context.Context, ws string, from, to time.Time) ([]byte, error) {
	p, err := x.read(ctx, ws, from, to)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := incident.Packed{Timeline: p.line, Built: timefmt.Format(now),
		SamplesNote: "stored pings from " + strconv.Itoa(int(aroundProbe/time.Minute)) + " min before to " + strconv.Itoa(int(aroundProbe/time.Minute)) + " min after the start and the end of the newest " + strconv.Itoa(packedAlerts) + " outages",
		Every:       map[string]int{"device_ping": 2, "player_ping": 2, "gateway_ping": 1, "switch_ports": 30, "firewall_ports": 10, "firewall_roles": 60, "switch_resources": 120}}
	n, failed := 0, false
	for _, e := range p.events {
		key := pingKey(e)
		if key == "" {
			continue
		}
		if n++; n > packedAlerts {
			break
		}
		since, _ := timefmt.Parse(e.ProblemSince)
		spans := [][2]time.Time{{since.Add(-aroundProbe), since.Add(aroundProbe)}}
		if e.ResolvedAt != nil {
			until, _ := timefmt.Parse(*e.ResolvedAt)
			if a := until.Add(-aroundProbe); a.After(spans[0][1]) {
				spans = append(spans, [2]time.Time{a, until.Add(aroundProbe)})
			} else {
				spans[0][1] = until.Add(aroundProbe)
			}
		}
		for _, s := range spans {
			points, err := x.history(ctx, ws, key, s[0], earliest(s[1], now))
			failed = failed || err != nil
			for _, q := range points {
				out.Samples = append(out.Samples, incident.Sample{Target: e.Subject, Address: e.Detail[notify.DetailAddress], At: q.At, Valid: q.Valid, OK: q.OK, RTTms: q.RTTms, Loss: q.Loss})
			}
		}
	}
	if failed {
		out.Timeline.Missing = append(out.Timeline.Missing, "probes")
	}
	return out.Zip()
}

// Each morning the report of the day before is saved, once.
const (
	daysTick  = 10 * time.Minute
	daysAfter = 10 * time.Minute // after midnight
)

func (x *incidents) run(ctx context.Context) {
	t := time.NewTicker(daysTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			list, err := x.app.activeWorkspaces(ctx)
			if err != nil {
				continue
			}
			for _, ws := range list {
				if err := x.yesterday(ctx, ws, now); err != nil && ctx.Err() == nil {
					x.app.Logger.Warn("day report not saved", "workspace", ws, "error", err.Error())
				}
			}
		}
	}
}

// yesterday saves the report of the day that ended last, when there is a
// record of some of it.
func (x *incidents) yesterday(ctx context.Context, ws string, now time.Time) error {
	_, loc := x.zone(ctx, ws)
	day := now.In(loc).Add(-daysAfter).AddDate(0, 0, -1).Format(time.DateOnly)
	if has, err := x.Store.Has(ctx, ws, incident.KindDaily, day); err != nil || has {
		return err
	}
	head, b, err := x.Day(ctx, ws, day)
	if err != nil {
		return err
	}
	var d incident.Day
	if err := json.Unmarshal(b.Report, &d); err != nil {
		return err
	}
	if d.Complete == nil || *d.Complete == 0 {
		return nil
	}
	_, err = x.Store.Save(ctx, ws, "system", head, b, true, now)
	return err
}
