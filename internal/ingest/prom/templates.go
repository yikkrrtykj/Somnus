package prom

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
)

// Scope is what a template is bound to.
type Scope string

const (
	ScopeDevice Scope = "device"
	ScopePort   Scope = "port"
)

// LabelContract names the labels that carry trusted identity in the
// scraped series (configurable: raw metrics carry no Workspace label).
type LabelContract struct {
	Target  string // label holding the device management address, e.g. instance
	IfIndex string // label holding ifIndex
}

// Expression is one named PromQL expression of a template. Metric names
// are fixed; %s is replaced by the generated selector body and %d by the
// range window in seconds.
type Expression struct {
	Name   string
	Metric string
	Format string
	// Unit describes the values ("bits_per_second").
	Unit string
	// Source is the raw scraped metric behind the expression; its newest
	// sample time is the source freshness (B0-R06).
	Source string
	// Reach marks the highest of a step: the range is the step, and Reach how
	// far before each moment of it the samples may lie.
	Reach time.Duration
}

// Template is a server-defined query. Users choose a template and a
// subject; they never send PromQL or label matchers.
type Template struct {
	Name        string
	Description string
	Scope       Scope
	Action      auth.Action
	// FixedLabels are extra exact matchers (e.g. job) from the contract.
	FixedLabels map[string]string
	Expressions []Expression
	// Window is the rate window (for recorded templates: the window inside
	// the recording rule); it must cover at least two scrapes.
	Window time.Duration
	// Recorded marks templates served from Recording Rules.
	Recorded bool
	// TargetLabel and IfIndexLabel override the global label contract for
	// this template: V1 jobs do not agree on where the address is (most
	// relabel it into target_ip and put the display name in instance;
	// firewall-snmp keeps the address in instance). Only labels written by
	// Prometheus relabelling from the scrape target are trusted.
	TargetLabel  string
	IfIndexLabel string
	// Probe is set on Blackbox templates: the prober the fixed job uses.
	// An ICMP template only binds jobs whose module is icmp, so an
	// application probe failure can never be read as ICMP loss.
	Probe string
	// CoversStep widens Window to the step of the request, so a long range
	// with a coarse step still sees what happened between two points (a
	// port that was down for a minute).
	CoversStep bool
	// step of the request, for expressions with a Reach.
	step time.Duration
}

// trustedLabels are the labels a template may bind identity to: they are
// written by relabelling from the scrape target (target_ip, instance) or
// by the SNMP exporter's index (ifIndex), never by file_sd metadata such
// as display_name, team or switch.
var trustedLabels = map[string]bool{"target_ip": true, "instance": true, "ifIndex": true}

// v1ICMPJobs are the V1 Prometheus jobs whose Blackbox module is icmp
// (prometheus-gen-config.sh write_ping_job; COLLECTION-SOURCE-MATRIX).
var v1ICMPJobs = map[string]bool{
	"infra-core-ping": true, "infra-dist-ping": true, "infra-fw-ping": true, "infra-fw-unit-ping": true,
	"infra-srv-ping": true, "infra-isp-ping": true, "infra-wan-ping": true, "infra-ap-ping": true, "player-ping": true, "custom-ping": true,
}

func (t Template) targetLabel(c LabelContract) string {
	if t.TargetLabel != "" {
		return t.TargetLabel
	}
	return c.Target
}

func (t Template) ifIndexLabel(c LabelContract) string {
	if t.IfIndexLabel != "" {
		return t.IfIndexLabel
	}
	return c.IfIndex
}

// metricName is the allowlist pattern for metric names in templates; every
// template metric must also be listed in AllowedMetrics.
var metricName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

// AllowedMetrics is the metric allowlist (B0-4). Templates may only read
// these; Recording Rule outputs follow the monitor_v2:<subject>:<op>
// naming contract (deploy/v2/prometheus/monitor-v2.rules.yml).
var AllowedMetrics = map[string]bool{
	"ifHCInOctets": true, "ifHCOutOctets": true, "ifInErrors": true, "ifOutErrors": true, "ifInDiscards": true, "ifOutDiscards": true, "ifOperStatus": true, "up": true,
	"monitor_v2:interface_in_bits:rate5m": true, "monitor_v2:interface_out_bits:rate5m": true,
	"probe_success": true, "probe_duration_seconds": true, "sysUpTime": true,
	"ifHighSpeed": true, "cpmCPUTotal5minRev": true, "ciscoMemoryPoolUsed": true, "ciscoMemoryPoolFree": true,
	"sysCPU": true, "sysCurMemory": true, "sysTotalMemory": true,
	"wgSystemCpuUtil1": true, "memTotalReal": true, "memAvailReal": true, "memBuffer": true, "memCached": true, "memSysAvail": true,
}

// trafficExpressions are the in/out throughput (bits/s) of 64-bit IF-MIB
// octet counters. Each call returns a new slice: templates never share
// one.
func trafficExpressions() []Expression {
	return []Expression{
		{Name: "in", Metric: "ifHCInOctets", Format: "rate(ifHCInOctets{%s}[%ds]) * 8", Unit: "bits_per_second", Source: "ifHCInOctets"},
		{Name: "out", Metric: "ifHCOutOctets", Format: "rate(ifHCOutOctets{%s}[%ds]) * 8", Unit: "bits_per_second", Source: "ifHCOutOctets"},
	}
}

// peakExpressions are the highest throughput between two reads in a row since
// the previous point: a burst is thinned out in the mean of a window. reach
// holds at least two reads and one missed; four looks per minute see every one
// of a port read every 30 s.
func peakExpressions(reach time.Duration) []Expression {
	of := func(metric string) string {
		return fmt.Sprintf("max_over_time((irate(%s{%%s}[%ds]) * 8)[%%ds:15s])", metric, int(reach/time.Second))
	}
	return []Expression{
		{Name: "in_peak", Metric: "ifHCInOctets", Format: of("ifHCInOctets"), Unit: "bits_per_second", Source: "ifHCInOctets", Reach: reach},
		{Name: "out_peak", Metric: "ifHCOutOctets", Format: of("ifHCOutOctets"), Unit: "bits_per_second", Source: "ifHCOutOctets", Reach: reach},
	}
}

// rawCounterExpressions are the raw 64-bit octet counters with their own
// sample times (B1-R01): an instant selector repeats the newest sample for
// up to the lookback, so the evaluation instant is not the collection
// time. A reader pairs each raw value with its sample time and drops
// repeats (the reference is CounterSamples in rawcounter_test.go).
func rawCounterExpressions() []Expression {
	return []Expression{
		{Name: "in_raw", Metric: "ifHCInOctets", Format: "ifHCInOctets{%s}", Unit: "octets_counter_raw", Source: "ifHCInOctets"},
		{Name: "out_raw", Metric: "ifHCOutOctets", Format: "ifHCOutOctets{%s}", Unit: "octets_counter_raw", Source: "ifHCOutOctets"},
		{Name: "in_raw_at", Metric: "ifHCInOctets", Format: "timestamp(ifHCInOctets{%s})", Unit: "unix_seconds_sample_time", Source: "ifHCInOctets"},
		{Name: "out_raw_at", Metric: "ifHCOutOctets", Format: "timestamp(ifHCOutOctets{%s})", Unit: "unix_seconds_sample_time", Source: "ifHCOutOctets"},
	}
}

// portHealthExpressions are the raw counters, operational status, errors
// and discards of a port.
func portHealthExpressions() []Expression {
	return append(rawCounterExpressions(),
		Expression{Name: "oper_status", Metric: "ifOperStatus", Format: "ifOperStatus{%s}", Unit: "if_oper_status", Source: "ifOperStatus"},
		Expression{Name: "in_errors", Metric: "ifInErrors", Format: "rate(ifInErrors{%s}[%ds])", Unit: "errors_per_second", Source: "ifInErrors"},
		Expression{Name: "out_errors", Metric: "ifOutErrors", Format: "rate(ifOutErrors{%s}[%ds])", Unit: "errors_per_second", Source: "ifOutErrors"},
		Expression{Name: "in_discards", Metric: "ifInDiscards", Format: "rate(ifInDiscards{%s}[%ds])", Unit: "discards_per_second", Source: "ifInDiscards"},
		Expression{Name: "out_discards", Metric: "ifOutDiscards", Format: "rate(ifOutDiscards{%s}[%ds])", Unit: "discards_per_second", Source: "ifOutDiscards"},
	)
}

// icmpTemplate is the B1 template for one V1 ICMP job. probe_success is
// the Blackbox verdict of one probe (1 reply, 0 no reply within the
// module timeout); an absent sample (exporter down, scrape failed, target
// not configured) is Unknown, never loss. scrape is the job's own up: 0
// means the probe result is unknown, not that the device is down.
func icmpTemplate(name, job, desc string) Template {
	return Template{Name: name, Description: desc, Scope: ScopeDevice, Action: auth.ActionMetricsRead,
		FixedLabels: map[string]string{"job": job}, TargetLabel: "target_ip", Probe: "icmp", Expressions: []Expression{
			{Name: "reply", Metric: "probe_success", Format: "probe_success{%s}", Unit: "icmp_reply_boolean", Source: "probe_success"},
			{Name: "duration", Metric: "probe_duration_seconds", Format: "probe_duration_seconds{%s}", Unit: "seconds", Source: "probe_duration_seconds"},
			{Name: "scrape", Metric: "up", Format: "up{%s}", Unit: "exporter_scrape_boolean", Source: "up"},
		}}
}

// Templates are the representative B0/B1/B3 templates. WAN, HA, Tunnel,
// SVI, Ping, DNS and player adapters reuse B0 attributed query templates.
var Templates = map[string]Template{
	"interface_traffic": {Name: "interface_traffic", Description: "interface throughput (bits/s) from 64-bit IF-MIB counters",
		Scope: ScopePort, Action: auth.ActionMetricsRead, Window: 5 * time.Minute, Expressions: trafficExpressions()},
	"interface_errors": {Name: "interface_errors", Description: "interface error rate (errors/s)",
		Scope: ScopePort, Action: auth.ActionMetricsRead, Window: 5 * time.Minute, Expressions: []Expression{
			{Name: "in", Metric: "ifInErrors", Format: "rate(ifInErrors{%s}[%ds])", Unit: "errors_per_second", Source: "ifInErrors"},
			{Name: "out", Metric: "ifOutErrors", Format: "rate(ifOutErrors{%s}[%ds])", Unit: "errors_per_second", Source: "ifOutErrors"},
		}},
	"device_scrape_up": {Name: "device_scrape_up", Description: "SNMP scrape success of the device (1 up, 0 down)",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "snmp"}, Expressions: []Expression{
			{Name: "up", Metric: "up", Format: "up{%s}", Unit: "boolean", Source: "up"},
		}},
	"interface_traffic_recorded": {Name: "interface_traffic_recorded", Description: "interface throughput from Recording Rules (5m rate)",
		Scope: ScopePort, Action: auth.ActionMetricsRead, Recorded: true, Window: 5 * time.Minute, Expressions: []Expression{
			{Name: "in", Metric: "monitor_v2:interface_in_bits:rate5m", Format: "monitor_v2:interface_in_bits:rate5m{%s}", Unit: "bits_per_second", Source: "ifHCInOctets"},
			{Name: "out", Metric: "monitor_v2:interface_out_bits:rate5m", Format: "monitor_v2:interface_out_bits:rate5m{%s}", Unit: "bits_per_second", Source: "ifHCOutOctets"},
		}},
	// B1 V1-contract templates (COLLECTION-SOURCE-MATRIX). The job names
	// and label positions are those prometheus-gen-config.sh writes; their
	// presence on a real deployment is 待证 (real label verification).
	"icmp_core":    icmpTemplate("icmp_core", "infra-core-ping", "ICMP reachability of a core switch (V1 infra-core-ping)"),
	"icmp_dist":    icmpTemplate("icmp_dist", "infra-dist-ping", "ICMP reachability of a distribution/access switch (V1 infra-dist-ping)"),
	"icmp_fw":      icmpTemplate("icmp_fw", "infra-fw-ping", "ICMP reachability of the firewall VIP (V1 infra-fw-ping)"),
	"icmp_fw_unit": icmpTemplate("icmp_fw_unit", "infra-fw-unit-ping", "ICMP reachability of one firewall unit (V1 infra-fw-unit-ping)"),
	"icmp_srv":     icmpTemplate("icmp_srv", "infra-srv-ping", "ICMP reachability of a server (V1 infra-srv-ping)"),
	"icmp_ap":      icmpTemplate("icmp_ap", "infra-ap-ping", "ICMP reachability of an AP (V1 infra-ap-ping)"),
	"switch_uptime_raw": {Name: "switch_uptime_raw", Description: "raw sysUpTime (TimeTicks, 1/100 s; wraps at 2^32) from V1 infra-switch-snmp",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-switch-snmp"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "uptime", Metric: "sysUpTime", Format: "sysUpTime{%s}", Unit: "timeticks_raw", Source: "sysUpTime"},
		}},
	"switch_port_traffic": {Name: "switch_port_traffic", Description: "switch port throughput (bits/s) from V1 infra-switch-ifmib (30 s scrape)",
		Scope: ScopePort, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-switch-ifmib"}, TargetLabel: "target_ip",
		Window: 2 * time.Minute, Expressions: append(trafficExpressions(), rawCounterExpressions()...)},
	"switch_port_health": {Name: "switch_port_health", Description: "switch/SVI port raw counters, operational status, errors and discards from V1 infra-switch-ifmib",
		Scope: ScopePort, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-switch-ifmib"}, TargetLabel: "target_ip",
		Window: 2 * time.Minute, Expressions: portHealthExpressions()},
	// The history of one port: traffic, and the counters of errors and
	// discards as they are, so a reader gets the exact number of packets of
	// any period from their differences. status is the worst ifOperStatus
	// since the previous point (1: it was up all along).
	"switch_port_history": {Name: "switch_port_history", Description: "one switch port over time: throughput, raw error and discard counters, worst ifOperStatus and negotiated speed since the previous point",
		Scope: ScopePort, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-switch-ifmib"}, TargetLabel: "target_ip",
		Window: time.Minute, CoversStep: true, Expressions: append(append(trafficExpressions(), peakExpressions(90*time.Second)...),
			Expression{Name: "in_errors", Metric: "ifInErrors", Format: "ifInErrors{%s}", Unit: "packets_counter_raw", Source: "ifInErrors"},
			Expression{Name: "out_errors", Metric: "ifOutErrors", Format: "ifOutErrors{%s}", Unit: "packets_counter_raw", Source: "ifOutErrors"},
			Expression{Name: "in_discards", Metric: "ifInDiscards", Format: "ifInDiscards{%s}", Unit: "packets_counter_raw", Source: "ifInDiscards"},
			Expression{Name: "out_discards", Metric: "ifOutDiscards", Format: "ifOutDiscards{%s}", Unit: "packets_counter_raw", Source: "ifOutDiscards"},
			Expression{Name: "status", Metric: "ifOperStatus", Format: "max_over_time(ifOperStatus{%s}[%ds])", Unit: "if_oper_status", Source: "ifOperStatus"},
			Expression{Name: "speed", Metric: "ifHighSpeed", Format: "ifHighSpeed{%s}", Unit: "megabits_per_second", Source: "ifHighSpeed"},
		)},
	"switch_cpu": {Name: "switch_cpu", Description: "highest CPU (percent, 5 minute average of the device) of a switch",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-switch-resources"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "cpu", Metric: "cpmCPUTotal5minRev", Format: "max(cpmCPUTotal5minRev{%s})", Unit: "percent", Source: "cpmCPUTotal5minRev"},
		}},
	"switch_memory": {Name: "switch_memory", Description: "processor memory pool (bytes) of a switch",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-switch-resources", "ciscoMemoryPoolType": "1"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "used", Metric: "ciscoMemoryPoolUsed", Format: "ciscoMemoryPoolUsed{%s}", Unit: "bytes", Source: "ciscoMemoryPoolUsed"},
			{Name: "free", Metric: "ciscoMemoryPoolFree", Format: "ciscoMemoryPoolFree{%s}", Unit: "bytes", Source: "ciscoMemoryPoolFree"},
		}},
	"firewall_unit_cpu": {Name: "firewall_unit_cpu", Description: "CPU (percent) of a Hillstone, one unit of a pair or a single one",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-fw-ha-snmp"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "cpu", Metric: "sysCPU", Format: "sysCPU{%s}", Unit: "percent", Source: "sysCPU"},
		}},
	"firewall_unit_memory": {Name: "firewall_unit_memory", Description: "memory of a Hillstone, one unit of a pair or a single one",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-fw-ha-snmp"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "used", Metric: "sysCurMemory", Format: "sysCurMemory{%s}", Unit: "kilobytes", Source: "sysCurMemory"},
			{Name: "total", Metric: "sysTotalMemory", Format: "sysTotalMemory{%s}", Unit: "kilobytes", Source: "sysTotalMemory"},
		}},
	"watchguard_cpu": {Name: "watchguard_cpu", Description: "CPU (percent, average of a minute) of a WatchGuard",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-fw-watchguard-snmp"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "cpu", Metric: "wgSystemCpuUtil1", Format: "wgSystemCpuUtil1{%s} / 100", Unit: "percent", Source: "wgSystemCpuUtil1"},
		}},
	"watchguard_memory": {Name: "watchguard_memory", Description: "memory of a WatchGuard; what is cache is not in use",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-fw-watchguard-snmp"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "total", Metric: "memTotalReal", Format: "memTotalReal{%s}", Unit: "kilobytes", Source: "memTotalReal"},
			{Name: "available", Metric: "memSysAvail", Format: "memSysAvail{%s}", Unit: "kilobytes", Source: "memSysAvail"},
			{Name: "free", Metric: "memAvailReal", Format: "memAvailReal{%s}", Unit: "kilobytes", Source: "memAvailReal"},
			{Name: "buffers", Metric: "memBuffer", Format: "memBuffer{%s}", Unit: "kilobytes", Source: "memBuffer"},
			{Name: "cached", Metric: "memCached", Format: "memCached{%s}", Unit: "kilobytes", Source: "memCached"},
		}},
	"firewall_interface_traffic": {Name: "firewall_interface_traffic", Description: "firewall interface throughput (bits/s) from V1 firewall-snmp (address in instance)",
		Scope: ScopePort, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "firewall-snmp"}, TargetLabel: "instance",
		Window: time.Minute, Expressions: trafficExpressions()},
	"firewall_interface_raw": {Name: "firewall_interface_raw", Description: "firewall WAN/Tunnel interface raw counters, operational status, errors and discards from V1 firewall-snmp",
		Scope: ScopePort, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "firewall-snmp"}, TargetLabel: "instance",
		Window: time.Minute, Expressions: portHealthExpressions()},
	"firewall_uptime_raw": {Name: "firewall_uptime_raw", Description: "raw sysUpTime (TimeTicks, 1/100 s) for firewall VIP from V1 infra-fw-snmp",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-fw-snmp"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "uptime", Metric: "sysUpTime", Format: "sysUpTime{%s}", Unit: "timeticks_raw", Source: "sysUpTime"},
		}},
	"firewall_unit_uptime_raw": {Name: "firewall_unit_uptime_raw", Description: "raw sysUpTime (TimeTicks, 1/100 s) for one firewall HA unit from V1 infra-fw-unit-snmp",
		Scope: ScopeDevice, Action: auth.ActionMetricsRead, FixedLabels: map[string]string{"job": "infra-fw-unit-snmp"}, TargetLabel: "target_ip",
		Expressions: []Expression{
			{Name: "uptime", Metric: "sysUpTime", Format: "sysUpTime{%s}", Unit: "timeticks_raw", Source: "sysUpTime"},
		}},
}

// escapeLabelValue quotes v as a PromQL string literal. Values come from
// validated bindings (IP addresses, integers); escaping is defence in depth.
func escapeLabelValue(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// selector builds the exact-match selector body for one segment. Only
// label names from the contract and the template's fixed labels appear.
func selector(t Template, labels LabelContract, seg Segment) string {
	matchers := map[string]string{t.targetLabel(labels): seg.Target}
	if t.Scope == ScopePort {
		matchers[t.ifIndexLabel(labels)] = strconv.Itoa(seg.IfIndex)
	}
	for k, v := range t.FixedLabels {
		matchers[k] = v
	}
	keys := make([]string, 0, len(matchers))
	for k := range matchers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+escapeLabelValue(matchers[k]))
	}
	return strings.Join(parts, ",")
}

// promQL renders expression e of t for one segment.
func promQL(t Template, e Expression, labels LabelContract, seg Segment) string {
	sel := selector(t, labels, seg)
	if e.Reach > 0 {
		return fmt.Sprintf(e.Format, sel, int(t.step/time.Second))
	}
	if usesRange(e) {
		return fmt.Sprintf(e.Format, sel, int(t.Window/time.Second))
	}
	return fmt.Sprintf(e.Format, sel)
}

// validateTemplates checks the static template table (tests and startup).
func validateTemplates() error {
	for name, t := range Templates {
		if t.Name != name || len(t.Expressions) == 0 || t.Action == "" || (t.Recorded && t.Window <= 0) {
			return fmt.Errorf("template %s is incomplete", name)
		}
		for _, e := range t.Expressions {
			if !AllowedMetrics[e.Metric] || !metricName.MatchString(e.Metric) || !strings.Contains(e.Format, e.Metric+"{%s}") || !AllowedMetrics[e.Source] {
				return fmt.Errorf("template %s uses a metric outside the allowlist or without the selector", name)
			}
			// A range expression needs the template window; an expression
			// with any other format verb is not a known shape.
			if pct := strings.Count(e.Format, "%"); (usesRange(e) && (pct != 2 || t.Window <= 0 || t.Recorded)) || (!usesRange(e) && pct != 1) || (e.Reach > 0 && !t.CoversStep) {
				return fmt.Errorf("template %s expression %s has an unsupported shape", name, e.Name)
			}
			if strings.HasPrefix(e.Metric, "probe_") && (t.Probe != "icmp" || !v1ICMPJobs[t.FixedLabels["job"]]) {
				return fmt.Errorf("template %s reads probe results without a fixed ICMP job", name)
			}
		}
		if t.Probe != "" && (t.Probe != "icmp" || !v1ICMPJobs[t.FixedLabels["job"]]) {
			return fmt.Errorf("template %s: probe template must bind a fixed ICMP job", name)
		}
		for _, l := range []string{t.TargetLabel, t.IfIndexLabel} {
			if l != "" && !trustedLabels[l] {
				return fmt.Errorf("template %s uses an untrusted identity label", name)
			}
		}
	}
	return nil
}

// Horizon is how far before an evaluation instant t the source samples of
// a returned point can lie (B0-R01). A point at t is attributable to a
// binding that started at B only if t-Horizon >= B (Prometheus windows and
// lookback are left-open). A template's horizon is the largest of its
// expressions' horizons (B1-R01): every series of one template is
// attributed, refused and cached with the same window, so a template that
// mixes a range rate with raw instant selectors draws on the longer one.
func (t Template) Horizon(lookback time.Duration) time.Duration {
	var h time.Duration
	for _, e := range t.Expressions {
		if eh := t.exprHorizon(e, lookback); eh > h {
			h = eh
		}
	}
	return h
}

// exprHorizon is the source window of one expression:
//   - range-vector function over a raw series: the range window W;
//   - the highest of a step: the step and the reach of each look in it;
//   - instant selector on a raw series (a gauge or a raw counter): the
//     lookback delta (the newest sample within it is returned, possibly
//     the previous holder's);
//   - recorded series: lookback plus the rule window: the returned sample
//     was evaluated by the rule at some T in (t-lookback, t] from samples in
//     (T-W, T], whatever the rule's evaluation schedule.
func (t Template) exprHorizon(e Expression, lookback time.Duration) time.Duration {
	switch {
	case t.Recorded:
		return lookback + t.Window
	case e.Reach > 0:
		return t.step + e.Reach
	case usesRange(e):
		return t.Window
	}
	return lookback
}

// usesRange reports whether the expression is a range-vector function of
// its selector (the selector is followed by the [%ds] window).
func usesRange(e Expression) bool { return e.Reach > 0 || strings.Contains(e.Format, "{%s}[%ds]") }

// freshnessQuery returns the PromQL giving the timestamp of the newest raw
// sample (or recorded evaluation) of metric for one segment.
func freshnessQuery(t Template, metric string, labels LabelContract, seg Segment) string {
	return "timestamp(" + metric + "{" + selector(t, labels, seg) + "})"
}
