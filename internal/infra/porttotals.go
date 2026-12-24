package infra

import (
	"context"
	"errors"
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

// totalsReach is how far before an end of the period its reading may lie.
const totalsReach = 2 * time.Minute

// PortTotals reads the error and discard counters of every port of the
// switch at target at from and at to (two requests) and returns the
// differences by ifIndex. A counter that went back was reset by a restart:
// what it counted since then is the total.
func PortTotals(ctx context.Context, r Reader, target string, from, to time.Time) (map[int]PortTotal, error) {
	read, err := errorCounters(ctx, r, target)
	if err != nil {
		return nil, err
	}
	a, err := read(from)
	b, err2 := read(to)
	if err := errors.Join(err, err2); err != nil {
		return nil, err
	}
	out := map[int]PortTotal{}
	add := func(idx string, in, outName string) *float64 {
		sum, found := 0.0, false
		for _, m := range []string{in, outName} {
			x, ok1 := a[idx+"|"+m]
			y, ok2 := b[idx+"|"+m]
			if !ok1 || !ok2 {
				continue
			}
			found = true
			if y >= x {
				sum += y - x
			} else {
				sum += y
			}
		}
		if !found {
			return nil
		}
		return &sum
	}
	for k := range b {
		for i := range k {
			if k[i] != '|' {
				continue
			}
			n, err := strconv.Atoi(k[:i])
			if _, done := out[n]; err == nil && !done {
				out[n] = PortTotal{Errors: add(k[:i], "ifInErrors", "ifOutErrors"), Discards: add(k[:i], "ifInDiscards", "ifOutDiscards")}
			}
			break
		}
	}
	return out, nil
}

// errorCounters returns a reader of the counters at an instant, by
// "ifIndex|metric".
func errorCounters(ctx context.Context, r Reader, target string) (func(time.Time) (map[string]float64, error), error) {
	sel, err := selector(errorMetrics, PortJob, [][3]string{inSet("target_ip", []string{target}, false)}, totalsReach)
	if err != nil {
		return nil, err
	}
	return func(at time.Time) (map[string]float64, error) {
		raw, err := r.QueryRawSamples(ctx, sel, at)
		if err != nil {
			return nil, err
		}
		out := map[string]float64{}
		for _, s := range convert(raw) {
			if last, ok := latest(s.Samples); ok {
				out[s.Labels["ifIndex"]+"|"+s.Labels["__name__"]] = last.V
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
	read, err := errorCounters(ctx, r, target)
	if err != nil {
		return nil, err
	}
	third := to.Sub(from) / 3
	var at [4]map[string]float64
	for i := range at {
		if at[i], err = read(from.Add(time.Duration(i) * third)); err != nil {
			return nil, err
		}
	}
	need := LastingErrors * max(1, float64(to.Sub(from))/float64(15*time.Minute))
	sums := map[int][3]float64{}
	for i := range 3 {
		for k, y := range at[i+1] {
			idx, metric, _ := strings.Cut(k, "|")
			x, ok := at[i][k]
			n, err := strconv.Atoi(idx)
			if !ok || err != nil || metric != "ifInErrors" && metric != "ifOutErrors" {
				continue
			}
			s := sums[n]
			if y >= x {
				s[i] += y - x
			} else {
				s[i] += y
			}
			sums[n] = s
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
