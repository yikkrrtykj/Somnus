package main

import (
	"bytes"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

type labels map[string]string

func (l labels) with(more labels) labels {
	out := maps.Clone(l)
	maps.Copy(out, more)
	return out
}

func (l labels) String() string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(l)) {
		parts = append(parts, fmt.Sprintf(`%s="%s"`, k, l[k]))
	}
	return strings.Join(parts, ",")
}

type sample struct {
	t int
	v float64
}

func (s sample) value() string {
	if s.v == math.Trunc(s.v) {
		return strconv.FormatFloat(s.v, 'f', 0, 64)
	}
	return strconv.FormatFloat(s.v, 'g', -1, 64)
}

type series struct {
	labels  string
	samples []sample
}

// metrics are the series of an OpenMetrics file by the name of the metric.
type metrics map[string][]series

func (m metrics) add(name string, l labels, samples []sample) {
	key := l.String()
	for _, s := range m[name] {
		if s.labels == key {
			panic(fmt.Sprintf("%s{%s} twice", name, key))
		}
	}
	m[name] = append(m[name], series{key, samples})
}

func (m metrics) render() []byte {
	var out bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&out, "# TYPE %s gauge\n", name)
		for _, s := range m[name] {
			for _, x := range s.samples {
				fmt.Fprintf(&out, "%s{%s} %s %d\n", name, s.labels, x.value(), x.t)
			}
		}
	}
	out.WriteString("# EOF\n")
	return out.Bytes()
}

// each is one sample every step seconds from start until before stop.
func each(start, stop, step int, v func(t int) float64) []sample {
	var out []sample
	for t := start; t < stop; t += step {
		out = append(out, sample{t, v(t)})
	}
	return out
}

func always(v float64) func(int) float64 { return func(int) float64 { return v } }

func without(samples []sample, gone func(t int) bool) []sample {
	return slices.DeleteFunc(slices.Clone(samples), func(s sample) bool { return gone(s.t) })
}

func utc(hour int) int {
	return int(time.Date(2026, 11, 20, hour, 0, 0, 0, time.UTC).Unix())
}

// promHistory is the data of the B0-4 test: 08:00 to 12:00.
//   - 192.0.2.80 ifIndex 5 is used by an earlier event until 10:00 and by a
//     later event from 10:00 (same label set: the counter drops at 10:00);
//   - later event: in 3000 B/s with a 20-minute gap (11:00-11:20) and a
//     counter reset at 11:40; out flat (real zero traffic);
//   - up{job="snmp"} with a real outage (0) 09:00-09:30, ending at 11:50;
//   - decoys: up{job="blackbox"} for the same instance (must not be read),
//     another instance, and an instance scraped by two SNMP jobs (ambiguous);
//   - gauge lookback (B0-R01): up{instance="192.0.2.88"} is 0 for the earlier
//     holder until 09:59 and 1 for the later holder only from 10:03, so an
//     instant selector at 10:00-10:02 would return the earlier holder's value;
//   - B1-R01 mixed template (V1 infra-switch-ifmib, address in target_ip):
//     192.0.2.84 ifIndex 7 is the earlier holder's until 09:59 (counter near
//     9e9), the later holder's from 10:03 (no sample 10:00-10:02), which
//     reboots at 11:00 (counter and sysUpTime restart) and misses polls
//     11:20-11:29;
//   - 192.0.2.86 ifIndex 9 is one port of one switch that is called "office"
//     until 10:29:30 and "core-1" from 10:30 (10:00-11:00 only).
func promHistory() []byte {
	const step = 60
	start, reuse, eleven, end := utc(8), utc(10), utc(11), utc(12)
	m := metrics{}
	// rate in bytes per second.
	counter := func(rate, from, to, base int) []sample {
		return each(from, to, step, func(t int) float64 { return float64(base + rate*(t-from)) })
	}

	port := labels{"instance": "192.0.2.80", "ifIndex": "5", "job": "snmp"}
	reset := eleven + 40*60
	later := append(counter(3000, reuse, reset, 0), counter(3000, reset, end, 0)...)
	later = without(later, func(t int) bool { return t >= eleven && t < eleven+20*60 })
	m.add("ifHCInOctets", port, append(counter(1000, start, reuse, 5_000_000), later...))
	m.add("ifHCOutOctets", port, append(counter(500, start, reuse, 1_000_000), counter(0, reuse, end, 42)...))
	m.add("up", labels{"instance": "192.0.2.80", "job": "snmp"}, each(start, eleven+50*60, step, func(t int) float64 {
		if t >= utc(9) && t < utc(9)+30*60 {
			return 0
		}
		return 1
	}))
	m.add("up", labels{"instance": "192.0.2.80", "job": "blackbox"}, each(start, end, step, always(0)))
	m.add("ifHCInOctets", labels{"instance": "192.0.2.81", "ifIndex": "5", "job": "snmp"}, counter(9999, start, end, 0))
	for _, job := range []string{"snmp", "snmp_dup"} {
		m.add("ifHCInOctets", labels{"instance": "192.0.2.90", "ifIndex": "1", "job": job}, counter(100, start, end, 0))
		m.add("ifHCOutOctets", labels{"instance": "192.0.2.90", "ifIndex": "1", "job": job}, counter(100, start, end, 0))
	}
	m.add("up", labels{"instance": "192.0.2.88", "job": "snmp"}, append(each(start, reuse, step, always(0)), each(reuse+180, end, step, always(1))...))

	// B1-R01: V1 job names and label positions (prometheus-gen-config.sh).
	missed := func(t int) bool { return t >= eleven+20*60 && t < eleven+30*60 }
	second := reuse + 180
	rebooting := func(rate int) []sample {
		return append(counter(rate, second, eleven, 0), without(counter(rate, eleven, end, 0), missed)...)
	}
	sw := labels{"target_ip": "192.0.2.84", "ifIndex": "7", "job": "infra-switch-ifmib", "instance": "sw-84"}
	m.add("ifHCInOctets", sw, append(counter(1000, start, reuse, 9_000_000_000), rebooting(2000)...))
	m.add("ifHCOutOctets", sw, append(counter(250, start, reuse, 8_000_000_000), rebooting(500)...))
	ticks := func(from, to, boot, base int) []sample {
		return each(from, to, step, func(t int) float64 { return float64((t-boot)*100 + base) })
	}
	m.add("sysUpTime", labels{"target_ip": "192.0.2.84", "job": "infra-switch-snmp", "instance": "sw-84"}, slices.Concat(
		ticks(start, reuse, start, 5_000_000), ticks(second, eleven, reuse, 0), without(ticks(eleven, end, eleven, 0), missed)))

	// Read every 30 s, like a site.
	named := each(reuse, eleven+1, 30, func(t int) float64 { return float64(7_000 + (t-start)*3000) })
	renamed := func(t int) bool { return t >= reuse+30*60 }
	for _, name := range []string{"office", "core-1"} {
		samples := without(named, func(t int) bool { return renamed(t) != (name == "core-1") })
		port := labels{"target_ip": "192.0.2.86", "ifIndex": "9", "job": "infra-switch-ifmib", "instance": name, "display_name": name}
		flat := func(v float64) []sample {
			out := slices.Clone(samples)
			for i := range out {
				out[i].v = v
			}
			return out
		}
		m.add("ifHCInOctets", port, samples)
		m.add("ifHCOutOctets", port, samples)
		m.add("ifInErrors", port, flat(7))
		m.add("ifOperStatus", port, flat(1))
	}
	return m.render()
}

// promInfra is the data of the B2 isolated Prometheus test
// (tools/v2/infra_prometheus_isolated.sh).
//
// Job and label positions follow the V1 jobs (prometheus-gen-config.sh):
// firewall-snmp (address in instance), infra-switch-ifmib / infra-fw-ha-snmp /
// Blackbox ICMP jobs (address in target_ip). Window: 10:00:00Z .. 11:00:00Z
// (the test evaluates at 11:00:00Z).
//
// Workspace A (192.0.2.0/24):
//
//	WAN  VIP 192.0.2.1 ifIndex 1  50/10 Mbit/s, Counter64 near 2^52
//	     VIP 192.0.2.1 ifIndex 2  30/5 Mbit/s, counter reset at 10:55
//	     VIP 192.0.2.1 ifIndex 3  duplicate series (two module label values)
//	     VIP 192.0.2.1 ifIndex 4  missing samples 10:50..10:56
//	     VIP 192.0.2.1 ifIndex 6  values above 2^53 (not exact in float64)
//	     unit 192.0.2.11 ifIndex 5 member view of ifIndex 1 (same traffic)
//	HA   192.0.2.11 master (4), 192.0.2.12 backup (3), every 60 s
//	OB   192.0.2.1 tunnel1 ifIndex 12, 8 Mbit/s, discontinuity change at
//	     10:57 with the counter restarting above its previous value
//	     (rebuild; without the epoch break it would read as a spike)
//	SVI  192.0.2.5 Vl20 ifIndex 120, 100 Mbit/s, every 30 s
//	ICMP infra-core-ping 192.0.2.50 (every 2 s, last 3 min, 1 in 10 lost)
//	     infra-isp-ping 100.64.1.1 (every 1 s, last 2 min)
//	WAN evidence (B2-R02): ifCounterDiscontinuityTime 0 for ifIndex 1/2/4/6,
//	     up every 10 s, sysUpTime (infra-fw-snmp, target_ip) every 600 s
//	     with a boot one day before the window.
//	WAN  192.0.2.7 ifIndex 1  20 Mbit/s; fast reboot at 10:57 (no failed
//	     scrape, discontinuity time stays 0) and the counter restarts ABOVE
//	     its previous value: only sysUpTime (11:00 sample) shows the boot.
//
// Workspace B (198.51.100.0/24):
//
//	WAN  198.51.100.1 ifIndex 1  999 Mbit/s (must never appear in A)
//
// Both Workspaces (B2-R01 overlap):
//
//	WAN  192.0.2.8 ifIndex 1  70 Mbit/s; both Workspaces' devices hold the
//	     address for the whole window: attributed to neither.
//
// Switch ports (C-R01 Inspector live metrics, infra-switch-ifmib every 30 s,
// sysUpTime in infra-switch-snmp every 600 s, boot one day before):
//
//	192.0.2.30 ifIndex 3  200/20 Mbit/s, 3 errors/s in, ifHighSpeed 1000
//	192.0.2.31 ifIndex 1  address reuse: Workspace B's device until
//	     10:58:05, Workspace A's since; one continuous counter (900 Mbit/s
//	     before, 10 Mbit/s after)
//	192.0.2.32 ifIndex 7  re-assigned from port X to port Y at 10:58:05
//	     (counter continues, 500 Mbit/s before, 10 after); X moves to
//	     ifIndex 8 (300 Mbit/s from 10:58:05)
//	192.0.2.33 ifIndex 1  fast reboot at 10:58:05, discontinuity time stays
//	     0, the counter restarts ABOVE its previous value, no failed scrape;
//	     only sysUpTime (11:00 sample) shows the boot; 20 Mbit/s
//	192.0.2.34 ifIndex 1  no sysUpTime at all, 50 Mbit/s
func promInfra() []byte {
	start := utc(10)
	end := start + 3600
	last := end + 1 // each stops before it
	boot := start - 86400
	m := metrics{}

	// mbps as bytes since a moment.
	octets := func(mbps, since, t int) float64 { return float64((t - since) * mbps * 125000) }
	counter := func(mbps, step int, base float64) []sample {
		return each(start, last, step, func(t int) float64 { return base + octets(mbps, start, t) })
	}
	// breaking: the counter starts again from second at the moment at.
	breaking := func(mbps, at int, first, second float64) []sample {
		return each(start, last, 10, func(t int) float64 {
			if t < at {
				return first + octets(mbps, start, t)
			}
			return second + octets(mbps, at, t)
		})
	}
	flat := func(step int, v float64) []sample { return each(start, last, step, always(v)) }
	uptime := func(at, boot, again int) []sample {
		return each(start, last, at, func(t int) float64 {
			if t < again {
				return float64((t - boot) * 100)
			}
			return float64((t - again) * 100)
		})
	}
	traffic := func(l labels, in, out []sample) {
		m.add("ifHCInOctets", l, in)
		m.add("ifHCOutOctets", l, out)
	}

	fw := labels{"job": "firewall-snmp", "instance": "192.0.2.1"}
	line := func(index string) labels { return fw.with(labels{"ifIndex": index}) }
	traffic(line("1"), counter(50, 10, 4.5e15), counter(10, 10, 4.5e15))
	reset := start + 3300
	traffic(line("2"), breaking(30, reset, 9e12, 0), breaking(5, reset, 9e12, 0))
	for _, module := range []string{"if_mib", "if_mib_dup"} {
		traffic(line("3").with(labels{"module": module}), counter(20, 10, 1e9), counter(2, 10, 1e9))
	}
	gap := func(t int) bool { return t >= start+3000 && t <= start+3360 }
	traffic(line("4"), without(counter(40, 10, 1e9), gap), without(counter(4, 10, 1e9), gap))
	traffic(line("6"), counter(10, 10, 1<<53+1e6), counter(10, 10, 1<<53+1e6))
	traffic(labels{"job": "firewall-snmp", "instance": "192.0.2.11", "ifIndex": "5"}, counter(50, 10, 4.5e15), counter(10, 10, 4.5e15))
	for _, index := range []string{"1", "2", "4", "6"} {
		m.add("ifCounterDiscontinuityTime", line(index), flat(10, 0))
	}
	m.add("sysUpTime", labels{"job": "infra-fw-snmp", "target_ip": "192.0.2.1"}, uptime(600, boot, last))

	// Fast reboot with the counter restarting higher (B2-R02).
	reboot := start + 3420
	r7 := labels{"job": "firewall-snmp", "instance": "192.0.2.7"}
	r7Line := r7.with(labels{"ifIndex": "1"})
	traffic(r7Line, breaking(20, reboot, 1e12, 2e12), breaking(2, reboot, 1e12, 2e12))
	m.add("ifCounterDiscontinuityTime", r7Line, flat(10, 0))
	m.add("up", r7, flat(10, 1))
	m.add("sysUpTime", labels{"job": "infra-fw-snmp", "target_ip": "192.0.2.7"}, uptime(600, boot, reboot))

	// One address held by both Workspaces (B2-R01), and Workspace B.
	traffic(labels{"job": "firewall-snmp", "instance": "192.0.2.8", "ifIndex": "1"}, counter(70, 10, 1e9), counter(7, 10, 1e9))
	traffic(labels{"job": "firewall-snmp", "instance": "198.51.100.1", "ifIndex": "1"}, counter(999, 10, 1e9), counter(999, 10, 1e9))

	m.add("sysHAStatus", labels{"job": "infra-fw-ha-snmp", "target_ip": "192.0.2.11"}, flat(60, 4))
	m.add("sysHAStatus", labels{"job": "infra-fw-ha-snmp", "target_ip": "192.0.2.12"}, flat(60, 3))

	// Remote OB tunnel, rebuilt at 10:57: the counter restarts ABOVE its
	// previous value, only the discontinuity time tells it from traffic.
	rebuild := start + 3420
	ob := line("12").with(labels{"ifName": "tunnel1", "ifDescr": "tunnel1"})
	traffic(ob, breaking(8, rebuild, 7e12, 8e12), breaking(4, rebuild, 7e12, 8e12))
	m.add("ifOperStatus", ob, flat(10, 1))
	m.add("ifCounterDiscontinuityTime", ob, each(start, last, 10, func(t int) float64 {
		if t < rebuild {
			return 100
		}
		return 5000
	}))
	m.add("up", fw, flat(10, 1))

	// Business VLAN SVI.
	sw := labels{"job": "infra-switch-ifmib", "target_ip": "192.0.2.5"}
	svi := sw.with(labels{"ifIndex": "120", "ifName": "Vl20", "ifDescr": "Vlan20"})
	traffic(svi, counter(100, 30, 1e9), counter(60, 30, 1e9))
	m.add("ifOperStatus", svi, flat(30, 1))
	m.add("ifCounterDiscontinuityTime", svi, flat(30, 0))
	m.add("up", sw, flat(30, 1))

	// Switch ports (C-R01).
	event := start + 3485
	port := func(addr, index string, in, out []sample) labels {
		l := labels{"job": "infra-switch-ifmib", "target_ip": addr, "ifIndex": index}
		m.add("ifHCInOctets", l, in)
		if out != nil {
			m.add("ifHCOutOctets", l, out)
		}
		m.add("ifCounterDiscontinuityTime", l, each(in[0].t, last, 30, always(0)))
		m.add("ifOperStatus", l, each(in[0].t, last, 30, always(1)))
		return l
	}
	// two is one counter: before Mbit/s until the event and after Mbit/s
	// since, plus jump there (a restart above the previous value).
	two := func(before, after int, jump float64) []sample {
		return each(start, last, 30, func(t int) float64 {
			v := 1e9 + octets(before, start, min(t, event))
			if t >= event {
				v += jump + octets(after, event, t)
			}
			return v
		})
	}
	busy := port("192.0.2.30", "3", counter(200, 30, 1e9), counter(20, 30, 1e9))
	m.add("ifInErrors", busy, each(start, last, 30, func(t int) float64 { return float64(1000 + (t-start)*3) }))
	m.add("ifOutErrors", busy, flat(30, 0))
	m.add("ifInDiscards", busy, flat(30, 5))
	m.add("ifOutDiscards", busy, flat(30, 5))
	m.add("ifHighSpeed", busy, flat(30, 1000))
	port("192.0.2.31", "1", two(900, 10, 0), nil)
	port("192.0.2.32", "7", two(500, 10, 0), nil)
	port("192.0.2.32", "8", without(each(start, last, 30, func(t int) float64 { return 5e9 + octets(300, event, t) }), func(t int) bool { return t < event }), nil)
	port("192.0.2.33", "1", two(20, 20, 5e12), nil)
	port("192.0.2.34", "1", counter(50, 30, 1e9), nil)
	for _, addr := range []string{"192.0.2.30", "192.0.2.31", "192.0.2.32", "192.0.2.33", "192.0.2.34"} {
		m.add("up", labels{"job": "infra-switch-ifmib", "target_ip": addr}, flat(30, 1))
	}
	for addr, again := range map[string]int{"192.0.2.30": last, "192.0.2.31": last, "192.0.2.32": last, "192.0.2.33": event} {
		m.add("sysUpTime", labels{"job": "infra-switch-snmp", "target_ip": addr}, uptime(600, boot, again))
	}

	// ICMP.
	core := labels{"job": "infra-core-ping", "target_ip": "192.0.2.50"}
	lost := func(t int) bool { return (t/2)%10 == 3 }
	m.add("probe_success", core, each(end-180, last, 2, func(t int) float64 {
		if lost(t) {
			return 0
		}
		return 1
	}))
	m.add("probe_icmp_duration_seconds", core.with(labels{"phase": "rtt"}), without(each(end-180, last, 2, func(t int) float64 { return 0.002 + float64((t/2)%3)*0.001 }), lost))
	m.add("up", core, each(end-180, last, 2, always(1)))
	isp := labels{"job": "infra-isp-ping", "target_ip": "100.64.1.1"}
	m.add("probe_success", isp, each(end-120, last, 1, always(1)))
	m.add("probe_icmp_duration_seconds", isp.with(labels{"phase": "rtt"}), each(end-120, last, 1, always(0.005)))
	m.add("up", isp, each(end-120, last, 1, always(1)))

	for _, s := range m {
		slices.SortFunc(s, func(a, b series) int { return strings.Compare(a.labels, b.labels) })
	}
	return m.render()
}
