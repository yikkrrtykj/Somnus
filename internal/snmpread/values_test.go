package snmpread

import (
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

func TestAnswersOfBothProgramsReadTheSame(t *testing.T) {
	exporter := `# HELP ifHCInOctets The total number of octets - 1.3.6.1.2.1.31.1.1.1.6
# TYPE ifHCInOctets counter
ifHCInOctets{ifAlias="a \"b\", {c}\\\n",ifDescr="",ifIndex="7",ifName="eth7"} 9.007199254740991e+15
# TYPE ifMtu gauge
ifMtu{ifIndex="7"} 1500
# TYPE snmp_scrape_duration_seconds gauge
snmp_scrape_duration_seconds{module="if_mib"} 0.02
`
	own := `# TYPE ifHCInOctets counter
ifHCInOctets{ifIndex="7",ifAlias="a \"b\", {c}\\\n",ifDescr="",ifName="eth7"} 9007199254740991
`
	a, err := parsePage(exporter, "if_mib")
	if err != nil {
		t.Fatal(err)
	}
	b, err := parsePage(own, "if_mib")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("%v %v", a, b)
	}
	for k, v := range a {
		if b[k] != v || rowOf(k) != "7" {
			t.Fatalf("%q: %v and %v", k, v, b)
		}
	}
	for _, bad := range []string{"ifHCInOctets", "ifHCInOctets x", `ifHCInOctets{ifIndex="1 5`, `ifHCInOctets{ifIndex} 5`, " 5"} {
		if v, err := parsePage(bad, "if_mib"); err == nil {
			t.Errorf("%q read as %v", bad, v)
		}
	}
}

// The serial numbers of a cluster are values as well: another one differs.
func TestWatchGuardOfBothPrograms(t *testing.T) {
	page := func(serial string) string {
		return "wgSystemCpuUtil1 1250\nmemTotalReal 4.0e+06\nwgClusterEnabled 1\nwgFirstMemberId{wgFirstMemberId=\"" + serial + "\"} 1\nwgFirstMemberRole 3\nwgClusterOther 5\n"
	}
	at := time.Unix(1000, 0)
	stored, err := parsePage(page("SYN-A"), "watchguard")
	if err != nil || len(stored) != 5 {
		t.Fatalf("%v %v", stored, err)
	}
	before, after := scrape{at: at, got: stored}, scrape{at: at.Add(time.Minute), got: stored}
	for serial, differ := range map[string]int{"SYN-A": 0, "SYN-C": 1} {
		read, err := parsePage(page(serial), "watchguard")
		if err != nil {
			t.Fatal(err)
		}
		if _, wrong := compare("watchguard", read, at.Add(30*time.Second), before, &after); (len(wrong) > 0) != (differ > 0) {
			t.Errorf("%s: %v", serial, wrong)
		}
	}
}

func p(v float64) *float64 { return &v }

func TestWhatFits(t *testing.T) {
	none := (*float64)(nil)
	for _, c := range []struct {
		name string
		how  kind
		v    float64
		b, a *float64
		want bool
	}{
		{"state before", state, 1, p(1), p(2), true},
		{"state after", state, 2, p(1), p(2), true},
		{"state neither", state, 3, p(1), p(2), false},
		{"counter between", counter, 15, p(10), p(20), true},
		{"counter still", counter, 10, p(10), p(10), true},
		{"counter low", counter, 9, p(10), p(20), false},
		{"counter high", counter, 21, p(10), p(20), false},
		{"counter restarted, before it", counter, 101, p(100), p(5), true},
		{"counter restarted, after it", counter, 3, p(100), p(5), true},
		{"counter restarted, neither", counter, 50, p(100), p(5), false},
		{"counter, port went down", counter, 11, p(10), none, true},
		{"counter, port went down, low", counter, 9, p(10), none, false},
		{"counter, port came up", counter, 9, none, p(10), true},
		{"counter, port came up, high", counter, 11, none, p(10), false},
		{"counter out of nowhere", counter, 0, none, none, false},
		{"cpu moves", percent, 45, p(20), p(30), true},
		{"cpu no percentage", percent, 4500, p(20), p(30), false},
		{"cpu far off", percent, 95, p(20), p(30), false},
		{"cpu in 0.01 percent moves", hundredths, 4500, p(2000), p(3000), true},
		{"cpu in 0.01 percent far off", hundredths, 9500, p(2000), p(3000), false},
		{"cpu in 0.01 percent, too much", hundredths, 10_100, p(9900), p(10_000), false},
		{"memory", amount, 1050, p(1000), p(1000), true},
		{"memory far off", amount, 500, p(1000), p(1000), false},
	} {
		if got := fits(c.how, c.v, c.b, c.a, time.Minute); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	for v, want := range map[float64]bool{16_000: true, 15_500: true, 10_000: false, 60_000: false} {
		if fits(clock, v, p(10_000), nil, time.Minute) != want {
			t.Errorf("uptime %v a minute after 10000: %v", v, !want)
		}
	}
	if !fits(clock, 5000, p(clockWrap-1000), nil, time.Minute) {
		t.Error("uptime passes 497 days")
	}
}

func TestPortsThatComeAndGo(t *testing.T) {
	at := time.Unix(1000, 0)
	up := func(i, status string, octets float64) Values {
		v := Values{`ifOperStatus{ifIndex="` + i + `"}`: 2}
		if status == "up" {
			v[`ifOperStatus{ifIndex="`+i+`"}`] = 1
			v[`ifHCInOctets{ifIndex="`+i+`"}`] = octets
		}
		return v
	}
	before := scrape{at: at, got: up("1", "up", 100)}
	after := scrape{at: at.Add(30 * time.Second), got: up("1", "down", 0)}
	for _, read := range []Values{up("1", "up", 120), up("1", "down", 0)} {
		if n, wrong := compare("switch_port", read, at, before, &after); len(wrong) != 0 || n == 0 {
			t.Errorf("%v: %v", read, wrong)
		}
	}
	// Up all the time, and its counter is missing; a port that is not there.
	after.got = up("1", "up", 200)
	n, wrong := compare("switch_port", Values{`ifOperStatus{ifIndex="1"}`: 1, `ifOperStatus{ifIndex="2"}`: 1}, at, before, &after)
	if n != 3 || len(wrong) != 2 {
		t.Fatalf("%d %v", n, wrong)
	}
	if d := wrong[`ifHCInOctets{ifIndex="1"}`]; d.Read != nil || len(d.Stored) != 2 || d.Port != "1" || d.Metric != "ifHCInOctets" {
		t.Errorf("%+v", d)
	}
	if d := wrong[`ifOperStatus{ifIndex="2"}`]; d.Read == nil || len(d.Stored) != 0 {
		t.Errorf("%+v", d)
	}
}

func TestStoredSamplesByRead(t *testing.T) {
	l := func(name string) map[string]string {
		return map[string]string{"__name__": name, "job": "infra-switch-snmp", "instance": "sw", "target_ip": "192.0.2.1", "workspace_id": "ev"}
	}
	name := l("sysName")
	name["sysName"] = "sw-1"
	got := scrapesOf([]prom.RawSeries{
		{Labels: l("up"), Samples: []prom.Sample{{T: 610.5, V: 0}, {T: 10.5, V: 1}}},
		{Labels: l("scrape_duration_seconds"), Samples: []prom.Sample{{T: 10.5, V: 0.25}}},
		{Labels: l("sysUpTime"), Samples: []prom.Sample{{T: 10.5, V: 77}}},
		{Labels: name, Samples: []prom.Sample{{T: 10.5, V: 1}}},
	})
	if len(got) != 2 || !got[0].ok || got[1].ok || got[0].took != 250*time.Millisecond || got[0].got["sysUpTime{}"] != 77 || got[0].got[`sysName{sysName="sw-1"}`] != 1 {
		t.Fatalf("%+v", got)
	}
}
