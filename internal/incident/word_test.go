package incident

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"image/png"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
)

// parts unpacks a Word file; every XML part has to be well formed, and every
// picture one that can be read.
func parts(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		out[f.Name] = string(b)
		if strings.HasSuffix(f.Name, ".png") {
			if _, err := png.Decode(bytes.NewReader(b)); err != nil {
				t.Errorf("%s: %v", f.Name, err)
			}
			continue
		}
		for d := xml.NewDecoder(bytes.NewReader(b)); ; {
			if _, err := d.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: %v", f.Name, err)
			}
		}
	}
	return out
}

func dayOf() Day {
	line := event("event-07", "d9", "Telecom", 1000, 1120)
	line.Detail = map[string]string{notify.DetailClass: notify.ClassISP}
	again := line
	again.ID, again.Key = "event-08", "infra:isp_port:t" // the same outage, told by the interface
	c := NewCurve("Telecom", "bps", 2, t0.Add(-4*time.Hour), t0.Add(20*time.Hour), time.Minute)
	c.Add(0, t0, 8e8)
	c.Add(0, t0.Add(time.Second), 3e8)
	c.Add(1, t0, 5e6)
	peak := 8e8
	return NewDay(DayInput{Day: "2026-12-26", Zone: "UTC", Event: "A <B> & C", From: t0.Add(-4 * time.Hour), To: t0.Add(20 * time.Hour), Net: site(), GapsKnown: true, Gaps: []Gap{{From: ts(3600), To: ts(4200), Reason: GapMonitor, PrecisionS: 30}},
		Events: []notify.Event{line, again, event("event-01", "d2", "FOH\x01", 0, 90), event("event-02", "d2", "FOH\x01", 700, 790)}, Lines: []Line{{Name: "Telecom", PeakIn: &peak, PeakOverS: 90, Traffic: c}},
		SeatLoss: []SeatLoss{{Seat{1, 1}, 0.02}, {Seat{1, 2}, 0}}, Now: t0.Add(24 * time.Hour)})
}

// What the page shows is in the file, whatever is in a name.
func TestWord(t *testing.T) {
	day, fault := dayOf(), faultOf([]notify.Event{event("event-01", "d2", "FOH", 0, 90)}, []Entry{port(-3, "d1", "p1", "TenGigabitEthernet1/1/1", "down")}, nil, &Note{Cause: "a\nb", By: "ops", At: ts(600)})
	for name, r := range map[string]written{"day": day, "fault": fault} {
		b, err := NewBody(r, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		pictures := 0
		for _, c := range b.Charts {
			pictures += len(c.Strips) + 1
			for _, k := range c.Ticks {
				for _, r := range k.Label {
					if digits[r] == nil {
						t.Errorf("%s: %q cannot be drawn", name, k.Label)
					}
				}
			}
			for _, m := range c.Marks {
				for _, r := range label(m) {
					if digits[r] == nil {
						t.Errorf("%s: %q cannot be drawn", name, label(m))
					}
				}
			}
		}
		for _, lang := range Languages {
			x := b.Text[lang]
			raw, err := Word(x, b.Charts, t0)
			if err != nil {
				t.Fatal(err)
			}
			got := parts(t, raw)
			var words struct {
				T []string `xml:"body>p>r>t"`
			}
			if err := xml.Unmarshal([]byte(got["word/document.xml"]), &words); err != nil || !slices.Contains(words.T, x.Title) {
				t.Errorf("%s %s: %v, no title in %q", name, lang, err, words.T)
			}
			n := 0
			for part := range got {
				if strings.HasPrefix(part, "word/media/") {
					n++
				}
			}
			if n != pictures {
				t.Errorf("%s %s: %d pictures, want %d", name, lang, n, pictures)
			}
			if doc := got["word/document.xml"]; !strings.Contains(doc, esc(x.Sections[0].Lines[0])) || name == "fault" && (!strings.Contains(doc, "Te1/1/1") || strings.Contains(doc, "TenGigabit")) || name == "day" && !strings.Contains(doc, "A &lt;B&gt; &amp; C") {
				t.Errorf("%s %s: %s", name, lang, doc)
			}
		}
	}
	// A report 2.2.8 saved: a title and lines, and no charts.
	var old Body
	if err := json.Unmarshal([]byte(`{"report":{"version":1},"text":{"zh-CN":{"title":"日报 2026-12-26","sections":[{"title":"故障","lines":["故障 2 次"]}]}}}`), &old); err != nil {
		t.Fatal(err)
	}
	raw, err := Word(old.Text["zh-CN"], old.Charts, t0)
	if err != nil || !strings.Contains(parts(t, raw)["word/document.xml"], "故障 2 次") {
		t.Errorf("%v", err)
	}
}

// Two alerts of one outage are one, a rate is drawn at its highest, and what
// has no value stays a hole.
func TestDayFigures(t *testing.T) {
	d := dayOf()
	l := d.Lines[0]
	if l.Outages != 1 || l.DownS != 120 || l.Up == nil || percent(*l.Up, 2) != "99.86%" {
		t.Errorf("%+v", l)
	}
	if len(d.Often) != 2 || d.Often[1].Times != 1 || d.Often[0].Times != 2 || d.Often[0].Seconds != 180 {
		t.Errorf("%+v", d.Often)
	}
	charts := d.Charts(time.UTC)
	if len(charts) != 2 || len(charts[0].Strips) != 3 || charts[0].Strips[2][0].Kind != SpanGap {
		t.Fatalf("%+v", charts)
	}
	c, some := charts[1], 0
	for _, v := range c.Values[0] {
		if v != nil {
			some++
			if *v != 800 {
				t.Errorf("%v", *v)
			}
		}
	}
	if some != 1 || c.Unit != "Mbps" || c.Top != 800 || !slices.Equal(c.Marks, []float64{0, 200, 400, 600, 800}) {
		t.Errorf("%d %+v", some, c)
	}
	var at []string
	for _, k := range c.Ticks {
		at = append(at, k.Label)
	}
	if strings.Join(at, " ") != "00:00 03:00 06:00 09:00 12:00 15:00 18:00 21:00 24:00" {
		t.Errorf("%v", at)
	}
}

// The summary says no more than the record does.
func TestDaySummary(t *testing.T) {
	day := func(change func(*DayInput)) Day {
		in := DayInput{Day: "2026-12-26", Zone: "UTC", From: t0.Add(-4 * time.Hour), To: t0.Add(20 * time.Hour), Net: site(), GapsKnown: true, Now: t0.Add(24 * time.Hour)}
		change(&in)
		return NewDay(in)
	}
	for _, c := range []struct {
		name, want string
		d          Day
	}{
		{"nothing", "00:00 至 24:00，未发生设备或线路断开。", day(func(*DayInput) {})},
		{"nothing, but half unrecorded", "仅覆盖统计时段 50%", day(func(in *DayInput) {
			in.Gaps = []Gap{{From: ts(0), To: ts(12 * 3600), Reason: GapPrometheus}}
		})},
		{"nothing known", "监控数据是否完整未知", day(func(in *DayInput) { in.GapsKnown = false })},
		{"one over", "共发生故障 1 次，均已恢复，当日累计 1 分 30 秒。", day(func(in *DayInput) { in.Events = []notify.Event{event("event-01", "d2", "FOH", 0, 90)} })},
		{"one open", "仍有 1 次故障未恢复", day(func(in *DayInput) { in.Events = []notify.Event{event("event-01", "d2", "FOH", 0, -1)} })},
		{"from the day before", "未发生新故障；前一日 1 次故障延续至当日，均已恢复，当日累计 4 小时 1 分。", day(func(in *DayInput) { in.Events = []notify.Event{event("event-01", "d2", "FOH", -5*3600, 90)} })},
	} {
		if got := c.d.Text("zh-CN", time.UTC).Sections[0].Lines[0]; !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	// All figures of a day are of the same time: that of the day, without what
	// was not recorded.
	line := func(id string, a, b int) notify.Event {
		e := event(id, "d9", "Telecom", a, b)
		e.Detail = map[string]string{notify.DetailClass: notify.ClassISP}
		return e
	}
	before := line("event-01", -8*3600, 0) // over an hour after midnight
	over := ts(-3 * 3600)
	before.ResolvedAt = &over
	for _, c := range []struct {
		name string
		want []string
		d    Day
	}{
		{"switched off at 22:00, the monitor at 22:05, both back next morning", []string{"故障 1 次，均已恢复，当日累计 5 分 0 秒。", "持续 11 小时 0 分（当日计 5 分 0 秒）", "Telecom | 99.62% | 1 次，5 分 0 秒"}, day(func(in *DayInput) {
			in.Now = t0.Add(30 * time.Hour)
			in.Events = []notify.Event{line("event-01", 18*3600, 29*3600)}
			in.Gaps = []Gap{{From: ts(18*3600 + 300), To: ts(20 * 3600), Reason: GapMonitor}}
		})},
		{"one of the day before and one new", []string{"故障 1 次，另有前一日延续 1 次，均已恢复，当日累计 1 小时 1 分。", "外网断开 | 1 次，另有前一日延续 1 次，累计 1 小时 1 分", "持续 5 小时 0 分（当日计 1 小时 0 分）"}, day(func(in *DayInput) {
			in.Events = []notify.Event{before, line("event-02", 3600, 3700)}
		})},
	} {
		text := strings.Join(c.d.Text("zh-CN", time.UTC).Lines(), "\n")
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: no %q in\n%s", c.name, w, text)
			}
		}
	}
	gone := faultOf([]notify.Event{event("event-01", "d2", "FOH", 0, 90)}, nil, []Gap{{From: ts(-60), To: ts(20), Reason: GapMonitor}}, nil).Text("zh-CN", time.UTC).Sections[0].Lines[0]
	if !strings.Contains(gone, "无法判断") {
		t.Errorf("%q", gone)
	}
}
