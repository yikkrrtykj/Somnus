package infra

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// WAN history (V2.0-D F01; V1 WAN traffic history parity). The live view
// carries only the 15-minute trend window; this read covers a preset or a
// custom range of up to 7 days and never presents the live window as the
// history.
//
// Identity: a line key is metric_target + ifIndex (V1). Each generation of
// a key froze its trusted (device, port) binding; a point of generation g
// is served only while the B0 attribution segment of that address and
// ifIndex names g's port (or, for a generation without a port, any single
// trusted segment) for the whole rate window. History is therefore never
// joined by today's ifIndex or address: a replaced device, a re-indexed
// port or another holder of the address yields a gap, not borrowed data.
//
// Rates: ifHCIn/OutOctets x 8 between two reads in a row, and of the reads of
// one step the highest, so that a burst of seconds is not thinned out. Where a
// step holds many reads (over 30 s) the point is the mean of the step and the
// highest read stands beside it (in_peak_bps, out_peak_bps). A minute that
// contains a counter decrease (resets) or a change of
// ifCounterDiscontinuityTime is left out of the highest, and the whole step
// of the mean (stricter than Prometheus' reset repair, as the live view). A
// step with fewer than two samples has no rate. A failed query is an error of
// that line, never zeros.

// WAN history bounds.
const (
	WANHistoryMaxLines  = 4
	WANHistoryMaxSpan   = 7 * 24 * time.Hour
	WANHistoryPoints    = 240
	wanHistoryMinStep   = 10 * time.Second
	wanHistoryMinWindow = time.Minute // of a mean
	// wanHistoryPeakStep: up to this step the points are single reads.
	wanHistoryPeakStep = 30 * time.Second
	// wanHistoryMaxQueries bounds the Prometheus requests of one read
	// (two per generation in range, four with the means).
	wanHistoryMaxQueries = 48
	// WANHistoryMaxInFlight bounds concurrent history reads.
	WANHistoryMaxInFlight = 4
)

// WANHistoryPresets are the fixed history windows.
var WANHistoryPresets = map[string]time.Duration{
	"5m": 5 * time.Minute, "15m": 15 * time.Minute, "30m": 30 * time.Minute,
	"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour,
}

// RangeReader is the Prometheus range access of history reads (selectors
// are built by the server only).
type RangeReader interface {
	QueryRange(ctx context.Context, promql string, start, end time.Time, step time.Duration) ([]prom.RawSeries, error)
}

// WANHistoryRequest is a validated request.
type WANHistoryRequest struct {
	LineIDs    []string
	Start, End time.Time
}

// ParseWANHistory validates line keys and a preset or a custom range.
func ParseWANHistory(ids []string, preset, start, end string, now time.Time) (WANHistoryRequest, error) {
	bad := func(reason, m string) (WANHistoryRequest, error) {
		return WANHistoryRequest{}, apperr.Reasoned(apperr.CodeBadRequest, reason, m, nil)
	}
	if len(ids) == 0 || len(ids) > WANHistoryMaxLines {
		return bad("wan_history_lines", "between 1 and 4 lines")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || len(id) > 160 || seen[id] {
			return bad("wan_history_lines", "invalid or repeated line")
		}
		seen[id] = true
	}
	r := WANHistoryRequest{LineIDs: ids}
	switch {
	case preset != "" && start == "" && end == "":
		d, ok := WANHistoryPresets[preset]
		if !ok {
			return bad("wan_history_range", "unknown range")
		}
		r.End = now.UTC().Truncate(time.Second)
		r.Start = r.End.Add(-d)
	case preset == "" && start != "" && end != "":
		s, err1 := time.Parse(time.RFC3339, start)
		e, err2 := time.Parse(time.RFC3339, end)
		if err1 != nil || err2 != nil {
			return bad("wan_history_range", "start and end must be RFC 3339")
		}
		r.Start, r.End = s.UTC().Truncate(time.Second), e.UTC().Truncate(time.Second)
		if r.End.Sub(r.Start) < time.Minute || r.End.After(now.Add(time.Minute)) || r.End.Sub(r.Start) > WANHistoryMaxSpan || now.Sub(r.Start) > WANHistoryMaxSpan+time.Hour {
			return bad("wan_history_range", "range must be ordered, at least 1 min, not in the future and at most 7 d within the last 7 d")
		}
	default:
		return bad("wan_history_range", "give a range or start and end")
	}
	return r, nil
}

// wanHistoryStep returns the evaluation step of a span and the window of its
// means, 0 when the points are single reads: at most WANHistoryPoints points,
// never below the 10 s a firewall is read in; the window covers the step so
// every sample counts.
func wanHistoryStep(span time.Duration) (step, window time.Duration) {
	step = time.Duration(math.Ceil(float64(span)/float64(WANHistoryPoints)/float64(time.Second))) * time.Second
	if step < wanHistoryMinStep {
		step = wanHistoryMinStep
	}
	if step <= wanHistoryPeakStep {
		return step, 0
	}
	return step, max(step, wanHistoryMinWindow)
}

// WANHistoryPoint is one point; a nil rate is a gap.
type WANHistoryPoint struct {
	T      string   `json:"t"`
	InBPS  *float64 `json:"in_bps"`
	OutBPS *float64 `json:"out_bps"`
	// The highest read of a step whose point is a mean.
	InPeakBPS  *float64 `json:"in_peak_bps,omitempty"`
	OutPeakBPS *float64 `json:"out_peak_bps,omitempty"`
}

// Peak returns the highest read the point stands for, per direction.
func (p WANHistoryPoint) Peak() (in, out *float64) {
	in, out = p.InBPS, p.OutBPS
	if p.InPeakBPS != nil {
		in = p.InPeakBPS
	}
	if p.OutPeakBPS != nil {
		out = p.OutPeakBPS
	}
	return in, out
}

// WANHistoryGeneration is one generation of the line inside the range.
type WANHistoryGeneration struct {
	Generation int    `json:"generation"`
	DeviceID   string `json:"device_id,omitempty"`
	PortID     string `json:"port_id,omitempty"`
	From       string `json:"from"`
	To         string `json:"to"`
	// EndReason: device_replaced, port_changed, binding_gained,
	// binding_lost, removed; empty for the current generation.
	EndReason string `json:"end_reason,omitempty"`
	// Attribution: bound, or the binding state that kept it from data.
	Attribution string `json:"attribution"`
	Error       string `json:"error,omitempty"`
}

// WANHistoryLine is the history of one line.
type WANHistoryLine struct {
	ID          string                 `json:"id"`
	Name        string                 `json:"name"`
	Role        string                 `json:"role"`
	Observation string                 `json:"observation"`
	State       string                 `json:"state"`
	Capacity    Capacity               `json:"capacity"`
	Generations []WANHistoryGeneration `json:"generations"`
	Points      []WANHistoryPoint      `json:"points"`
	// Coverage counts grid points with a rate per direction.
	InPoints  int `json:"in_points"`
	OutPoints int `json:"out_points"`
	// Gaps counts points without a rate by reason: no_generation (the
	// line did not exist), not_attributed (no trusted segment of the
	// generation's port), no_rate (missing samples, a counter reset or a
	// discontinuity), source_error.
	Gaps  map[string]int `json:"gaps"`
	Error string         `json:"error,omitempty"`
}

// WANHistoryResult is one history read.
type WANHistoryResult struct {
	Start       string `json:"start"`
	End         string `json:"end"`
	StepSeconds int    `json:"step_seconds"`
	// RateWindowSeconds is what the rate of a point is the mean of, and
	// PeakWindowSeconds what its highest is.
	RateWindowSeconds int              `json:"rate_window_seconds"`
	PeakWindowSeconds int              `json:"peak_window_seconds"`
	Source            string           `json:"source"`
	Lines             []WANHistoryLine `json:"lines"`
	// Partial is true when any line had a source error.
	Partial bool `json:"partial"`
}

// wanGen is one generation with its parsed window.
type wanGen struct {
	Line
	from, to time.Time // to zero while current
}

// lineGenerations returns every generation of id in inv (current last). A key
// carries the ifIndex, and the members of a firewall pair may number the same
// interface differently: the generations of the same port under its other
// numbers at the address belong to the line as well, each read by its own.
func lineGenerations(inv Inventory, id string) (cur *Line, gens []wanGen) {
	add := func(l Line) {
		g := wanGen{Line: l, from: parseStamp(l.ValidFrom)}
		if l.ValidTo != "" {
			g.to = parseStamp(l.ValidTo)
		}
		gens = append(gens, g)
	}
	ports := map[[2]string]bool{}
	for _, l := range append(append([]Line{}, inv.Lines...), inv.History...) {
		if l.ID == id && l.PortID != "" {
			ports[[2]string{l.MetricTarget, l.PortID}] = true
		}
	}
	for _, l := range inv.History {
		if l.ID == id || ports[[2]string{l.MetricTarget, l.PortID}] {
			add(l)
		}
	}
	for i := range inv.Lines {
		if inv.Lines[i].ID == id {
			cur = &inv.Lines[i]
			add(inv.Lines[i])
		}
	}
	sort.SliceStable(gens, func(i, j int) bool {
		if gens[i].from.Equal(gens[j].from) {
			return gens[i].Generation < gens[j].Generation
		}
		return gens[i].from.Before(gens[j].from)
	})
	return cur, gens
}

// wanRateQuery is the strict rate selector of one direction of one
// interface: fn (rate, irate) x 8, minus windows with a counter decrease or a
// discontinuity change. Labels are validated values (IPv4, integer).
func wanRateQuery(fn, metric, target string, ifIndex int, window time.Duration) (string, error) {
	m := [][3]string{equal(WANTargetLabel, target), equal(WANIfIndexLabel, strconv.Itoa(ifIndex))}
	ctr, err := selector([]string{metric}, WANJob, m, window)
	if err != nil {
		return "", err
	}
	disc, err := selector([]string{"ifCounterDiscontinuityTime"}, WANJob, m, window)
	if err != nil {
		return "", err
	}
	return "(" + fn + "(" + ctr + ") * 8) unless on(" + WANTargetLabel + "," + WANIfIndexLabel + ") (resets(" + ctr + ") > 0)" +
		" unless on(" + WANTargetLabel + "," + WANIfIndexLabel + ") (changes(" + disc + ") > 0)", nil
}

// wanPeakQuery is the highest rate between two reads within a step. averaged:
// the firewall renews its counter too slowly for that (slowCounter); the
// highest mean of a minute stands in.
func wanPeakQuery(metric, target string, ifIndex int, step, reach time.Duration, averaged bool) (string, error) {
	fn := "irate"
	if averaged {
		fn = "rate"
	}
	q, err := wanRateQuery(fn, metric, target, ifIndex, reach)
	if err != nil {
		return "", err
	}
	// Twice as often as a firewall is read, so no read falls between.
	return "max_over_time((" + q + ")[" + strconv.Itoa(int(step/time.Second)) + "s:5s])", nil
}

// WANHistory reads the RX/TX history of up to four lines of ws. ids are the
// keys as the caller sees them (redacted for readers without identity
// values); the body is redacted the same way.
func (r *Runtime) WANHistory(ctx context.Context, ws string, req WANHistoryRequest, identityValues bool) (json.RawMessage, error) {
	if r.o.History == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "wan history is not enabled")
	}
	select {
	case r.histSem <- struct{}{}:
		defer func() { <-r.histSem }()
	default:
		return nil, apperr.Reasoned(apperr.CodeRateLimited, "wan_history_busy", "too many history reads in progress", nil)
	}
	inv, err := r.o.Store.Load(ctx, ws)
	if err != nil {
		return nil, err
	}
	// Resolve the caller's keys (a redacted key maps to exactly one line).
	byCaller := map[string]string{}
	all := map[string]bool{}
	for _, l := range append(append([]Line{}, inv.Lines...), inv.History...) {
		all[l.ID] = true
	}
	for id := range all {
		k := id
		if !identityValues {
			k = redactString(id, r.redactKey, true)
		}
		byCaller[k] = id
	}
	res, err := readWANHistory(ctx, r.o.History, r.o.Attributor, ws, inv, req, byCaller, r.wanReads(ws))
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(res)
	if err != nil || identityValues {
		return body, err
	}
	return Redact(body, r.redactKey)
}

// wanReads is how the counters of the lines are read: how often, and the lines
// whose firewall renews them more slowly.
type wanReads struct {
	every    time.Duration
	averaged map[string]bool
}

func (r *Runtime) wanReads(ws string) wanReads {
	how := wanReads{every: 10 * time.Second, averaged: map[string]bool{}}
	if st := r.state(ws); st != nil {
		st.mu.Lock()
		how.every = max(how.every, st.cfg.FirewallScrapeInterval)
		st.mu.Unlock()
	}
	if full, _, ok := r.GetPair(ws); ok && full.Snapshot != nil {
		for _, l := range full.Snapshot.WAN.Lines {
			how.averaged[l.ID] = l.In.Averaged || l.Out.Averaged
		}
	}
	return how
}

// reach is how far back the two reads of a rate may lie: a minute, and one
// missed read.
func (w wanReads) reach() time.Duration { return max(time.Minute, 3*w.every) }

func readWANHistory(ctx context.Context, rr RangeReader, attr Attributor, ws string, inv Inventory, req WANHistoryRequest, keys map[string]string, how wanReads) (WANHistoryResult, error) {
	step, mean := wanHistoryStep(req.End.Sub(req.Start))
	// What a point draws on: the reads of its step, and the one before each.
	window := max(step+how.reach(), mean)
	// Grid aligned to the step so equal requests share points.
	first := req.Start.Truncate(step)
	if first.Before(req.Start) {
		first = first.Add(step)
	}
	var grid []time.Time
	for t := first; !t.After(req.End); t = t.Add(step) {
		grid = append(grid, t)
	}
	res := WANHistoryResult{Start: timefmt.Format(req.Start), End: timefmt.Format(req.End), StepSeconds: int(step / time.Second),
		RateWindowSeconds: int(max(mean, how.every) / time.Second), PeakWindowSeconds: int(how.every / time.Second), Source: WANJob, Lines: []WANHistoryLine{}}
	queries := 0
	for _, key := range req.LineIDs {
		id, ok := keys[key]
		if !ok {
			return WANHistoryResult{}, apperr.Reasoned(apperr.CodeNotFound, "wan_line_not_found", "line not found", nil)
		}
		cur, gens := lineGenerations(inv, id)
		hl := WANHistoryLine{ID: id, Generations: []WANHistoryGeneration{}, Gaps: map[string]int{}}
		latest := gens[len(gens)-1].Line
		if cur != nil {
			latest = *cur
		}
		hl.Name, hl.Role, hl.Observation, hl.State, hl.Capacity = latest.Name, latest.Role, latest.Observation, latest.State, latest.Capacity
		in := make([]*float64, len(grid))
		out := make([]*float64, len(grid))
		inPeak := make([]*float64, len(grid))
		outPeak := make([]*float64, len(grid))
		peakOver := how.every
		if how.averaged[id] {
			peakOver = how.reach()
		}
		res.PeakWindowSeconds = max(res.PeakWindowSeconds, int(peakOver/time.Second))
		covered := make([]bool, len(grid))
		attributed := make([]bool, len(grid))
		failed := make([]bool, len(grid))
		for _, g := range gens {
			// The generation's part of the range (a point needs its whole
			// rate window inside the generation).
			from, to := g.from, g.to
			if to.IsZero() || to.After(req.End) {
				to = req.End
			}
			if from.Before(req.Start.Add(-window)) {
				from = req.Start.Add(-window)
			}
			if !to.After(from) || g.MetricTarget == "" || g.MetricIfIndex <= 0 {
				continue
			}
			hg := WANHistoryGeneration{Generation: g.Generation, DeviceID: g.DeviceID, PortID: g.PortID,
				From: g.ValidFrom, To: g.ValidTo, Attribution: BindingUnbound}
			if g.State == LineHistorical {
				hg.EndReason = g.StateReason
			}
			for i, t := range grid {
				if !t.Before(g.from) && (g.to.IsZero() || t.Before(g.to)) {
					covered[i] = true
				}
			}
			subject := Subject{Key: id, Address: g.MetricTarget, IfIndex: g.MetricIfIndex}
			var b Binding
			if attr != nil {
				bs, err := attr.Resolve(ctx, ws, []Subject{subject}, nil, from, to)
				if err != nil {
					return WANHistoryResult{}, err
				}
				if !bs.Active {
					hg.Attribution = BindingInactive
				} else {
					b = bs.Get(id)
					hg.Attribution = b.State
				}
			}
			// pointOK: the whole window [t-window, t] lies in one trusted
			// segment of this generation's port and inside the generation.
			pointOK := func(t time.Time) bool {
				w0 := t.Add(-window)
				if w0.Before(g.from) || !g.to.IsZero() && !t.Before(g.to) {
					return false
				}
				a, ok1 := b.SegmentAt(w0)
				c, ok2 := b.SegmentAt(t)
				if !ok1 || !ok2 || !a.sameDomain(c) || b.OverlapsOther(w0, t) {
					return false
				}
				if g.PortID != "" && c.PortID != g.PortID || g.DeviceID != "" && c.DeviceID != g.DeviceID {
					return false
				}
				return true
			}
			found := false
			for i, t := range grid {
				if covered[i] && pointOK(t) {
					attributed[i], found = true, true
				}
			}
			if !found {
				hl.Generations = append(hl.Generations, hg)
				continue
			}
			type read struct {
				metric string
				dst    []*float64
				peak   bool
			}
			reads := []read{{"ifHCInOctets", in, true}, {"ifHCOutOctets", out, true}}
			if mean > 0 {
				reads = []read{{"ifHCInOctets", in, false}, {"ifHCOutOctets", out, false}, {"ifHCInOctets", inPeak, true}, {"ifHCOutOctets", outPeak, true}}
			}
			for _, dir := range reads {
				if queries >= wanHistoryMaxQueries {
					hg.Error = "budget_exceeded"
					break
				}
				q, err := wanRateQuery("rate", dir.metric, g.MetricTarget, g.MetricIfIndex, max(mean, wanHistoryMinWindow))
				if dir.peak {
					q, err = wanPeakQuery(dir.metric, g.MetricTarget, g.MetricIfIndex, step, how.reach(), how.averaged[id])
				}
				if err != nil {
					hg.Error = "invalid_identity"
					break
				}
				queries++
				qs, qe := first, req.End
				raw, err := rr.QueryRange(ctx, q, qs, qe, step)
				if err != nil {
					hg.Error = classify(ctx, err)
					break
				}
				if len(raw) > 1 {
					if one, ok := prom.JoinPoints(raw, q, window, step); ok {
						raw = []prom.RawSeries{one} // the firewall was renamed
					}
				}
				if len(raw) > 1 {
					// Two series for one interface are never chosen or summed.
					hg.Error = "duplicate_series"
					break
				}
				if len(raw) == 0 {
					continue
				}
				vals := map[int64]float64{}
				for _, s := range raw[0].Samples {
					vals[int64(math.Round(s.T))] = s.V
				}
				for i, t := range grid {
					if !attributed[i] || !pointOK(t) {
						continue
					}
					if v, ok := vals[t.Unix()]; ok && v >= 0 && v <= maxBps && !math.IsNaN(v) {
						x := v
						dir.dst[i] = &x
					}
				}
			}
			if hg.Error != "" {
				for i, t := range grid {
					if pointOK(t) {
						failed[i] = true
						in[i], out[i], inPeak[i], outPeak[i] = nil, nil, nil, nil
					}
				}
				hl.Error = hg.Error
			}
			hl.Generations = append(hl.Generations, hg)
		}
		hl.Points = make([]WANHistoryPoint, len(grid))
		for i, t := range grid {
			hl.Points[i] = WANHistoryPoint{T: timefmt.Format(t), InBPS: in[i], OutBPS: out[i]}
			if in[i] != nil {
				hl.InPoints++
				hl.Points[i].InPeakBPS = inPeak[i]
			}
			if out[i] != nil {
				hl.OutPoints++
				hl.Points[i].OutPeakBPS = outPeak[i]
			}
			if in[i] != nil && out[i] != nil {
				continue
			}
			switch {
			case failed[i]:
				hl.Gaps["source_error"]++
			case !covered[i]:
				hl.Gaps["no_generation"]++
			case !attributed[i]:
				hl.Gaps["not_attributed"]++
			default:
				hl.Gaps["no_rate"]++
			}
		}
		if hl.Error != "" {
			res.Partial = true
		}
		res.Lines = append(res.Lines, hl)
	}
	return res, nil
}

func classify(ctx context.Context, err error) string {
	var qe *prom.QueryError
	if errors.As(err, &qe) {
		return qe.Kind
	}
	if ctx.Err() != nil {
		return "timeout"
	}
	return "unavailable"
}
