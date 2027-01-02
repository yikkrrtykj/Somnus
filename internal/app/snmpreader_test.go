package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/somnus/internal/apperr"
	"github.com/yikkrrtykj/somnus/internal/collect"
	"github.com/yikkrrtykj/somnus/internal/infra"
	"github.com/yikkrrtykj/somnus/internal/ingest/prom"
	"github.com/yikkrrtykj/somnus/internal/ingest/snmp"
	"github.com/yikkrrtykj/somnus/internal/ingest/snmp/snmptest"
	"github.com/yikkrrtykj/somnus/internal/snmpread"
)

func TestTheExportersOwnCommunity(t *testing.T) {
	installed, err := os.ReadFile(filepath.Join("..", "..", "deploy", "standalone", "snmp-auth.yml.example"))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ file, want string }{
		"as installed":    {string(installed), "CHANGE_ME_SNMP_COMMUNITY"},
		"quoted, others":  {"# note\nauths:\n  old:\n    community: no\n    version: 2\n  global:\n    community: \"a \\\"b\\\" # c\"  # the switches\n    security_level: noAuthNoPriv\n    version: 2\n", `a "b" # c`},
		"single quotes":   {"---\nauths:\n    global:\n        version: 2\n        community: 'it''s'\n", "it's"},
		"comment behind":  {"auths:\n  global:\n    community: word # the core\n    version: 2 # c\n", "word"},
		"json":            {`{"auths":{"global":{"community":"word","version":2}}}`, "word"},
		"version 3":       {"auths:\n  global:\n    version: 3\n    username: u\n    password: p\n", ""},
		"version 1":       {"auths:\n  global:\n    version: 1\n    community: word\n", ""},
		"laid out anyhow": {"auths: {global: {version: 2, community: word}}\n", ""},
		"other name":      {"auths:\n  core:\n    version: 2\n    community: word\n", ""},
		"empty":           {"", ""},
		"nonsense":        {"- a\n- b\n", ""},
	} {
		if got := exporterCommunity([]byte(c.file), "global"); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// program is one of the two, as far as it is asked here.
type program struct {
	*httptest.Server
	mu   sync.Mutex
	down bool
	told string
	n    int
}

func newProgram(t *testing.T) *program {
	p := &program{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if r.URL.Path == "/v1/auths" {
			raw, _ := io.ReadAll(r.Body)
			p.told, p.n = string(raw), p.n+1
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *program) address() string { return strings.TrimPrefix(p.URL, "http://") }

func (p *program) set(down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = down
}

type storedUp []prom.RawSeries

func (s storedUp) QueryRawSamples(context.Context, string, time.Time) ([]prom.RawSeries, error) {
	if s == nil {
		return nil, errors.New("down")
	}
	return s, nil
}

func testReader(t *testing.T, dir string, exporter, somnus *program) (*snmpReader, *int) {
	t.Helper()
	r := newSNMPReader(dir, exporter.address(), somnus.address(), filepath.Join(dir, "etc-auth.yml"), []byte("key"), readingSamples{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	published := new(int)
	r.publish = func(context.Context) { *published++ }
	return r, published
}

func reason(err error) string {
	var e *apperr.Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

func TestChoiceOfTheReader(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	exporter, somnus := newProgram(t), newProgram(t)
	r, published := testReader(t, dir, exporter, somnus)
	if r.current() != readerExporter || r.label() != "" {
		t.Fatal("an upgrade keeps the exporter")
	}
	if err := r.Use(ctx, readerSomnus, false); reason(err) != reasonNotCompared {
		t.Fatalf("not compared: %v", err)
	}
	if err := r.Use(ctx, "other", true); reason(err) != reasonReaderUnknown {
		t.Fatalf("unknown: %v", err)
	}
	somnus.set(true)
	if err := r.Use(ctx, readerSomnus, true); reason(err) != reasonReaderDown {
		t.Fatalf("down: %v", err)
	}
	if err := r.Compare(ctx, true); reason(err) != reasonReaderDown {
		t.Fatalf("down: %v", err)
	}
	somnus.set(false)
	if *published != 0 || r.current() != readerExporter {
		t.Fatal("a refused change changes nothing")
	}
	if err := r.Use(ctx, readerSomnus, true); err != nil || r.label() != "somnus" || *published != 1 {
		t.Fatalf("%v, published %d", err, *published)
	}
	if st, err := os.Stat(r.path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	// It stays over a restart, and goes back without a comparison.
	r, published = testReader(t, dir, exporter, somnus)
	if r.current() != readerSomnus || r.file.Since == nil {
		t.Fatalf("%+v", r.file)
	}
	if err := r.Use(ctx, readerExporter, false); err != nil || r.label() != "" || *published != 1 {
		t.Fatalf("%v", err)
	}
	// Unreadable: the exporter.
	if err := os.WriteFile(r.path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, _ = testReader(t, dir, exporter, somnus); r.current() != readerExporter {
		t.Fatal("exporter expected")
	}
}

// A comparison that agreed lets somnus-snmp take over, also after a restart,
// but not days later.
func TestAgreedOnce(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	exporter, somnus := newProgram(t), newProgram(t)
	keep := func(l comparisonResult, noted bool) *snmpReader {
		one := []infra.SNMPTarget{{WorkspaceID: "ev", Job: infra.PortJob, Address: "192.0.2.1", Name: "sw"}}
		r, _ := testReader(t, dir, exporter, somnus)
		r.configure(ctx, nil, one)
		file := readerFile{Reader: readerExporter, Last: &l}
		if noted {
			file.Compared = comparedOf(r.compareTargets())
		}
		if err := r.save(file); err != nil {
			t.Fatal(err)
		}
		r, _ = testReader(t, dir, exporter, somnus)
		if st := r.Status(ctx); st.Agreed || st.Stale != nil {
			t.Errorf("before the configuration is read: %+v", st)
		}
		r.configure(ctx, nil, one)
		return r
	}
	now := time.Now().UTC()
	for _, c := range []struct {
		l     comparisonResult
		noted bool
		want  bool
		stale string
	}{
		{comparisonResult{Reader: readerSomnus, Verdict: snmpread.Same, To: now.Add(-time.Hour)}, true, true, ""},
		{comparisonResult{Reader: readerSomnus, Verdict: snmpread.Same, To: now.Add(-time.Hour)}, false, false, staleUnknown}, // kept by 2.3.0
		{comparisonResult{Reader: readerSomnus, Verdict: snmpread.Same, To: now.Add(-72 * time.Hour)}, true, false, staleOld},
		{comparisonResult{Reader: readerSomnus, Verdict: snmpread.Differs, To: now}, true, false, ""},
		{comparisonResult{Reader: readerSomnus, Verdict: snmpread.Waiting, To: now}, true, false, ""},
		{comparisonResult{Reader: readerExporter, Verdict: snmpread.Same, To: now}, true, false, ""},
	} {
		r := keep(c.l, c.noted)
		st := r.Status(ctx)
		if stale := st.Stale; st.Agreed != c.want || st.Last == nil || (stale == nil) != (c.stale == "") || stale != nil && stale.Reason != c.stale {
			t.Errorf("%+v: %v %+v", c.l, st.Agreed, stale)
		}
		if err := r.Use(ctx, readerSomnus, false); (err == nil) != c.want {
			t.Errorf("%+v: %v", c.l, err)
		}
	}
}

func TestComparisonStartsAndEnds(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	exporter, somnus := newProgram(t), newProgram(t)
	r, _ := testReader(t, dir, exporter, somnus)
	run, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { r.Run(run); close(ended) }()
	r.configure(ctx, nil, []infra.SNMPTarget{{WorkspaceID: "ev", Job: infra.PortJob, Address: "192.0.2.1", Name: "sw"}})
	for range 2 {
		if err := r.Compare(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	st := r.Status(ctx)
	if st.Comparison == nil || !st.Comparison.Running || st.Compared != readerSomnus || st.Agreed || len(st.Comparison.Devices) != 1 {
		t.Fatalf("%+v", st)
	}
	if err := r.Compare(ctx, false); err != nil {
		t.Fatal(err)
	}
	if st = r.Status(ctx); st.Comparison.Running || st.Last == nil || st.Last.Verdict != snmpread.Waiting || st.Last.Devices != 1 {
		t.Fatalf("%+v", st)
	}
	if err := r.Compare(ctx, true); err != nil {
		t.Fatal(err)
	}
	stop()
	<-ended
	var file readerFile
	if raw, err := os.ReadFile(r.path); err != nil || json.Unmarshal(raw, &file) != nil || file.Last == nil || !file.Last.From.After(st.Last.From) {
		t.Fatalf("the service stopped: %v %+v", err, file)
	}
}

func TestSomnusSNMPIsToldTheCommunities(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	exporter, somnus := newProgram(t), newProgram(t)
	r, _ := testReader(t, dir, exporter, somnus)
	if r.tell(ctx) || somnus.n != 0 {
		t.Fatal("nothing is told before the configuration is read")
	}
	if err := os.WriteFile(r.authFile, []byte("auths:\n  global:\n    version: 2\n    community: g\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !r.configure(ctx, map[string]exporterAuth{"ev/sw": {Community: `a b+%"`, Version: 2}}, nil) {
		t.Fatal("told")
	}
	if want := "ev%2Fsw a+b%2B%25%22\nglobal g\n"; somnus.told != want {
		t.Fatalf("%q", somnus.told)
	}
	somnus.set(true)
	if !r.configure(ctx, map[string]exporterAuth{"ev/sw": {Community: `a b+%"`, Version: 2}}, nil) {
		t.Fatal("it is down and has nothing to learn: no reason to hold an apply")
	}
	if r.configure(ctx, map[string]exporterAuth{}, nil) {
		t.Fatal("it does not know that one was taken back")
	}
	somnus.set(false)
	if !r.tell(ctx) || somnus.told != "global g\n" {
		t.Fatalf("%q", somnus.told)
	}
}

func TestHowTheReaderFares(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	r, _ := testReader(t, dir, newProgram(t), newProgram(t))
	r.targets = []infra.SNMPTarget{
		{Job: infra.PortJob, Address: "192.0.2.1", Name: "sw-1"}, {Job: infra.UptimeJob, Address: "192.0.2.1", Name: "sw-1"},
		{Job: infra.PortJob, Address: "192.0.2.2", Name: "sw-2"}, {Job: infra.WANJob, Address: "192.0.2.3", Name: "fw"}, {Job: infra.PortJob, Address: "192.0.2.4", Name: "sw-4"}}
	if st := r.Status(ctx).Reading; st.Known {
		t.Fatalf("Prometheus is down: %+v", st)
	}
	now := time.Now()
	at := func(ago time.Duration, v float64) prom.Sample {
		return prom.Sample{T: float64(now.Add(-ago).Unix()), V: v}
	}
	up := storedUp{
		{Labels: map[string]string{"job": infra.PortJob, "target_ip": "192.0.2.1"}, Samples: []prom.Sample{at(40*time.Second, 0), at(10*time.Second, 1)}},
		{Labels: map[string]string{"job": infra.UptimeJob, "target_ip": "192.0.2.1"}, Samples: []prom.Sample{at(9*time.Minute, 0)}},
		{Labels: map[string]string{"job": infra.PortJob, "target_ip": "192.0.2.2"}, Samples: []prom.Sample{at(10*time.Second, 0)}},
		{Labels: map[string]string{"job": infra.WANJob, "instance": "192.0.2.3"}, Samples: []prom.Sample{at(time.Second, 1)}},
	}
	r.stored = readingSamples{storedUp: up, ports: []prom.RawSeries{
		{Labels: up[0].Labels, Samples: []prom.Sample{{V: up[0].Samples[1].T}}},
		{Labels: up[3].Labels, Samples: []prom.Sample{{V: up[3].Samples[0].T}}},
	}}
	since := now.Add(-time.Minute)
	r.file.Since = &since
	st := r.Status(ctx).Reading
	if !st.Known || st.Total != 4 || st.OK != 2 || len(st.Failing) != 1 || st.Failing[0].Name != "sw-2" {
		t.Fatalf("%+v", st)
	}
}

// uptimes are the stored reads of system_uptime for every device asked for.
type uptimes struct{ began time.Time }

func (u uptimes) QueryInstant(context.Context, string, time.Time) ([]prom.RawSeries, error) {
	return nil, nil
}

func (u uptimes) at(t time.Time) float64 { return float64(t.Sub(u.began).Milliseconds() / 10) }

func (u uptimes) QueryRawSamples(_ context.Context, q string, now time.Time) ([]prom.RawSeries, error) {
	if !strings.HasPrefix(q, "{__name__") {
		return nil, errors.New("not asked here")
	}
	t := now.Add(-100 * time.Second)
	one := func(name string, v float64) prom.RawSeries {
		return prom.RawSeries{Labels: map[string]string{"__name__": name}, Samples: []prom.Sample{{T: float64(t.UnixMilli()) / 1000, V: v}}}
	}
	return []prom.RawSeries{one("up", 1), one("scrape_duration_seconds", 0.1), one("sysUpTime", u.at(t))}, nil
}

// The two agreed on the devices there were: one that came since, or is read
// with something else, was not compared.
func TestAgreedOnTheseDevices(t *testing.T) {
	t.Parallel()
	dir, ctx := t.TempDir(), context.Background()
	up := uptimes{time.Now().Add(-time.Hour)}
	exporter := newProgram(t)
	somnus := &program{Server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/snmp" {
			fmt.Fprintf(w, "sysUpTime %f\n", up.at(time.Now()))
		}
	}))}
	t.Cleanup(somnus.Close)
	auths := map[string]exporterAuth{"ev/sw": {Community: "one", Version: 2}}
	device := func(n int) infra.SNMPTarget {
		return infra.SNMPTarget{WorkspaceID: "ev", Job: infra.UptimeJob, Address: fmt.Sprintf("192.0.2.%d", n), Name: fmt.Sprintf("sw-%d", n), Auth: "ev/sw"}
	}
	two := []infra.SNMPTarget{device(1), device(2)}
	r, _ := testReader(t, dir, exporter, somnus)
	r.stored = up
	r.configure(ctx, auths, two)
	if err := r.Compare(ctx, true); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); !r.Status(ctx).Agreed; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%+v", r.Status(ctx).Comparison)
		}
	}
	// One that is configured right while the result is looked at.
	r.now = func() time.Time {
		r.now = time.Now
		r.configure(ctx, auths, append(two[:2:2], device(3)))
		return time.Now()
	}
	if ok, _ := r.agreed(); ok {
		t.Error("sw-3 was not compared")
	}
	r.configure(ctx, auths, two)
	if err := r.Compare(ctx, false); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(r.path); err != nil || strings.Contains(string(raw), `"one"`) || !strings.Contains(string(raw), "192.0.2.2") {
		t.Errorf("%v %s", err, raw)
	}
	restarted, _ := testReader(t, dir, exporter, somnus)
	for name, r := range map[string]*snmpReader{"stopped": r, "restarted": restarted} {
		renamed, other, moved := device(2), device(2), device(2)
		renamed.Name, other.Job, moved.Address = "stage", infra.WANUptimeJob, "192.0.2.9"
		for _, c := range []struct {
			what  string
			auths map[string]exporterAuth
			now   []infra.SNMPTarget
			want  bool
			new   string // what was not compared
		}{
			{"the same", auths, two, true, ""},
			{"one more", auths, append(two[:2:2], device(3)), false, "sw-3"},
			{"the same again", auths, two, true, ""},
			{"in another order", auths, []infra.SNMPTarget{device(2), device(1)}, true, ""},
			{"one less", auths, two[:1], true, ""},
			{"one renamed", auths, []infra.SNMPTarget{device(1), renamed}, true, ""},
			{"one replaced", auths, []infra.SNMPTarget{device(1), moved}, false, "sw-2"},
			{"read for something else too", auths, append(two[:2:2], other), false, "sw-2"},
			{"another community", map[string]exporterAuth{"ev/sw": {Community: "two", Version: 2}}, two, false, "sw-1 sw-2"},
			{"none", auths, nil, false, ""},
		} {
			r.configure(ctx, c.auths, c.now)
			st, new := r.Status(ctx), []string{}
			if st.Stale != nil {
				for _, d := range st.Stale.Devices {
					new = append(new, d.Name)
				}
			}
			if st.Agreed != c.want || strings.Join(new, " ") != c.new || (st.Stale != nil) != (c.new != "") {
				t.Errorf("%s, %s: agreed %v, %+v", name, c.what, st.Agreed, st.Stale)
			}
			if !c.want {
				if err := r.Use(ctx, readerSomnus, false); reason(err) != reasonNotCompared {
					t.Errorf("%s, %s: %v", name, c.what, err)
				}
			}
		}
	}
	// It can still be insisted on, and going back needs nothing.
	r.configure(ctx, auths, append(two[:2:2], device(3)))
	if err := r.Use(ctx, readerSomnus, true); err != nil || r.current() != readerSomnus || r.Status(ctx).Stale != nil {
		t.Fatalf("%v", err)
	}
	if err := r.Use(ctx, readerExporter, false); err != nil || r.current() != readerExporter {
		t.Fatalf("%v", err)
	}
	r.configure(ctx, auths, two)
	if err := r.Use(ctx, readerSomnus, false); err != nil {
		t.Fatalf("%v", err)
	}
}

// What Somnus itself reads changes over with the rest, and an installation
// that had somnus-snmp read the ports before 2.3.2 has the rest compared first.
func TestWhatSomnusReadsItself(t *testing.T) {
	t.Parallel()
	dir, ctx := t.TempDir(), context.Background()
	agent, err := snmptest.Listen("127.0.0.1:0", "word", map[string]snmptest.Value{
		"1.3.6.1.2.1.1.2.0": {Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.9.1.1208"},
		"1.3.6.1.2.1.1.3.0": {Type: gosnmp.TimeTicks, Value: uint32(5000)},
		"1.3.6.1.2.1.1.5.0": {Type: gosnmp.OctetString, Value: []byte("sw")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	at := netip.MustParseAddrPort(agent.Addr().String())
	plan := collect.Plan{Workspaces: []collect.Workspace{{ID: "ev", Targets: []collect.Target{{Address: at.Addr(), Port: at.Port(), Credential: snmp.Credentials{Version: "2c", Community: "word"},
		Capabilities: map[string]bool{snmp.CapSystem: true}}}}}}
	var by []string // which program was asked
	var mu sync.Mutex
	asked := func(name string) snmp.Dialer {
		return func(ctx context.Context, to netip.AddrPort, cred snmp.Credentials, lim snmp.Limits) (snmp.Device, error) {
			mu.Lock()
			defer mu.Unlock()
			by = append(by, name)
			return snmp.DialOwn(ctx, to, cred, lim)
		}
	}
	exporter, somnus := newProgram(t), newProgram(t)
	reader := func() *snmpReader {
		r, _ := testReader(t, dir, exporter, somnus)
		r.dial = map[string]snmp.Dialer{readerExporter: asked("own"), readerSomnus: asked("somnus")}
		return r
	}
	read := func(r *snmpReader) []string {
		t.Helper()
		mu.Lock()
		by = nil
		mu.Unlock()
		d, err := r.Dial(ctx, at, snmp.Credentials{Version: "2c", Community: "word"}, snmp.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		if got := d.Collect(ctx, snmp.Collector{}, map[string]bool{snmp.CapSystem: true}); got.System.SysName != "sw" {
			t.Fatalf("%+v", got)
		}
		_ = d.Close()
		time.Sleep(100 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(by)
	}
	if err := os.MkdirAll(filepath.Join(dir, "snmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "snmp", "reader.json"), []byte(`{"reader":"somnus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := reader()
	r.configure(ctx, nil, []infra.SNMPTarget{{WorkspaceID: "ev", Job: infra.PortJob, Address: "127.0.0.1", Name: "core"}})
	r.followDevices(plan)
	if st := r.Status(ctx); !st.Partly || st.Reader != readerSomnus || st.Agreed || r.label() != readerSomnus {
		t.Fatalf("%+v", st)
	}
	if got := read(r); !slices.Equal(got, []string{"own"}) {
		t.Fatalf("not changed over: %v", got)
	}
	if err := r.Use(ctx, readerSomnus, false); reason(err) != reasonNotCompared {
		t.Fatalf("%v", err)
	}
	if err := r.Compare(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := read(r); !slices.Equal(got, []string{"own", "somnus"}) {
		t.Fatalf("beside each other: %v", got)
	}
	st := r.Status(ctx)
	if c := st.Comparison; c == nil || len(c.Devices) != 1 || c.Devices[0].Name != "core" || c.Devices[0].Reads != 1 || st.Compared != readerSomnus {
		t.Fatalf("%+v", st.Comparison)
	}
	if err := r.Use(ctx, readerSomnus, true); err != nil {
		t.Fatal(err)
	}
	for range 2 { // and after a restart
		if st := r.Status(ctx); st.Partly || st.Reader != readerSomnus {
			t.Fatalf("%+v", st)
		}
		if got := read(r); !slices.Equal(got, []string{"somnus"}) {
			t.Fatalf("%v", got)
		}
		r = reader()
	}
	if err := r.Use(ctx, readerExporter, false); err != nil || r.label() != "" {
		t.Fatal(err)
	}
	if got := read(r); !slices.Equal(got, []string{"own"}) {
		t.Fatalf("back again: %v", got)
	}
	if snmpread.JobInventory != collect.ClassInventory || snmpread.JobFDB != collect.ClassFDB || snmpread.JobARP != collect.ClassARP {
		t.Fatal("what a comparison waits for is brought forward by these names")
	}
	// Agreed is of all that is read.
	r.followDevices(plan)
	r.configure(ctx, nil, []infra.SNMPTarget{{WorkspaceID: "ev", Job: infra.PortJob, Address: "127.0.0.1", Name: "core"}})
	last := &comparisonResult{Reader: readerSomnus, Verdict: snmpread.Same, To: time.Now()}
	all := r.compareTargets()
	r.file.Last, r.file.Compared = last, comparedOf(all[:1])
	if ok, st := r.agreed(); ok || st == nil || st.Reason != staleMore || len(all) != 2 {
		t.Fatalf("only the ports: %v %+v %+v", ok, st, all)
	}
	r.file.Compared = comparedOf(all[1:])
	if ok, st := r.agreed(); ok || st == nil || st.Reason != staleChanged {
		t.Fatalf("only the rest: %v %+v", ok, st)
	}
	r.file.Compared = comparedOf(all)
	if ok, _ := r.agreed(); !ok {
		t.Fatal("both")
	}
}

// The instant query returns the latest interface scrape timestamp per device.
type readingSamples struct {
	storedUp
	ports []prom.RawSeries
	err   error
}

func (s readingSamples) QueryInstant(context.Context, string, time.Time) ([]prom.RawSeries, error) {
	return s.ports, s.err
}

func TestReaderNeedsFreshInterfaceEvidence(t *testing.T) {
	r, _ := testReader(t, t.TempDir(), newProgram(t), newProgram(t))
	now := time.Unix(1800000000, 500000000)
	r.now = func() time.Time { return now }
	const addr = "192.0.2.5"
	r.targets = []infra.SNMPTarget{
		{Job: infra.WANJob, Address: addr, WorkspaceID: "a"},
		{Job: infra.UptimeJob, Address: addr, WorkspaceID: "a"},
	}
	sec := float64(now.UnixMilli()) / 1000
	wan := map[string]string{"job": infra.WANJob, "workspace_id": "a", "instance": addr}
	uptime := prom.RawSeries{Labels: map[string]string{"job": infra.UptimeJob, "workspace_id": "a", "target_ip": addr}, Samples: []prom.Sample{{T: sec - 300, V: 1}}}
	for _, tc := range []struct {
		name             string
		age, up, portAge float64
		ok, failed       int
	}{
		{"missing job", 0, 0, 0, 0, 0},
		{"up without ports", 5, 1, 0, 0, 0},
		{"ports from older scrape", 5, 1, 15, 0, 0},
		{"stale success", 120, 1, 120, 0, 0},
		{"stale failure", 120, 0, 0, 0, 0},
		{"future", -1, 1, -1, 0, 0},
		{"failed scrape", 5, 0, 15, 0, 1},
		{"recovered", 5, 1, 5, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := readingSamples{storedUp: storedUp{uptime}}
			if tc.age != 0 {
				s.storedUp = append(s.storedUp, prom.RawSeries{Labels: wan, Samples: []prom.Sample{{T: sec - tc.age, V: tc.up}}})
			}
			if tc.portAge != 0 {
				s.ports = []prom.RawSeries{{Labels: wan, Samples: []prom.Sample{{T: sec, V: sec - tc.portAge}}}}
			}
			r.stored = s
			got := r.Status(context.Background()).Reading
			if !got.Known || got.Total != 1 || got.OK != tc.ok || len(got.Failing) != tc.failed {
				t.Fatalf("%+v", got)
			}
		})
	}
	r.stored = readingSamples{storedUp: storedUp{uptime}, err: errors.New("query failed")}
	if r.Status(context.Background()).Reading.Known {
		t.Fatal("query failure is unknown")
	}
}
