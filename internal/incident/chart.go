package incident

import (
	"math"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Kinds of charts.
const (
	ChartLines  = "lines"  // values over time
	ChartStrips = "strips" // one strip a row, with the periods something was down
)

// Kinds of spans on a strip.
const (
	SpanDown = "down" // did not answer
	SpanGap  = "gap"  // nothing was recorded
)

// Chart is what a report draws, without words: the page and the Word file draw
// the same numbers, and the text names the lines (Plot).
type Chart struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
	// Ticks are the times on the axis, in the zone of the site, which is
	// OffsetS seconds ahead of UTC.
	Ticks   []Tick `json:"ticks"`
	OffsetS int    `json:"offset_s"`
	// Lines: a value every StepS seconds from From on, in Unit; null where
	// there is none.
	Unit   string       `json:"unit,omitempty"`
	StepS  int          `json:"step_s,omitempty"`
	Top    float64      `json:"top,omitempty"`
	Marks  []float64    `json:"marks,omitempty"` // the values on the axis
	Values [][]*float64 `json:"values,omitempty"`
	// Down are periods to shade behind the lines, Strips the rows of a
	// strip chart.
	Down   []Span   `json:"down,omitempty"`
	Strips [][]Span `json:"strips,omitempty"`
}

// Tick is a time on the axis; At is its place, 0 to 1.
type Tick struct {
	At    float64 `json:"at"`
	Label string  `json:"label"`
}

// Span is a period, as places on the axis.
type Span struct {
	A    float64 `json:"a"`
	B    float64 `json:"b"`
	Kind string  `json:"kind"`
}

// Curve is a course of values as it was read, for a chart.
type Curve struct {
	Subject string
	Unit    string // "bps" or "ms"
	From    time.Time
	Step    time.Duration
	Values  [][]*float64
}

// chartPoints is how many steps a chart has at most.
const chartPoints = 240

// NewCurve is an empty course of n lines over [from, to].
func NewCurve(subject, unit string, n int, from, to time.Time, least time.Duration) Curve {
	step := max(least, (to.Sub(from)+chartPoints-1)/chartPoints).Truncate(time.Second)
	step = max(step, time.Second)
	c := Curve{Subject: subject, Unit: unit, From: from, Step: step}
	for range n {
		c.Values = append(c.Values, make([]*float64, max(1, int((to.Sub(from)+step-1)/step))))
	}
	return c
}

// Add notes a value of line i; of several in one step the highest stays.
func (c Curve) Add(i int, at time.Time, v float64) {
	k := int(at.Sub(c.From) / c.Step)
	if at.Before(c.From) || k >= len(c.Values[i]) {
		return
	}
	if p := c.Values[i][k]; p == nil || v > *p {
		c.Values[i][k] = &v
	}
}

func (c Curve) empty() bool {
	for _, l := range c.Values {
		for _, v := range l {
			if v != nil {
				return false
			}
		}
	}
	return true
}

type axis struct{ from, to time.Time }

func (a axis) place(t time.Time) float64 {
	p := t.Sub(a.from).Seconds() / max(1, a.to.Sub(a.from).Seconds())
	return math.Round(min(1, max(0, p))*1e5) / 1e5
}

func (a axis) span(from, to time.Time, kind string) (Span, bool) {
	return Span{A: a.place(from), B: a.place(to), Kind: kind}, to.After(a.from) && from.Before(a.to)
}

func (a axis) gaps(list []Gap) []Span {
	var out []Span
	for _, g := range list {
		x, _ := timefmt.Parse(g.From)
		y, _ := timefmt.Parse(g.To)
		if s, ok := a.span(x, y, SpanGap); ok {
			out = append(out, s)
		}
	}
	return out
}

// ticks are at most about eight round times.
func (a axis) ticks(loc *time.Location) []Tick {
	length := a.to.Sub(a.from)
	every := 24 * time.Hour
	for _, d := range []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute,
		15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 4 * time.Hour, 6 * time.Hour, 12 * time.Hour} {
		if length <= 8*d {
			every = d
			break
		}
	}
	layout := "15:04"
	if every < time.Minute {
		layout = "15:04:05"
	}
	first := a.from.In(loc)
	midnight := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, loc)
	out := []Tick{}
	for t := midnight.Add(a.from.Sub(midnight).Truncate(every)); !t.After(a.to); t = t.Add(every) {
		if t.Before(a.from) {
			continue
		}
		l := t.In(loc).Format(layout)
		if l == "00:00" && t.Equal(a.to) && length == 24*time.Hour {
			l = "24:00"
		}
		out = append(out, Tick{At: a.place(t), Label: l})
	}
	return out
}

func offset(t time.Time, loc *time.Location) int {
	_, s := t.In(loc).Zone()
	return s
}

// scale is the unit a rate is written in, and its size.
func scale(top float64) (float64, string) {
	switch {
	case top >= 1e9:
		return 1e9, "Gbps"
	case top >= 1e6:
		return 1e6, "Mbps"
	case top >= 1e3:
		return 1e3, "Kbps"
	}
	return 1, "bps"
}

// marks are the round values of an axis that holds top: three to five steps.
func marks(top float64) []float64 {
	if top <= 0 {
		top = 1
	}
	p := math.Pow(10, math.Floor(math.Log10(top)))
	step := p
	for _, s := range []float64{p / 5, p / 4, p / 2, p, 2 * p} {
		if top <= 5*s {
			step = s
			break
		}
	}
	out := []float64{0}
	for v := step; ; v += step {
		out = append(out, round(v, 4))
		if v >= top {
			return out
		}
	}
}

// round keeps n significant digits.
func round(v float64, n int) float64 {
	x, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', n, 64), 64)
	return x
}

// lines draws a course. Its axis begins at nought.
func (c Curve) lines(id string, down []Span, loc *time.Location) Chart {
	top := 0.0
	for _, l := range c.Values {
		for _, v := range l {
			if v != nil {
				top = max(top, *v)
			}
		}
	}
	div, unit := 1.0, c.Unit
	if unit == "bps" {
		div, unit = scale(top)
	}
	least := 1.0 // a quiet line is no mountain
	if unit == "ms" {
		least = 5
	}
	a := axis{c.From, c.From.Add(time.Duration(len(c.Values[0])) * c.Step)}
	out := Chart{ID: id, Kind: ChartLines, From: timefmt.Format(a.from), To: timefmt.Format(a.to), Ticks: a.ticks(loc), OffsetS: offset(a.from, loc), Unit: unit, StepS: int(c.Step / time.Second), Marks: marks(max(least, top/div)), Down: down}
	out.Top = out.Marks[len(out.Marks)-1]
	for _, l := range c.Values {
		row := make([]*float64, len(l))
		for i, v := range l {
			if v != nil {
				x := round(*v/div, 4)
				row[i] = &x
			}
		}
		out.Values = append(out.Values, row)
	}
	return out
}

// strips are the periods the subjects of rows did not answer, and the gaps of
// the record as a last row without a name.
func strips(id string, a axis, rows []Often, events []notify.Event, gaps []Gap, now time.Time, loc *time.Location) (Chart, []string) {
	c := Chart{ID: id, Kind: ChartStrips, From: timefmt.Format(a.from), To: timefmt.Format(a.to), Ticks: a.ticks(loc), OffsetS: offset(a.from, loc)}
	var names []string
	for _, d := range rows[:min(len(rows), mostStrips)] {
		var row []Span
		for _, e := range events {
			if e.Subject != d.Name || !IsOutage(e) {
				continue
			}
			if s, ok := a.span(since(e), until(e, now), SpanDown); ok {
				row = append(row, s)
			}
		}
		names = append(names, d.Name)
		c.Strips = append(c.Strips, row)
	}
	if row := a.gaps(gaps); len(row) > 0 {
		names = append(names, "") // the text names it
		c.Strips = append(c.Strips, row)
	}
	return c, names
}

// label writes a value of an axis.
func label(v float64) string { return strconv.FormatFloat(round(v, 4), 'f', -1, 64) }
