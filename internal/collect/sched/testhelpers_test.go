package sched

import "time"

// Helpers only the tests use.

// Quantile returns the upper bound of the bucket holding quantile q (the
// maximum for the open bucket); zero when empty.
func (h Histogram) Quantile(q float64) time.Duration {
	if h.Count == 0 {
		return 0
	}
	rank := int64(q*float64(h.Count) + 0.999999)
	var seen int64
	for i, c := range h.Counts {
		seen += c
		if seen >= rank {
			if i < len(bucketBounds) {
				return min(bucketBounds[i], h.Max)
			}
			return h.Max
		}
	}
	return h.Max
}
