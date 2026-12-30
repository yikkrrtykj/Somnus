package snmpread

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

// unit is one second of the comparison in these tests.
const unit = 4 * time.Millisecond

// venue plays Prometheus with the program in use, and the other program.
// Every device has one port whose octets count with the time.
type venue struct {
	began time.Time
	mu    sync.Mutex
	asked map[string][]time.Time
	// down devices answer nobody; bad ones make the other program wrong.
	down, storedOnly, otherOnly, bad map[string]bool
	// oddAt: the other program is wrong once, at its nth read.
	oddAt map[string]int
}

func (v *venue) octets(at time.Time) float64 { return float64(at.Sub(v.began)/time.Microsecond) + 1000 }

func (v *venue) QueryRawSamples(_ context.Context, q string, at time.Time) ([]prom.RawSeries, error) {
	get := func(name string) string {
		_, rest, _ := strings.Cut(q, name+`="`)
		s, _, _ := strings.Cut(rest, `"`)
		return s
	}
	address, job := get("target_ip"), get("job")
	every := map[string]time.Duration{"ports": 30, "uptime": 600}[job] * unit
	var window int64
	if _, err := fmt.Sscanf(q[strings.LastIndex(q, "["):], "[%dms]", &window); err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	ok := !v.down[address] && !v.otherOnly[address]
	series := map[string]*prom.RawSeries{}
	add := func(name string, t time.Time, val float64) {
		if series[name] == nil {
			series[name] = &prom.RawSeries{Labels: map[string]string{"__name__": name, "job": job, "target_ip": address, "instance": "x"}}
			if strings.HasPrefix(name, "if") {
				series[name].Labels["ifIndex"] = "1"
			}
		}
		s := series[name]
		s.Samples = append(s.Samples, prom.Sample{T: float64(t.UnixMicro()) / 1e6, V: val})
	}
	for t := v.began.Add(-2 * every).Truncate(every); t.Before(at); t = t.Add(every) {
		if t.Before(at.Add(-time.Duration(window) * time.Millisecond)) {
			continue
		}
		// Prometheus keeps milliseconds.
		t = t.Truncate(time.Millisecond)
		add("up", t, map[bool]float64{true: 1}[ok])
		add("scrape_duration_seconds", t, 0)
		if ok && job == "ports" {
			add("ifOperStatus", t, 1)
			add("ifHCInOctets", t, v.octets(t))
		} else if ok {
			add("sysUpTime", t, 5)
		}
	}
	var out []prom.RawSeries
	for _, s := range series {
		out = append(out, *s)
	}
	return out, nil
}

func (v *venue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	address := q.Get("target")
	v.mu.Lock()
	defer v.mu.Unlock()
	k := address + " " + q.Get("module")
	v.asked[k] = append(v.asked[k], time.Now())
	if q.Get("auth") != "ev/sw" {
		http.Error(w, "unknown auth", http.StatusServiceUnavailable)
		return
	}
	if v.down[address] || v.storedOnly[address] {
		http.Error(w, "snmp timeout: no response", http.StatusInternalServerError)
		return
	}
	if q.Get("module") == "system_uptime" {
		fmt.Fprint(w, "sysUpTime 9\n")
		return
	}
	o := v.octets(time.Now())
	if v.bad[address] || v.oddAt[address] == len(v.asked[k]) {
		o *= 1000
	}
	fmt.Fprintf(w, "# TYPE ifOperStatus gauge\nifOperStatus{ifIndex=\"1\"} 1\nifHCInOctets{ifIndex=\"1\"} %f\n", o)
}

func TestComparison(t *testing.T) {
	set := func(s ...string) map[string]bool {
		m := map[string]bool{}
		for _, x := range s {
			m[x] = true
		}
		return m
	}
	v := &venue{began: time.Now(), asked: map[string][]time.Time{}, down: set("192.0.2.2"), storedOnly: set("192.0.2.3"),
		otherOnly: set("192.0.2.4"), bad: set("192.0.2.5"), oddAt: map[string]int{"192.0.2.6": 3}}
	srv := httptest.NewServer(v)
	defer srv.Close()
	target := func(n int, job string) Target {
		x := Target{Job: job, Module: "switch_port", Address: fmt.Sprintf("192.0.2.%d", n), Name: fmt.Sprintf("sw-%d", n), Auth: "ev/sw", Label: "target_ip", Every: 30 * time.Second}
		if job == "uptime" {
			x.Module, x.Every = "system_uptime", 600*time.Second
		}
		return x
	}
	var targets []Target
	for n := 1; n <= 6; n++ {
		targets = append(targets, target(n, "ports"), target(n, "uptime"))
	}
	c := start(context.Background(), v, strings.TrimPrefix(srv.URL, "http://"), nil, targets, unit)
	defer c.Stop()
	if r := c.Report(); r.Verdict != Waiting || r.Progress != 0 || !r.Running || len(r.Devices) != 6 {
		t.Fatalf("%+v", r)
	}
	want := map[string]string{"sw-1": Same, "sw-2": Silent, "sw-3": Unread, "sw-4": Alone, "sw-5": Differs, "sw-6": Same}
	var r Report
	state := map[string]Device{}
	settled := func() bool {
		r = c.Report()
		for _, d := range r.Devices {
			state[d.Name] = d
		}
		for n, s := range want {
			if state[n].State != s {
				return false
			}
		}
		return true
	}
	for end := time.Now().Add(20 * time.Second); !settled(); time.Sleep(10 * unit) {
		if time.Now().After(end) {
			t.Fatalf("%+v", r.Devices)
		}
	}
	if r.Verdict != Differs || r.Devices[0].State != Differs || r.Devices[1].State != Unread {
		t.Errorf("verdict %s, first %+v", r.Verdict, r.Devices[:2])
	}
	if d := state["sw-1"]; d.Once != 0 || d.Reads < 11 || d.Values < 21 {
		t.Errorf("same: %+v", d)
	}
	if d := state["sw-3"]; d.Why != "timeout" || d.Missed < 2 {
		t.Errorf("unread: %+v", d)
	}
	if d := state["sw-5"]; len(d.Differences) != 1 || d.Differences[0].Metric != "ifHCInOctets" || d.Differences[0].Port != "1" || len(d.Differences[0].Stored) != 2 {
		t.Errorf("differs: %+v", d)
	}
	// Wrong once and right afterwards is told, and does not stay a difference.
	if d := state["sw-6"]; d.Once != 1 {
		t.Errorf("once: %+v", d)
	}
	if r.Progress != 100 {
		t.Errorf("progress %d", r.Progress)
	}
	if _, of := c.Result(); len(of) != len(targets) {
		t.Errorf("%d targets", len(of))
	}
	// The others go: the rest agrees.
	c.Follow([]Target{target(1, "ports"), target(1, "uptime"), target(2, "ports")})
	if r := c.Report(); r.Verdict != Same || len(r.Devices) != 2 {
		t.Errorf("%+v", r)
	}
	// Read with another community it is compared anew.
	again := target(1, "ports")
	again.ReadAs = "other"
	c.Follow([]Target{again, target(1, "uptime"), target(2, "ports")})
	if r := c.Report(); r.Verdict != Waiting {
		t.Errorf("%+v", r)
	}
	c.Follow([]Target{target(1, "uptime"), target(2, "ports")})
	c.Stop()
	if r := c.Report(); r.Running || r.To == nil || r.Verdict != Same {
		t.Errorf("stopped: %+v", r)
	}
	// Never more often than Prometheus, and away from its reads.
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, at := range v.asked["192.0.2.1 switch_port"] {
		if i > 0 && at.Sub(v.asked["192.0.2.1 switch_port"][i-1]) < 20*unit {
			t.Errorf("read %d only %s after the one before", i, at.Sub(v.asked["192.0.2.1 switch_port"][i-1]))
		}
	}
}

type broken struct{}

func (broken) QueryRawSamples(context.Context, string, time.Time) ([]prom.RawSeries, error) {
	return nil, errors.New("down")
}

// Without Prometheus there is nothing to compare with, and no result.
func TestNothingStored(t *testing.T) {
	c := start(context.Background(), broken{}, "127.0.0.1:1", nil, []Target{{Job: "ports", Module: "switch_port", Address: "192.0.2.1", Label: "target_ip", Every: 30 * time.Second}}, unit)
	time.Sleep(50 * unit)
	if r := c.Report(); r.Verdict != Waiting || r.Reads+r.Missed != 0 {
		t.Fatalf("%+v", r)
	}
	c.Stop()
	if r := start(context.Background(), broken{}, "127.0.0.1:1", nil, nil, unit).Report(); r.Verdict != None {
		t.Fatalf("no devices: %+v", r)
	}
}

func TestBetweenTheReadsOfPrometheus(t *testing.T) {
	last := time.Unix(1000, 0)
	for _, c := range []struct{ since, every, want int }{
		{1, 30, 15}, {16, 30, 45}, {15, 30, 15}, {31, 30, 45}, // ports
		{3, 10, 5}, {8, 10, 15}, // firewall
		{5, 600, 15}, {100, 600, 100}, {595, 600, 615}, // uptime
	} {
		got := between(last, last.Add(time.Duration(c.since)*time.Second), time.Duration(c.every)*time.Second, time.Second)
		if int(got.Sub(last).Seconds()) != c.want {
			t.Errorf("%+v: %s", c, got.Sub(last))
		}
	}
}

// A device that went away after one of its jobs was compared did not agree.
func TestGoneAfterOneJobAgreed(t *testing.T) {
	c := &Comparison{ctx: context.Background(), targets: map[targetKey]*follower{}}
	add := func(job string, every time.Duration, f follower) {
		f.t = Target{Job: job, Address: "192.0.2.1", Every: every}
		c.targets[targetKey{job, "192.0.2.1"}] = &f
	}
	add("uptime", 10*time.Minute, follower{reads: 1})
	add("ports", 30*time.Second, follower{silent: 2})
	if r := c.Report(); r.Devices[0].State != Silent || r.Verdict != None {
		t.Fatalf("%+v", r)
	}
	add("ports", 30*time.Second, follower{reads: 10})
	if r := c.Report(); r.Devices[0].State != Same || r.Verdict != Same {
		t.Fatalf("%+v", r)
	}
}

// Packet loss has the SNMP Exporter answer with the states alone.
func TestReadWithoutCounters(t *testing.T) {
	now := time.Now()
	all := Values{`ifOperStatus{ifIndex="1"}`: 1, `ifHCInOctets{ifIndex="1"}`: 5}
	states := Values{`ifOperStatus{ifIndex="1"}`: 1}
	stored := func(v Values) *scrape { return &scrape{at: now, ok: true, got: v} }
	for _, x := range []struct {
		name                              string
		got                               Values
		before, after                     *scrape
		reads, odd, silent, alone, missed int
	}{
		{"both whole", all, stored(all), stored(all), 1, 0, 0, 0, 0},
		{"stored ones without", all, stored(states), stored(states), 0, 0, 0, 1, 0},
		{"one of them without", all, stored(all), stored(states), 0, 0, 0, 0, 0},
		{"the other program without", states, stored(all), stored(all), 0, 0, 0, 0, 1},
		{"a device that has none", states, stored(states), stored(states), 1, 0, 0, 0, 0},
	} {
		f := &follower{t: Target{Module: "switch_port", Every: 30 * time.Second}}
		(&Comparison{}).keep(f, now, x.got, nil, x.before, x.after)
		if f.reads != x.reads || f.odd != x.odd || f.silent != x.silent || f.alone != x.alone || f.missed != x.missed {
			t.Errorf("%s: %+v", x.name, f)
		}
	}
}

// What each program answers, word for word (SNMP Exporter 0.26.0, somnus-snmp).
func TestWhatTheAnswerMeans(t *testing.T) {
	const exporter = "An error has occurred while serving metrics:\n\nerror collecting metric Desc{fqName: \"snmp_error\", help: \"Error scraping target\", constLabels: {module=\"system_uptime\"}, variableLabels: {}}: "
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   string // "": read
	}{
		{"named timeout", 200, "# TYPE sysName gauge\nsysName{sysName=\"timeout-switch\"} 1\nsysUpTime 9\n", ""},
		{"exporter, no answer", 500, exporter + "error getting target 192.0.2.1: request timeout (after 0 retries)\n", "timeout"},
		{"exporter, given up", 500, exporter + "scrape canceled after 9.5s (possible timeout) walking target 192.0.2.1\n", "timeout"},
		{"somnus-snmp, no answer", 500, "snmp timeout: no response\n", "timeout"},
		{"somnus-snmp, still busy", 500, "snmp timeout: the device is still being read\n", "timeout"},
		{"exporter, port closed", 500, exporter + "error getting target 192.0.2.1: error reading from socket: read udp 192.0.2.9:5->192.0.2.1:161: recvfrom: connection refused\n", "refused"},
		{"somnus-snmp, port closed", 500, "snmp refused: port unreachable\n", "refused"},
		{"exporter, a port described so, twice", 500, "An error has occurred while serving metrics:\n\ncollected metric \"ifHCInOctets\" { label:{name:\"ifAlias\" value:\"timeout test\"} counter:{value:1}} was collected before with the same name and label values\n", "refused"},
		{"exporter, unknown auth", 400, "Unknown auth 'timeout/sw'\n", "refused"},
		{"somnus-snmp, unknown auth", 503, "unknown auth\n", "no_community"},
		{"no page", 200, "timeout\n", "refused"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			fmt.Fprint(w, c.body)
		}))
		cmp := &Comparison{other: strings.TrimPrefix(srv.URL, "http://"), client: srv.Client()}
		got, err := cmp.ask(context.Background(), Target{Module: "system_uptime", Address: "192.0.2.1"})
		if why := fmt.Sprint(err); err == nil && (c.want != "" || got[`sysName{sysName="timeout-switch"}`] != 1) || err != nil && why != c.want {
			t.Errorf("%s: %v %v, want %q", c.name, got, err, c.want)
		}
		srv.Close()
	}
}
