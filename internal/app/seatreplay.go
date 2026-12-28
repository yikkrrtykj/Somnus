package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/seatreplay"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// logsEach is how many log lines before and after the moment are listed.
const logsEach = 100

// seatRead is one replay while it is put together. Everything is read from
// the database, from Prometheus and from the published views: no device is
// asked.
type seatRead struct {
	*incidents
	ws  string
	by  auth.Principal
	now time.Time
	w   seatreplay.Window
	out seatreplay.Replay
	pub *topology.Published
	mu  sync.Mutex
}

// miss names a part that could not be read.
func (x *seatRead) miss(what string, err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !slices.Contains(x.out.Missing, what) {
		x.out.Missing = append(x.out.Missing, what)
	}
	if err != nil {
		x.app.Logger.Debug("seat replay source not read", "workspace", x.ws, "source", what, "error", err.Error())
	}
}

// SeatReplay is one seat at the moment at.
func (x *incidents) SeatReplay(ctx context.Context, ws string, by auth.Principal, team, seat int, at time.Time) (seatreplay.Replay, error) {
	now := time.Now().UTC()
	at = earliest(at.UTC().Truncate(time.Second), now)
	r := &seatRead{incidents: x, ws: ws, by: by, now: now, w: seatreplay.NewWindow(at, now)}
	r.out = seatreplay.Replay{Team: team, Seat: seat, At: timefmt.Format(at), From: timefmt.Format(r.w.From), To: timefmt.Format(r.w.To),
		Devices: []seatreplay.Device{}, Hops: []seatreplay.Hop{}, Findings: []seatreplay.Finding{}, Events: []incident.Entry{}, Missing: []string{}}
	var ok bool
	if r.pub, ok = x.source(ws); !ok {
		r.pub = &topology.Published{}
	}
	err := r.read(ctx, players.SeatKey{Team: team, Seat: seat})
	return r.out, err
}

func (x *seatRead) read(ctx context.Context, key players.SeatKey) error {
	_, loc := x.zone(ctx, x.ws)
	local := x.w.At.In(loc)
	day := seatreplay.Span{From: time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)}
	day.To = earliest(day.From.AddDate(0, 0, 1), x.now)
	from, to := earliest(day.From, x.w.From), day.To
	if to.Before(x.w.To) {
		to = x.w.To
	}
	stays, err := players.SeatStays(ctx, x.app.Store, x.ws, key, from, to)
	if err != nil {
		return err
	}
	stay, there := seatreplay.Then(stays, x.w.At)
	home := x.home(ctx, key, stay, there)
	access, changes := x.access(ctx, home, from, to)
	if access != nil {
		stays = seatreplay.Stays(stays, access.PortID, changes, x.now)
		stay, there = seatreplay.Then(stays, x.w.At)
	}
	for _, s := range slices.Backward(stays) {
		if s.From.Before(day.To) && (s.To.IsZero() || s.To.After(day.From)) {
			x.out.Devices = append(x.out.Devices, deviceOf(s))
		}
	}
	if there {
		d := deviceOf(stay)
		x.out.Device = &d
	}
	wireless := there && stay.Network == players.NetworkWireless
	if wireless {
		access = nil
	} else if access == nil {
		x.miss("access", nil)
	}
	cables := x.way(ctx, access)
	x.beyond(ctx)

	// Each part is read by itself. Only pings touches the hops meanwhile: what
	// the others need of them is taken here, what they find is put in after.
	way := x.onWay()
	x.behindCore(cables)
	up := map[string][]seatreplay.Port{}
	var wg sync.WaitGroup
	var pings, ports []seatreplay.Finding
	wg.Go(func() { pings = x.pings(ctx, stay, there, access, changes) })
	wg.Go(func() { ports = x.ports(ctx, access, changes, cables, up) })
	rates := map[string]*seatreplay.Rate{}
	wg.Go(func() { rates = x.rates(ctx) })
	wg.Go(func() { x.events(ctx, way, access, wireless) })
	wg.Go(func() { x.logs(ctx, way) })
	wg.Wait()
	for i := range x.out.Hops {
		h := &x.out.Hops[i]
		h.Rate, h.Ports = rates[h.ID], up[h.ID]
	}
	x.out.Findings = seatreplay.Order(append(ports, pings...))
	slices.Sort(x.out.Missing)
	return ctx.Err()
}

func deviceOf(s players.SeatStay) seatreplay.Device {
	d := seatreplay.Device{IP: s.Address, MAC: s.MAC, Network: s.Network, From: timefmt.Format(s.From)}
	if !s.To.IsZero() {
		d.To = timefmt.Format(s.To)
	}
	return d
}

// home is the port of the seat: where its device was found, else where the
// seat was found nearest in time, else where its description is now.
func (x *seatRead) home(ctx context.Context, key players.SeatKey, stay players.SeatStay, there bool) players.SeatPortMeta {
	if there && stay.PortID != "" {
		return players.SeatPortMeta{DeviceID: stay.DeviceID, PortID: stay.PortID, PortName: stay.PortName}
	}
	m, ok, err := players.SeatHome(ctx, x.app.Store, x.ws, key, x.w.At)
	if err != nil {
		x.miss("access", err)
	}
	if ok || x.app.Players == nil {
		return m
	}
	v, _ := x.app.Players.Get(x.ws)
	if v == nil {
		return m
	}
	for _, t := range v.Teams {
		for _, s := range t.Seats {
			if t.Team != key.Team || s.Seat != key.Seat || s.Port == nil {
				continue
			}
			for _, l := range x.pub.PortLoads() {
				if l.Address == s.Port.Device && l.Index != nil && l.Index.IfIndex == s.Port.IfIndex {
					return players.SeatPortMeta{DeviceID: l.DeviceID, PortID: l.PortID, PortName: l.Port}
				}
			}
		}
	}
	return m
}

// port names a port of the way.
func (x *seatRead) port(ctx context.Context, device, id, name string) seatreplay.Port {
	p := seatreplay.Port{DeviceID: device, PortID: id, Port: name}
	if x.app.Ports != nil && x.app.Ports.History != nil && id != "" {
		if at, ok, err := x.app.Ports.History.Port(ctx, x.ws, id); err == nil && ok {
			p.Port, p.Description = at.Port, at.Description
		}
	}
	return p
}

// access is the port of the seat and what the switch logged of it in
// [from, to], the oldest first.
func (x *seatRead) access(ctx context.Context, home players.SeatPortMeta, from, to time.Time) (*seatreplay.Port, []seatreplay.Change) {
	if home.PortID == "" {
		return nil, nil
	}
	p := x.port(ctx, home.DeviceID, home.PortID, home.PortName)
	return &p, x.changes(ctx, p, from, to)
}

func (x *seatRead) changes(ctx context.Context, p seatreplay.Port, from, to time.Time) []seatreplay.Change {
	_, addresses, _ := x.pub.Device(p.DeviceID)
	if x.app.Syslog == nil || len(addresses) == 0 || p.Port == "" {
		return nil
	}
	list, err := x.app.Syslog.Store.PortEvents(ctx, x.ws, addresses, p.Port, from, to)
	if err != nil {
		x.miss("logs", err)
		return nil
	}
	var out []seatreplay.Change
	for _, e := range slices.Backward(list) {
		if at, err := timefmt.Parse(e.At); err == nil {
			out = append(out, seatreplay.Change{At: at, Up: e.State == "up"})
		}
	}
	return out
}

// way fills in the switches from the seat to the core, with their ports that
// lead on.
func (x *seatRead) way(ctx context.Context, access *seatreplay.Port) (cables map[string][]seatreplay.Link) {
	x.out.Hops = append(x.out.Hops, seatreplay.Hop{ID: seatreplay.HopPlayer, Kind: seatreplay.HopPlayer})
	if x.out.Device != nil {
		x.out.Hops[0].Address = x.out.Device.IP
	}
	then, err := topology.At(ctx, x.app.Store, x.ws, x.w.At)
	if err != nil && !apperr.Is(err, apperr.CodeNotFound) {
		x.miss("way", err)
	}
	current := topology.NewGraph()
	for _, n := range x.pub.Nodes {
		current.Nodes[n.ID] = n.Node
	}
	for _, e := range x.pub.Edges {
		current.Edges[e.ID] = e
	}
	var steps []seatreplay.Step
	x.out.Way = seatreplay.WayUnknown
	for _, g := range []struct {
		topology.Graph
		way string
	}{{then, seatreplay.WayThen}, {current, seatreplay.WayNow}} {
		if access != nil {
			steps = seatreplay.WayOf(g.Graph, access.DeviceID)
		} else {
			steps = seatreplay.CoresOf(g.Graph)
		}
		if len(steps) > 0 {
			x.out.Way = g.way
			break
		}
	}
	cables = map[string][]seatreplay.Link{}
	for _, s := range steps {
		h := seatreplay.Hop{ID: s.ID, Kind: seatreplay.HopSwitch, Name: s.Name, DeviceID: s.ID}
		if s.Core {
			h.Kind = seatreplay.HopCore
		}
		if name, addresses, ok := x.pub.Device(s.ID); ok {
			h.Name = name
			if len(addresses) > 0 {
				h.Address = addresses[0]
			}
		}
		x.out.Hops = append(x.out.Hops, h)
		cables[s.ID] = s.Up
	}
	if len(steps) == 0 || !steps[len(steps)-1].Core {
		x.miss("way", nil)
	}
	return cables
}

func (x *seatRead) snapshot() *infra.Snapshot {
	if x.app.Infra == nil {
		return nil
	}
	v, ok := x.app.Infra.Get(x.ws, true)
	if !ok {
		return nil
	}
	return v.Snapshot
}

// shownLine: a line with traffic, or whose gateway is pinged though its port
// is not known.
func shownLine(l infra.Line) bool {
	pinged := l
	if l.State == infra.LineUnbound && l.Gateway != "" {
		pinged.State = ""
	}
	return pinged.Counted()
}

// deviceAt is the device with a management address.
func (x *seatRead) deviceAt(address string) string {
	for _, n := range x.pub.Nodes {
		if _, addresses, _ := x.pub.Device(n.ID); slices.Contains(addresses, address) {
			return n.ID
		}
	}
	return ""
}

// beyond fills in what is behind the core: the firewall, the Internet lines
// and the game servers, those of the configuration now.
func (x *seatRead) beyond(ctx context.Context) {
	s := x.snapshot()
	if s == nil {
		return
	}
	add := func(kind string, n int, h seatreplay.Hop) {
		h.Kind = kind
		h.ID = cmp.Or(h.DeviceID, kind+"|"+strconv.Itoa(n))
		x.out.Hops = append(x.out.Hops, h)
	}
	units := s.HA.Units
	if len(units) > 1 {
		roles, err := x.roles(ctx, x.ws, x.w.At.Add(-5*time.Minute), earliest(x.w.At.Add(time.Minute), x.now))
		if err != nil {
			x.app.Logger.Debug("seat replay source not read", "workspace", x.ws, "source", "firewall", "error", err.Error())
		}
		active := incident.ActiveAt(roles, x.w.At)
		if !slices.ContainsFunc(units, func(u infra.HAUnit) bool { return u.Name == active }) {
			active = "" // a cluster member, and not known which unit it is
		}
		for i, u := range units {
			if active == "" || u.Name == active {
				add(seatreplay.HopFirewall, i, seatreplay.Hop{Name: u.Name, Address: u.Address, DeviceID: x.deviceAt(u.Address), Active: active != ""})
			}
		}
	} else {
		for i, g := range s.Gateways {
			if g.Job == "infra-fw-ping" {
				add(seatreplay.HopFirewall, i, seatreplay.Hop{Name: g.Name, Address: g.Address, DeviceID: x.deviceAt(g.Address)})
			}
		}
	}
	for i, l := range s.WAN.Lines {
		if shownLine(l.Line) {
			add(seatreplay.HopLine, i, seatreplay.Hop{Name: cmp.Or(l.Name, l.ID), Address: l.Gateway})
		}
	}
	n := 0
	for _, g := range s.Gateways {
		if g.Kind == "server" {
			add(seatreplay.HopServer, n, seatreplay.Hop{Name: g.Name, Address: g.Address})
			n++
		}
	}
	if x.app.Ping != nil {
		if v, ok := x.app.Ping.Get(x.ws); ok {
			if c := v.EventPing(x.now); c != nil {
				if t, ok := v.Target(c.Key); ok && !slices.ContainsFunc(x.out.Hops, func(h seatreplay.Hop) bool { return h.Address == t.Address }) {
					add(seatreplay.HopServer, n, seatreplay.Hop{Name: t.Name, Address: t.Address, Ping: &seatreplay.Ping{Key: c.Key}})
				}
			}
		}
	}
}

// probeKey is the ping target of a hop, "" when nothing pings it.
func (x *seatRead) probeKey(h seatreplay.Hop, s *infra.Snapshot) string {
	switch {
	case h.Ping != nil:
		return h.Ping.Key
	case h.Kind == seatreplay.HopPlayer:
		if h.Address == "" {
			return ""
		}
		return infra.PlayerPingJob + "|" + h.Address
	}
	addresses := []string{h.Address}
	if _, more, ok := x.pub.Device(h.DeviceID); ok {
		addresses = append(addresses, more...)
	}
	var gateways []infra.GatewayResult
	if s != nil {
		gateways = s.Gateways
	}
	for _, a := range addresses {
		for _, g := range gateways {
			if a != "" && g.Address == a && (g.Kind == "isp_gateway") == (h.Kind == seatreplay.HopLine) {
				return g.Job + "|" + a
			}
		}
	}
	if x.app.Ping == nil {
		return ""
	}
	v, ok := x.app.Ping.Get(x.ws)
	if !ok {
		return ""
	}
	for _, a := range addresses {
		for _, t := range v.Targets {
			if a != "" && t.Address == a && t.Job != infra.PlayerPingJob && (t.Job == "infra-isp-ping") == (h.Kind == seatreplay.HopLine) {
				return t.Key
			}
		}
	}
	return ""
}

func (x *seatRead) pings(ctx context.Context, stay players.SeatStay, there bool, access *seatreplay.Port, changes []seatreplay.Change) []seatreplay.Finding {
	var out []seatreplay.Finding
	s := x.snapshot()
	cfg := struct {
		loss, rtt float64
		every     map[string]time.Duration
	}{}
	if x.app.Ping != nil {
		c, _ := x.app.Ping.Config(x.ws)
		cfg.loss, cfg.rtt, cfg.every = c.LossPct, c.RTTMs, c.Intervals
	}
	for i := range x.out.Hops {
		h := &x.out.Hops[i]
		key := x.probeKey(*h, s)
		h.Ping = nil
		job, address, _ := strings.Cut(key, "|")
		if key == "" {
			h.Reason = seatreplay.NoProbe
			if h.Kind == seatreplay.HopPlayer {
				h.Reason = seatreplay.NoData
			}
			continue
		}
		if x.app.Answered.Silent(x.ws, job, address) {
			h.Reason = seatreplay.NoData
			continue
		}
		points, err := x.probesOf(ctx, key)
		if err != nil {
			h.Reason = seatreplay.Failed
			if apperr.Is(err, apperr.CodeNotFound) {
				h.Reason = seatreplay.NoData
			} else {
				x.miss("ping", err)
			}
			continue
		}
		limits := seatreplay.LossLimits(cfg.rtt, 0, cfg.loss)
		var off []seatreplay.Off
		if h.Kind == seatreplay.HopPlayer {
			limits = seatreplay.LossLimits(players.LatencyWarnMs, players.LatencyBadMs, cfg.loss)
			down := seatreplay.DownOf(changes, x.w.From, x.w.To)
			all := points
			points = seatreplay.Present(points, stay.From, stay.To, down)
			if access != nil && !x.w.Logged(changes) { // the switch sends no logs
				s, _ := x.portSeries(ctx, *access) // what fails is told by ports
				down = seatreplay.DownRead(x.w, s.Status)
				points = seatreplay.Plugged(points, down)
			}
			points = seatreplay.Trim(points, there && stay.From.After(x.w.From), there && !stay.To.IsZero() && stay.To.Before(x.w.To), down)
			off = seatreplay.Left(all, points)
		}
		if len(points) == 0 {
			h.Reason = seatreplay.NoData
			continue
		}
		p, found := seatreplay.PingOf(h.ID, x.w, points, infra.JobInterval(job, cfg.every), limits)
		p.Off = off
		if p.Key = key; !x.by.Can(auth.ActionIdentityValuesRead, x.ws) {
			// The key of a device that left opens nothing for a visitor.
			if v, ok := x.app.Ping.Get(x.ws); ok {
				if _, ok := v.Target(key); !ok {
					p.Key = ""
				}
			}
		}
		h.Ping = p
		out = append(out, found...)
	}
	return out
}

// again reads something once more shortly after it was refused because too
// many were reading: the reads of everybody share a few places.
func again[T any](ctx context.Context, full apperr.Code, read func() (T, error)) (T, error) {
	v, err := read()
	for n := 0; n < 5 && apperr.Is(err, full); n++ {
		select {
		case <-ctx.Done():
			return v, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		v, err = read()
	}
	return v, err
}

// probesOf are the stored pings of a target around the window.
func (x *seatRead) probesOf(ctx context.Context, key string) ([]seatreplay.Probe, error) {
	raw, err := again(ctx, apperr.CodeRateLimited, func() ([]ping.RawPoint, error) { return x.history(ctx, x.ws, key, x.w.From, x.w.To) })
	var out []seatreplay.Probe
	for _, p := range raw {
		if at, perr := timefmt.Parse(p.At); perr == nil && p.Valid {
			out = append(out, seatreplay.Probe{At: at, OK: p.OK, RTT: p.RTTms, Loss: p.Loss})
		}
	}
	return out, err
}

// ports fills in the port of the seat and the ports that lead on.
func (x *seatRead) ports(ctx context.Context, access *seatreplay.Port, changes []seatreplay.Change, cables map[string][]seatreplay.Link, up map[string][]seatreplay.Port) []seatreplay.Finding {
	var out []seatreplay.Finding
	one := func(p seatreplay.Port, role seatreplay.Role, changes []seatreplay.Change) seatreplay.Port {
		s, err := x.portSeries(ctx, p)
		if err != nil {
			x.miss("ports", err)
		}
		p, found := seatreplay.PortOf(p, role, x.w, s, seatreplay.DownOf(changes, x.w.From, x.w.To), x.w.Logged(changes))
		out = append(out, found...)
		return p
	}
	if access != nil {
		p := one(*access, seatreplay.Role{Access: true}, changes)
		x.out.Access = &p
	}
	for _, id := range slices.Sorted(maps.Keys(cables)) {
		for _, l := range cables[id] {
			p := x.port(ctx, id, l.Port, l.PortName)
			p.Description, p.Peer, p.PeerPort = "", l.Peer, l.PeerPort
			if name, _, ok := x.pub.Device(l.PeerID); ok {
				p.Peer = name
			}
			up[id] = append(up[id], one(p, seatreplay.Role{Hop: id}, x.changes(ctx, p, x.w.From, x.w.To)))
		}
	}
	return out
}

// behindCore adds the ports of the cores that lead to the firewall.
func (x *seatRead) behindCore(cables map[string][]seatreplay.Link) {
	firewall, core := map[string]bool{}, map[string]bool{}
	for _, h := range x.out.Hops {
		switch h.Kind {
		case seatreplay.HopFirewall:
			firewall[h.Name] = true
		case seatreplay.HopCore:
			core[h.ID] = true
		}
	}
	for _, f := range x.pub.FirewallPorts {
		if core[f.DeviceID] && firewall[f.Gateway] {
			cables[f.DeviceID] = append(cables[f.DeviceID], seatreplay.Link{Port: f.PortID, PortName: f.PortName, Peer: f.Gateway})
		}
	}
}

func (x *seatRead) portSeries(ctx context.Context, p seatreplay.Port) (s seatreplay.PortSeries, err error) {
	if x.app.Metrics == nil || p.PortID == "" {
		return s, apperr.New(apperr.CodeUnavailable, "metrics are not enabled")
	}
	res, err := again(ctx, apperr.CodeUnavailable, func() (*prom.Result, error) {
		return x.app.Metrics.Query(ctx, x.by, x.ws, prom.Request{Template: "switch_port_history", DeviceID: p.DeviceID, PortID: p.PortID,
			Start: x.w.From, End: x.w.ReadUntil(x.now), Step: 30 * time.Second})
	})
	if err != nil {
		return s, err
	}
	return seriesOf(res), failed(res)
}

// failed is what of res could not be read: such an answer is no error, and
// what is missing of it must not pass for nothing recorded.
func failed(res *prom.Result) error {
	if res.Status != "error" && res.Status != "partial" {
		return nil
	}
	return errors.New(strings.Join(res.Errors, "; "))
}

func seriesOf(res *prom.Result) (s seatreplay.PortSeries) {
	s.Errors, s.Discards = make([][]seatreplay.Reading, 2), make([][]seatreplay.Reading, 2)
	into := map[string]*[]seatreplay.Reading{"in": &s.In, "out": &s.Out, "status": &s.Status, "speed": &s.Speed,
		"in_errors": &s.Errors[0], "out_errors": &s.Errors[1], "in_discards": &s.Discards[0], "out_discards": &s.Discards[1]}
	for _, r := range res.Series {
		to := into[r.Name]
		if to == nil {
			continue
		}
		for _, v := range r.Points {
			if at, err := timefmt.Parse(v.T); err == nil {
				*to = append(*to, seatreplay.Reading{At: at, V: v.V})
			}
		}
	}
	for _, list := range into {
		slices.SortStableFunc(*list, func(a, b seatreplay.Reading) int { return a.At.Compare(b.At) })
	}
	return s
}

// rates are the traffic of the lines, by hop.
func (x *seatRead) rates(ctx context.Context) map[string]*seatreplay.Rate {
	out := map[string]*seatreplay.Rate{}
	s := x.snapshot()
	if s == nil {
		return out
	}
	id := map[string]string{}
	for i, l := range s.WAN.Lines {
		if shownLine(l.Line) {
			id[l.ID] = seatreplay.HopLine + "|" + strconv.Itoa(i)
		}
	}
	for some := range slices.Chunk(slices.Sorted(maps.Keys(id)), infra.WANHistoryMaxLines) {
		raw, err := again(ctx, apperr.CodeRateLimited, func() (json.RawMessage, error) {
			return x.app.Infra.WANHistory(ctx, x.ws, infra.WANHistoryRequest{LineIDs: some, Start: x.w.From, End: x.w.ReadUntil(x.now)}, true)
		})
		var res infra.WANHistoryResult
		if err == nil {
			err = json.Unmarshal(raw, &res)
		}
		if err != nil {
			x.miss("lines", err)
			continue
		}
		for _, l := range res.Lines {
			if l.Error != "" {
				x.miss("lines", errors.New(l.Error))
			}
			var in, sent []seatreplay.Reading
			for _, p := range l.Points {
				at, err := timefmt.Parse(p.T)
				if err != nil {
					continue
				}
				if p.InBPS != nil {
					in = append(in, seatreplay.Reading{At: at, V: *p.InBPS})
				}
				if p.OutBPS != nil {
					sent = append(sent, seatreplay.Reading{At: at, V: *p.OutBPS})
				}
			}
			out[id[l.ID]] = seatreplay.RateOf(x.w, in, sent, 10*time.Second, time.Duration(res.RateWindowSeconds)*time.Second)
		}
	}
	return out
}

// onWay are the devices of the way.
func (x *seatRead) onWay() map[string]bool {
	out := map[string]bool{}
	for _, h := range x.out.Hops {
		if h.DeviceID != "" {
			out[h.DeviceID] = true
		}
	}
	return out
}

// events lists what happened around the moment: every alert, and of the
// devices of the way what else is recorded, without the other seats' cables.
func (x *seatRead) events(ctx context.Context, way map[string]bool, access *seatreplay.Port, wireless bool) {
	p, err := x.incidents.read(ctx, x.ws, x.w.From, x.w.To)
	if err != nil {
		x.miss("events", err)
		return
	}
	if len(p.line.Gaps) > 0 {
		x.miss("gaps", nil)
	}
	if len(p.line.Missing) > 0 {
		x.miss("events", nil)
	}
	mine := func(e incident.Entry) bool { return access != nil && e.PortID != "" && e.PortID == access.PortID }
	for _, e := range p.line.Entries {
		keep := true
		switch e.Kind {
		case incident.KindPort:
			keep = mine(e) || way[e.DeviceID] && !e.Seat
		case "moved":
			keep = mine(e)
		case incident.KindLinkNew, incident.KindLinkGone, incident.KindLinkOld:
			keep = way[e.DeviceID] || way[e.PeerID]
		case "config_changed", "restarted", "new_device":
			keep = way[e.DeviceID]
		case "ap_channel", "ap_restarted", "ap_upgraded":
			keep = wireless
		}
		if keep {
			x.out.Events = append(x.out.Events, e)
		}
	}
}

// logs lists what the devices of the way logged, for who may read addresses.
func (x *seatRead) logs(ctx context.Context, way map[string]bool) {
	if x.app.Syslog == nil || !x.by.Can(auth.ActionIdentityValuesRead, x.ws) {
		return
	}
	var sources []string
	for id := range way {
		_, addresses, _ := x.pub.Device(id)
		for _, a := range addresses {
			if ip, err := netip.ParseAddr(a); err == nil {
				sources = append(sources, ip.Unmap().String())
			}
		}
	}
	slices.Sort(sources)
	var err error
	if x.out.Logs, x.out.LogsMore, err = x.app.Syslog.Store.Around(ctx, x.ws, slices.Compact(sources), x.w.From, x.w.At, x.w.To, logsEach); err != nil {
		x.out.Logs = []syslog.Row{}
		x.miss("logs", err)
		return
	}
	since, err := x.app.Syslog.Store.Since(ctx, x.ws)
	if err == nil && (since.IsZero() || since.After(x.w.To)) {
		x.miss("logs_cut", nil)
	}
}
