package infra

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// PortTotal is how many packets a port counted as errors or discards in a
// period; nil when a counter has no reading at both ends.
type PortTotal struct {
	Errors   *float64
	Discards *float64
}

// totalsReach is how far before a period the readings of its start may lie:
// a port without a link is not read, and its counters stand still.
const totalsReach = 6 * time.Hour

// PortTotals reads the error and discard counters of every port of the
// switch at target at from and at to (two requests) and returns the
// differences by ifIndex. A counter that went back was reset by a restart:
// what it counted since then is the total.
func PortTotals(ctx context.Context, r Reader, target string, from, to time.Time) (map[int]PortTotal, error) {
	read, err := errorCounters(r, target, to.Sub(from))
	if err != nil {
		return nil, err
	}
	a, err := read(ctx, from)
	b, err2 := read(ctx, to)
	if err := errors.Join(err, err2); err != nil {
		return nil, err
	}
	if err := firstReadings(ctx, r, target, a, b, from, to); err != nil {
		return nil, err
	}
	out := map[int]PortTotal{}
	for k := range b {
		idx, _, _ := strings.Cut(k, "|")
		n, err := strconv.Atoi(idx)
		if _, done := out[n]; err != nil || done {
			continue
		}
		add := func(metrics ...string) *float64 {
			sum, found := 0.0, false
			for _, m := range metrics {
				if x, ok := counted(a, b, idx, m); ok {
					sum, found = sum+x, true
				}
			}
			if !found {
				return nil
			}
			return &sum
		}
		out[n] = PortTotal{Errors: add("ifInErrors", "ifOutErrors"), Discards: add("ifInDiscards", "ifOutDiscards")}
	}
	return out, nil
}

// firstReadings adds to a, the readings at the start of a period, the first
// ones of the ports that had no link for hours before and got one in it.
func firstReadings(ctx context.Context, r Reader, target string, a, b map[string]float64, from, to time.Time) error {
	var late []string
	for k := range b {
		idx, metric, _ := strings.Cut(k, "|")
		_, was := a[idx+"|ifOperStatus"]
		if _, read := a[k]; was && !read && metric != "ifOperStatus" && !slices.Contains(late, idx) {
			late = append(late, idx)
		}
	}
	if len(late) == 0 {
		return nil
	}
	sel, err := selector(errorMetrics, PortJob, [][3]string{inSet("target_ip", []string{target}, false), inSet("ifIndex", late, false)}, to.Sub(from))
	if err != nil {
		return err
	}
	raw, err := r.QueryRawSamples(ctx, sel, to)
	if err != nil {
		return err
	}
	for _, s := range convert(raw) {
		if k := s.Labels["ifIndex"] + "|" + s.Labels["__name__"]; len(s.Samples) > 0 {
			if _, read := a[k]; !read {
				a[k] = s.Samples[0].V
			}
		}
	}
	return nil
}

// counted is what the metric of a port counted from the readings a to the
// readings b. Counters that were not read are those of a port that had no
// link; ok is false when the port itself was not read at both.
func counted(a, b map[string]float64, idx, metric string) (_ float64, ok bool) {
	_, was := a[idx+"|ifOperStatus"]
	_, is := b[idx+"|ifOperStatus"]
	x, ok1 := a[idx+"|"+metric]
	y, ok2 := b[idx+"|"+metric]
	switch {
	case ok1 && ok2 && y >= x:
		return y - x, true
	case ok1 && ok2:
		return y, true
	case was && is && !ok2:
		return 0, true
	}
	return 0, false
}

// errorCounters returns a reader of the last counters and status before an
// instant, by "ifIndex|metric".
func errorCounters(r Reader, target string, period time.Duration) (func(context.Context, time.Time) (map[string]float64, error), error) {
	sel, err := selector(append([]string{"ifOperStatus"}, errorMetrics...), PortJob, [][3]string{inSet("target_ip", []string{target}, false)}, period+totalsReach)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, at time.Time) (map[string]float64, error) {
		// One value per series, not the samples of all these hours.
		raw, err := r.QueryRawSamples(ctx, "last_over_time("+sel+")[1s:1s]", at)
		if err != nil {
			return nil, err
		}
		out := map[string]float64{}
		for _, s := range convert(raw) {
			k := s.Labels["ifIndex"] + "|" + s.Labels["__name__"]
			// A port called by another name before has two series here: the
			// later reading is the larger one.
			if last, ok := latest(s.Samples); ok {
				out[k] = max(out[k], last.V)
			}
		}
		return out, nil
	}, nil
}

const (
	// LastingErrors: fewer errors than this in a quarter of an hour are
	// single ones, whatever caused them.
	LastingErrors = 3
	// ManyErrors at once are worth a look even when they stopped.
	ManyErrors = 100
)

// LastingPortErrors tells which ports go on counting errors: in at least two
// thirds of the period, and LastingErrors for every quarter of an hour of it.
// Errors of one moment (a cable plugged in, a switch restarted) are not
// lasting.
func LastingPortErrors(ctx context.Context, r Reader, target string, from, to time.Time) (map[int]bool, error) {
	read, err := errorCounters(r, target, to.Sub(from))
	if err != nil {
		return nil, err
	}
	third := to.Sub(from) / 3
	var at [4]map[string]float64
	for i := range at {
		if at[i], err = read(ctx, from.Add(time.Duration(i)*third)); err != nil {
			return nil, err
		}
	}
	need := LastingErrors * max(1, float64(to.Sub(from))/float64(15*time.Minute))
	sums := map[int][3]float64{}
	for i := range 3 {
		for k := range at[i+1] {
			idx, metric, _ := strings.Cut(k, "|")
			n, err := strconv.Atoi(idx)
			if err != nil || metric != "ifInErrors" && metric != "ifOutErrors" {
				continue
			}
			if x, ok := counted(at[i], at[i+1], idx, metric); ok {
				s := sums[n]
				s[i] += x
				sums[n] = s
			}
		}
	}
	out := map[int]bool{}
	for n, s := range sums {
		thirds := 0
		for _, x := range s {
			if x > 0 {
				thirds++
			}
		}
		out[n] = thirds >= 2 && s[0]+s[1]+s[2] >= need
	}
	return out, nil
}
