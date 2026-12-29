package infra

import (
	"math"
	"net/netip"
	"slices"
	"sort"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/fastping"
)

// Gateway ICMP (B1 icmp_* templates, V1 Blackbox jobs with module icmp,
// address in target_ip), following the frozen V1 ping contract
// (bigscreen/ping/model.js, #104) with stricter evidence rules:
//
// Reachability comes from the newest scrape only. It is fresh when its
// age is at most max(10 s, 3 x the job interval). A newest scrape that
// failed (up != 1) is an exporter / scrape failure, not an ICMP failure:
// Unknown (scrape_failed), never masked by older successful scrapes. A
// newest probe_success of 1 at that scrape is Up; 0 is Down once the target
// is silent (see silent) and not merely losing pings: a line or a player
// with 5 % loss still works. Until then it keeps the RTT of its last answer
// and Lost says that the newest probe failed.
//
// Quality is a separate fact over the loss window (60 s; 300 s for AP
// targets) of valid probes (probe_success with up == 1 at the same
// timestamp): loss needs coverage (the time valid probes cover, each at
// most MaxProbeGap, over the window) of at least 0.8; the newest RTT must be a finite value > 0 at the newest probe;
// mean and standard deviation need at least 30 such RTTs (N/A below).
// Degraded when loss >= loss_pct or the newest RTT >= rtt_ms (the
// configured thresholds, V1 BIGSCREEN_PING_QUALITY_LOSS_PCT / _RTT_MS);
// Good only when both are known and below; otherwise Unknown. Thresholds
// are never invented: without them quality is Unknown
// (thresholds_unconfigured). Insufficient samples never prove health
// (V1 treated an unknown loss as not degraded; labelled difference).
//
// ConsecutiveFailures counts the newest failed probes back to the first
// success or hole (a gap larger than MaxProbeGap or a failed scrape):
// failures are never counted across unknown holes.
//
// An ISP gateway that answers does not prove the public route works.
const (
	GatewayWindow = 60 * time.Second
	APWindow      = 300 * time.Second
	// PlayerWindow is short: the PCs and phones of an event are plugged in
	// and out, and the loss of that has to leave the screen soon.
	PlayerWindow  = 60 * time.Second
	MinCoverage   = 0.8
	MinRTTSamples = 30
	// minPlayerSamples: a player who just appeared gets numbers after ten
	// seconds, counted from the first probe.
	minPlayerSamples = 5
	gatewayChunkSize = 200
)

// ICMPQuality are the configured quality thresholds; nil: not configured.
type ICMPQuality struct {
	LossPct *float64
	RTTMs   *float64
	// Recent is the loss of an address over the last seconds from the dense
	// pings (internal/fastping), false when there are none; nil: never any. It
	// is no part of the configuration.
	Recent func(address string) (fastping.Loss, bool) `json:"-"`
}

// jobInterval is the probe interval of an ICMP job unless configured
// (ISP 1 s, every other job 2 s, players and APs included; V1 probed those
// every 5 s).
func jobInterval(job string, configured map[string]time.Duration) time.Duration {
	if d, ok := configured[job]; ok && d > 0 {
		return d
	}
	if job == "infra-isp-ping" {
		return time.Second
	}
	return 2 * time.Second
}

// legacyInterval is the V1 default interval of a job
// (prometheus-gen-config.sh): a stack not yet moved to the F02 defaults
// still probes at this cadence.
func legacyInterval(job string) time.Duration {
	if job == PlayerPingJob || job == APPingJob {
		return 5 * time.Second
	}
	return jobInterval(job, nil)
}

const minLegacyCadenceRun = 3

func probeGapCap(d time.Duration) time.Duration {
	return d + d/2
}

// sampleCadences assigns the local expected scrape cadence per sample.
// When a job supports a slower V1 cadence (players and APs: 5 s vs V2 default 2 s),
// a sample range switches to legacy 5 s only when at least minLegacyCadenceRun
// consecutive scrape intervals land inside [4.5s, 5.5s] (which strictly excludes
// missed 2 s scrapes at 4 s, 6 s, ...). A single isolated gap never alters the
// expected cadence.
func sampleCadences(job string, ups []Sample, configured map[string]time.Duration) []time.Duration {
	base := jobInterval(job, configured)
	cadence := make([]time.Duration, len(ups))
	for i := range cadence {
		cadence[i] = base
	}
	legacy := legacyInterval(job)
	if legacy <= base || len(ups) < minLegacyCadenceRun+1 {
		return cadence
	}
	legacyMin := legacy - legacy/10
	legacyMax := legacy + legacy/10
	legacyCap := probeGapCap(legacy)

	inLegacyBand := func(dt time.Duration) bool {
		return dt >= legacyMin && dt <= legacyMax
	}

	i := 1
	for i < len(ups) {
		if !inLegacyBand(ups[i].At.Sub(ups[i-1].At)) {
			i++
			continue
		}
		j := i
		for j+1 < len(ups) && inLegacyBand(ups[j+1].At.Sub(ups[j].At)) {
			j++
		}
		if j-i+1 >= minLegacyCadenceRun {
			for k := i; k <= j; k++ {
				cadence[k] = legacy
			}
			if i == 1 {
				cadence[0] = legacy
			}
		}
		i = j + 1
	}

	// Preserve legacy cadence on a single missing scrape (e.g. 10 s gap) that
	// sits strictly between two confirmed legacy segments; post-gap credit still
	// stays bounded to 1 x legacy in the caller because dt > legacyCap.
	for k := 1; k+1 < len(ups); k++ {
		if cadence[k] == base && cadence[k-1] == legacy && cadence[k+1] == legacy && ups[k].At.Sub(ups[k-1].At) > legacyCap {
			cadence[k] = legacy
		}
	}
	return cadence
}

// PlayerPingJob is the V1 player ICMP job (instance is the address).
const PlayerPingJob = "player-ping"

// JobInterval is the V1 scrape interval of an ICMP job (exported for the
// B3 ping domain, which must use the same rule).
func JobInterval(job string, configured map[string]time.Duration) time.Duration {
	return jobInterval(job, configured)
}

// LossWindow is the loss window of an ICMP job: 300 s for AP targets (V1
// ping/model.js), 60 s otherwise.
func LossWindow(job string) time.Duration { return lossWindow(job) }

func lossWindow(job string) time.Duration {
	switch job {
	case APPingJob:
		return APWindow
	case PlayerPingJob:
		return PlayerWindow
	}
	return GatewayWindow
}

// FreshAge is the V1 freshness of the newest scrape of a job.
func FreshAge(interval time.Duration) time.Duration {
	if d := 3 * interval; d > 10*time.Second {
		return d
	}
	return 10 * time.Second
}

var gatewayMetrics = []string{"probe_success", "probe_icmp_duration_seconds", "up"}

// GatewayTarget is one ICMP target of the projection.
type GatewayTarget struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Address string `json:"address"`
	Job     string `json:"job"`
	Key     bool   `json:"key"`
	// Origin: configured or isp_inventory (the gateway of a discovered
	// WAN line, V1 ISP_TARGETS_FILE).
	Origin string `json:"origin"`
	// Scope: the target scope check of the address (B2-R01): ok, or
	// target_scope_conflict / held_by_other_workspace.
	Scope string `json:"scope,omitempty"`
	// AddrLabel is the label carrying Address ("" = target_ip). V1 jobs do
	// not share one address label: player-ping keeps the address in
	// instance (B3-1).
	AddrLabel string `json:"-"`
	// Match are further labels a series must carry (custom-ping: the
	// stable custom_id), so two targets on one address never share data.
	Match map[string]string `json:"-"`
	// NotBefore ignores every sample at or before it (B3-2: a DNS
	// resolution generation never inherits the samples of an earlier
	// address or generation).
	NotBefore time.Time `json:"-"`
	// Silent: nobody asked for this target and it has never answered
	// (Answered). Without an answer it is unknown, not down.
	Silent bool `json:"-"`
}

// ReasonNeverAnswered is the reason of a Silent target without an answer.
const ReasonNeverAnswered = "never_answered"

// GatewayTargets returns the configured targets plus the gateways of the
// given WAN lines not already configured as isp_gateway.
func GatewayTargets(cfg []Gateway, lines []Line) []GatewayTarget {
	var out []GatewayTarget
	seen := map[string]bool{}
	for _, g := range cfg {
		out = append(out, GatewayTarget{ID: g.ID, Name: g.Name, Kind: g.Kind, Address: g.Address, Job: g.Job, Key: g.Key, Origin: "configured"})
		seen[g.Job+"|"+g.Address] = true
	}
	for _, l := range lines {
		job := gatewayJobs["isp_gateway"]
		if l.Gateway == "" || !l.Counted() || seen[job+"|"+l.Gateway] || len(out) >= MaxGateways {
			continue
		}
		seen[job+"|"+l.Gateway] = true
		out = append(out, GatewayTarget{ID: "isp-gw:" + l.Gateway, Name: l.Name, Kind: "isp_gateway", Address: l.Gateway, Job: job, Key: true, Origin: "isp_inventory"})
	}
	return out
}

// OriginFirewall marks the ICMP targets of the firewall VIP and units
// (UX-17). They feed the HA reachability only: they are not gateways and
// never appear in the gateway list or its counts.
const OriginFirewall = "firewall"

// FirewallTargets are the ICMP targets of the firewall VIP (infra-fw-ping)
// and units (infra-fw-unit-ping, and infra-fw-ping where a site pings the
// units under the VIP job) that are not already configured gateways.
// Without them the HA panel had no ICMP fact at all ("unknown") while the
// Ping view showed the same addresses up.
func FirewallTargets(fw *Firewall, existing []GatewayTarget) []GatewayTarget {
	if fw == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, t := range existing {
		seen[t.Job+"|"+t.Address] = true
	}
	var out []GatewayTarget
	add := func(name, kind, addr, job string) {
		if addr == "" || seen[job+"|"+addr] {
			return
		}
		seen[job+"|"+addr] = true
		out = append(out, GatewayTarget{ID: "fw:" + job + ":" + addr, Name: name, Kind: kind, Address: addr, Job: job, Origin: OriginFirewall})
	}
	add(fw.Name, "firewall_vip", fw.VIP, gatewayJobs["firewall_vip"])
	for _, u := range fw.Units {
		add(u.Name, "firewall_unit", u.Address, gatewayJobs["firewall_unit"])
		add(u.Name, "firewall_unit", u.Address, gatewayJobs["firewall_vip"])
	}
	return out
}

// ICMPTargets are every infrastructure ICMP target of cfg: the gateways
// (configured and WAN line gateways) and the firewall targets.
func ICMPTargets(cfg Config, lines []Line) []GatewayTarget {
	gws := GatewayTargets(cfg.Gateways, lines)
	return append(gws, FirewallTargets(cfg.Firewall, gws)...)
}

// GatewayQueries groups targets by job and chunks addresses so a request
// stays bounded. Targets outside their scope are not requested.
func GatewayQueries(ts []GatewayTarget) []Query {
	byJob := map[string][]string{}
	for _, t := range ts {
		if t.Scope != "" && t.Scope != "ok" {
			continue
		}
		byJob[t.Job] = append(byJob[t.Job], t.Address)
	}
	jobs := make([]string, 0, len(byJob))
	for j := range byJob {
		jobs = append(jobs, j)
	}
	sort.Strings(jobs)
	var out []Query
	for _, j := range jobs {
		addrs := uniqueStrings(byJob[j])
		for i := 0; i < len(addrs); i += gatewayChunkSize {
			k := i + gatewayChunkSize
			if k > len(addrs) {
				k = len(addrs)
			}
			sel, err := selector(gatewayMetrics, j, [][3]string{inSet("target_ip", addrs[i:k], false), inSet("phase", []string{"", "rtt"}, false)}, lossWindow(j))
			if err == nil {
				out = append(out, Query{Domain: "gateway", PromQL: sel})
			}
		}
	}
	return out
}

// GatewayResult is the ICMP result of one target.
type GatewayResult struct {
	GatewayTarget
	// State combines both facts: down / unknown / stale from
	// reachability; up with degraded quality is degraded; up otherwise
	// (quality may still be unknown: see Quality).
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Reachability of the newest scrape: up, down, unknown, stale.
	Reachability       string `json:"reachability"`
	ReachabilityReason string `json:"reachability_reason,omitempty"`
	// Quality: good, degraded, unknown.
	Quality       string   `json:"quality"`
	QualityReason string   `json:"quality_reason,omitempty"`
	RTTms         *float64 `json:"rtt_ms"`
	RTTMeanMs     *float64 `json:"rtt_mean_ms"`
	RTTMedianMs   *float64 `json:"rtt_median_ms"`
	RTTStddevMs   *float64 `json:"rtt_stddev_ms"`
	RTTSamples    int      `json:"rtt_samples"`
	// Loss is a fraction (0..1), of the last ten seconds where the target is
	// pinged densely, else of the window; nil below MinCoverage.
	Loss                *float64 `json:"loss"`
	Coverage            float64  `json:"coverage"`
	ValidSamples        int      `json:"valid_samples"`
	ScrapeFailures      int      `json:"scrape_failures"`
	ConsecutiveFailures int      `json:"consecutive_failures"`
	// Answered: some probe of the window succeeded.
	Answered bool `json:"-"`
	// Lost: the newest probe failed, but the target is not silent yet. The
	// alerts, which wait on their own, count from here.
	Lost bool `json:"-"`
	// Lossy is the settled word on loss: a probe of the window was lost, and
	// the dense pings of the last ten seconds were not all answered.
	Lossy bool `json:"-"`
	// LossMinute is the loss of the whole window, whatever Loss covers.
	LossMinute      *float64 `json:"-"`
	WindowSeconds   int      `json:"window_seconds"`
	IntervalSeconds float64  `json:"interval_seconds"`
	SampleAt        *string  `json:"sample_at"`
	Source          string   `json:"source"`
	// Newest are the valid probes of the last NewestSpan, up to SampleAt.
	Newest []Probe `json:"-"`
}

// Probe is one valid probe; RTTms is nil when it was lost.
type Probe struct {
	At    time.Time
	RTTms *float64
}

// silent tells an outage from loss: failures are the probes that failed since
// the last answer, l what the dense pings say (ok: there are any). Six of them in a
// row take about two seconds for a player and four for a switch or a line;
// at 20 % loss that happens once in 15 000 pings.
func silent(failures int, l fastping.Loss, ok bool) bool {
	return failures >= 5 || (ok && l.Row >= 6) || (!ok && failures >= 2)
}

// NewestSpan is how far back GatewayResult.Newest goes: longer than a screen
// waits between two reads of the history.
const NewestSpan = 40 * time.Second

// ComputeGateways computes every target. fetchErr maps a job to the
// error of its request(s); intervals are the configured job intervals.
func ComputeGateways(ts []GatewayTarget, series []Series, fetchErr map[string]string, q ICMPQuality, intervals map[string]time.Duration, now time.Time) []GatewayResult {
	out := make([]GatewayResult, 0, len(ts))
	idxs := map[string]map[string][]Series{}
	for _, t := range ts {
		label := t.AddrLabel
		if label == "" {
			label = "target_ip"
		}
		idx := idxs[label]
		if idx == nil {
			idx = byTarget(series, label)
			idxs[label] = idx
		}
		interval, window := jobInterval(t.Job, intervals), lossWindow(t.Job)
		r := GatewayResult{GatewayTarget: t, State: Unknown, Reachability: Unknown, Quality: Unknown,
			WindowSeconds: int(window / time.Second), IntervalSeconds: interval.Seconds(), Source: "blackbox_icmp:" + t.Job}
		finish := func(reason string) {
			if r.ReachabilityReason == "" {
				r.ReachabilityReason = reason
			}
			if r.QualityReason == "" {
				r.QualityReason = reason
			}
			r.Reason = reason
			out = append(out, r)
		}
		if t.Scope != "" && t.Scope != "ok" {
			finish(t.Scope)
			continue
		}
		if e := fetchErr[t.Job]; e != "" {
			finish("source_error")
			continue
		}
		mine := idx[t.Job+"|"+t.Address]
		base := map[string]string{"job": t.Job, label: t.Address}
		for k, v := range t.Match {
			base[k] = v
		}
		succ := pick(mine, with(base, "__name__", "probe_success"))
		upS := pick(mine, with(base, "__name__", "up"))
		rtt := pick(mine, with(with(base, "__name__", "probe_icmp_duration_seconds"), "phase", "rtt"))
		if len(succ) > 1 || len(upS) > 1 || len(rtt) > 1 {
			finish("duplicate_series")
			continue
		}
		from := now.Add(-window)
		if t.NotBefore.After(from) {
			from = t.NotBefore
		}
		var ups []Sample
		for _, s := range samplesOf(upS) {
			if s.At.After(from) && !s.At.After(now) {
				ups = append(ups, s)
				if s.V != 1 {
					r.ScrapeFailures++
				}
			}
		}
		ps, rs := samplesOf(succ), samplesOf(rtt)
		// Reachability: the newest scrape decides.
		newest, ok := latest(ups)
		switch {
		case !ok:
			finish("no_samples")
			continue
		case now.Sub(newest.At) > FreshAge(interval):
			r.State, r.Reachability = Stale, Stale
			finish("newest_scrape_too_old")
			continue
		case newest.V != 1:
			finish("scrape_failed")
			continue
		}
		pv, okP := valueAt(ps, newest.At)
		if !okP || (pv != 0 && pv != 1) {
			finish("probe_missing_at_scrape")
			continue
		}
		s := stamp(newest.At)
		r.SampleAt = &s
		if pv == 1 {
			r.Reachability = "up"
		} else {
			r.Reachability = Down
		}
		// Valid probes of the window, in time order.
		type probe struct {
			at                  time.Time
			ok, hole, gapBefore bool
		}
		var probes []probe
		var rtts []float64
		var lastRTT *float64
		failed := 0
		// Time-weighted coverage (D-F02 / D-R06): each valid probe covers the
		// time since the previous scrape up to 1.5 x its local cadence; any longer
		// gap is a missing-sample hole whose post-hole sample contributes only its
		// own expected interval (never 1.5 x and never a global 7.5 s cap).
		cadences := sampleCadences(t.Job, ups, intervals)
		var covered, rttCovered time.Duration
		prev := from
		for i, u := range ups {
			dt := u.At.Sub(prev)
			prev = u.At
			c := cadences[i]
			capGap := probeGapCap(c)
			gapHole := dt > capGap
			span := dt
			if gapHole {
				span = c
			}
			v, ok := valueAt(ps, u.At)
			if u.V != 1 || !ok || (v != 0 && v != 1) {
				// A failed scrape or a missing / invalid probe is a hole:
				// neither a success nor a failure, and covers zero time.
				probes = append(probes, probe{at: u.At, hole: true, gapBefore: gapHole})
				continue
			}
			r.ValidSamples++
			covered += span
			probes = append(probes, probe{at: u.At, ok: v == 1, gapBefore: gapHole})
			one := Probe{At: u.At}
			if v == 1 {
				if x, ok := valueAt(rs, u.At); ok && x > 0 && !math.IsInf(x, 0) && !math.IsNaN(x) {
					ms := x * 1000
					one.RTTms, lastRTT = &ms, &ms
					rtts = append(rtts, ms)
					rttCovered += span
				}
			} else {
				failed++
			}
			if t.Kind == "isp_gateway" || t.Kind == "server" { // drawn on the event screen
				if newest.At.Sub(u.At) <= NewestSpan && (one.RTTms != nil || v == 0) {
					r.Newest = append(r.Newest, one)
				}
			}
		}
		r.Answered = failed < r.ValidSamples
		if t.Silent && pv == 0 && !r.Answered {
			// It is no fault and no gap either: it leaves the counts.
			r.Key, r.Reachability = false, Unknown
			finish(ReasonNeverAnswered)
			continue
		}
		// Consecutive failures: newest valid probes back to a success or a
		// hole (failed scrape, missing probe or a missing-sample gap).
		for i := len(probes) - 1; i >= 0; i-- {
			p := probes[i]
			if p.hole || p.ok {
				break
			}
			r.ConsecutiveFailures++
			if p.gapBefore {
				break
			}
		}
		var dense fastping.Loss
		var hasDense bool
		if q.Recent != nil {
			dense, hasDense = q.Recent(t.Address)
		}
		sinceOK := 0
		for i := len(probes) - 1; i >= 0 && !probes[i].ok; i-- {
			if !probes[i].hole {
				sinceOK++
			}
		}
		if pv == 0 && r.Answered && !silent(sinceOK, dense, hasDense) {
			r.Reachability, r.Lost, r.RTTms = "up", true, lastRTT
		}
		span, minRTT := window, MinRTTSamples
		if t.Job == PlayerPingJob && r.ValidSamples >= minPlayerSamples {
			// Since the first probe, when that is within the window.
			minRTT = minPlayerSamples
			if first := ups[0].At.Add(-interval); first.Sub(now.Add(-window)) > interval {
				span = now.Sub(first)
			}
		}
		r.Coverage = math.Min(1, covered.Seconds()/span.Seconds())
		if r.ValidSamples > 0 && r.Coverage >= MinCoverage {
			l := float64(failed) / float64(r.ValidSamples)
			r.Loss, r.LossMinute = &l, &l
		}
		// A state keeps to the probes, so a single lost ping turns nothing
		// yellow; it ends when the loss shown is back at 0.
		slow := r.Loss
		if hasDense {
			r.Loss = &dense.Fraction
			if dense.Clean && slow != nil {
				slow = new(float64)
			}
		}
		r.Lossy = slow != nil && *slow > 0
		r.RTTSamples = len(rtts)
		if pv == 1 {
			if x, ok := valueAt(rs, newest.At); ok && x > 0 && !math.IsInf(x, 0) && !math.IsNaN(x) {
				ms := x * 1000
				r.RTTms = &ms
			}
		}
		rttCoverage := rttCovered.Seconds() / span.Seconds()
		if n := len(rtts); n >= minRTT && rttCoverage >= MinCoverage {
			var sum float64
			for _, v := range rtts {
				sum += v
			}
			mean := sum / float64(n)
			var sq float64
			for _, v := range rtts {
				sq += (v - mean) * (v - mean)
			}
			sd := math.Sqrt(sq / float64(n))
			sorted := slices.Sorted(slices.Values(rtts))
			median := (sorted[(n-1)/2] + sorted[n/2]) / 2
			r.RTTMeanMs, r.RTTMedianMs, r.RTTStddevMs = &mean, &median, &sd
		}
		// Quality.
		switch {
		case r.Reachability == Down:
			r.Quality, r.QualityReason = Unknown, "target_down"
		case q.LossPct == nil || q.RTTMs == nil:
			r.Quality, r.QualityReason = Unknown, "thresholds_unconfigured"
		case slow != nil && *slow*100 >= *q.LossPct:
			r.Quality, r.QualityReason = Degraded, "loss_over_threshold"
		case r.RTTms != nil && *r.RTTms >= *q.RTTMs:
			r.Quality, r.QualityReason = Degraded, "rtt_over_threshold"
		case slow == nil:
			r.Quality, r.QualityReason = Unknown, "insufficient_coverage"
		case r.RTTms == nil:
			r.Quality, r.QualityReason = Unknown, "newest_rtt_invalid"
		default:
			r.Quality = "good"
		}
		switch {
		case r.Reachability == Down:
			r.State, r.Reason = Down, "newest_probe_failed"
		case r.Quality == Degraded:
			r.State, r.Reason = Degraded, r.QualityReason
		default:
			r.State = "up"
		}
		out = append(out, r)
	}
	return out
}

// DensePings are the gateways to ping densely, with the spacing of their job
// (0: none). What never answered is left alone: the probes will notice when
// it does.
func DensePings(rs []GatewayResult, every func(job string) time.Duration) map[netip.Addr]time.Duration {
	out := map[netip.Addr]time.Duration{}
	for _, r := range rs {
		a, err := netip.ParseAddr(r.Address)
		if err != nil || r.Scope != "" && r.Scope != "ok" || r.Reason == ReasonNeverAnswered {
			continue
		}
		if d := every(r.Job); d > 0 && (out[a] == 0 || d < out[a]) {
			out[a] = d
		}
	}
	return out
}

// ReachabilityOf returns the ICMP facts of the given jobs by address
// (firewall VIP / unit jobs for HA, remote jobs for tunnels): the
// reachability fact only (a degraded target still answers: up).
func ReachabilityOf(rs []GatewayResult, jobs ...string) map[string]Reachability {
	out := map[string]Reachability{}
	for _, r := range rs {
		if !inStrings(jobs, r.Job) {
			continue
		}
		// One address probed by more than one job: a known fact is never
		// replaced by an unknown one.
		if prev, ok := out[r.Address]; ok && prev.State != "unknown" && r.Reachability == "unknown" {
			continue
		}
		out[r.Address] = Reachability{State: r.Reachability, SampleAt: r.SampleAt}
	}
	return out
}

func inStrings(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// ICMPQueries returns the bounded raw requests of one ICMP job for the
// given addresses (B3-1): the same metrics, phase filter and loss window
// as the gateway domain, the address matched on the job's own address
// label, chunked so one request stays bounded. Addresses must be
// validated IPv4 text.
func ICMPQueries(domain, job, addrLabel string, addrs []string) []Query {
	if addrLabel == "" {
		addrLabel = "target_ip"
	}
	addrs = uniqueStrings(addrs)
	var out []Query
	for i := 0; i < len(addrs); i += gatewayChunkSize {
		k := i + gatewayChunkSize
		if k > len(addrs) {
			k = len(addrs)
		}
		sel, err := selector(gatewayMetrics, job, [][3]string{inSet(addrLabel, addrs[i:k], false), inSet("phase", []string{"", "rtt"}, false)}, lossWindow(job))
		if err == nil {
			out = append(out, Query{Domain: domain, PromQL: sel})
		}
	}
	return out
}

// GatewayJob returns the ICMP job of a gateway kind ("" if none).
func GatewayJob(kind string) string { return gatewayJobs[kind] }
