package app

import (
	"context"
	"database/sql"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/porthistory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// ports answers what is on the switch ports: from the published topology
// (current counters), the port history and the stored switch logs. Only the
// packets counted in a period ask Prometheus; nothing here reads a switch.
type ports struct {
	app     *App
	History *porthistory.Service
	Reader  infra.Reader

	mu    sync.Mutex
	trend map[string][]httpapi.APTrendPoint
}

const (
	// topPorts is the length of the ranking.
	topPorts = 5
	// crowd is more MACs than are behind the port of one device: there is a
	// switch that is not read. An access point has them too.
	crowd = 8
	// herePerPort bounds the devices listed for one port.
	herePerPort = 3
	// trendPoints is a day at one a minute, trendOut what one answer holds.
	trendPoints = 24 * 60
	trendOut    = 288
)

func (a *App) newPorts(r infra.Reader) *ports {
	return &ports{app: a, History: porthistory.New(a.Store, a.Collection, a.Topology), Reader: r, trend: map[string][]httpapi.APTrendPoint{}}
}

// run records the port history and the number of WiFi devices.
func (p *ports) run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		p.History.Run(ctx, p.active, func(ws string, err error) {
			p.app.Logger.Warn("port history not recorded", "workspace", ws, "error", err.Error())
		})
	})
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if list, err := p.active(ctx); err == nil {
				p.sampleAPs(list, now)
			}
		}
	}
}

func (p *ports) active(ctx context.Context) ([]string, error) {
	list, err := p.app.Workspaces.List(ctx, nil)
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
}

func (p *ports) loads(ws string) map[string]topology.PortLoad {
	out := map[string]topology.PortLoad{}
	if pub, ok := p.app.Topology.Get(ws); ok {
		for _, l := range pub.PortLoads() {
			out[l.PortID] = l
		}
	}
	return out
}

// stateOf is the port as it is now.
func stateOf(port porthistory.Port, l topology.PortLoad, now time.Time) httpapi.PortState {
	st := httpapi.PortState{Port: port, Status: "unknown", PeerID: l.PeerID, Peer: l.Peer, PeerPort: l.PeerPort, Uplink: l.Uplink}
	switch {
	case l.AdminDown:
		st.Status = "shut"
	case l.Status == "up" || l.Status == "down":
		st.Status = l.Status
	}
	m := l.Current(now)
	if m == nil {
		return st
	}
	st.InBPS, st.OutBPS = m.InBPS, m.OutBPS
	if m.CapacityBPS != nil && *m.CapacityBPS > 0 && st.Status == "up" {
		v := *m.CapacityBPS / 1e6
		st.SpeedMbps = &v
	}
	for _, u := range []*float64{m.InUtilization, m.OutUtilization} {
		if u != nil && (st.Utilization == nil || *u > *st.Utilization) {
			st.Utilization = u
		}
	}
	return st
}

func (p *ports) Find(ctx context.Context, ws, query string) (porthistory.Lookup, error) {
	return p.History.Find(ctx, ws, query, time.Now())
}

func (p *ports) PortDetail(ctx context.Context, ws, port string, from, to time.Time) (httpapi.PortDetail, error) {
	out := httpapi.PortDetail{Events: []syslog.PortEvent{}}
	at, ok, err := p.History.Port(ctx, ws, port)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, apperr.New(apperr.CodeNotFound, "port not found")
	}
	out.Port = stateOf(at, p.loads(ws)[port], time.Now())
	if out.Stays, out.More, err = p.History.OnPort(ctx, ws, port, from, to); err != nil {
		return out, err
	}
	if out.Events, err = p.events(ctx, ws, at.DeviceID, at.Port, from, to); err != nil {
		return out, err
	}
	if l, ok := p.loads(ws)[port]; ok && l.Index != nil {
		if h, ok := p.app.Collection.Hardware(ws, l.Address, time.Now()); ok {
			out.Port.PoE = poePorts(h.Ports)[l.Index.IfIndex]
		}
	}
	limits, err := p.History.Limits(ctx, ws)
	if l, ok := limits[port]; ok {
		out.Limit = &l
	}
	return out, err
}

func (p *ports) events(ctx context.Context, ws, device, port string, from, to time.Time) ([]syslog.PortEvent, error) {
	pub, ok := p.app.Topology.Get(ws)
	if !ok || p.app.Syslog == nil {
		return []syslog.PortEvent{}, nil
	}
	_, addresses, _ := pub.Device(device)
	return p.app.Syslog.Store.PortEvents(ctx, ws, addresses, port, from, to)
}

func here(list []porthistory.Stay) ([]porthistory.Stay, int) {
	n := min(len(list), herePerPort)
	return append([]porthistory.Stay{}, list[:n]...), len(list) - n
}

func (p *ports) DevicePorts(ctx context.Context, ws, device string, from, to time.Time) (httpapi.DevicePorts, error) {
	out := httpapi.DevicePorts{Ports: []httpapi.DevicePort{}, Events: []syslog.PortEvent{}, Optics: []httpapi.Optic{}, Addresses: []string{}}
	pub, ok := p.app.Topology.Get(ws)
	if !ok {
		return out, apperr.New(apperr.CodeUnavailable, "topology view not yet available")
	}
	_, addresses, ok := pub.Device(device)
	if !ok {
		return out, apperr.New(apperr.CodeNotFound, "device not found")
	}
	out.Addresses = append(out.Addresses, addresses...)
	now := time.Now()
	limits, err := p.History.Limits(ctx, ws)
	if err != nil {
		return out, err
	}
	on := p.History.Here(ctx, ws)
	alias := p.app.Collection.PortAliases(ws)
	target := ""
	index := map[int]int{} // ifIndex -> row
	for _, l := range pub.PortLoads() {
		if l.DeviceID != device || l.Kind != "physical" && l.Kind != "lag" {
			continue
		}
		at := porthistory.Port{DeviceID: device, Device: l.Device, PortID: l.PortID, Port: l.Port, Description: alias[l.PortID]}
		row := httpapi.DevicePort{PortState: stateOf(at, l, now), Kind: l.Kind, LAG: l.LAG}
		if l.Peer == "" { // behind a cable to another device is everything
			row.Here, row.HereMore = here(on[l.PortID])
		} else {
			row.Here = []porthistory.Stay{}
		}
		_, row.Limited = limits[l.PortID]
		if l.Index != nil {
			index[l.Index.IfIndex] = len(out.Ports)
			target = l.Address
		}
		out.Ports = append(out.Ports, row)
	}
	if target != "" && p.Reader != nil {
		totals, err := infra.PortTotals(ctx, p.Reader, target, from, to)
		if err != nil {
			// The table is still worth showing; the counts stay unknown.
			p.app.Logger.Debug("port totals not read", "workspace", ws, "error", err.Error())
		}
		for i, row := range index {
			if t, ok := totals[i]; ok {
				out.Ports[row].Errors, out.Ports[row].Discards = t.Errors, t.Discards
			}
		}
	}
	for _, a := range addresses {
		if h, ok := p.app.Collection.Hardware(ws, a, now); ok {
			out.Hardware = hardwareOf(h.Hardware)
			for i, poe := range poePorts(h.Ports) {
				if row, ok := index[i]; ok {
					out.Ports[row].PoE = poe
				}
			}
			break
		}
	}
	for _, o := range p.app.Collection.Optics(ws) {
		for _, a := range addresses {
			if o.Address == a && !o.Failed && o.Fresh(now) {
				for _, r := range o.Ports {
					out.Optics = append(out.Optics, httpapi.Optic{Port: r.Sensor, DBm: r.DBm, OK: r.OK})
				}
			}
		}
	}
	out.Events, err = p.events(ctx, ws, device, "", from, to)
	return out, err
}

// poePorts are the ports with power over Ethernet by ifIndex.
func poePorts(list []snmp.PoEPort) map[int]*httpapi.PortPoE {
	out := map[int]*httpapi.PortPoE{}
	for _, x := range list {
		if x.IfIndex == 0 {
			continue
		}
		v := httpapi.PortPoE{State: "idle"}
		switch x.Status {
		case snmp.PoEDisabled:
			v.State = "off"
		case snmp.PoEDelivering:
			v.State = "on"
			if x.MilliWatts != nil {
				w := float64(*x.MilliWatts) / 1000
				v.Watts = &w
			}
		case snmp.PoEFault, snmp.PoEOtherFault:
			v.State = "fault"
		}
		out[x.IfIndex] = &v
	}
	return out
}

// hardwareOf is h for the page, without the parts that are not there; nil
// when nothing is left.
func hardwareOf(h snmp.Hardware) *httpapi.Hardware {
	parts := func(in []snmp.EnvPart) []httpapi.Part {
		out := []httpapi.Part{}
		for _, x := range in {
			v := httpapi.Part{Name: x.Name, State: "ok", Celsius: x.Celsius, Limit: x.Limit}
			switch x.State {
			case snmp.EnvNormal:
			case snmp.EnvWarning:
				v.State = "warning"
			case snmp.EnvNotPresent:
				continue
			default:
				v.State = "failed"
			}
			out = append(out, v)
		}
		return out
	}
	out := httpapi.Hardware{At: timefmt.Format(h.At), Temperatures: parts(h.Temperatures), Fans: parts(h.Fans), Supplies: parts(h.Supplies), PoE: []httpapi.PoESupply{}}
	for _, x := range h.PoE {
		out.PoE = append(out.PoE, httpapi.PoESupply{Member: x.Member, Watts: x.Watts, Used: x.Used, OK: x.OK})
	}
	if len(out.Temperatures)+len(out.Fans)+len(out.Supplies)+len(out.PoE) == 0 {
		return nil
	}
	return &out
}

func (p *ports) PortLoads(ctx context.Context, ws string) (httpapi.PortLoads, error) {
	out := httpapi.PortLoads{Top: []httpapi.TopPort{}, Uplinks: map[string]httpapi.PortState{}}
	now := time.Now()
	alias := p.app.Collection.PortAliases(ws)
	on := p.History.Here(ctx, ws)
	var all []httpapi.PortState
	loads := p.loads(ws)
	ends := p.endpoints(ws, on)
	for _, l := range loads {
		// An aggregate stands for its members.
		if l.Kind != "physical" && l.Kind != "lag" || l.LAG != "" && loads[l.LAG].Live != nil {
			continue
		}
		st := stateOf(porthistory.Port{DeviceID: l.DeviceID, Device: l.Device, PortID: l.PortID, Port: l.Port, Description: alias[l.PortID]}, l, now)
		if st.InBPS == nil && st.OutBPS == nil {
			continue
		}
		if l.Uplink {
			if b, ok := out.Uplinks[l.DeviceID]; !ok || busiest(st) > busiest(b) {
				out.Uplinks[l.DeviceID] = st
			}
		}
		if busiest(st) > 0 && ends.at(l, on[l.PortID], st.Description) {
			all = append(all, st)
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if a, b := busiest(all[i]), busiest(all[j]); a != b {
			return a > b
		}
		return all[i].PortID < all[j].PortID
	})
	for _, st := range all[:min(len(all), topPorts)] {
		row := httpapi.TopPort{PortState: st, Here: []porthistory.Stay{}}
		if st.Peer == "" {
			row.Here, row.HereMore = here(on[st.PortID])
		}
		out.Top = append(out.Top, row)
	}
	return out, nil
}

// endpoints tells the ports of end devices from those between switches,
// firewalls and Internet lines, whose traffic is only the sum of the others.
type endpoints struct {
	network map[string]bool // addresses of switches, firewalls and gateways
	boxes   map[string]bool // MACs of these without the last byte
	aps     map[string]bool // addresses of access points
}

func (p *ports) endpoints(ws string, on map[string][]porthistory.Stay) endpoints {
	e := endpoints{network: map[string]bool{}, boxes: map[string]bool{}, aps: map[string]bool{}}
	if pub, _ := p.app.Topology.Get(ws); pub != nil {
		for _, a := range pub.NetworkAddresses() {
			e.network[a] = true
		}
	}
	if p.app.Infra != nil {
		if v, ok := p.app.Infra.Get(ws, true); ok {
			e.network[v.Snapshot.HA.VIP] = true
			for _, u := range v.Snapshot.HA.Units {
				e.network[u.Address] = true
			}
			for _, g := range v.Snapshot.Gateways {
				if g.Kind != "server" {
					e.network[g.Address] = true
				}
			}
			for _, a := range v.Snapshot.PublishedAPs() {
				e.aps[a.IP] = true
			}
		}
	}
	delete(e.network, "")
	e.learn(on)
	return e
}

// learn notes the MACs of the network's own devices: the ports of one box
// are numbered in a row, so its other interfaces are known by their
// neighbour.
func (e endpoints) learn(on map[string][]porthistory.Stay) {
	for _, list := range on {
		for _, x := range list {
			if e.network[x.IP] {
				e.boxes[box(x.MAC)] = true
			}
		}
	}
}

func box(mac string) string { return mac[:max(0, len(mac)-3)] }

// linkWords in a port description say that it leads to other equipment.
var linkWords = regexp.MustCompile(`(?i)防火墙|外网|运营商|互联|上联|级联|核心|汇聚|(^|[^a-z0-9])(fw|firewall|isp|wan|uplink|trunk|core|sw)[0-9]*($|[^a-z0-9])`)

// at reports whether end devices are seen on the port and nothing says that
// it leads further.
func (e endpoints) at(l topology.PortLoad, here []porthistory.Stay, description string) bool {
	if l.Link || linkWords.MatchString(description) {
		return false
	}
	switch l.PeerKind {
	case "":
	case "ap", "server":
		return true
	default:
		return false
	}
	ap, macs := false, 0
	for _, x := range here {
		if e.network[x.IP] || e.boxes[box(x.MAC)] {
			return false
		}
		ap = ap || e.aps[x.IP]
		macs = max(macs, x.PortMACs)
	}
	return len(here) > 0 && (ap || macs <= crowd)
}

// busiest is the traffic of the busier direction.
func busiest(st httpapi.PortState) float64 {
	v := 0.0
	for _, x := range []*float64{st.InBPS, st.OutBPS} {
		if x != nil {
			v = max(v, *x)
		}
	}
	return v
}

func (p *ports) PortLimits(ctx context.Context, ws string) ([]httpapi.PortLimit, error) {
	out := []httpapi.PortLimit{}
	limits, err := p.History.Limits(ctx, ws)
	if err != nil || len(limits) == 0 {
		return out, err
	}
	loads := p.loads(ws)
	now := time.Now()
	for id, l := range limits {
		at, ok, err := p.History.Port(ctx, ws, id)
		if err != nil {
			return out, err
		}
		if !ok { // the switch is gone: it can still be removed
			at = porthistory.Port{PortID: id}
		}
		out = append(out, httpapi.PortLimit{PortState: stateOf(at, loads[id], now), InMbps: l.InMbps, OutMbps: l.OutMbps, UpdatedAt: l.UpdatedAt})
	}
	sort.Slice(out, func(i, j int) bool { return porthistory.Less(out[i].Port, out[j].Port) })
	return out, nil
}

func (p *ports) SetPortLimit(ctx context.Context, ws, actor, port string, in, out *float64) error {
	if err := p.History.SetLimit(ctx, ws, actor, port, in, out, time.Now()); err != nil {
		return err
	}
	detail := map[string]any{"in_mbps": in, "out_mbps": out}
	if err := p.app.Auth.Audit(ctx, actor, ws, "port.traffic_limit", port, "success", detail); err != nil {
		p.app.Logger.Warn("port limit audit failed", "error", err.Error())
	}
	return nil
}

// signals are the traffic alerts: the current rate of every port with a
// limit against it. A limit that was taken away ends its alert at once.
func (p *ports) signals(ws string, now time.Time) []notify.Signal {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	limits, err := p.History.Limits(ctx, ws)
	if err != nil {
		return nil // no signal: open alerts wait
	}
	loads := map[string]topology.PortLoad{}
	var alias map[string]string
	if len(limits) > 0 {
		loads, alias = p.loads(ws), p.app.Collection.PortAliases(ws)
	}
	return trafficSignals(limits, loads, alias, p.app.Notify.OpenKeys(ws, notify.CategoryPortTraffic), now)
}

func trafficSignals(limits map[string]porthistory.Limit, loads map[string]topology.PortLoad, alias map[string]string, open []string, now time.Time) []notify.Signal {
	var out []notify.Signal
	have := map[string]bool{}
	for id, limit := range limits {
		l, ok := loads[id]
		if !ok {
			continue
		}
		m := l.Current(now)
		for _, d := range []struct {
			name  string
			limit *float64
		}{{"in", limit.InMbps}, {"out", limit.OutMbps}} {
			if d.limit == nil {
				continue
			}
			detail := map[string]string{notify.DetailAddress: l.Address, notify.DetailDeviceID: l.DeviceID, notify.DetailPortID: id,
				notify.DetailDirection: d.name, notify.DetailThreshold: mbps(*d.limit)}
			if a := alias[id]; a != "" {
				detail[notify.DetailPortDesc] = a
			}
			st := notify.StatusUnknown
			if m != nil {
				bps := m.InBPS
				if d.name == "out" {
					bps = m.OutBPS
				}
				if bps != nil {
					detail[notify.DetailValue] = mbps(*bps / 1e6)
					st = notify.StatusOK
					if *bps > *d.limit*1e6 {
						st = notify.StatusProblem
					}
				}
			}
			key := notify.CategoryPortTraffic + ":" + id + ":" + d.name
			have[key] = true
			out = append(out, notify.Signal{Key: key, Category: notify.CategoryPortTraffic, Class: notify.ClassPortTraffic,
				Subject: l.Device + " " + l.Port, Status: st, Detail: detail})
		}
	}
	for _, key := range open {
		id, dir, _ := strings.Cut(strings.TrimPrefix(key, notify.CategoryPortTraffic+":"), ":")
		l, ok := limits[id]
		if !have[key] && (!ok || dir == "in" && l.InMbps == nil || dir == "out" && l.OutMbps == nil) {
			out = append(out, notify.Signal{Key: key, Category: notify.CategoryPortTraffic, Class: notify.ClassPortTraffic, Status: notify.StatusVoid})
		}
	}
	return out
}

// mbps writes a rate with at most one decimal.
func mbps(v float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

// limited names the ports with a limit: their counters are always read.
func (p *ports) limited(ws string) map[string]bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	limits, err := p.History.Limits(ctx, ws)
	if err != nil {
		return nil
	}
	out := make(map[string]bool, len(limits))
	for id := range limits {
		out[id] = true
	}
	return out
}

// maxRecords bounds each kind of record of one answer.
const maxRecords = 200

func (p *ports) SiteRecords(ctx context.Context, ws string, from, to time.Time) ([]httpapi.SiteRecord, error) {
	out := []httpapi.SiteRecord{}
	// The devices of the first list were there before Somnus was.
	if err := p.app.Store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT device_id, name, known_at FROM known_devices WHERE workspace_id=? AND known_at BETWEEN ? AND ?
			AND known_at > (SELECT min(known_at) FROM known_devices WHERE workspace_id=?) ORDER BY known_at DESC LIMIT ?`,
			ws, timefmt.Format(from), timefmt.Format(to), ws, maxRecords)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r := httpapi.SiteRecord{Kind: "new_device"}
			if err := rows.Scan(&r.DeviceID, &r.Subject, &r.At); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	}); err != nil {
		return out, err
	}
	moves, err := p.History.Moves(ctx, ws, from, to, maxRecords)
	if err != nil {
		return out, err
	}
	for _, m := range moves {
		who := m.IP
		if who == "" {
			who = m.MAC
		}
		out = append(out, httpapi.SiteRecord{At: m.At, Kind: "moved", Subject: who, From: m.From.Device + " " + m.From.Port, To: m.To.Device + " " + m.To.Port,
			DeviceID: m.To.DeviceID, PortID: m.To.PortID})
	}
	if p.app.Syslog != nil {
		logs, err := p.app.Syslog.Store.Notices(ctx, ws, from, to, maxRecords)
		if err != nil {
			return out, err
		}
		byAddress := map[string][2]string{}
		if pub, ok := p.app.Topology.Get(ws); ok {
			for _, n := range pub.Nodes {
				name, addresses, _ := pub.Device(n.ID)
				for _, a := range addresses {
					byAddress[a] = [2]string{n.ID, name}
				}
			}
		}
		for _, l := range logs {
			r := httpapi.SiteRecord{At: l.ReceivedAt, Kind: "config_changed", Subject: l.Source, Text: l.Text}
			if strings.Contains(l.Text, "SYS-5-RESTART") {
				r.Kind, r.Text = "restarted", ""
			} else if _, by, ok := strings.Cut(l.Text, "Configured from "); ok {
				r.Text = by
			}
			if d, ok := byAddress[l.Source]; ok {
				r.DeviceID, r.Subject = d[0], d[1]
			}
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out, nil
}

// apListAge is how old the controller's list may be to still count.
const apListAge = time.Minute

func (p *ports) APs(ctx context.Context, ws string) (httpapi.APList, error) {
	out := httpapi.APList{Controller: httpapi.WirelessController{State: "none"}, APs: []httpapi.AP{}, Trend: []httpapi.APTrendPoint{}}
	if p.app.UniFi == nil {
		return out, nil
	}
	r, ok := p.app.UniFi.Get(ws)
	if !ok {
		return out, nil
	}
	now := time.Now()
	switch {
	case r.Err != "":
		out.Controller = httpapi.WirelessController{State: "error", Reason: r.Err}
	case r.At.IsZero() || now.Sub(r.At) > apListAge:
		out.Controller.State = "reading"
	default:
		out.Controller.State = "ok"
	}
	targets := map[string]httpapi.AP{}
	if v, ok := p.app.Ping.Get(ws); ok {
		for _, t := range v.Targets {
			targets[t.Address] = httpapi.AP{State: t.State, RTTMs: t.RTTms}
		}
	}
	taken := map[string]bool{} // addresses of APs that are online
	for _, a := range r.APs {
		taken[a.IP] = taken[a.IP] || a.Online
	}
	places := map[string]porthistory.Stay{}
	for _, list := range p.History.Here(ctx, ws) {
		for _, x := range list {
			places[x.MAC] = x
		}
	}
	for _, a := range r.APs {
		x := httpapi.AP{Name: a.Name, Model: a.Model, Address: a.IP, State: "unknown", Online: a.Online, Clients: a.Clients, Radios: []httpapi.APRadio{}}
		// The Ping of an address is not that of the AP that had it before.
		if t, ok := targets[a.IP]; ok && (a.Online || !taken[a.IP]) {
			x.State, x.RTTMs = t.State, t.RTTMs
		}
		if a.Uptime > 0 && a.Online {
			s := int64(a.Uptime / time.Second)
			x.Uptime = &s
		}
		for _, d := range a.Radios {
			y := httpapi.APRadio{Band: d.Band, Channel: d.Channel, Clients: d.Clients}
			if d.Busy >= 0 {
				b := float64(d.Busy) / 100
				y.Busy = &b
			}
			x.Radios = append(x.Radios, y)
		}
		if at, ok := places[a.MAC]; ok {
			if port, ok, err := p.History.Port(ctx, ws, at.PortID); err != nil {
				return out, err
			} else if ok {
				x.DeviceID, x.Device, x.PortID, x.Port = port.DeviceID, port.Device, port.PortID, port.Port
			}
		}
		out.APs = append(out.APs, x)
	}
	sort.SliceStable(out.APs, func(i, j int) bool {
		if out.APs[i].Clients != out.APs[j].Clients {
			return out.APs[i].Clients > out.APs[j].Clients
		}
		return out.APs[i].Name < out.APs[j].Name
	})
	p.mu.Lock()
	defer p.mu.Unlock()
	all := p.trend[ws]
	step := (len(all) + trendOut - 1) / trendOut
	for i := len(all) - 1; i >= 0; i -= max(step, 1) {
		out.Trend = append(out.Trend, all[i])
	}
	for i, j := 0, len(out.Trend)-1; i < j; i, j = i+1, j-1 {
		out.Trend[i], out.Trend[j] = out.Trend[j], out.Trend[i]
	}
	return out, nil
}

// sampleAPs notes the number of WiFi devices of each Workspace (in memory:
// a restart begins again).
func (p *ports) sampleAPs(active []string, now time.Time) {
	if p.app.UniFi == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	on := map[string]bool{}
	for _, ws := range active {
		on[ws] = true
		r, ok := p.app.UniFi.Get(ws)
		if !ok || r.Err != "" || now.Sub(r.At) > apListAge {
			continue
		}
		n := 0
		for _, a := range r.APs {
			n += a.Clients
		}
		list := append(p.trend[ws], httpapi.APTrendPoint{At: now.UTC().Format(time.RFC3339), Clients: n})
		p.trend[ws] = list[max(0, len(list)-trendPoints):]
	}
	for ws := range p.trend {
		if !on[ws] {
			delete(p.trend, ws)
		}
	}
}
