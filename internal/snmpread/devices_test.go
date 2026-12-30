package snmpread

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	snmptest.StopSomnus()
	os.Exit(code)
}

// otherProgram is somnus-snmp when snmptest.SomnusEnv names it.
func otherProgram(t *testing.T) snmp.Dialer {
	at, err := snmptest.Somnus()
	if err != nil {
		t.Fatal(err)
	}
	if at == "" {
		return snmp.DialOwn
	}
	return snmp.NewSomnus(at).Dial
}

// altered reads as the program below it, but for what change does.
type altered struct {
	snmp.Device
	change func(*snmp.Report)
}

func (a altered) Collect(ctx context.Context, c snmp.Collector, caps map[string]bool) snmp.Report {
	r := a.Device.Collect(ctx, c, caps)
	a.change(&r)
	return r
}

// bench is one switch, read by this program and compared with other.
type bench struct {
	t     *testing.T
	agent *snmptest.Agent
	table map[string]snmptest.Value
	c     *Comparison
	at    netip.AddrPort
	memo  snmp.Memo
	job   string
	// between runs before the other program reads.
	between func()
}

var inventory = map[string]bool{snmp.CapSystem: true, snmp.CapIfMIB: true, snmp.CapEntity: true, snmp.CapStackWise: true, snmp.CapLLDP: true, snmp.CapCDP: true}

func newBench(t *testing.T, job string, change func(*snmp.Report)) *bench {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "fixtures", "v2", "b1-snmp", "synthetic-cisco-stack.snmprec"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	table, err := snmptest.ParseSnmprec(f)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := snmptest.Listen("127.0.0.1:0", "bench", table)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Close() })
	dial := otherProgram(t)
	b := &bench{t: t, agent: agent, table: table, at: netip.MustParseAddrPort(agent.Addr().String()), job: job}
	b.c = start(context.Background(), broken{}, "127.0.0.1:1", func(ctx context.Context, to netip.AddrPort, cred snmp.Credentials, lim snmp.Limits) (snmp.Device, error) {
		if b.between != nil {
			b.between()
		}
		d, err := dial(ctx, to, cred, lim)
		if err != nil || change == nil {
			return d, err
		}
		return altered{d, change}, nil
	}, []Target{{Job: job, Address: "127.0.0.1", Name: "sw", Every: DeviceEvery}}, time.Millisecond)
	t.Cleanup(b.c.Stop)
	return b
}

// run is one run of the program in use; it returns once the other one has
// answered too.
func (b *bench) run(edit ...func()) Device {
	b.t.Helper()
	for _, f := range edit {
		f()
		b.agent.SetTable(b.table)
	}
	time.Sleep(40 * time.Millisecond) // deviceRest here
	lim := snmp.DefaultLimits()
	lim.RequestTimeout, lim.Retries = 50*time.Millisecond, 0
	cred := snmp.Credentials{Version: "2c", Community: "bench"}
	d, err := snmp.DialOwn(context.Background(), b.at, cred, lim)
	if err != nil {
		b.t.Fatal(err)
	}
	d = b.c.Watch(d, b.at, cred, lim)
	caps := map[string]bool{snmp.CapSystem: true, b.job: true}
	if b.job == JobInventory {
		caps = inventory
	}
	d.Collect(context.Background(), snmp.Collector{Memo: &b.memo, MaxNeighbors: 100, Hardware: true}, caps)
	_ = d.Close()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		b.c.mu.Lock()
		asking := len(b.c.asking)
		b.c.mu.Unlock()
		if asking == 0 {
			break
		}
	}
	return b.c.Report().Devices[0]
}

func TestDevicesThatAgree(t *testing.T) {
	for _, job := range []string{JobInventory, JobFDB, JobARP} {
		b := newBench(t, job, nil)
		time.Sleep(40 * time.Millisecond)
		if w := b.c.Wanted(); len(w) != 1 || w[0].Job != job || len(b.c.Wanted()) != 0 {
			t.Fatalf("%s: %+v", job, w)
		}
		if d := b.run(); d.State != Waiting || d.Reads != 1 {
			t.Fatalf("%s: one read: %+v", job, d)
		}
		// Up for longer, and a port, a MAC and an address changed.
		d := b.run(func() {
			b.table["1.3.6.1.2.1.2.2.1.8.10102"] = snmptest.Value{Type: gosnmp.Integer, Value: 2}
			delete(b.table, "1.3.6.1.2.1.17.7.1.2.2.1.2.20.2.0.0.0.0.1")
		})
		if d.State != Same || d.Once != 0 || d.Values < 10 {
			t.Fatalf("%s: %+v", job, d)
		}
		time.Sleep(40 * time.Millisecond)
		if w := b.c.Wanted(); len(w) != 0 {
			t.Fatalf("%s: nothing waits: %+v", job, w)
		}
	}
}

func TestDevicesThatDiffer(t *testing.T) {
	b := newBench(t, JobInventory, func(r *snmp.Report) {
		r.System.SysName = "another"
		if len(r.Interfaces) > 1 {
			r.Interfaces[0].OperStatus += 3
			r.Interfaces = slices.Delete(r.Interfaces, 1, 2)
		}
	})
	var d Device
	for range 3 {
		d = b.run()
	}
	if d.State != Differs || b.c.Report().Verdict != Differs {
		t.Fatalf("%+v", d)
	}
	found := map[string]Difference{}
	for _, x := range d.Differences {
		found[x.Metric+" "+x.Port] = x
	}
	name := found["system.name "]
	if name.Read != "another" || len(name.Stored) != 2 || found["interfaces.oper_status 1001"].Read == nil && len(found) < 8 {
		t.Fatalf("%+v", d.Differences)
	}
}

// What moves while the two read is no difference: it fits one of the runs
// around it.
func TestDeviceThatMoves(t *testing.T) {
	b := newBench(t, JobInventory, nil)
	b.run()
	moved := 0
	for range 6 {
		// After the run and before the other program reads.
		b.between = func() {
			moved++
			b.table["1.3.6.1.2.1.2.2.1.8.10102"] = snmptest.Value{Type: gosnmp.Integer, Value: 1 + moved%2}
			b.agent.SetTable(b.table)
		}
		if d := b.run(); d.State == Differs || d.Once != 0 {
			t.Fatalf("%+v", d)
		}
	}
	if moved < 3 {
		t.Fatal(moved)
	}
}

func TestDevicesThatDoNotAnswer(t *testing.T) {
	b := newBench(t, JobFDB, func(r *snmp.Report) { *r = snmp.Report{Error: snmp.ErrTimeout} })
	b.run()
	if d := b.run(); d.State != Unread || d.Why != "timeout" || d.Missed != 2 {
		t.Fatalf("only the other one fails: %+v", d)
	}
	b = newBench(t, JobFDB, nil)
	b.agent.SetMode(snmptest.Silent)
	b.run()
	if d := b.run(); d.State != Silent {
		t.Fatalf("nobody gets an answer: %+v", d)
	}
}

// A run that asks something else says nothing about a read that waits.
func TestDevicesOfOtherQuestions(t *testing.T) {
	p := &asked{signature: "x", read: facts{of: map[fact]any{{"optics.dbm", "1"}: -4.0, {"arp.mac", "a"}: "1", {"system.started", ""}: 100.0}, status: map[string]string{}},
		before: facts{of: map[fact]any{{"optics.dbm", "1"}: -9.0, {"arp.mac", "a"}: "2", {"system.started", ""}: 90.0}, status: map[string]string{}}}
	p.values, p.wrong = p.read.against(p.before)
	if len(p.wrong) != 3 {
		t.Fatal(p.wrong)
	}
	after := facts{of: map[fact]any{{"optics.dbm", "1"}: -2.0, {"arp.mac", "a"}: "1", {"system.started", ""}: 91.0}, status: map[string]string{}}
	if w := stillWrong(p, after); len(w) != 1 || w["system.started\x00"].Read == nil {
		t.Fatalf("%+v", w)
	}
	// A part that could not be read is that, and not each of its values.
	lost := facts{of: map[fact]any{{"arp.mac", "a"}: "1", {"sections", "arp"}: "timeout"}, status: map[string]string{"arp": "timeout"}}
	full := facts{of: map[fact]any{{"arp.mac", "a"}: "1", {"arp.mac", "b"}: "1", {"sections", "arp"}: "complete"}, status: map[string]string{"arp": "complete"}}
	if _, w := lost.against(full); len(w) != 1 || w[0].metric != "sections" {
		t.Fatalf("%+v", w)
	}
}
