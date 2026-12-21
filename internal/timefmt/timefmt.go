// Package timefmt is the single representation of stored and served times
// (R-08): UTC, RFC 3339, with exactly nine fractional digits. Every value
// has the same length, so text order (SQL comparisons, ORDER BY, CHECK
// constraints) is time order. Trimmed RFC3339Nano is not: "10:00:00.5Z"
// sorts before "10:00:00Z".
package timefmt

import "time"

// Layout is the fixed-width storage layout.
const Layout = "2006-01-02T15:04:05.000000000Z"

// Format renders t in UTC with nine fractional digits.
func Format(t time.Time) string {
	t = t.UTC()
	year, month, day := t.Date()
	if year < 0 || year > 9999 {
		return t.Format(Layout)
	}
	hour, min, sec := t.Clock()
	// Fixed width: write the digits in place (time.Format interprets the
	// layout on every call; this is on every refresh's hot path).
	var b [len(Layout)]byte
	put := func(i, v, n int) {
		for j := i + n - 1; j >= i; j-- {
			b[j] = byte('0' + v%10)
			v /= 10
		}
	}
	put(0, year, 4)
	b[4] = '-'
	put(5, int(month), 2)
	b[7] = '-'
	put(8, day, 2)
	b[10] = 'T'
	put(11, hour, 2)
	b[13] = ':'
	put(14, min, 2)
	b[16] = ':'
	put(17, sec, 2)
	b[19] = '.'
	put(20, t.Nanosecond(), 9)
	b[29] = 'Z'
	return string(b[:])
}

// Parse reads any RFC 3339 time, including the trimmed form written before
// schema 5.
func Parse(s string) (time.Time, error) { return time.Parse(time.RFC3339Nano, s) }
