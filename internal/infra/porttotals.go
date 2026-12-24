package infra

import (
	"context"
	"errors"
	"strconv"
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
	sel, err := selector(errorMetrics, PortJob, [][3]string{inSet("target_ip", []string{target}, false)}, totalsReach)
	if err != nil {
		return nil, err
	}
	read := func(at time.Time) (map[string]float64, error) {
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
