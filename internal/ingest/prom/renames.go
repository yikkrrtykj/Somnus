package prom

import (
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The name of a target is a label of its series: when a switch or a VLAN
// gets another name, or another event takes the device over, Prometheus
// ends one series and starts the next. These are one source. Everything
// that tells sources apart (job, target_ip, ifIndex, ...) is another label.

// maxRenames bounds the changes of name one read takes for renames. Two
// sources scraped side by side alternate all the time; someone who tries a
// second event on the same devices goes back and forth, and each stays for
// a while (minRun samples on average).
const (
	maxRenames = 3
	minRun     = 8
)

// SourceOf is what identifies the source of a series: its labels without
// the name shown and without the event that publishes it. instance is a
// name only next to target_ip; without it, instance is the address.
func SourceOf(labels map[string]string) string {
	id := make([]string, 0, len(labels))
	for k, v := range labels {
		switch k {
		case "display_name", "custom_group":
			continue
		case "ifName", "ifDescr", "ifAlias":
			// Names of the interface; ifIndex says which it is. The series
			// of the switches had them until 2.2.6.
			if labels["ifIndex"] != "" {
				continue
			}
		case "workspace_id":
			// Which event publishes it. Without one it is not ours.
			v = strconv.FormatBool(v != "")
		case "instance":
			if labels["target_ip"] != "" {
				continue
			}
		}
		id = append(id, k+"\x00"+v)
	}
	sort.Strings(id)
	return strings.Join(id, "\x01")
}

// bySource groups the indexes of raw, in order of first appearance.
func bySource(raw []RawSeries) [][]int {
	at := map[string]int{}
	var out [][]int
	for i, s := range raw {
		k := SourceOf(s.Labels)
		g, ok := at[k]
		if !ok {
			g = len(out)
			at[k] = g
			out = append(out, nil)
		}
		out[g] = append(out[g], i)
	}
	return out
}

// JoinRenames makes one series of stored samples out of those a renamed
// target left behind one after the other; it carries the newest name. Series
// that run side by side are two sources and stay apart, as they are.
func JoinRenames(raw []RawSeries) []RawSeries {
	if len(raw) < 2 {
		return raw
	}
	out := make([]RawSeries, 0, len(raw))
	for _, g := range bySource(raw) {
		if s, ok := joinSamples(raw, g); ok {
			out = append(out, s)
			continue
		}
		for _, i := range g {
			out = append(out, raw[i])
		}
	}
	return out
}

func joinSamples(raw []RawSeries, group []int) (RawSeries, bool) {
	if len(group) == 1 {
		return raw[group[0]], true
	}
	type sample struct {
		Sample
		series int
	}
	var all []sample
	invalid := 0
	for _, i := range group {
		invalid += raw[i].Invalid
		for _, x := range raw[i].Samples {
			all = append(all, sample{x, i})
		}
	}
	if len(all) == 0 {
		return RawSeries{}, false
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].T < all[j].T })
	s := RawSeries{Labels: raw[all[len(all)-1].series].Labels, Invalid: invalid, Samples: make([]Sample, len(all))}
	changes, most := 0, max(maxRenames, len(all)/minRun)
	for i, x := range all {
		s.Samples[i] = x.Sample
		if i > 0 && x.series != all[i-1].series {
			if changes++; changes > most || x.T == all[i-1].T {
				return RawSeries{}, false
			}
		}
	}
	return s, true
}

// gappy says whether an instant from first on is missing before the last one
// raw has: there the metric may have been recorded under its older name.
func gappy(raw []RawSeries, first time.Time, step time.Duration) bool {
	var at []float64
	for _, s := range raw {
		for _, x := range s.Samples {
			at = append(at, x.T)
		}
	}
	slices.Sort(at)
	next := float64(first.UnixMilli()) / 1000
	for _, t := range at {
		if t > next+step.Seconds()/2 {
			return true
		}
		next = t + step.Seconds()
	}
	return len(at) == 0
}

// continued puts the points that a metric has under its older name before
// those under the name of today; where both have one, that of today counts.
func continued(was, now []RawSeries) []RawSeries {
	have := map[float64]bool{}
	for _, s := range now {
		for _, x := range s.Samples {
			have[x.T] = true
		}
	}
	var out []RawSeries
	for _, s := range was {
		s.Samples = slices.DeleteFunc(slices.Clone(s.Samples), func(x Sample) bool { return have[x.T] })
		if len(s.Samples) == 0 {
			continue
		}
		s.Labels = maps.Clone(s.Labels)
		delete(s.Labels, "__name__")
		out = append(out, s)
	}
	for _, s := range now {
		s.Labels = maps.Clone(s.Labels)
		delete(s.Labels, "__name__")
		out = append(out, s)
	}
	return out
}

// JoinPoints is JoinRenames for the points of a range query of expr. Around a
// rename both series have points, for as long as expr looks back: there a
// rate is the sum of the two (each counts its own part of the window), a
// maximum the larger one, and any other value the newer one. A longer time
// side by side means two sources: ok is false.
func JoinPoints(raw []RawSeries, expr string, reach, step time.Duration) (_ RawSeries, ok bool) {
	expr = strings.TrimLeft(expr, "(")
	if len(bySource(raw)) != 1 {
		return RawSeries{}, false
	}
	order := append([]RawSeries(nil), raw...)
	for _, s := range order {
		if len(s.Samples) == 0 {
			return RawSeries{}, false
		}
	}
	first := func(s RawSeries) float64 { return s.Samples[0].T }
	last := func(s RawSeries) float64 { return s.Samples[len(s.Samples)-1].T }
	sort.SliceStable(order, func(i, j int) bool {
		if first(order[i]) != first(order[j]) {
			return first(order[i]) < first(order[j])
		}
		return last(order[i]) < last(order[j])
	})
	out := RawSeries{Labels: order[0].Labels, Samples: append([]Sample(nil), order[0].Samples...), Invalid: order[0].Invalid}
	for i, s := range order[1:] {
		if prev := order[i]; first(s) == first(prev) && last(s) == last(prev) {
			return RawSeries{}, false
		}
		before := len(out.Samples)
		at := make(map[float64]int, before)
		for i, x := range out.Samples {
			at[x.T] = i
		}
		both := 0
		for _, x := range s.Samples {
			i, seen := at[x.T]
			if !seen {
				out.Samples = append(out.Samples, x)
				continue
			}
			both++
			switch have := out.Samples[i].V; {
			case strings.HasPrefix(expr, "rate("):
				out.Samples[i].V = have + x.V
			case strings.HasPrefix(expr, "max_over_time("):
				out.Samples[i].V = max(have, x.V)
			default:
				out.Samples[i].V = x.V
			}
		}
		// Twice: a name changed and changed back. More often: still most of
		// the time only one of them is there.
		if time.Duration(both)*step > 2*(reach+step) && 2*both > min(before, len(s.Samples)) {
			return RawSeries{}, false
		}
		sort.Slice(out.Samples, func(i, j int) bool { return out.Samples[i].T < out.Samples[j].T })
		out.Labels, out.Invalid = s.Labels, out.Invalid+s.Invalid
	}
	return out, true
}
