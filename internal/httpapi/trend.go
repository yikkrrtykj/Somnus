package httpapi

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// V2.0-D D-R01/D-R04: the seat latency trend of the tournament screen. The
// event view, its fullscreen and the big screen read the same projection
// (ActionProjectionRead): team/seat keyed points only — never an address,
// MAC, port, target key or target name. The seat's target is the entry
// that decided its status in the published players view (the same entry
// the tournament projection shows).

// trendRanges are the windows the screen offers (V1 trend panel: 15 min).
var trendRanges = map[string]time.Duration{"5m": 5 * time.Minute, "15m": 15 * time.Minute, "30m": 30 * time.Minute}

// maxTrendSeats bounds one read (the largest layout has 18 teams x 5).
const maxTrendSeats = 128

// trendTTL is how long one computed trend is shared by every screen of a
// Workspace (players are probed every 2 s; each screen refreshes on its own).
const trendTTL = 10 * time.Second

// trendFailTTL is how long a trend with unavailable seats or probes is
// shared: a history source that recovers shows on every screen within a
// couple of seconds, while a source that stays down is not hit by every
// screen request.
const trendFailTTL = 2 * time.Second

type trendSeat struct {
	Team   int    `json:"team"`
	Seat   int    `json:"seat"`
	Status string `json:"status"` // ok | no_target | unattributed | unavailable
	// Points are [unix seconds, rtt ms | null, loss 0..1 | null]: null RTT
	// is a lost or missing probe, null loss a scrape failure (never zero).
	Points [][3]*float64 `json:"points"`
}

type trendBody struct {
	Start         string      `json:"start"`
	End           string      `json:"end"`
	Range         string      `json:"range"`
	PlayersVer    int64       `json:"players_version"`
	Mode          string      `json:"mode"` // raw | aggregate | mixed
	StepSeconds   int         `json:"step_seconds,omitempty"`
	Seats         []trendSeat `json:"seats"`
	Unavailable   int         `json:"unavailable"`
	ComputedAt    string      `json:"computed_at"`
	ComputeMillis float64     `json:"compute_ms"`
}

type trendEntry struct {
	at   time.Time
	ttl  time.Duration
	body json.RawMessage
}

type trendCache struct {
	mu sync.Mutex
	m  map[string]trendEntry
}

func (c *trendCache) get(key string, now time.Time) (json.RawMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || now.Sub(e.at) >= e.ttl || now.Before(e.at) {
		return nil, false
	}
	return e.body, true
}

func (c *trendCache) put(key string, now time.Time, body json.RawMessage, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]trendEntry{}
	}
	for k, e := range c.m { // bounded: drop expired entries
		if now.Sub(e.at) >= e.ttl {
			delete(c.m, k)
		}
	}
	c.m[key] = trendEntry{now, ttl, body}
}

// seatTargets returns each placed seat with the ping key of its deciding
// entry ("" when the seat has none).
func seatTargets(p *players.Published) ([]trendSeat, []string) {
	var seats []trendSeat
	var keys []string
	for _, t := range p.Teams {
		for _, s := range t.Seats {
			ts := trendSeat{Team: t.Team, Seat: s.Seat, Status: "no_target", Points: [][3]*float64{}}
			key := ""
			for _, e := range s.Entries {
				if e.Status == s.Status && e.PingKey != "" {
					key = e.PingKey
					break
				}
			}
			seats = append(seats, ts)
			keys = append(keys, key)
		}
	}
	return seats, keys
}

func f64(v float64) *float64 { return &v }

func segmentPoints(seg ping.HistorySegment) [][3]*float64 {
	var out [][3]*float64
	if seg.Mode == "aggregate" {
		for _, b := range seg.Buckets {
			at, err := timefmt.Parse(b.From)
			if err != nil {
				continue
			}
			var loss *float64
			if b.Probes > 0 {
				loss = f64(float64(b.Failures) / float64(b.Probes))
			}
			out = append(out, [3]*float64{f64(float64(at.Unix())), b.RTTAvgMs, loss})
		}
		return out
	}
	for _, p := range seg.Points {
		at, err := timefmt.Parse(p.At)
		if err != nil {
			continue
		}
		var rtt, loss *float64
		if p.Valid {
			if p.OK {
				rtt, loss = p.RTTms, f64(0)
			} else {
				loss = f64(1)
			}
		}
		// To the millisecond: every seat is probed at its own moment.
		out = append(out, [3]*float64{f64(float64(at.UnixMilli()) / 1000), rtt, loss})
	}
	return out
}

// trendRange reads the only query parameter of a trend, range (default
// 15m), and its span.
func trendRange(r *http.Request) (string, time.Duration, error) {
	q := r.URL.Query()
	for k := range q {
		if k != "range" {
			return "", 0, apperr.New(apperr.CodeBadRequest, "unknown query parameter "+k)
		}
	}
	rg := q.Get("range")
	if rg == "" {
		rg = "15m"
	}
	span, ok := trendRanges[rg]
	if !ok {
		return "", 0, apperr.New(apperr.CodeBadRequest, "unknown range")
	}
	return rg, span, nil
}

// seriesPoints flattens one history series into time-ordered points and a
// status, recording its modes and raising *step to its largest step. A
// series without segments has no probe authorization window in range
// (B3-R3): no attributable history, which is not "no samples".
func seriesPoints(hs ping.HistorySeries, modes map[string]bool, step *int) ([][3]*float64, string) {
	pts := [][3]*float64{}
	for _, seg := range hs.Segments {
		modes[seg.Mode] = true
		if seg.StepSecond > *step {
			*step = seg.StepSecond
		}
		pts = append(pts, segmentPoints(seg)...)
	}
	sort.SliceStable(pts, func(a, b int) bool { return *pts[a][0] < *pts[b][0] })
	if len(hs.Segments) == 0 {
		return pts, "unattributed"
	}
	return pts, "ok"
}

// trendMode names the resolution of a trend from the modes it read.
func trendMode(modes map[string]bool) string {
	switch {
	case modes["raw"] && modes["aggregate"]:
		return "mixed"
	case modes["aggregate"]:
		return "aggregate"
	}
	return "raw"
}

func (s *Server) tournamentTrend(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	rg, span, err := trendRange(r)
	if err != nil {
		return err
	}
	p, err := s.playersPublished(rc)
	if err != nil {
		return err
	}
	if s.deps.History == nil || s.deps.Ping == nil {
		return apperr.New(apperr.CodeUnavailable, "ping history is not enabled")
	}
	now := s.now()
	ckey := rc.ws + "|" + rg + "|" + strconv.FormatInt(p.Version, 10)
	if body, ok := s.trend.get(ckey, now); ok {
		writeView(w, body, p.Expired(now))
		return nil
	}
	started := time.Now()
	seats, keys := seatTargets(p)
	if len(seats) > maxTrendSeats {
		return apperr.New(apperr.CodeBadRequest, "too many seats for one trend")
	}
	end := now.Truncate(time.Second)
	out := trendBody{Start: timefmt.Format(end.Add(-span)), End: timefmt.Format(end), Range: rg, PlayersVer: p.Version, Seats: seats}
	v, vOK := s.deps.Ping.Get(rc.ws)
	cfg, _ := s.deps.Ping.Config(rc.ws)
	interval := func(job string) time.Duration { return infra.JobInterval(job, cfg.Intervals) }
	idx := map[string][]int{}
	var uniq []string
	for i, k := range keys {
		if k == "" {
			continue
		}
		if _, seen := idx[k]; !seen {
			uniq = append(uniq, k)
		}
		idx[k] = append(idx[k], i)
	}
	modes := map[string]bool{}
	apply := func(series []ping.HistorySeries) {
		for _, hs := range series {
			pts, status := seriesPoints(hs, modes, &out.StepSeconds)
			for _, i := range idx[hs.Key] {
				out.Seats[i].Status, out.Seats[i].Points = status, pts
			}
		}
	}
	if len(uniq) > 0 && vOK {
		req := ping.HistoryRequest{Keys: uniq, Start: end.Add(-span), End: end}
		res, err := s.deps.History.Read(r.Context(), rc.ws, v, req, interval)
		if err == nil {
			apply(res.Series)
		} else {
			// Isolate the failing seats: read one by one (bounded by the
			// seat count) so one target's conflict never blanks the screen.
			for _, k := range uniq {
				one, err := s.deps.History.Read(r.Context(), rc.ws, v, ping.HistoryRequest{Keys: []string{k}, Start: req.Start, End: req.End}, interval)
				if err != nil {
					for _, i := range idx[k] {
						out.Seats[i].Status = "unavailable"
					}
					continue
				}
				apply(one.Series)
			}
		}
	} else if len(uniq) > 0 {
		for _, k := range uniq {
			for _, i := range idx[k] {
				out.Seats[i].Status = "unavailable"
			}
		}
	}
	for _, st := range out.Seats {
		if st.Status == "unavailable" {
			out.Unavailable++
		}
	}
	out.Mode = trendMode(modes)
	out.ComputedAt = timefmt.Format(now)
	out.ComputeMillis = float64(time.Since(started).Microseconds()) / 1000
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	ttl := trendTTL
	if out.Unavailable > 0 {
		ttl = trendFailTTL
	}
	s.trend.put(ckey, now, body, ttl)
	writeView(w, body, p.Expired(now))
	return nil
}
