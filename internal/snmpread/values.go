// Package snmpread compares the two programs that can read switches and
// firewalls for Prometheus: the SNMP Exporter and somnus-snmp. One of them is
// in use and Prometheus stores what it reads. The other one is asked the same
// questions halfway between two of those reads, and every value has to fit
// between the stored one before and the stored one after: a state is one of
// the two, a counter lies between them. The devices are asked by the second
// program only as often as Prometheus asks the first.
package snmpread

import (
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

// kind says how two readings of one metric are compared.
type kind int

const (
	state      kind = iota // one of the two stored values
	counter                // between them; it may start again from zero
	percent                // CPU: changes from read to read
	hundredths             // the same in 0.01 percent
	amount                 // memory in use: changes a little
	clock                  // sysUpTime: goes on with the time, 1/100 s
)

// metrics are the ones Somnus uses, by module. The SNMP Exporter answers for
// more than these of a firewall; the rest is not stored either.
var metrics = map[string]map[string]kind{
	"if_mib":        interfaces,
	"switch_port":   interfaces,
	"system_uptime": {"sysUpTime": clock, "sysName": state},
	"hillstone_ha":  {"sysHAStatus": state, "sysTotalMemory": state, "sysCurMemory": amount, "sysCPU": percent},
	"watchguard": {"sysUpTime": clock, "wgSystemCpuUtil1": hundredths, "memTotalReal": state, "memAvailReal": amount, "memBuffer": amount, "memCached": amount, "memSysAvail": amount,
		"wgClusterEnabled": state, "wgFirstMemberId": state, "wgFirstMemberRole": state, "wgSecondMemberId": state, "wgSecondMemberRole": state},
	"cisco_resources": {"cpmCPUTotal5min": percent, "cpmCPUTotal5minRev": percent, "ciscoMemoryPoolUsed": amount, "ciscoMemoryPoolFree": amount},
}

var interfaces = map[string]kind{
	"ifAdminStatus": state, "ifOperStatus": state, "ifHighSpeed": state, "ifCounterDiscontinuityTime": state,
	"ifHCInOctets": counter, "ifHCOutOctets": counter, "ifInErrors": counter, "ifOutErrors": counter, "ifInDiscards": counter, "ifOutDiscards": counter,
}

const (
	percentRoom = 30.0
	amountRoom  = 0.10
	clockRoom   = 15 * time.Second
	// clockWrap: sysUpTime is a 32-bit number.
	clockWrap = 1 << 32
)

// Values of one read: "name{label="value",...}" (labels in order, empty ones
// left out, as Prometheus stores them) to the number.
type Values map[string]float64

// half reports a read with ports that are up but without any counter.
func (v Values) half() bool {
	up := false
	for k, n := range v {
		name, _, _ := strings.Cut(k, "{")
		if interfaces[name] == counter {
			return false
		}
		up = up || name == "ifOperStatus" && n == 1
	}
	return up
}

func seriesKey(name string, labels map[string]string) string {
	names := make([]string, 0, len(labels))
	for k, v := range labels {
		if v != "" {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(name)
	b.WriteByte('{')
	for i, k := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k + "=" + strconv.Quote(labels[k]))
	}
	b.WriteByte('}')
	return b.String()
}

func nameOf(key string) string {
	name, _, _ := strings.Cut(key, "{")
	return name
}

var errPage = errors.New("the answer cannot be read")

// parsePage reads the answer of either program (Prometheus text format) and
// keeps the metrics of the module.
func parsePage(page, module string) (Values, error) {
	want := metrics[module]
	out := Values{}
	for line := range strings.Lines(page) {
		line = strings.TrimRight(line, "\n")
		if line == "" || line[0] == '#' {
			continue
		}
		at := strings.IndexAny(line, "{ ")
		if at <= 0 {
			return nil, errPage
		}
		name, rest := line[:at], line[at:]
		if _, ok := want[name]; !ok {
			continue
		}
		labels := map[string]string{}
		if rest[0] == '{' {
			var ok bool
			if labels, rest, ok = parseLabels(rest[1:]); !ok {
				return nil, errPage
			}
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(rest), 64)
		if err != nil {
			return nil, errPage
		}
		out[seriesKey(name, labels)] = v
	}
	return out, nil
}

// parseLabels reads name="value",... up to and with the closing brace.
func parseLabels(s string) (map[string]string, string, bool) {
	labels := map[string]string{}
	for {
		if rest, ok := strings.CutPrefix(s, "}"); ok {
			return labels, rest, true
		}
		name, rest, ok := strings.Cut(s, `="`)
		if !ok {
			return nil, "", false
		}
		var v strings.Builder
		for i := 0; ; i++ {
			if i >= len(rest) {
				return nil, "", false
			}
			c := rest[i]
			if c == '"' {
				s = strings.TrimPrefix(rest[i+1:], ",")
				break
			}
			if c == '\\' && i+1 < len(rest) {
				i++
				if c = rest[i]; c == 'n' {
					c = '\n'
				}
			}
			v.WriteByte(c)
		}
		labels[name] = v.String()
	}
}

// scrape is one read Prometheus made of a target.
type scrape struct {
	at   time.Time
	took time.Duration
	ok   bool
	got  Values
}

// ownLabels are put on by Prometheus and are not the device's.
var ownLabels = map[string]bool{"__name__": true, "job": true, "instance": true, "target_ip": true, "workspace_id": true, "display_name": true}

// scrapesOf sorts what Prometheus stored of one target by read. All samples
// of a read carry its time.
func scrapesOf(raw []prom.RawSeries) []scrape {
	byTime := map[int64]*scrape{}
	at := func(t float64) *scrape {
		ms := int64(math.Round(t * 1000))
		s := byTime[ms]
		if s == nil {
			s = &scrape{at: time.UnixMilli(ms), got: Values{}}
			byTime[ms] = s
		}
		return s
	}
	for _, r := range raw {
		name := r.Labels["__name__"]
		labels := map[string]string{}
		for k, v := range r.Labels {
			if !ownLabels[k] {
				labels[k] = v
			}
		}
		key := seriesKey(name, labels)
		for _, p := range r.Samples {
			switch s := at(p.T); name {
			case "up":
				s.ok = p.V == 1
			case "scrape_duration_seconds":
				s.took = time.Duration(p.V * float64(time.Second))
			default:
				s.got[key] = p.V
			}
		}
	}
	out := make([]scrape, 0, len(byTime))
	for _, s := range byTime {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// Difference is a value the two programs do not agree on.
type Difference struct {
	Metric string `json:"metric"`
	// Port is the ifIndex, or the row of another table ("" for one value of
	// the whole device).
	Port string `json:"port,omitempty"`
	// Stored is what the program in use read before and after, Read what the
	// other one read between: numbers, or what Somnus itself reads as text;
	// nil where there is no value.
	Stored []any `json:"stored"`
	Read   any   `json:"read"`
}

// compare holds a read against the stored one before it and, unless nil, the
// one after it. It returns how many values it compared and the keys that do
// not fit.
func compare(module string, read Values, at time.Time, before scrape, after *scrape) (int, map[string]Difference) {
	n, wrong := 0, map[string]Difference{}
	keys := map[string]bool{}
	for k := range read {
		keys[k] = true
	}
	for k := range before.got {
		keys[k] = true
	}
	for key := range keys {
		how, used := metrics[module][nameOf(key)]
		if !used {
			continue
		}
		var b, a *float64
		if x, ok := before.got[key]; ok {
			b = &x
		}
		if after != nil {
			if x, ok := after.got[key]; ok {
				a = &x
			}
		}
		v, have := read[key]
		// A port that came up or went down meanwhile has values on one side
		// only: neither having nor missing them is wrong then.
		if !have && (b == nil || after != nil && a == nil) {
			continue
		}
		n++
		if have && fits(how, v, b, a, at.Sub(before.at)) {
			continue
		}
		d := Difference{Metric: nameOf(key), Port: rowOf(key), Stored: []any{}}
		for _, x := range []*float64{b, a} {
			if x != nil {
				d.Stored = append(d.Stored, *x)
			}
		}
		if have {
			d.Read = v
		}
		wrong[key] = d
	}
	return n, wrong
}

// fits holds v against the stored values before (b) and after (a) it; nil
// where there is none. later is the time since b.
func fits(how kind, v float64, b, a *float64, later time.Duration) bool {
	if b == nil && a == nil {
		return false
	}
	if how == counter {
		// Started again in between: what holds is one of the two.
		again := b != nil && a != nil && *a < *b
		over, under := b == nil || v >= *b, a == nil || v <= *a
		return over && under || again && (over || under)
	}
	if b == nil {
		b = a
	}
	if a == nil {
		a = b
	}
	low, high := min(*b, *a), max(*b, *a)
	switch how {
	case percent:
		return v >= max(0, low-percentRoom) && v <= min(100, high+percentRoom)
	case hundredths:
		return v >= max(0, low-100*percentRoom) && v <= min(100*100, high+100*percentRoom)
	case amount:
		return v >= low*(1-amountRoom) && v <= high*(1+amountRoom)
	case clock:
		off := math.Abs(math.Mod(v-*b-float64(later.Milliseconds()/10), clockWrap))
		return min(off, clockWrap-off) <= float64(clockRoom.Milliseconds()/10)
	}
	return v == *b || v == *a
}

// rowOf takes the row out of a key: ifIndex, or the only label of a table.
func rowOf(key string) string {
	_, rest, _ := strings.Cut(key, "{")
	labels, _, ok := parseLabels(rest)
	if !ok {
		return ""
	}
	if i := labels["ifIndex"]; i != "" {
		return i
	}
	if len(labels) == 1 {
		for k, v := range labels {
			if k != nameOf(key) {
				return v
			}
		}
	}
	return ""
}
