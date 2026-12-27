package incident

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// The charts of a Word file are pictures: every viewer shows them, those of
// phones included. The only words on them are digits, which are drawn as
// strokes, so no font is needed.

type rgb [3]uint8

// The colours of a report on paper; web/src/proto/Document.tsx has the same.
var (
	colPaper = rgb{0xFF, 0xFF, 0xFF}
	colGrid  = rgb{0xE4, 0xE7, 0xEC}
	colAxis  = rgb{0x98, 0xA0, 0xAC}
	colText  = rgb{0x6B, 0x72, 0x80}
	colDown  = rgb{0xD0, 0x3B, 0x3B}
	colShade = rgb{0xFB, 0xE9, 0xE9}
	colGap   = rgb{0xB4, 0xBA, 0xC4}
	colMist  = rgb{0xEE, 0xF0, 0xF3}
	colTrack = rgb{0xF3, 0xF4, 0xF6}
	colLines = []rgb{{0x2A, 0x78, 0xD6}, {0xEB, 0x68, 0x34}}
)

// dots is how many dots of a picture stand for one of the page's pixels.
const dots = 2

type picture struct {
	img  *image.RGBA
	w, h int
}

// newPicture is a white picture of w by h page pixels.
func newPicture(w, h int) *picture {
	p := &picture{img: image.NewRGBA(image.Rect(0, 0, w*dots, h*dots)), w: w * dots, h: h * dots}
	p.box(0, 0, float64(w), float64(h), colPaper)
	return p
}

func (p *picture) png() ([]byte, error) {
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	err := enc.Encode(&b, p.img)
	return b.Bytes(), err
}

func (p *picture) blend(x, y int, c rgb, a float64) {
	if x < 0 || y < 0 || x >= p.w || y >= p.h || a <= 0 {
		return
	}
	a = min(a, 1)
	i := p.img.PixOffset(x, y)
	mix := func(old, now uint8) uint8 { return uint8(math.Round(float64(old)*(1-a) + float64(now)*a)) }
	px := p.img.Pix[i : i+4 : i+4]
	p.img.SetRGBA(x, y, color.RGBA{mix(px[0], c[0]), mix(px[1], c[1]), mix(px[2], c[2]), 0xFF})
}

// box fills a rectangle; its edges may lie between two dots.
func (p *picture) box(x0, y0, x1, y1 float64, c rgb) {
	x0, y0, x1, y1 = x0*dots, y0*dots, x1*dots, y1*dots
	part := func(i int, a, b float64) float64 { return min(float64(i+1), b) - max(float64(i), a) }
	for y := int(math.Floor(y0)); y < int(math.Ceil(y1)); y++ {
		for x := int(math.Floor(x0)); x < int(math.Ceil(x1)); x++ {
			p.blend(x, y, c, part(x, x0, x1)*part(y, y0, y1))
		}
	}
}

type spot struct{ x, y float64 }

// strokes draws connected lines, round at their ends. What several of them
// cover is covered once.
func (p *picture) strokes(paths [][]spot, width float64, c rgb) {
	half := width * dots / 2
	cover := map[int]float64{}
	for _, path := range paths {
		for i := range path {
			a, b := path[i], path[min(i+1, len(path)-1)]
			if i == len(path)-1 && len(path) > 1 {
				break
			}
			ax, ay, bx, by := a.x*dots, a.y*dots, b.x*dots, b.y*dots
			dx, dy := bx-ax, by-ay
			long := dx*dx + dy*dy
			for y := int(min(ay, by) - half - 1); y <= int(max(ay, by)+half+1); y++ {
				for x := int(min(ax, bx) - half - 1); x <= int(max(ax, bx)+half+1); x++ {
					if x < 0 || y < 0 || x >= p.w || y >= p.h {
						continue
					}
					px, py := float64(x)+0.5, float64(y)+0.5
					t := 0.0
					if long > 0 {
						t = min(1, max(0, ((px-ax)*dx+(py-ay)*dy)/long))
					}
					if v := half + 0.5 - math.Hypot(px-ax-t*dx, py-ay-t*dy); v > 0 {
						cover[y*p.w+x] = max(cover[y*p.w+x], min(1, v))
					}
				}
			}
		}
	}
	for i, v := range cover {
		p.blend(i%p.w, i/p.w, c, v)
	}
}

// arc is a part of an ellipse, in quarters of a turn clockwise from the top.
func arc(cx, cy, rx, ry, from, to float64) []spot {
	const n = 20
	out := make([]spot, 0, n+1)
	for i := range n + 1 {
		a := (from + (to-from)*float64(i)/n) * math.Pi / 2
		out = append(out, spot{cx + rx*math.Sin(a), cy - ry*math.Cos(a)})
	}
	return out
}

// Digits stand in a box 0.6 wide and 1 high.
var digits = map[rune][][]spot{
	'0': {arc(0.3, 0.5, 0.25, 0.45, 0, 4)},
	'1': {{{0.12, 0.22}, {0.32, 0.05}, {0.32, 0.95}}},
	'2': {append(arc(0.3, 0.3, 0.24, 0.25, -1, 1.35), spot{0.06, 0.95}, spot{0.56, 0.95})},
	'3': {arc(0.29, 0.28, 0.21, 0.23, -0.9, 2), arc(0.29, 0.72, 0.25, 0.23, 0, 2.9)},
	'4': {{{0.42, 0.95}, {0.42, 0.05}, {0.04, 0.68}, {0.58, 0.68}}},
	'5': {append([]spot{{0.52, 0.05}, {0.13, 0.05}, {0.09, 0.47}}, arc(0.29, 0.65, 0.25, 0.3, -0.7, 2.8)...)},
	'6': {arc(0.3, 0.66, 0.24, 0.29, 0, 4), {{0.42, 0.05}, {0.2, 0.32}, {0.07, 0.6}}},
	'7': {{{0.05, 0.05}, {0.55, 0.05}, {0.22, 0.95}}},
	'8': {arc(0.3, 0.27, 0.2, 0.22, 0, 4), arc(0.3, 0.72, 0.25, 0.23, 0, 4)},
	'9': {arc(0.3, 0.34, 0.24, 0.29, 0, 4), {{0.53, 0.4}, {0.4, 0.68}, {0.18, 0.95}}},
	':': {{{0.15, 0.34}}, {{0.15, 0.8}}},
	'.': {{{0.12, 0.93}}},
	'-': {{{0.1, 0.55}, {0.42, 0.55}}},
}

const (
	digitSize = 8.5 // height
	digitGap  = 0.76
)

func digitWidth(r rune) float64 {
	switch r {
	case ':', '.':
		return 0.42
	}
	return digitGap
}

func textWidth(s string) float64 {
	w := 0.0
	for _, r := range s {
		w += digitWidth(r) * digitSize
	}
	return w
}

// write puts digits with their top left at x, y.
func (p *picture) write(s string, x, y float64) {
	var paths [][]spot
	for _, r := range s {
		for _, path := range digits[r] {
			moved := make([]spot, len(path))
			for i, d := range path {
				moved[i] = spot{x + d.x*digitSize, y + d.y*digitSize}
			}
			paths = append(paths, moved)
		}
		x += digitWidth(r) * digitSize
	}
	p.strokes(paths, 0.95, colText)
}

// pictureWidth is the width of a chart on the page.
const pictureWidth = 640

// times writes the axis of time: ticks over x0 to x1, at y.
func (p *picture) times(list []Tick, x0, x1, y float64) {
	end := -4.0
	for _, t := range list {
		x := x0 + t.At*(x1-x0)
		w := textWidth(t.Label)
		at := min(max(0, x-w/2), float64(p.w)/dots-w)
		if at < end+4 {
			continue
		}
		p.write(t.Label, at, y)
		end = at + w
	}
}

// drawLines is a chart of values over time.
func (c Chart) drawLines() ([]byte, error) {
	const h, top, bottom, left, right = 150, 8, 22, 40, 8
	p := newPicture(pictureWidth, h)
	x0, x1, y0, y1 := float64(left), float64(pictureWidth-right), float64(top), float64(h-bottom)
	for _, s := range c.Down {
		col := colShade
		if s.Kind == SpanGap {
			col = colMist
		}
		a, b := x0+s.A*(x1-x0), x0+s.B*(x1-x0)
		p.box(a, y0, max(b, a+1.5), y1, col)
	}
	y := func(v float64) float64 { return y1 - v/max(1e-9, c.Top)*(y1-y0) }
	for _, m := range c.Marks {
		col := colGrid
		if m == 0 {
			col = colAxis
		}
		p.box(x0, y(m)-0.25, x1, y(m)+0.25, col)
		s := label(m)
		p.write(s, x0-6-textWidth(s), y(m)-digitSize/2)
	}
	for i, l := range c.Values {
		var paths [][]spot
		var run []spot
		for k, v := range append(l[:len(l):len(l)], nil) {
			if v == nil {
				if len(run) > 0 {
					paths = append(paths, run)
				}
				run = nil
				continue
			}
			run = append(run, spot{x0 + (float64(k)+0.5)/float64(len(l))*(x1-x0), y(min(*v, c.Top))})
		}
		p.strokes(paths, 1.5, colLines[i%len(colLines)])
	}
	p.times(c.Ticks, x0, x1, y1+7)
	return p.png()
}

// stripWidth is the width of a strip on the page: names stand beside it.
const stripWidth = 470

// drawStrip is one row of a strip chart.
func (c Chart) drawStrip(row []Span) ([]byte, error) {
	const h = 16
	p := newPicture(stripWidth, h)
	p.box(0, 3, stripWidth, h-3, colTrack)
	for _, t := range c.Ticks {
		p.box(t.At*stripWidth-0.25, 0, t.At*stripWidth+0.25, h, colGrid)
	}
	for _, s := range row {
		col := colDown
		if s.Kind == SpanGap {
			col = colGap
		}
		a, b := s.A*stripWidth, s.B*stripWidth
		if b < a+2 {
			a = min(a, stripWidth-2)
			b = a + 2
		}
		p.box(a, 3, b, h-3, col)
	}
	return p.png()
}

func (c Chart) drawTimes() ([]byte, error) {
	p := newPicture(stripWidth, 12)
	p.times(c.Ticks, 0, stripWidth, 1)
	return p.png()
}
