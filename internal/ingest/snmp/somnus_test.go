package snmp

import (
	"context"
	"encoding/json"
	"fmt"
	mapsof "maps"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

// This program and somnus-snmp have the same device before them, in turn, and
// have to ask it the same requests in the same order and to come to the same
// report. These tests are left out without the program (snmptest.SomnusEnv).

func TestMain(m *testing.M) {
	code := m.Run()
	snmptest.StopSomnus()
	os.Exit(code)
}

func somnusProgram(t testing.TB) *Somnus {
	t.Helper()
	at, err := snmptest.Somnus()
	if err != nil {
		t.Fatal(err)
	}
	if at == "" {
		t.Skip(snmptest.SomnusEnv + " is not set")
	}
	return NewSomnus(at)
}

type tbl = map[string]snmptest.Value

// step is one run against the device as change left it.
type step struct {
	change func(*snmptest.Agent)
	c      Collector // without Memo
	caps   []string
	lim    func(*Limits)
	// also asks for what is not part of a run.
	also []int
	late bool // the model, on its own after the run
}

type sight struct {
	reports  []string
	requests [][]string
}

func asked(p *gosnmp.SnmpPacket) string {
	var b strings.Builder
	_, vlan, _ := strings.Cut(p.Community, "@")
	fmt.Fprintf(&b, "%s@%s", p.PDUType, vlan)
	if p.PDUType == gosnmp.GetBulkRequest {
		fmt.Fprintf(&b, " x%d", p.MaxRepetitions)
	}
	for _, v := range p.Variables {
		b.WriteString(" " + strings.TrimPrefix(v.Name, "."))
	}
	return b.String()
}

// told is a report without its times and bytes.
func told(r Report) string {
	r.Started, r.Finished, r.SystemAt, r.ifChange = time.Time{}, time.Time{}, time.Time{}, 0
	r.Usage = Usage{Requests: r.Usage.Requests}
	if r.Hardware != nil {
		h := *r.Hardware
		h.At = time.Time{}
		r.Hardware = &h
	}
	raw, err := json.MarshalIndent(struct {
		Report
		StackRing int
		Optics    []OpticReading
		Hardware  *Hardware
		Model     string
	}{r, r.StackRing, r.Optics, r.Hardware, r.Model}, "", " ")
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

func look(t testing.TB, dial Dialer, table tbl, setup func(*snmptest.Agent), steps []step) sight {
	t.Helper()
	var s sight
	a, err := snmptest.Listen("127.0.0.1:0", testCommunity, table)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if setup != nil {
		setup(a)
	}
	var mu sync.Mutex
	var log []string
	altered := a.Look
	a.Look = func(req, resp *gosnmp.SnmpPacket) *gosnmp.SnmpPacket {
		mu.Lock()
		log = append(log, asked(req))
		mu.Unlock()
		if altered != nil {
			return altered(req, resp)
		}
		return resp
	}
	var memo Memo
	for _, st := range steps {
		if st.change != nil {
			st.change(a)
		}
		lim := DefaultLimits()
		lim.RequestTimeout = 400 * time.Millisecond
		if st.lim != nil {
			st.lim(&lim)
		}
		d, err := dial(context.Background(), netip.MustParseAddrPort(a.Addr().String()), Credentials{Version: "2c", Community: testCommunity}, lim)
		if err != nil {
			t.Fatal(err)
		}
		c := st.c
		c.Memo = &memo
		r := d.Collect(context.Background(), c, capSet(st.caps...))
		if st.late {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			r.Model += " late: " + d.LateModel(ctx, &memo, r)
			cancel()
		}
		text := told(r)
		if st.also != nil {
			// Each of these is a session of its own, as the engine has it.
			_ = d.Close()
			if d, err = dial(context.Background(), netip.MustParseAddrPort(a.Addr().String()), Credentials{Version: "2c", Community: testCommunity}, lim); err != nil {
				t.Fatal(err)
			}
			id, e1 := d.Identity(context.Background())
			states, e2 := d.PortStates(context.Background())
			errs, e3 := d.PortErrors(context.Background(), st.also)
			text += fmt.Sprint("\nalso: ", id, Category(e1), states, Category(e2), errs, Category(e3), d.OperStatus(context.Background(), st.also), d.Links(context.Background(), st.also))
		}
		_ = d.Close()
		s.reports = append(s.reports, text)
		mu.Lock()
		s.requests = append(s.requests, log)
		log = nil
		mu.Unlock()
	}
	return s
}

// firstDifference shows where two texts part.
func firstDifference(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range max(len(x), len(y)) {
		at := func(l []string) string {
			if i < len(l) {
				return l[i]
			}
			return "(end)"
		}
		if at(x) != at(y) {
			return fmt.Sprintf("line %d\n  here:   %s\n  somnus: %s\n  after %s", i, at(x), at(y), strings.Join(x[max(0, i-6):min(i, len(x))], " "))
		}
	}
	return "none"
}

// same runs the steps with both programs. ways: also the requests are the
// same.
func same(t testing.TB, p *Somnus, table func() tbl, setup func(*snmptest.Agent), steps []step, ways bool) (here sight) {
	t.Helper()
	here = look(t, DialOwn, table(), setup, steps)
	there := look(t, p.Dial, table(), setup, steps)
	for i := range steps {
		if ways && !reflect.DeepEqual(here.requests[i], there.requests[i]) {
			t.Fatalf("read %d: other requests: %s", i, firstDifference(strings.Join(here.requests[i], "\n"), strings.Join(there.requests[i], "\n")))
		}
		if here.reports[i] != there.reports[i] {
			t.Fatalf("read %d: another report: %s", i, firstDifference(here.reports[i], there.reports[i]))
		}
	}
	return here
}

func times(n int, s step) []step { return slices.Repeat([]step{s}, n) }

func fixtures(t testing.TB) map[string]func() tbl {
	files, _ := filepath.Glob(filepath.Join("..", "..", "..", "fixtures", "v2", "b1-snmp", "*.snmprec"))
	if len(files) < 3 {
		t.Fatalf("fixtures: %v", files)
	}
	out := map[string]func() tbl{}
	for _, f := range files {
		out[strings.TrimSuffix(filepath.Base(f), ".snmprec")] = func() tbl { return fixture(t, filepath.Base(f)) }
	}
	return out
}

var allParts = append(slices.Clone(everyCap), CapWAN)

func TestSomnusRecordedSwitches(t *testing.T) {
	p := somnusProgram(t)
	c := Collector{MaxFDBRows: 1000, MaxNeighbors: 100, Hardware: true, Serial: true}
	for name, table := range fixtures(t) {
		t.Run(name, func(t *testing.T) {
			same(t, p, table, nil, append(times(4, step{c: c, caps: allParts, also: []int{1, 10101, 10102, 77}, late: true}),
				step{c: Collector{HardwareNow: true}, caps: []string{CapIfMIB, CapEntity}}), true)
			// Without a memory, and with one part at a time.
			for _, part := range allParts {
				same(t, p, table, nil, times(2, step{c: c, caps: []string{part}}), true)
			}
			for mode := snmptest.Loop; mode <= snmptest.Columnwise; mode++ {
				same(t, p, table, func(a *snmptest.Agent) { a.TooBigLimit = 5 }, []step{{c: c, caps: allParts},
					{change: func(a *snmptest.Agent) { a.SetMode(mode) }, c: c, caps: allParts, lim: func(l *Limits) { l.MaxResponseBytes = 200 << 10; l.RequestTimeout = 100 * time.Millisecond }},
					{c: c, caps: allParts, lim: func(l *Limits) { l.MaxResponseBytes = 200 << 10; l.RequestTimeout = 100 * time.Millisecond }},
					{change: func(a *snmptest.Agent) { a.SetMode(snmptest.Normal) }, c: c, caps: allParts}}, true)
			}
			for what, lim := range map[string]func(*Limits){"rows": func(l *Limits) { l.MaxRowsPerWalk = 5 }, "steps": func(l *Limits) { l.MaxStepsPerWalk, l.MaxRepetitions = 1, 5 },
				"requests": func(l *Limits) { l.MaxRequests = 9 }, "objects": func(l *Limits) { l.MaxOIDsPerGet = 7 }, "neighbours": nil} {
				few := c
				if lim == nil {
					few.MaxNeighbors, few.MaxFDBRows, few.MaxARPRows = 1, 2, 1
				}
				t.Run(what, func(t *testing.T) { same(t, p, table, nil, times(3, step{c: few, caps: allParts, lim: lim}), true) })
			}
		})
	}
}

// What the memory of a switch is about: parts change, boots, another box,
// tables that grow, an agent that answers less than it did.
func TestSomnusSwitchesThatChange(t *testing.T) {
	p := somnusProgram(t)
	c := Collector{MaxFDBRows: 1000, MaxNeighbors: 100, Hardware: true}
	stack := func() tbl {
		x := fixture(t, "synthetic-cisco-stack.snmprec")
		addSensors(x, 60)
		addParts(x, 48)
		return x
	}
	edit := func(f func(tbl)) func(*snmptest.Agent) {
		return func(a *snmptest.Agent) { x := stack(); f(x); a.SetTable(x) }
	}
	read := step{c: c, caps: allParts}
	now := step{c: Collector{HardwareNow: true, MaxNeighbors: 100}, caps: allParts}
	then := func(f func(tbl)) []step { return []step{{change: edit(f), c: now.c, caps: now.caps}, read, now} }
	const sensor, ent = "1.3.6.1.4.1.9.9.91.1.1.1.1.", "1.3.6.1.2.1.47.1.1.1.1."
	for name, steps := range map[string][]step{
		"nothing":                    {now, now},
		"entLastChangeTime":          then(func(x tbl) { x["1.3.6.1.2.1.47.1.4.1.0"] = ticksV(987654) }),
		"chassis serial":             then(func(x tbl) { x[ent+"11.1001"] = strV("SWAPPED1") }),
		"interface count":            then(func(x tbl) { x["1.3.6.1.2.1.2.1.0"] = intV(4321) }),
		"boot":                       then(func(x tbl) { x["1.3.6.1.2.1.1.3.0"] = ticksV(100) }),
		"name":                       then(func(x tbl) { x["1.3.6.1.2.1.1.5.0"] = strV("other") }),
		"optical power":              then(func(x tbl) { x[sensor+"4.5001"] = intV(-140) }),
		"optical power out of range": then(func(x tbl) { x[sensor+"4.5001"] = intV(-140000) }),
		"a sensor that went away":    then(func(x tbl) { delete(x, sensor+"1.5001"); delete(x, sensor+"4.5001") }),
		"a sensor without its scale": then(func(x tbl) { x["1.3.6.1.2.1.47.1.4.1.0"] = ticksV(5); delete(x, sensor+"2.5001") }),
		"a sensor without a name":    then(func(x tbl) { x["1.3.6.1.2.1.47.1.4.1.0"] = ticksV(5); delete(x, ent+"7.5001"); delete(x, ent+"4.5001") }),
		"no ENTITY-MIB":              then(func(x tbl) { drop(x, "1.3.6.1.2.1.47.") }),
		"no entLastChangeTime":       then(func(x tbl) { delete(x, "1.3.6.1.2.1.47.1.4.1.0") }),
		"no BRIDGE-MIB":              then(func(x tbl) { drop(x, "1.3.6.1.2.1.17.") }),
		"no Q-BRIDGE":                then(func(x tbl) { drop(x, "1.3.6.1.2.1.17.7.") }),
		"no neighbours":              then(func(x tbl) { drop(x, "1.0.8802.1.1.2.1.4."); drop(x, "1.3.6.1.4.1.9.9.23.1.2.") }),
		"no LLDP, no CDP":            then(func(x tbl) { drop(x, "1.0.8802."); drop(x, "1.3.6.1.4.1.9.9.23.") }),
		"a supply gone": then(func(x tbl) {
			delete(x, "1.3.6.1.4.1.9.9.13.1.5.1.3.1058")
			delete(x, "1.3.6.1.4.1.9.9.13.1.5.1.2.1058")
		}),
		"a PoE member gone": then(func(x tbl) { drop(x, "1.3.6.1.2.1.105.1.3.") }),
		"PoE without watts": then(func(x tbl) { x["1.3.6.1.2.1.1.3.0"] = ticksV(100); drop(x, "1.3.6.1.4.1.9.9.402.") }),
		"no parts": then(func(x tbl) {
			x["1.3.6.1.2.1.1.3.0"] = ticksV(100)
			drop(x, "1.3.6.1.4.1.9.9.13.")
			drop(x, "1.3.6.1.2.1.105.")
		}),
		"a port was named": then(func(x tbl) { x["1.3.6.1.2.1.31.1.1.1.18.10102"] = strV(" team 1-2\x00 ") }),
		"a port took another's place": then(func(x tbl) {
			drop(x, "1.3.6.1.2.1.2.2.1.", ".10103")
			drop(x, "1.3.6.1.2.1.31.1.1.1.", ".10103")
			addInterface(x, 200, "Vlan200")
		}),
		"a port with no name": then(func(x tbl) {
			delete(x, "1.3.6.1.2.1.31.1.1.1.1.10103")
			delete(x, "1.3.6.1.2.1.2.2.1.2.10103")
			x["1.3.6.1.2.1.31.1.5.0"] = ticksV(77)
		}),
		"a port with a very long name": then(func(x tbl) {
			x["1.3.6.1.2.1.31.1.1.1.1.10103"] = strV(strings.Repeat("x", 129))
			x["1.3.6.1.2.1.31.1.5.0"] = ticksV(77)
		}),
		"a device on a port not in it": then(func(x tbl) {
			x["1.3.6.1.2.1.17.7.1.2.2.1.2.30.2.0.0.0.0.9"], x["1.3.6.1.2.1.17.7.1.2.2.1.3.30.2.0.0.0.0.9"] = intV(77), intV(3)
		}),
		"200 more interfaces and MACs": then(func(x tbl) { grow(x, 200) }),
		"other words in every text":    then(func(x tbl) { words(x) }),
		"stack without ring, bad member": then(func(x tbl) {
			x["1.3.6.1.4.1.9.9.500.1.1.3.0"] = intV(7)
			x["1.3.6.1.4.1.9.9.500.1.2.1.1.1.1001"] = intV(99)
		}),
	} {
		t.Run(name, func(t *testing.T) {
			same(t, p, stack, nil, append([]step{read, read}, steps...), true)
		})
	}
	t.Run("the standard sensor MIB", func(t *testing.T) {
		same(t, p, func() tbl {
			x := stack()
			for k, v := range mapsof.Clone(x) {
				if tail, ok := strings.CutPrefix(k, sensor); ok {
					delete(x, k)
					x["1.3.6.1.2.1.99.1.1.1."+tail] = v
				}
			}
			return x
		}, nil, times(3, read), true)
	})
}

func drop(x tbl, prefix string, suffix ...string) {
	for k := range x {
		if strings.HasPrefix(k, prefix) && (len(suffix) == 0 || strings.HasSuffix(k, suffix[0])) {
			delete(x, k)
		}
	}
}

func grow(x tbl, n int) {
	for i := range n {
		addInterface(x, 30000+i, fmt.Sprintf("Gi3/0/%d", i))
		mac := fmt.Sprintf(".30.2.0.0.1.%d.%d", i/256, i%256)
		x["1.3.6.1.2.1.17.7.1.2.2.1.2"+mac], x["1.3.6.1.2.1.17.7.1.2.2.1.3"+mac] = intV(1), intV(3+i%2)
	}
}

func words(x tbl) {
	for k, v := range x {
		if b, ok := v.Value.([]byte); ok && len(b) != 6 && len(b) != 4 {
			x[k] = strV("\x01 核心\"\\\xff\xfe\u00a0 " + string(b) + "\t\u2028")
		}
	}
}

// A stage switch is read VLAN by VLAN, and asked for the access points.
func TestSomnusByVLAN(t *testing.T) {
	p := somnusProgram(t)
	const ios = "1.3.6.1.4.1.9.1.1208"
	bare := func() tbl {
		return tbl{"1.3.6.1.2.1.1.1.0": strV("switch"), "1.3.6.1.2.1.1.2.0": {Type: gosnmp.ObjectIdentifier, Value: "." + ios}, "1.3.6.1.2.1.1.3.0": ticksV(90000), "1.3.6.1.2.1.1.5.0": strV("sw"), "1.3.6.1.2.1.2.1.0": intV(3)}
	}
	vlan := func(status int, rows ...[3]int) tbl {
		x := tbl{}
		for _, r := range rows {
			x[fmt.Sprintf("1.3.6.1.2.1.17.4.3.1.2.2.0.0.0.0.%d", r[0])] = intV(r[1])
			if status != 0 {
				x[fmt.Sprintf("1.3.6.1.2.1.17.4.3.1.3.2.0.0.0.0.%d", r[0])] = intV(status)
			}
			if r[2] != 0 {
				x[fmt.Sprintf("1.3.6.1.2.1.17.1.4.1.2.%d", r[1])] = intV(r[2])
			}
		}
		return x
	}
	set := func(n int, x tbl) func(*snmptest.Agent) { return func(a *snmptest.Agent) { a.SetVLAN(n, x) } }
	quick := func(l *Limits) { l.RequestTimeout, l.Retries = 60*time.Millisecond, 0 }
	c := Collector{Seats: []int{10101, 10102}, VLANs: []int{100, 101}, APs: []string{"02:00:00:00:00:21", "no mac", "02:00:00:00:00:22", "02:00:00:00:00:23", "02:00:00:00:00:01"}, APVLANs: []int{1, 60, 61}}
	read := step{c: c, caps: []string{CapFDB}, lim: quick}
	after := func(f func(*snmptest.Agent)) step { s := read; s.change = f; return s }
	seatsOnly := read
	seatsOnly.c.APs = nil
	person, access := [3]int{1, 1, 10101}, [3]int{0x21, 5, 10105}
	for name, x := range map[string]struct {
		setup func(*snmptest.Agent)
		steps []step
	}{
		"one VLAN, one that is not there": {set(100, vlan(3, person, [3]int{2, 2, 10102}, [3]int{9, 40, 0})),
			append(times(5, read), after(set(100, vlan(3, person, [3]int{3, 7, 10102}))), after(set(100, tbl{"1.3.6.1.2.1.17.1.4.1.2.1": intV(10101)})), after(set(100, nil)), read, read, read, read, after(set(100, vlan(3, person))), read)},
		"no VLAN answers": {nil, times(5, read)},
		"access points": {func(a *snmptest.Agent) {
			a.SetVLAN(100, vlan(3, person))
			a.SetVLAN(60, vlan(3, access, [3]int{0x22, 9, 10109}, [3]int{0x30, 9, 10109}))
		}, append(times(3, read), after(set(60, nil)), seatsOnly, read, read)},
		"the switch names the VLANs": {func(a *snmptest.Agent) {
			x := bare()
			x["1.3.6.1.4.1.9.9.68.1.2.2.1.2.10101"], x["1.3.6.1.4.1.9.9.68.1.2.2.1.2.10102"] = intV(30), intV(30)
			a.SetTable(x)
			a.SetVLAN(30, vlan(0, person))
			a.SetVLAN(100, vlan(3, [3]int{8, 3, 10103}))
		}, []step{seatsOnly, seatsOnly, {change: set(30, tbl{"1.3.6.1.2.1.17.1.4.1.2.1": intV(10101)}), c: seatsOnly.c, caps: seatsOnly.caps, lim: quick},
			after(set(30, vlan(5, person))), after(set(30, vlan(4, person)))}},
		"only one seat has a VLAN": {func(a *snmptest.Agent) {
			x := bare()
			x["1.3.6.1.4.1.9.9.68.1.2.2.1.2.10102"] = intV(4095)
			a.SetTable(x)
			a.SetVLAN(100, vlan(3, person))
		}, times(3, read)},
		"a table without a VLAN too": {func(a *snmptest.Agent) {
			x := bare()
			x["1.3.6.1.2.1.17.1.2.0"] = intV(4)
			mapsof.Copy(x, vlan(3, [3]int{7, 4, 10103}))
			a.SetTable(x)
			a.SetVLAN(100, vlan(3, person))
		}, times(3, read)},
		"Q-BRIDGE places a seat": {func(a *snmptest.Agent) {
			x := bare()
			x["1.3.6.1.2.1.17.1.2.0"], x["1.3.6.1.2.1.17.1.4.1.2.1"] = intV(4), intV(10101)
			x["1.3.6.1.2.1.17.7.1.2.2.1.2.100.2.0.0.0.0.7"], x["1.3.6.1.2.1.17.7.1.2.2.1.3.100.2.0.0.0.0.7"] = intV(1), intV(3)
			a.SetTable(x)
			a.SetVLAN(100, vlan(3, person))
		}, times(3, read)},
		"another make": {func(a *snmptest.Agent) {
			x := bare()
			x["1.3.6.1.2.1.1.2.0"] = snmptest.Value{Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.41112.1.6"}
			a.SetTable(x)
			a.SetVLAN(60, vlan(3, access))
		}, times(2, read)},
	} {
		t.Run(name, func(t *testing.T) { t.Parallel(); same(t, p, bare, x.setup, x.steps, true) })
	}
}

// ARP tables of both kinds, whole and by VLAN, and what an uplink is known by.
func TestSomnusAddresses(t *testing.T) {
	p := somnusProgram(t)
	const phys, media = "1.3.6.1.2.1.4.35.1.", "1.3.6.1.2.1.4.22.1."
	mac := func(b ...byte) snmptest.Value { return snmptest.Value{Type: gosnmp.OctetString, Value: b} }
	core := func(old bool, v6 bool) func() tbl {
		return func() tbl {
			x := bigTable()
			for i, n := range []string{"Vlan100", "Vl101", "Vlan-interface102"} {
				addInterface(x, 100+i, n)
			}
			add := func(i, a, b int, m snmptest.Value, kind int) {
				k, base := fmt.Sprintf("%d.1.4.10.%d.0.%d", i, a, b), phys
				cols := []string{"4.", "6."}
				if old {
					k, base, cols = fmt.Sprintf("%d.10.%d.0.%d", i, a, b), media, []string{"2.", "4."}
				}
				x[base+cols[0]+k] = m
				if kind > 0 {
					x[base+cols[1]+k] = intV(kind)
				}
			}
			for n := range 90 {
				add(100+n%3, n%3, n+1, mac(2, 0, 0, 0, byte(n%3), byte(n)), 3+n%2)
			}
			add(100, 0, 201, mac(2, 0, 0, 0, 9, 1), 2)
			add(100, 0, 202, mac(255, 255, 255, 255, 255, 255), 3)
			add(100, 0, 203, mac(0, 0, 0, 0, 0, 0), 3)
			add(100, 0, 204, mac(1, 0, 94, 0, 0, 1), 3)
			add(100, 0, 205, mac(2, 0, 0), 3)
			add(100, 0, 206, intV(1), 3)
			add(100, 0, 207, mac(2, 0, 0, 0, 9, 7), 0)
			if v6 {
				x[phys+"4.100.2.16.32.1.13.184.0.0.0.0.0.0.0.0.0.0.0.1"], x[phys+"6.100.2.16.32.1.13.184.0.0.0.0.0.0.0.0.0.0.0.1"] = mac(2, 0, 0, 0, 0, 1), intV(3)
			}
			x[phys+"4.100.1.4.224.0.0.5"], x[phys+"4.100.1.4.10.1"], x[phys+"4.100.1"] = mac(2, 0, 0, 0, 0, 9), mac(2, 0, 0, 0, 0, 9), mac(2, 0, 0, 0, 0, 9)
			if old {
				drop(x, phys+"4.100.1")
			}
			return x
		}
	}
	whole := step{caps: []string{CapIfMIB, CapARP}}
	by := func(v ...int) step { return step{c: Collector{ARPVLANs: v}, caps: []string{CapARP}} }
	for name, table := range map[string]func() tbl{"ipNetToPhysical": core(false, true), "ipNetToMedia": core(true, false), "ipNetToMedia, IPv6 in the other": core(true, true)} {
		t.Run(name, func(t *testing.T) {
			same(t, p, table, nil, []step{by(100), whole, by(100), by(101, 100), by(100, 999), whole, {change: func(a *snmptest.Agent) { x := table(); drop(x, phys); drop(x, media); a.SetTable(x) }, c: Collector{ARPVLANs: []int{100}}, caps: whole.caps}, whole}, true)
			few := whole
			few.c.MaxARPRows = 7
			same(t, p, table, nil, times(3, few), true)
		})
	}
	ip := func(s string) snmptest.Value { return snmptest.Value{Type: gosnmp.IPAddress, Value: s} }
	const addr, cidr, old = "1.3.6.1.2.1.4.20.1.", "1.3.6.1.2.1.4.24.4.1.", "1.3.6.1.2.1.4.21.1."
	for name, f := range map[string]func(tbl){
		"two uplinks": func(x tbl) {
			for i, h := range []string{"203.0.113.1", "198.51.100.1"} {
				x[cidr+"4.0.0.0.0.0.0.0.0.0."+h], x[cidr+"5.0.0.0.0.0.0.0.0.0."+h] = ip(h), intV(i+1)
			}
			x[cidr+"4.10.0.0.0.255.0.0.0.0.10.0.0.1"] = ip("10.0.0.1")
		},
		"a hop that is none":        func(x tbl) { x[cidr+"4.0.0.0.0.0.0.0.0.0.1.2.3.4"] = intV(5) },
		"the old table":             func(x tbl) { x[old+"7.0.0.0.0"], x[old+"2.0.0.0.0"] = ip("203.0.113.9"), intV(2) },
		"the old table, no hop":     func(x tbl) { x[old+"7.0.0.0.0"] = strV("none") },
		"the old table, no port":    func(x tbl) { x[old+"7.0.0.0.0"] = strV(" 203.0.113.9 ") },
		"an address without a mask": func(x tbl) { delete(x, addr+"3.203.0.113.2") },
		"addresses that make none":  func(x tbl) { x[addr+"2.1.2.3"], x[addr+"2.1.2.3.256"], x[addr+"2.9.9.9.9"] = intV(1), intV(1), intV(0) },
	} {
		t.Run(name, func(t *testing.T) {
			same(t, p, func() tbl {
				x := bigTable()
				x[addr+"2.203.0.113.2"], x[addr+"3.203.0.113.2"] = intV(1), ip("255.255.255.252")
				x[addr+"2.10.0.0.1"], x[addr+"3.10.0.0.1"] = intV(3), strV("not one")
				f(x)
				return x
			}, nil, times(3, step{caps: []string{CapIfMIB, CapWAN}}), true)
		})
	}
}

// Every column that is read, with rows, holes and values that nobody
// expects, changed between the reads.
func TestSomnusAnyDevice(t *testing.T) {
	p := somnusProgram(t)
	n := 150
	if s := os.Getenv("SOMNUS_SNMP_SEEDS"); s != "" {
		n, _ = strconv.Atoi(s)
	}
	begin := time.Now().UnixNano()
	if s := os.Getenv("SOMNUS_SNMP_SEED"); s != "" {
		begin, _ = strconv.ParseInt(s, 10, 64)
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	requests, rows := 0, 0
	var mu sync.Mutex
	for i := range n {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			seed := uint64(begin) + uint64(i)
			ok := t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
				rnd := rand.New(rand.NewPCG(seed, 1))
				first, steps := anyDevice(rnd)
				s := same(t, p, func() tbl { return mapsof.Clone(first) }, anyVLANs(rand.New(rand.NewPCG(seed, 2))), steps, true)
				mu.Lock()
				defer mu.Unlock()
				for i := range s.requests {
					requests += len(s.requests[i])
					rows += strings.Count(s.reports[i], "\n")
				}
			})
			if !ok {
				t.Logf("again with SOMNUS_SNMP_SEED=%d", seed)
			}
		})
	}
	wg.Wait()
	t.Logf("%d devices: %d requests, %d lines of report, all the same", n, requests, rows)
}

// columnsRead are the columns, with how many numbers their index has.
var columnsRead = func() []struct {
	oid   OID
	index int
} {
	var out []struct {
		oid   OID
		index int
	}
	add := func(index int, cols ...OID) {
		for _, c := range cols {
			out = append(out, struct {
				oid   OID
				index int
			}{c, index})
		}
	}
	add(1, oidIfDescr, oidIfType, oidIfAdminStatus, oidIfOperStatus, oidIfName, oidIfAlias, oidDot3adAttachedAggID, oidDot3adAggAdminKey, oidDot3adPortAdminKey, oidPagpGroupIfIndex,
		oidEntPhysicalDescr, oidEntPhysicalContained, oidEntPhysicalClass, oidEntPhysicalRelPos, oidEntPhysicalName, oidEntPhysicalSerial, oidEntPhysicalModel,
		oidCswSwitchNumCurrent, oidCswSwitchRole, oidCswSwitchState, oidLldpLocPortIDSubtype, oidLldpLocPortID, oidLldpLocPortDesc, oidDot1dBasePortIfIndex,
		oidEntSensorType, oidEntSensorScale, oidEntSensorPrecision, oidEntSensorValue, oidEntSensorStatus, oidEntPhySensorType, oidEntPhySensorScale, oidEntPhySensorPrecision, oidEntPhySensorValue, oidEntPhySensorOper,
		oidEnvTempDescr, oidEnvTempValue, oidEnvTempLimit, oidEnvTempState, oidEnvFanDescr, oidEnvFanState, oidEnvSupplyDescr, oidEnvSupplyState, oidPoEMainPower, oidPoEMainState, oidPoEMainUsed, oidVMVlan,
		oidIfHighSpeed, oidDot3DuplexStatus, oidIfInErrors, oidIfOutErrors)
	add(2, oidIfStackStatus, oidEntAliasMapping, oidCdpCacheAddress, oidCdpCacheDeviceID, oidCdpCacheDevicePort, oidPoEStatus, oidPoEPortUsed, oidPoEPortPhys)
	add(3, oidLldpRemChassisSubtype, oidLldpRemChassisID, oidLldpRemPortIDSubtype, oidLldpRemPortID, oidLldpRemPortDesc, oidLldpRemSysName)
	add(4, oidIPAdEntIfIndex, oidIPAdEntNetMask)
	add(5, oidIPNetToMediaPhysAddress, oidIPNetToMediaType, oidCidrDefaultNextHop, oidCidrDefaultIfIndex)
	add(6, oidDot1dTpFdbPort, oidDot1dTpFdbStatus)
	add(7, oidDot1qTpFdbPort, oidDot1qTpFdbStatus, oidIPNetToPhysicalPhysAddress, oidIPNetToPhysicalType)
	return out
}()

// anyValue is mostly what the column has, for its name decides nothing here:
// small numbers, texts, MACs, addresses, names of objects.
func anyValue(r *rand.Rand) snmptest.Value {
	switch r.IntN(20) {
	case 0, 1, 2, 3, 4, 5, 6, 7:
		return intV(r.IntN(6))
	case 8, 9:
		return intV([]int{-1, 3, 14, 161, 100, -140, 1<<31 - 1, -1 << 31}[r.IntN(8)])
	case 10:
		return snmptest.Value{Type: gosnmp.Gauge32, Value: uint(r.IntN(8))}
	case 11:
		return snmptest.Value{Type: gosnmp.Counter32, Value: uint(r.Uint32())}
	case 12:
		return snmptest.Value{Type: gosnmp.Counter64, Value: r.Uint64()}
	case 13, 14:
		return snmptest.Value{Type: gosnmp.OctetString, Value: []byte{2 * byte(r.IntN(2)), 0, 0, 0, 0, byte(r.IntN(4))}}
	case 15:
		return snmptest.Value{Type: gosnmp.IPAddress, Value: fmt.Sprintf("10.0.%d.%d", r.IntN(3), r.IntN(3))}
	case 16:
		return snmptest.Value{Type: gosnmp.ObjectIdentifier, Value: []string{".1.3.6.1.2.1.2.2.1.1.3", ".1.3.6.1.2.1.2.2.1.1.3.4", ".1.3.6.1.2.1.2.2.1.1", ".0.0", ".1.3.6.1.2.1.2.2.1.1.0"}[r.IntN(5)]}
	case 17:
		return snmptest.Value{Type: gosnmp.OctetString, Value: []byte{10, 0, 0, byte(r.IntN(9))}}
	}
	return strV([]string{"", "Gi1/0/1", "Po1", "Vlan100", "vl101", "Te1/0/2", "ae3", " x ", "\x00\xff", "FOC1", "10.1.2.3", "Fa0/3", "Gi1/0/2.10"}[r.IntN(13)])
}

func anyRows(r *rand.Rand, x tbl, cols func(OID) bool) {
	for _, c := range columnsRead {
		if !cols(c.oid) || r.IntN(6) == 0 {
			continue
		}
		for range r.IntN(12) {
			index := make(OID, c.index)
			for i := range index {
				index[i] = uint32(r.IntN(5))
			}
			if c.index == 7 && r.IntN(4) > 0 {
				index[1], index[2] = 1, 4 // an IPv4 address in ipNetToPhysical
			}
			switch r.IntN(40) {
			case 0:
				index = append(index, 1)
			case 1:
				index = index[:len(index)-1]
			case 2:
				index[len(index)-1] = []uint32{256, 1 << 31, 1<<32 - 1}[r.IntN(3)]
			}
			if len(index) > 0 {
				x[c.oid.String()+"."+index.String()] = anyValue(r)
			}
		}
	}
}

func anyDevice(r *rand.Rand) (tbl, []step) {
	x := tbl{}
	scalars := []OID{oidSysDescr, oidSysName, oidIfNumber, oidIfTableLastChange, oidEntLastChangeTime, oidCswRingRedundant, oidLldpLocChassisSubtype, oidLldpLocChassisID, oidBaseBridgeAddress,
		oidCdpGlobalRun, oidDot1dBaseNumPorts, oidRouteDefaultNextHop, oidRouteDefaultIfIndex, oidHillstoneSerial, oidSysServices}
	for _, s := range scalars {
		if r.IntN(8) > 0 {
			x[s.String()] = anyValue(r)
		}
	}
	x[oidSysObjectID.String()] = snmptest.Value{Type: gosnmp.ObjectIdentifier, Value: []string{".1.3.6.1.4.1.9.1.1208", ".1.3.6.1.4.1.9.1.516", ".1.3.6.1.4.1.28557.1.126", ".1.3.6.1.4.1.9"}[r.IntN(4)]}
	x[oidSysUpTime.String()] = ticksV(r.Uint32())
	if r.IntN(4) > 0 {
		x[oidIfNumber.String()] = intV(r.IntN(50))
	}
	if r.IntN(4) > 0 {
		x[oidEntLastChangeTime.String()] = ticksV(r.Uint32())
	}
	anyRows(r, x, func(OID) bool { return true })
	some := func(of []string) (out []string) {
		for _, p := range of {
			if r.IntN(5) > 0 {
				out = append(out, p)
			}
		}
		return out
	}
	numbers := func(of ...int) (out []int) {
		for _, n := range of {
			if r.IntN(2) > 0 {
				out = append(out, n)
			}
		}
		return out
	}
	now, big := x, false
	var steps []step
	for i := range 2 + r.IntN(4) {
		s := step{caps: some(allParts), c: Collector{Hardware: r.IntN(2) > 0, HardwareNow: r.IntN(3) == 0, Serial: r.IntN(2) > 0, Seats: numbers(1, 2, 3), VLANs: numbers(1, 2, 100),
			APs: []string{"02:00:00:00:00:01", "00:00:00:00:00:02", "02:01:00:03:00:01"}[:r.IntN(4)], APVLANs: numbers(1, 2, 3, 100), ARPVLANs: numbers(100, 101)}, also: []int{1, 2, 3, 4}, late: r.IntN(40) == 0}
		if slices.Contains(s.caps, CapLAG) && !slices.Contains(s.caps, CapIfMIB) {
			s.caps = append(s.caps, CapIfMIB)
		}
		s.lim = func(l *Limits) { l.RequestTimeout, l.Retries = 300*time.Millisecond, 0 }
		if r.IntN(4) == 0 {
			s.c.MaxNeighbors, s.c.MaxFDBRows, s.c.MaxARPRows = 1+r.IntN(4), 1+r.IntN(4), 1+r.IntN(4)
		}
		if i > 0 && r.IntN(3) > 0 {
			next := mapsof.Clone(now)
			for range r.IntN(3) {
				c := columnsRead[r.IntN(len(columnsRead))]
				anyRows(r, next, func(o OID) bool { return o.Compare(c.oid) == 0 })
			}
			for _, k := range slices.Sorted(mapsof.Keys(next)) {
				if r.IntN(40) == 0 && k != oidSysObjectID.String() && k != oidSysUpTime.String() {
					delete(next, k)
				}
			}
			mode := snmptest.Normal
			if r.IntN(8) == 0 {
				mode = []snmptest.Mode{snmptest.Columnwise, snmptest.TooBigOver, snmptest.Loop, snmptest.Decrease}[r.IntN(4)]
			}
			s.change = func(a *snmptest.Agent) { a.SetTable(next); a.SetMode(mode) }
			now, big = next, mode == snmptest.TooBigOver
		}
		// How few rows a device can answer with is not remembered from the run
		// to the question for its model, which is another conversation there.
		s.late = s.late && !big
		steps = append(steps, s)
	}
	return x, steps
}

// anyVLANs gives the device tables of VLANs: it answers in all that are asked
// for, so that no read waits.
func anyVLANs(r *rand.Rand) func(*snmptest.Agent) {
	tables := map[int]tbl{}
	for _, v := range []int{1, 2, 3, 4, 5, 14, 100, 101, 161} {
		x := tbl{}
		anyRows(r, x, func(o OID) bool {
			return o.Compare(oidDot1dTpFdbPort) == 0 || o.Compare(oidDot1dTpFdbStatus) == 0 || o.Compare(oidDot1dBasePortIfIndex) == 0
		})
		tables[v] = x
	}
	return func(a *snmptest.Agent) {
		a.TooBigLimit = 3
		for v, x := range tables {
			a.SetVLAN(v, x)
		}
	}
}

// Packets that are lost, late, broken, doubled or not for us. The two take a
// broken one differently (this program asks anew at once, somnus-snmp waits
// for the right one); what they read is the same.
func TestSomnusOnABadLine(t *testing.T) {
	p := somnusProgram(t)
	nth := func(n int, f func([]byte) [][]byte) func(*snmptest.Agent) {
		return func(a *snmptest.Agent) {
			i := 0
			a.Send = func(out []byte) [][]byte {
				if i++; i%n == 0 {
					return f(out)
				}
				return [][]byte{out}
			}
		}
	}
	for name, setup := range map[string]func(*snmptest.Agent){
		"lost":           nth(7, func([]byte) [][]byte { return nil }),
		"broken":         nth(7, func(b []byte) [][]byte { return [][]byte{b[:len(b)/2]} }),
		"noise first":    nth(3, func(b []byte) [][]byte { return [][]byte{{0x30, 0xff, 1}, b} }),
		"doubled":        nth(2, func(b []byte) [][]byte { return [][]byte{b, b} }),
		"an empty one":   nth(3, func(b []byte) [][]byte { return [][]byte{{}, b} }),
		"late":           nth(9, func(b []byte) [][]byte { time.Sleep(150 * time.Millisecond); return [][]byte{b} }),
		"nothing at all": nth(1, func([]byte) [][]byte { return nil }),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			quick := func(l *Limits) { l.RequestTimeout, l.Retries = 100*time.Millisecond, 2 }
			untold := func(s sight) (out []string) {
				for _, r := range s.reports {
					var x map[string]any
					if err := json.Unmarshal([]byte(r), &x); err != nil {
						t.Fatal(err)
					}
					delete(x, "usage")
					b, _ := json.MarshalIndent(x, "", " ")
					out = append(out, string(b))
				}
				return out
			}
			steps := times(2, step{c: Collector{MaxNeighbors: 100}, caps: allParts, lim: quick})
			if name == "nothing at all" {
				steps = steps[:1]
			}
			table := func() tbl { return fixture(t, "synthetic-cisco-stack.snmprec") }
			here, there := untold(look(t, DialOwn, table(), setup, steps)), untold(look(t, p.Dial, table(), setup, steps))
			for i := range steps {
				if here[i] != there[i] {
					t.Fatalf("read %d: %s", i, firstDifference(here[i], there[i]))
				}
			}
			if name != "nothing at all" && !strings.Contains(there[1], `"complete"`) {
				t.Fatal(there[1])
			}
		})
	}
}

// A run that ends before its device has answered says what it had, a run
// that is called off ends at once and stops asking, and a program that is
// being started again is waited for.
func TestSomnusRunsThatEnd(t *testing.T) {
	p := somnusProgram(t)
	a := agent(t, fixture(t, "synthetic-cisco-access.snmprec"))
	at := netip.MustParseAddrPort(a.Addr().String())
	d, _ := p.Dial(context.Background(), at, Credentials{Version: "2c", Community: testCommunity}, fastLimits())
	a.SetDelay(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
	defer cancel()
	r := d.Collect(ctx, Collector{}, map[string]bool{CapSystem: true, CapIfMIB: true, CapLLDP: true})
	if ctx.Err() != nil || !r.SystemOK || r.Sections[CapIfMIB].Status != SectionTimeout || r.Sections[CapLLDP].Status != SectionTimeout || r.System.SysName == "" {
		t.Fatalf("%v %+v", ctx.Err(), r)
	}
	ctx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(250*time.Millisecond, cancel)
	begun := time.Now()
	if r = d.Collect(ctx, Collector{}, capSet(allParts...)); r.SystemOK || r.Error != ErrCanceled || time.Since(begun) > 400*time.Millisecond {
		t.Fatalf("called off: %+v after %s", r, time.Since(begun))
	}
	time.Sleep(200 * time.Millisecond)
	n := a.Requests()
	time.Sleep(400 * time.Millisecond)
	if a.Requests() != n {
		t.Fatal("it goes on asking for nobody")
	}
	a.SetDelay(0)

	listen, err := snmptest.FreePort()
	if err != nil {
		t.Fatal(err)
	}
	again := NewSomnus(listen)
	d, _ = again.Dial(context.Background(), at, Credentials{Version: "2c", Community: testCommunity}, fastLimits())
	cmd := exec.Command(os.Getenv(snmptest.SomnusEnv), "--listen", listen)
	time.AfterFunc(700*time.Millisecond, func() { _ = cmd.Start() })
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if r = d.Collect(context.Background(), Collector{}, capSet(CapIfMIB)); !r.SystemOK || len(r.Interfaces) != 24 {
		t.Fatalf("while it was started: %+v", r)
	}
}

// The community is in no answer, whatever goes wrong.
func TestSomnusKeepsTheCommunity(t *testing.T) {
	p := somnusProgram(t)
	for _, body := range []string{"address 127.0.0.1\nport 9\npatience 300\ncommunity " + testCommunity + "\n", "community " + testCommunity + "\n"} {
		resp, err := http.Post(p.url, "text/plain", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		raw := make([]byte, 4096)
		n, _ := resp.Body.Read(raw)
		_ = resp.Body.Close()
		if strings.Contains(string(raw[:n]), testCommunity) {
			t.Fatalf("%s", raw[:n])
		}
	}
}

// Answers with bytes changed at random: whatever the device sends, a run ends
// in time, and the next one of a device that answers properly is complete.
func TestSomnusSurvivesNonsense(t *testing.T) {
	p := somnusProgram(t)
	for i := range 24 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			a := agent(t, fixture(t, []string{"synthetic-cisco-stack.snmprec", "synthetic-cisco-access.snmprec", "synthetic-hillstone.snmprec"}[i%3]))
			rnd := rand.New(rand.NewPCG(uint64(i), uint64(time.Now().UnixNano())))
			var sane atomic.Bool
			a.Send = func(out []byte) [][]byte {
				if !sane.Load() && rnd.IntN(3) == 0 {
					for range 1 + rnd.IntN(4) {
						out[rnd.IntN(len(out))] = byte(rnd.Uint32())
					}
				}
				return [][]byte{out}
			}
			lim := fastLimits()
			lim.RequestTimeout, lim.Retries = 30*time.Millisecond, 3
			read := func(m *Memo) Report {
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				d, _ := p.Dial(ctx, netip.MustParseAddrPort(a.Addr().String()), Credentials{Version: "2c", Community: testCommunity}, lim)
				r := d.Collect(ctx, Collector{Memo: m, MaxNeighbors: 100, HardwareNow: true}, capSet(allParts...))
				if ctx.Err() != nil || r.Error == ErrTransport {
					t.Fatalf("%v %s", ctx.Err(), r.Error)
				}
				return r
			}
			var memo Memo
			for range 2 {
				read(&memo)
			}
			sane.Store(true)
			if r := read(&Memo{}); !r.SystemOK || r.Sections[CapIfMIB].Status != SectionComplete {
				t.Fatalf("%+v", r.Sections)
			}
		})
	}
}
