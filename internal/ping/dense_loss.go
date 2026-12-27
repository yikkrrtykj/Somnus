package ping

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/fastping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// denseGap: counters further apart than this (the monitor was restarted, a
// scrape failed) say nothing about the time between.
const denseGap = 6 * time.Second

// probeWeight is what one probe of Prometheus counts beside the dense pings: one
// more ping, in the seconds the densest class sends them at.
const probeWeight = 0.2

// totals are the counters of one address at one moment.
type totals struct {
	at        time.Time
	all, lost float64
}

// denseLoss adds the loss of the dense pings to the probes of a segment.
// Probes from before there were any keep to themselves, so a chart runs on
// across the upgrade. The probes are the history: without the counters it is
// given as it is.
func (h *Historian) denseLoss(ctx context.Context, seg *HistorySegment, w Window, secs int) {
	if len(seg.Points) == 0 {
		return
	}
	q := fmt.Sprintf(`{__name__=~"%s|%s",job=%q,target_ip=%q}[%ds]`, fastping.MetricSeconds, fastping.MetricLostSeconds, fastping.JobName, w.Address, secs+10)
	raw, err := h.Reader.QueryRawSamples(ctx, q, w.To)
	if err != nil || len(raw) == 0 {
		return
	}
	byAt := map[int64]*totals{}
	seen := map[int64]int{}
	for _, s := range raw {
		for _, p := range s.Samples {
			k := int64(p.T * 1000)
			t := byAt[k]
			if t == nil {
				t = &totals{at: time.UnixMilli(k)}
				byAt[k] = t
			}
			switch s.Labels["__name__"] {
			case fastping.MetricSeconds:
				t.all, seen[k] = p.V, seen[k]|1
			case fastping.MetricLostSeconds:
				t.lost, seen[k] = p.V, seen[k]|2
			}
		}
	}
	var c []totals
	for k, t := range byAt {
		if seen[k] == 3 {
			c = append(c, *t)
		}
	}
	slices.SortFunc(c, func(a, b totals) int { return a.at.Compare(b.at) })
	addDenseLoss(seg, c)
}

func addDenseLoss(seg *HistorySegment, c []totals) {
	var sum float64
	n := 0
	for i := range seg.Points {
		p := &seg.Points[i]
		at, err := timefmt.Parse(p.At)
		if err != nil || !p.Valid {
			continue
		}
		own := 0.0
		if !p.OK {
			own = 1
		}
		// The counters are read at moments of their own: the pair around the
		// probe, or the last one before it.
		j := sort.Search(len(c), func(j int) bool { return c[j].at.After(at) })
		if j == len(c) {
			j--
		}
		if j >= 1 && at.Sub(c[j].at).Abs() <= denseGap && c[j].at.Sub(c[j-1].at) <= denseGap {
			if all, lost := c[j].all-c[j-1].all, c[j].lost-c[j-1].lost; all > 0 && lost >= 0 && lost <= all*1.0001 {
				own = min(1, (lost+own*probeWeight)/(all+probeWeight))
				l := own
				p.Loss = &l
			}
		}
		sum += own
		n++
	}
	if n > 0 && seg.Stats.Loss != nil {
		l := sum / float64(n)
		seg.Stats.Loss = &l
	}
}
