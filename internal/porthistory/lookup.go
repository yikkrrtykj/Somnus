package porthistory

import (
	"cmp"
	"context"
	"database/sql"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// MaxMatches bounds an answer; More says that there were others.
const MaxMatches = 60

// Kinds of a query.
const (
	KindIP   = "ip"
	KindMAC  = "mac"
	KindPort = "port" // a device name, port name, description or seat
)

// Why nothing was found.
const (
	ReasonNoAddress = "no_address" // no switch has the IP in its ARP table
	ReasonNoPort    = "no_port"    // the MAC is on no edge port that is read
	ReasonNoMatch   = "no_match"
)

// Port names a switch port.
type Port struct {
	DeviceID    string `json:"device_id"`
	Device      string `json:"device"`
	PortID      string `json:"port_id"`
	Port        string `json:"port"`
	Description string `json:"description"`
}

// Stay is a device on a port. From and To are when the monitor saw it
// there; Current: it still does.
type Stay struct {
	Port
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	From     string `json:"from"`
	To       string `json:"to"`
	Current  bool   `json:"current"`
	PortMACs int    `json:"port_macs"`
}

// Lookup is the answer to a query: Stays (newest first) for an address,
// Ports for a name.
type Lookup struct {
	Kind   string `json:"kind"`
	Stays  []Stay `json:"stays"`
	Ports  []Port `json:"ports"`
	More   bool   `json:"more"`
	Reason string `json:"reason,omitempty"`
	// MAC and SeenAt: what the ARP tables say of an address that is on no
	// known port.
	MAC    string `json:"mac,omitempty"`
	SeenAt string `json:"seen_at,omitempty"`
	// Since is when the records of the Workspace begin (empty: none yet).
	Since string `json:"since"`
}

// Find looks up an IP, a MAC, a seat, a port description or a device and
// port name.
func (s *Service) Find(ctx context.Context, ws, query string, now time.Time) (Lookup, error) {
	q := strings.Join(strings.Fields(query), " ")
	out := Lookup{Kind: KindPort, Stays: []Stay{}, Ports: []Port{}}
	ports, err := s.ports(ctx, ws)
	if err != nil {
		return out, err
	}
	if err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT coalesce(min(first_seen), '') FROM port_attachments WHERE workspace_id=?`, ws).Scan(&out.Since)
	}); err != nil {
		return out, err
	}
	if ip, err := netip.ParseAddr(q); err == nil {
		out.Kind = KindIP
		if out.Ports, err = s.portsOf(ctx, ws, ip.Unmap().String(), ports); err != nil || len(out.Ports) > 0 {
			out.trim()
			return out, err
		}
		return out, s.findIP(ctx, ws, ip.Unmap().String(), ports, &out)
	}
	if mac := snmp.NormalizeMAC(q); mac != "" {
		out.Kind = KindMAC
		if out.Stays, err = s.stays(ctx, ws, "mac=?", mac, ports); err != nil {
			return out, err
		}
		addrs, err := s.addressesOf(ctx, ws, out.Stays)
		if err != nil {
			return out, err
		}
		for i := range out.Stays {
			out.Stays[i].IP = addrs.at(out.Stays[i])
		}
		if len(out.Stays) == 0 {
			out.Reason = ReasonNoPort
		}
		out.trim()
		return out, nil
	}
	out.Ports = match(ports, q)
	if len(out.Ports) == 0 {
		out.Reason = ReasonNoMatch
	}
	out.trim()
	return out, nil
}

func (l *Lookup) trim() {
	if len(l.Stays) > MaxMatches {
		l.Stays, l.More = l.Stays[:MaxMatches], true
	}
	if len(l.Ports) > MaxMatches {
		l.Ports, l.More = l.Ports[:MaxMatches], true
	}
}

// slack is how far an ARP reading and a forwarding table reading of the
// same moment can lie apart.
const slack = 20 * time.Minute

// findIP follows the address to the MACs that had it, and those to their
// ports at that time.
func (s *Service) findIP(ctx context.Context, ws, ip string, ports map[string]Port, out *Lookup) error {
	held, err := s.addresses(ctx, ws, "ip=?", ip)
	if err != nil {
		return err
	}
	if len(held) == 0 {
		out.Reason = ReasonNoAddress
		return nil
	}
	seen := map[string]bool{}
	for _, h := range held {
		list, err := s.stays(ctx, ws, "mac=?", h.mac, ports)
		if err != nil {
			return err
		}
		for _, x := range list {
			from, to := parse(x.From), parse(x.To)
			if from.After(h.last.Add(slack)) || to.Before(h.first.Add(-slack)) || seen[x.MAC+x.From] {
				continue
			}
			seen[x.MAC+x.From] = true
			x.IP = ip
			out.Stays = append(out.Stays, x)
		}
	}
	slices.SortStableFunc(out.Stays, newest)
	if len(out.Stays) == 0 {
		out.Reason, out.MAC, out.SeenAt = ReasonNoPort, held[0].mac, timefmt.Format(held[0].last)
	}
	out.trim()
	return nil
}

func newest(a, b Stay) int {
	if a.Current != b.Current {
		if a.Current {
			return -1
		}
		return 1
	}
	return cmp.Or(strings.Compare(b.To, a.To), strings.Compare(b.From, a.From), strings.Compare(a.MAC, b.MAC))
}

func parse(s string) time.Time { t, _ := timefmt.Parse(s); return t }

// OnPort lists what was on a port within [from, to], newest first.
func (s *Service) OnPort(ctx context.Context, ws, port string, from, to time.Time) ([]Stay, bool, error) {
	ports, err := s.ports(ctx, ws)
	if err != nil {
		return nil, false, err
	}
	all, err := s.stays(ctx, ws, "port_id=?", port, ports)
	if err != nil {
		return nil, false, err
	}
	out := slices.DeleteFunc(all, func(x Stay) bool { return parse(x.To).Before(from) || parse(x.From).After(to) })
	more := len(out) > MaxMatches
	out = out[:min(len(out), MaxMatches)]
	addrs, err := s.addressesOf(ctx, ws, out)
	for i := range out {
		out[i].IP = addrs.at(out[i])
	}
	return out, more, err
}

// stays reads the rows where cond holds for arg and gives those still
// followed their end of now. A port the inventory no longer has is left
// out.
func (s *Service) stays(ctx context.Context, ws, cond, arg string, ports map[string]Port) ([]Stay, error) {
	out := []Stay{}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(r *sql.Rows) error {
			var x Stay
			if err := r.Scan(&x.MAC, &x.PortID, &x.PortMACs, &x.From, &x.To); err != nil {
				return err
			}
			p, ok := ports[x.PortID]
			if !ok {
				return nil
			}
			x.Port = p
			out = append(out, x)
			return nil
		}, `SELECT mac, port_id, port_macs, first_seen, last_seen FROM port_attachments WHERE workspace_id=? AND `+cond+` ORDER BY last_seen DESC LIMIT 1000`, ws, arg)
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if w := s.ws[ws]; w != nil {
		for i := range out {
			if c := w.places[out[i].MAC]; c != nil && timefmt.Format(c.first) == out[i].From {
				out[i].To, out[i].Current, out[i].PortMACs = timefmt.Format(c.last), c.present, c.macs
			}
		}
	}
	s.mu.Unlock()
	slices.SortStableFunc(out, newest)
	return out, nil
}

// held is a MAC having an address.
type held struct {
	ip, mac     string
	first, last time.Time
}

func (s *Service) addresses(ctx context.Context, ws, cond, arg string) ([]held, error) {
	var out []held
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(r *sql.Rows) error {
			var h held
			var first, last string
			if err := r.Scan(&h.ip, &h.mac, &first, &last); err != nil {
				return err
			}
			h.first, h.last = parse(first), parse(last)
			out = append(out, h)
			return nil
		}, `SELECT ip, mac, first_seen, last_seen FROM address_macs WHERE workspace_id=? AND `+cond+` ORDER BY last_seen DESC LIMIT 50`, ws, arg)
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.ws[ws]; w != nil {
		for i, h := range out {
			if c := w.addresses[h.ip+"|"+h.mac]; c != nil && c.first.Equal(h.first) {
				out[i].last = c.last
			}
		}
	}
	slices.SortStableFunc(out, func(a, b held) int { return b.last.Compare(a.last) })
	return out, nil
}

// owners are the addresses each MAC had, newest first.
type owners map[string][]held

func (s *Service) addressesOf(ctx context.Context, ws string, list []Stay) (owners, error) {
	out := owners{}
	for _, x := range list {
		if _, ok := out[x.MAC]; ok {
			continue
		}
		h, err := s.addresses(ctx, ws, "mac=?", x.MAC)
		if err != nil {
			return out, err
		}
		out[x.MAC] = h
	}
	return out, nil
}

// at is the address the device had during the stay.
func (o owners) at(x Stay) string {
	from, to := parse(x.From), parse(x.To)
	for _, h := range o[x.MAC] {
		if !h.first.After(to.Add(slack)) && !h.last.Before(from.Add(-slack)) {
			return h.ip
		}
	}
	return ""
}

// ports are the present ports of the switches, by ID.
func (s *Service) ports(ctx context.Context, ws string) (map[string]Port, error) {
	alias := s.Source.PortAliases(ws)
	out := map[string]Port{}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(r *sql.Rows) error {
			var p Port
			if err := r.Scan(&p.PortID, &p.Port, &p.DeviceID, &p.Device); err != nil {
				return err
			}
			p.Description = alias[p.PortID]
			out[p.PortID] = p
			return nil
		}, `SELECT p.id, p.display_name, d.id, d.display_name FROM ports p JOIN devices d ON d.workspace_id=p.workspace_id AND d.id=p.device_id
			WHERE p.workspace_id=? AND p.state='present' AND p.kind IN ('physical', 'lag') AND d.kind IN ('switch', 'router') AND d.lifecycle<>'retired'`, ws)
	})
	return out, err
}

// portsOf are the ports of the switch that has the management address.
func (s *Service) portsOf(ctx context.Context, ws, address string, ports map[string]Port) ([]Port, error) {
	dev := ""
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(r *sql.Rows) error { return r.Scan(&dev) },
			`SELECT device_id FROM management_addresses WHERE workspace_id=? AND address=? AND valid_to IS NULL`, ws, address)
	})
	out := []Port{}
	for _, p := range ports {
		if dev != "" && p.DeviceID == dev {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, byName)
	return out, err
}

var (
	seatRE    = regexp.MustCompile(`^(\d{1,3})\s*(?:-|_|队)\s*(\d{1,2})\s*(?:号位?)?$`)
	portNumRE = regexp.MustCompile(`^\d+(?:/\d+)+$`)
	numberRE  = regexp.MustCompile(`\d+`)
)

// match finds the ports whose device, name and description together hold
// every word of q. A port number counts only as the whole number: 1/0/8
// is not 1/0/80.
func match(ports map[string]Port, q string) []Port {
	out := []Port{}
	if q == "" {
		return out
	}
	seatQ := regexp.MustCompile(`(?i)^team\s*`).ReplaceAllString(q, "")
	if m := seatRE.FindStringSubmatch(seatQ); m != nil {
		team, _ := strconv.Atoi(m[1])
		seat, _ := strconv.Atoi(m[2])
		for _, p := range ports {
			if t, n, ok := collect.ParseSeatAlias(p.Description); ok && t == team && n == seat {
				out = append(out, p)
			}
		}
		if len(out) > 0 {
			slices.SortFunc(out, byName)
			return out
		}
	}
	words := strings.Fields(strings.ToLower(q))
	for _, p := range ports {
		if matches(p, words) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, byName)
	return out
}

func matches(p Port, words []string) bool {
	device, desc, name := strings.ToLower(p.Device), strings.ToLower(p.Description), syslog.NormalizeIface(p.Port)
	for _, w := range words {
		short := syslog.NormalizeIface(w)
		num := strings.TrimLeft(name, "abcdefghijklmnopqrstuvwxyz-")
		if strings.Contains(device, w) || strings.Contains(desc, w) || short == name || portNumRE.MatchString(w) && w == num {
			continue
		}
		return false
	}
	return true
}

// byName orders by device, then by port with its numbers as numbers.
func byName(a, b Port) int {
	return cmp.Or(strings.Compare(a.Device, b.Device), natural(a.Port, b.Port), strings.Compare(a.PortID, b.PortID))
}

// Less is the order of the port lists.
func Less(a, b Port) bool { return byName(a, b) < 0 }

func natural(a, b string) int {
	x, y := numberRE.FindAllString(a, -1), numberRE.FindAllString(b, -1)
	if c := strings.Compare(numberRE.ReplaceAllString(a, "0"), numberRE.ReplaceAllString(b, "0")); c != 0 || len(x) != len(y) {
		return cmp.Or(c, cmp.Compare(len(x), len(y)))
	}
	for i := range x {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return cmp.Compare(m, n)
		}
	}
	return 0
}

// Port returns a present port of any device: the page of a firewall leads to
// its ports as well, though nothing is looked for on them (ports).
func (s *Service) Port(ctx context.Context, ws, port string) (Port, bool, error) {
	var p Port
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(r *sql.Rows) error { return r.Scan(&p.PortID, &p.Port, &p.DeviceID, &p.Device) },
			`SELECT p.id, p.display_name, d.id, d.display_name FROM ports p JOIN devices d ON d.workspace_id=p.workspace_id AND d.id=p.device_id
			WHERE p.workspace_id=? AND p.id=? AND p.state='present' AND d.lifecycle<>'retired'`, ws, port)
	})
	if err != nil || p.PortID == "" {
		return Port{}, false, err
	}
	p.Description = s.Source.PortAliases(ws)[port]
	return p, true, nil
}

// Last is where each MAC is plugged in, or was last since then. A port that
// turned out to lead to another switch is not where.
func (s *Service) Last(ctx context.Context, ws string, macs []string, since time.Time) (map[string]Port, error) {
	out := map[string]Port{}
	if len(macs) == 0 {
		return out, nil
	}
	ports, err := s.ports(ctx, ws)
	if err != nil {
		return nil, err
	}
	uplink, _ := s.uplinks(ws, time.Now())
	for _, mac := range macs {
		list, err := s.stays(ctx, ws, "mac=?", mac, ports)
		if err != nil {
			return nil, err
		}
		list = slices.DeleteFunc(list, func(x Stay) bool { return uplink[x.PortID] })
		if len(list) > 0 && !parse(list[0].To).Before(since) {
			out[mac] = list[0].Port
		}
	}
	return out, nil
}

// Here returns the devices on each port now, by port ID, the ones with an
// address first.
func (s *Service) Here(ctx context.Context, ws string) map[string][]Stay {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]Stay{}
	w := s.ws[ws]
	if w == nil {
		return out
	}
	type addr struct {
		ip   string
		last time.Time
	}
	ips := map[string]addr{}
	for k, c := range w.addresses {
		ip, mac, _ := strings.Cut(k, "|")
		if b, ok := ips[mac]; c.present && (!ok || c.last.After(b.last) || c.last.Equal(b.last) && ip < b.ip) {
			ips[mac] = addr{ip, c.last}
		}
	}
	for mac, c := range w.places {
		if c.present {
			out[c.port] = append(out[c.port], Stay{Port: Port{PortID: c.port, DeviceID: c.device}, MAC: mac, IP: ips[mac].ip,
				From: timefmt.Format(c.first), To: timefmt.Format(c.last), Current: true, PortMACs: c.macs})
		}
	}
	for _, l := range out {
		slices.SortFunc(l, func(a, b Stay) int {
			if (a.IP == "") != (b.IP == "") {
				if a.IP == "" {
					return 1
				}
				return -1
			}
			return cmp.Or(strings.Compare(a.IP, b.IP), strings.Compare(a.MAC, b.MAC))
		})
	}
	return out
}

// Move is a device that was plugged into another port.
type Move struct {
	At       string
	IP, MAC  string
	From, To Port
}

// Moves lists the devices that changed their port in [from, to], newest
// first. What hangs behind an AP or a small switch is left out: phones
// roam.
func (s *Service) Moves(ctx context.Context, ws string, from, to time.Time, limit int) ([]Move, error) {
	ports, err := s.ports(ctx, ws)
	if err != nil {
		return nil, err
	}
	var out []Move
	err = s.Store.Read(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(r *sql.Rows) error {
			var m Move
			var a, b string
			if err := r.Scan(&m.At, &m.MAC, &a, &b); err != nil {
				return err
			}
			var ok1, ok2 bool
			m.From, ok1 = ports[a]
			m.To, ok2 = ports[b]
			if ok1 && ok2 {
				out = append(out, m)
			}
			return nil
		}, `SELECT n.first_seen, n.mac, p.port_id, n.port_id FROM port_attachments n JOIN port_attachments p ON p.workspace_id=n.workspace_id AND p.mac=n.mac
				AND p.first_seen=(SELECT max(x.first_seen) FROM port_attachments x WHERE x.workspace_id=n.workspace_id AND x.mac=n.mac AND x.first_seen<n.first_seen)
			WHERE n.workspace_id=? AND n.last_seen>=? AND n.first_seen BETWEEN ? AND ? AND n.port_id<>p.port_id AND n.port_macs<=2 AND p.port_macs<=2
			ORDER BY n.first_seen DESC LIMIT ?`, ws, timefmt.Format(from), timefmt.Format(from), timefmt.Format(to), limit)
	})
	if err != nil {
		return nil, err
	}
	for i, m := range out {
		h, err := s.addresses(ctx, ws, "mac=?", m.MAC)
		if err != nil {
			return nil, err
		}
		at := parse(m.At)
		for _, x := range h {
			if !x.last.Before(at.Add(-slack)) && !x.first.After(at.Add(slack)) {
				out[i].IP = x.ip
				break
			}
		}
	}
	return out, nil
}
