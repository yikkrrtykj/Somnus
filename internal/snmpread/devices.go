package snmpread

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// What Somnus itself reads of a device: who it is, its ports, parts and
// neighbours, its MAC table and its ARP table. No scrape is stored of these.
// Each run of the program in use is seen here (Watch) and the other one asked
// the same right after it.
const (
	JobInventory = "inventory"
	JobFDB       = "fdb"
	JobARP       = "arp"
)

// DeviceEvery is Target.Every of these jobs: two reads that agree are
// enough, one that has everything to learn and one that has not.
const DeviceEvery = 150 * time.Second

const (
	// deviceRest is the least time between two reads of one job by the other
	// program: the seat lanes read every 15 seconds.
	deviceRest = 30 * time.Second
	// deviceTime bounds one read, and spread is how long it may rest
	// between its requests, as the program in use does.
	deviceTime = time.Minute
	spread     = 2500 * time.Millisecond
	// waitFor is how long a read that did not agree waits for the program in
	// use to ask the same again.
	waitFor = 15 * time.Minute
)

func deviceJob(job string) bool { return job == JobInventory || job == JobFDB || job == JobARP }

func jobOf(caps map[string]bool) string {
	switch {
	case caps[snmp.CapFDB]:
		return JobFDB
	case caps[snmp.CapARP]:
		return JobARP
	}
	return JobInventory
}

// JobsOf are the jobs of a device with these capabilities.
func JobsOf(caps map[string]bool) []string {
	jobs := []string{JobInventory}
	if caps[snmp.CapFDB] {
		jobs = append(jobs, JobFDB)
	}
	if caps[snmp.CapARP] {
		jobs = append(jobs, JobARP)
	}
	return jobs
}

// watched is a conversation of the program in use.
type watched struct {
	snmp.Device
	c       *Comparison
	of      question
	reports []seen
}

// question is what a device was asked with.
type question struct {
	to   netip.AddrPort
	cred snmp.Credentials
	lim  snmp.Limits
}

type seen struct {
	c    snmp.Collector
	caps map[string]bool
	ok   bool
	// parts: it has the temperatures and what else is read now and then.
	parts bool
	facts facts
}

// Watch lets the comparison see the runs of a conversation. It holds none of
// them up: the other program is asked once the conversation is closed.
func (c *Comparison) Watch(d snmp.Device, to netip.AddrPort, cred snmp.Credentials, lim snmp.Limits) snmp.Device {
	return &watched{Device: d, c: c, of: question{to, cred, lim}}
}

func (w *watched) Collect(ctx context.Context, c snmp.Collector, caps map[string]bool) snmp.Report {
	r := w.Device.Collect(ctx, c, caps)
	if (ctx.Err() == nil || r.SystemOK) && w.c.has(jobOf(caps), w.of.to) {
		s := seen{c: c, caps: caps, ok: r.SystemOK, parts: r.Hardware != nil}
		if s.ok {
			s.facts = factsOf(r)
		}
		w.reports = append(w.reports, s)
	}
	return r
}

func (w *watched) Close() error {
	err := w.Device.Close()
	for _, s := range w.reports {
		w.c.saw(w.of, s)
	}
	w.reports = nil
	return err
}

func (c *Comparison) has(job string, to netip.AddrPort) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx.Err() == nil && c.targets[targetKey{job, to.Addr().Unmap().String()}] != nil
}

// Wanted are the jobs of devices that a verdict waits for and that could be
// read now: the program in use would come to them within minutes only. Each is
// named once in deviceRest.
func (c *Comparison) Wanted() []Target {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Target
	now := c.now()
	if c.ctx.Err() != nil {
		return nil
	}
	for k, f := range c.targets {
		if deviceJob(k.job) && !now.Before(f.due) && now.Sub(f.hurried) >= c.span(deviceRest) && !c.asking[k.address] && (f.pending != nil || f.state() == Waiting) {
			f.hurried = now
			out = append(out, f.t)
		}
	}
	return out
}

// signature tells the questions of one job apart.
func (s seen) signature() string {
	return fmt.Sprint(s.caps, s.c.Seats, s.c.VLANs, s.c.APs, s.c.APVLANs, s.c.ARPVLANs, s.c.Serial)
}

// asked is a read of the other program that did not agree with the run
// before it, and waits for the next one.
type asked struct {
	signature string
	at        time.Time
	read      facts
	wrong     []fact
	before    facts
	values    int
}

// saw is a run of the program in use that ended.
func (c *Comparison) saw(q question, s seen) {
	c.mu.Lock()
	defer c.mu.Unlock()
	address := q.to.Addr().Unmap().String()
	f := c.targets[targetKey{jobOf(s.caps), address}]
	if f == nil || c.ctx.Err() != nil {
		return
	}
	now := c.now()
	if p := f.pending; p != nil {
		switch {
		case p.signature == s.signature() && s.ok:
			f.pending = nil
			f.agreed(p.values, stillWrong(p, s.facts))
			if len(f.strikes) > 0 {
				f.due = now // and soon once more
			}
		case now.Sub(p.at) > c.span(waitFor):
			f.pending = nil
		}
	}
	if f.pending != nil || c.asking[address] || now.Before(f.due) {
		return
	}
	c.asking[address] = true
	f.due = now.Add(c.span(deviceRest))
	if c.memos[address] == nil {
		c.memos[address] = &snmp.Memo{}
	}
	memo := c.memos[address]
	c.wg.Go(func() {
		r := c.askDevice(q, s, memo)
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.asking, address)
		if c.ctx.Err() == nil && c.targets[targetKey{f.t.Job, address}] == f {
			f.answered(s, r, now)
		}
	})
}

// askDevice has the other program read what the one in use did, at the same
// pace, with a memory of its own.
func (c *Comparison) askDevice(q question, s seen, memo *snmp.Memo) snmp.Report {
	ctx, cancel := context.WithTimeout(c.ctx, deviceTime)
	defer cancel()
	d, err := c.dial(ctx, q.to, q.cred, q.lim)
	if err != nil {
		return snmp.Report{Error: snmp.Category(err)}
	}
	defer func() { _ = d.Close() }()
	if jobOf(s.caps) == JobInventory {
		d.Space(spread)
	}
	ask := s.c
	ask.Memo = memo
	// The parts are read now and then, each program at a time of its own.
	ask.Hardware, ask.HardwareNow = false, s.parts
	return d.Collect(ctx, ask, s.caps)
}

// answered takes the read r of the other program after the run s. Under
// Comparison.mu.
func (f *follower) answered(s seen, r snmp.Report, at time.Time) {
	switch {
	case r.SystemOK && s.ok:
		p := &asked{signature: s.signature(), at: at, read: factsOf(r), before: s.facts}
		if p.values, p.wrong = p.read.against(p.before); len(p.wrong) == 0 {
			f.agreed(p.values, nil)
			return
		}
		f.pending = p
	case r.SystemOK:
		f.silent, f.misses = 0, 0
		f.alone++
	case s.ok:
		f.missed++
		f.misses++
		f.silent, f.alone, f.why = 0, 0, whyOf(r.Error)
	default:
		f.silent++
		f.alone, f.misses, f.strikes, f.last = 0, 0, map[string]int{}, nil
	}
}

func whyOf(category string) string {
	switch category {
	case snmp.ErrTimeout, snmp.ErrCanceled:
		return "timeout"
	case snmp.ErrTransport:
		return "unavailable"
	}
	return "refused"
}

// agreed counts one read and what did not fit in it.
func (f *follower) agreed(values int, wrong map[string]Difference) {
	strikes := map[string]int{}
	for k := range wrong {
		strikes[k] = f.strikes[k] + 1
	}
	f.reads++
	f.values += values
	f.odd += len(wrong)
	f.strikes, f.last, f.misses, f.silent, f.alone = strikes, wrong, 0, 0, 0
}

// fact names one value of a report: a column of one of its lists, and the
// row there.
type fact struct{ metric, row string }

func (f fact) group() string { g, _, _ := strings.Cut(f.metric, "."); return g }

// facts are the values of a report, and how the read of each part ended.
type facts struct {
	of     map[fact]any // string, bool or float64
	status map[string]string
}

// groups are the lists of a report and the section each was read in.
var groups = map[string]string{
	"interfaces": snmp.CapIfMIB, "entities": snmp.CapEntity, "entity_aliases": snmp.CapEntity, "stack": snmp.CapStackWise, "optics": snmp.CapOptics,
	"lldp": snmp.CapLLDP, "local_chassis": snmp.CapLLDP, "cdp": snmp.CapCDP, "fdb": snmp.CapFDB, "arp": snmp.CapARP, "wan": snmp.CapWAN,
}

// failedStatus: what such a section holds is no statement about the device.
func failedStatus(s string) bool { return s == snmp.SectionTimeout || s == snmp.SectionError }

func factsOf(r snmp.Report) facts {
	x := facts{of: map[fact]any{}, status: map[string]string{}}
	for name, s := range r.Sections {
		x.status[name] = s.Status
		x.of[fact{"sections", name}] = s.Status
	}
	sys := r.System
	for name, v := range map[string]any{"name": sys.SysName, "descr": sys.SysDescr, "object_id": sys.SysObjectID, "serial": sys.Serial, "model": r.Model, "if_number": float64(sys.IfNumber)} {
		x.of[fact{"system." + name, ""}] = v
	}
	x.of[fact{"system.started", ""}] = float64(r.UptimeAt().UnixMilli())/1000 - float64(sys.UptimeTicks)/100
	addRows(x, "interfaces", r.Interfaces, "if_index")
	addRows(x, "entities", r.Entities, "index")
	addRows(x, "entity_aliases", r.EntityAliases, "physical")
	addRows(x, "stack", r.Stack, "ent_physical_index")
	if r.StackRing != 0 {
		x.of[fact{"stack.ring", ""}] = float64(r.StackRing)
	}
	addRows(x, "optics", r.Optics, "ent_physical_index")
	addRows(x, "lldp", r.LLDP, "local_port_num", "chassis_id", "port_id")
	addRows(x, "local_chassis", []snmp.LLDPChassis{r.LocalChassis})
	addRows(x, "cdp", r.CDP, "local_if_index", "device_id", "device_port")
	for _, e := range r.FDB { // these two may be long
		x.add("fdb.port", e.MAC+" "+strconv.Itoa(e.FDBID), float64(e.IfIndex))
	}
	for _, e := range r.ARP {
		x.add("arp.mac", e.IP+" "+strconv.Itoa(e.IfIndex), e.MAC)
	}
	if w := r.WAN; w != nil {
		addRows(x, "wan", w.Addresses, "address")
		addRows(x, "wan", w.Routes, "next_hop", "table")
	}
	if h := r.Hardware; h != nil {
		addRows(x, "temperatures", h.Temperatures, "name")
		addRows(x, "fans", h.Fans, "name")
		addRows(x, "supplies", h.Supplies, "name")
		addRows(x, "poe", h.PoE, "member")
		addRows(x, "poe_ports", h.Ports, "member", "number")
	}
	return x
}

// add puts a value there; the second one of the same name is "#2".
func (x facts) add(metric, row string, v any) {
	k := fact{metric, row}
	for n := 2; x.of[k] != nil; n++ {
		k.row = row + " #" + strconv.Itoa(n)
	}
	x.of[k] = v
}

// addRows adds the columns of a list by the names they have in a report.
func addRows[T any](x facts, group string, list []T, keys ...string) {
	raw, err := json.Marshal(list)
	if err != nil {
		return
	}
	var rows []map[string]any
	if json.Unmarshal(raw, &rows) != nil {
		return
	}
	for _, row := range rows {
		name := make([]string, 0, len(keys))
		for _, k := range keys {
			if v := row[k]; v != nil {
				name = append(name, fmt.Sprint(shown(v)))
			}
		}
		// The keys too: a row there is only for its keys is there all the same.
		for column, v := range row {
			if v != nil {
				x.add(group+"."+column, strings.Join(name, " "), v)
			}
		}
	}
}

// room is how far a reading may move from one read to the next.
var room = map[string]float64{
	"system.started": 5, "optics.dbm": 1, "temperatures.celsius": 3, "poe.used": 15, "poe_ports.milliwatts": 5000,
}

// against counts the values of the two and lists those that do not fit. A
// part of the device that either could not read counts as that, not value by
// value; the parts read now and then only when both have them.
func (x facts) against(o facts) (n int, wrong []fact) {
	some := func(y facts, group string) bool {
		for k := range y.of {
			if k.group() == group {
				return true
			}
		}
		return false
	}
	skip := map[string]bool{}
	for _, g := range []string{"temperatures", "fans", "supplies", "poe", "poe_ports"} {
		skip[g] = some(x, g) != some(o, g)
	}
	for g, section := range groups {
		skip[g] = failedStatus(x.status[section]) || failedStatus(o.status[section])
	}
	for k, v := range x.of {
		if skip[k.group()] {
			continue
		}
		n++
		w, have := o.of[k]
		if !have || !near(k, v, w, w) {
			wrong = append(wrong, k)
		}
	}
	for k := range o.of {
		if _, have := x.of[k]; !have && !skip[k.group()] {
			n++
			wrong = append(wrong, k)
		}
	}
	return n, wrong
}

func near(k fact, v, b, a any) bool {
	x, ok := v.(float64)
	low, ok1 := b.(float64)
	high, ok2 := a.(float64)
	if r, moves := room[k.metric]; moves && ok && ok1 && ok2 {
		return x >= math.Min(low, high)-r && x <= math.Max(low, high)+r
	}
	return reflect.DeepEqual(v, b) || reflect.DeepEqual(v, a)
}

// stillWrong is what of a read fits neither the run before nor the one after
// it: what came, went or changed in between fits one of them.
func stillWrong(p *asked, after facts) map[string]Difference {
	_, list := p.read.against(after)
	again := make(map[fact]bool, len(list))
	for _, k := range list {
		again[k] = true
	}
	out := map[string]Difference{}
	for _, k := range p.wrong {
		if !again[k] {
			continue
		}
		v, have := p.read.of[k]
		b, hadBefore := p.before.of[k]
		a, hasAfter := after.of[k]
		if have && hadBefore && hasAfter && near(k, v, b, a) {
			continue
		}
		d := Difference{Metric: k.metric, Port: k.row, Stored: []any{}}
		if hadBefore {
			d.Stored = append(d.Stored, shownIn(k, b))
		}
		if hasAfter {
			d.Stored = append(d.Stored, shownIn(k, a))
		}
		if have {
			d.Read = shownIn(k, v)
		}
		out[k.metric+"\x00"+k.row] = d
	}
	return out
}

func shown(v any) any {
	if f, ok := v.(float64); ok && f == math.Trunc(f) {
		return int64(f)
	}
	return v
}

func shownIn(k fact, v any) any {
	if f, ok := v.(float64); ok && k.metric == "system.started" {
		return time.UnixMilli(int64(f * 1000)).Local().Format(time.DateTime)
	}
	return shown(v)
}
