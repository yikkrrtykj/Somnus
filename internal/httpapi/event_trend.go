package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// RC.4 E1/E4: the Ping history of the event screen's ISP gateway probes and
// game servers. Like the seat trend it is a projection read (the event
// view, its fullscreen and the Kiosk): series are keyed by screen slot
// (line / server order of the event_wan projection) and carry points only,
// never a key, address or target name.

// maxEventProbes bounds one read (lines + servers).
const maxEventProbes = 64

type eventTrendSeries struct {
	Slot int `json:"slot"`
	// Status: ok, no_target (no probe configured), unattributed (no
	// probe window in range) or unavailable (the read failed).
	Status string        `json:"status"`
	Points [][3]*float64 `json:"points"`
}

type eventTrendBody struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Range    string `json:"range"`
	InfraVer int64  `json:"infra_version"`
	// ProbeSlotsID: the probes of the slots below (see the event WAN
	// projection's probe_slots_id); a client draws the trend only when
	// both IDs match (R03).
	ProbeSlotsID  string             `json:"probe_slots_id"`
	Mode          string             `json:"mode"`
	StepSeconds   int                `json:"step_seconds,omitempty"`
	Lines         []eventTrendSeries `json:"lines"`
	Servers       []eventTrendSeries `json:"servers"`
	ComputedAt    string             `json:"computed_at"`
	ComputeMillis float64            `json:"compute_ms"`
}

// keyHistory reads the history of keys (bounded, one read; on failure one
// read per key so one failing target never blanks the others). It returns
// per key the points and a status, the largest step and the modes seen.
func (s *Server) keyHistory(ctx context.Context, ws string, keys []string, start, end time.Time) (map[string][][3]*float64, map[string]string, int, map[string]bool) {
	pts, status := map[string][][3]*float64{}, map[string]string{}
	modes, step := map[string]bool{}, 0
	var uniq []string
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, seen := status[k]; !seen {
			uniq = append(uniq, k)
			status[k] = "unavailable"
		}
	}
	if len(uniq) == 0 || s.deps.History == nil || s.deps.Ping == nil {
		return pts, status, 0, modes
	}
	v, ok := s.deps.Ping.Get(ws)
	if !ok {
		return pts, status, 0, modes
	}
	cfg, _ := s.deps.Ping.Config(ws)
	interval := func(job string) time.Duration { return infra.JobInterval(job, cfg.Intervals) }
	apply := func(series []ping.HistorySeries) {
		for _, hs := range series {
			p := [][3]*float64{}
			for _, seg := range hs.Segments {
				modes[seg.Mode] = true
				if seg.StepSecond > step {
					step = seg.StepSecond
				}
				p = append(p, segmentPoints(seg)...)
			}
			sort.SliceStable(p, func(a, b int) bool { return *p[a][0] < *p[b][0] })
			st := "ok"
			if len(hs.Segments) == 0 {
				st = "unattributed"
			}
			pts[hs.Key], status[hs.Key] = p, st
		}
	}
	// A configured gateway probe that is not a Ping view target (game
	// servers, ISP gateways) is read as its probe: job + target_ip, the
	// attribution of the live gateway reading.
	since := s.probeSince(ctx, ws, uniq, end)
	var viewKeys []string
	for _, k := range uniq {
		if _, ok := v.Target(k); ok {
			viewKeys = append(viewKeys, k)
			continue
		}
		// R03: only samples since the probe's configuration began are
		// this probe's (an address moved between servers, or given to a
		// server, carries an earlier owner's history).
		from, ok := since[k]
		if !ok {
			status[k] = "unattributed"
			continue
		}
		if from.Before(start) {
			from = start
		}
		if !end.After(from) {
			status[k] = "unattributed"
			continue
		}
		job, addr, _ := strings.Cut(k, "|")
		seg, err := s.deps.History.ProbeTrend(ctx, job, addr, from, end, interval(job))
		if err == nil {
			apply([]ping.HistorySeries{{Key: k, Segments: []ping.HistorySegment{seg}}})
		}
	}
	uniq = viewKeys
	if len(uniq) == 0 {
		return pts, status, step, modes
	}
	req := ping.HistoryRequest{Keys: uniq, Start: start, End: end}
	if res, err := s.deps.History.Read(ctx, ws, v, req, interval); err == nil {
		apply(res.Series)
		return pts, status, step, modes
	}
	for _, k := range uniq {
		one, err := s.deps.History.Read(ctx, ws, v, ping.HistoryRequest{Keys: []string{k}, Start: start, End: end}, interval)
		if err == nil {
			apply(one.Series)
		}
	}
	return pts, status, step, modes
}

func (s *Server) eventTrend(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	q := r.URL.Query()
	for k := range q {
		if k != "range" {
			return apperr.New(apperr.CodeBadRequest, "unknown query parameter "+k)
		}
	}
	rg := q.Get("range")
	if rg == "" {
		rg = "15m"
	}
	span, ok := trendRanges[rg]
	if !ok {
		return apperr.New(apperr.CodeBadRequest, "unknown range")
	}
	if s.deps.Infra == nil {
		return apperr.New(apperr.CodeUnavailable, "infrastructure monitoring is not enabled")
	}
	iv, ok := s.deps.Infra.Get(rc.ws, true)
	if !ok || iv.Snapshot == nil {
		return apperr.New(apperr.CodeUnavailable, "infrastructure view is not ready")
	}
	snap := iv.Snapshot
	now := s.now()
	ckey := "event|" + rc.ws + "|" + rg + "|" + strconv.FormatInt(snap.Sequence, 10)
	if body, ok := s.trend.get(ckey, now); ok {
		writeView(w, body, false)
		return nil
	}
	started := time.Now()
	lineKeys, serverKeys := infra.EventProbeKeys(snap)
	if len(lineKeys)+len(serverKeys) > maxEventProbes {
		return apperr.New(apperr.CodeBadRequest, "too many probes for one trend")
	}
	end := now.Truncate(time.Second)
	pts, status, step, modes := s.keyHistory(r.Context(), rc.ws, append(append([]string{}, lineKeys...), serverKeys...), end.Add(-span), end)
	series := func(keys []string) []eventTrendSeries {
		out := make([]eventTrendSeries, 0, len(keys))
		for i, k := range keys {
			e := eventTrendSeries{Slot: i, Status: "no_target", Points: [][3]*float64{}}
			if k != "" {
				e.Status = status[k]
				if p := pts[k]; p != nil {
					e.Points = p
				}
			}
			out = append(out, e)
		}
		return out
	}
	out := eventTrendBody{Start: timefmt.Format(end.Add(-span)), End: timefmt.Format(end), Range: rg, InfraVer: snap.Sequence, ProbeSlotsID: infra.EventProbeSlotsID(snap),
		StepSeconds: step, Lines: series(lineKeys), Servers: series(serverKeys)}
	switch {
	case modes["raw"] && modes["aggregate"]:
		out.Mode = "mixed"
	case modes["aggregate"]:
		out.Mode = "aggregate"
	default:
		out.Mode = "raw"
	}
	out.ComputedAt = timefmt.Format(now)
	out.ComputeMillis = float64(time.Since(started).Microseconds()) / 1000
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	s.trend.put(ckey, now, body)
	writeView(w, body, false)
	return nil
}

// probeSince returns when each probe key's configuration began: from the
// managed revision history (wsconfig.ProbeSince); a key it cannot prove
// (a file-configured Workspace) starts when this process first served it,
// so history from before a restart is not claimed without proof.
func (s *Server) probeSince(ctx context.Context, ws string, keys []string, now time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	var proved map[string]time.Time
	if s.deps.Store != nil {
		if m, _, err := wsconfig.ProbeSince(ctx, s.deps.Store.Reader(), ws); err == nil {
			proved = m
		}
	}
	s.trend.mu.Lock()
	defer s.trend.mu.Unlock()
	if s.trend.seen == nil {
		s.trend.seen = map[string]map[string]time.Time{}
	}
	seen := map[string]time.Time{}
	for _, k := range keys {
		if at, ok := proved[k]; ok {
			out[k] = at
			continue
		}
		at, ok := s.trend.seen[ws][k]
		if !ok {
			at = now
		}
		seen[k], out[k] = at, at
	}
	// Bounded: only the keys of the current read are remembered.
	s.trend.seen[ws] = seen
	return out
}
