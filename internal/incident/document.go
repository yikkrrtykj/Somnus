package incident

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// What the reports say, in the order of a written report: what it is about,
// a summary, the particulars with their tables and charts, what is left to do,
// and at the end how the figures were taken. What is not known is written as
// such.

const (
	mostStrips = 8 // rows of a strip chart
	mostRows   = 40
	unknown    = "—"
)

// writtenBy names the cell of who filled the report in.
var writtenBy = []string{"填写人", "Written by"}

func (w writer) clock(s string) string {
	t, err := timefmt.Parse(s)
	if err != nil {
		return unknown
	}
	return t.In(w.loc).Format("15:04:05")
}

func (w writer) day(s string) string {
	t, err := timefmt.Parse(s)
	if err != nil {
		return ""
	}
	return t.In(w.loc).Format("2006-01-02")
}

// date is a day in words, and long an instant with its day.
func (w writer) date(day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil || w.en {
		return day
	}
	return t.Format("2006年1月2日")
}

func (w writer) long(s string) string { return strings.TrimSpace(w.day(s) + " " + w.clock(s)) }

func (w writer) times(n int) string { return w.say("%d 次", "%d", n) }

// began is how many outages began in the day, and how many of before went on
// into it.
func (w writer) began(n, carried int) string {
	if carried == 0 {
		return w.times(n)
	}
	return w.say("%d 次，另有前一日延续 %d 次", "%d, and %d of the day before", n, carried)
}

// lastedInDay is how long a fault was, and how much of it counts for the day
// when that is less.
func (d Day) lastedInDay(w writer, g Group) string {
	s := w.lasted(g.Seconds)
	if in := d.inDay[g.ID]; g.Seconds-in >= 1 {
		s += w.say("（当日计 %s）", " (%s of it in the day)", w.lasted(in))
	}
	return s
}

// closed ends what a person wrote with one full stop.
func (w writer) closed(s string) string {
	return strings.TrimRight(s, "。.；; \n") + w.say("。", ".")
}

// text puts sentences into one paragraph.
func (w writer) text(list ...string) string {
	return strings.Join(slices.DeleteFunc(list, func(s string) bool { return s == "" }), w.say("", " "))
}

// listed numbers the lines when there are several.
func listed(list []string) []string {
	if len(list) < 2 {
		return list
	}
	for i := range list {
		list[i] = strconv.Itoa(i+1) + ". " + list[i]
	}
	return list
}

// percent is a share rounded down, so that 100 % is the whole.
func percent(v float64, digits int) string {
	p := 1.0
	for range digits {
		p *= 10
	}
	return strconv.FormatFloat(float64(int(v*100*p+1e-6))/p, 'f', -1, 64) + "%"
}

// loss is a share lost: what is above nought never reads as nought.
func loss(v float64) string { return strconv.FormatFloat(max(0.01, v*100), 'f', 2, 64) + "%" }

func (w writer) seat(s Seat) string { return w.say("%d 队 %d 号", "Team %d seat %d", s.Team, s.Seat) }

func (w writer) what(category string, line bool) string {
	if line {
		return w.say("外网线路断开", "Internet line down")
	}
	return w.category(category)
}

// sections adds numbered sections to t, with their tables and charts numbered.
func (w writer) sections(t *Text) func(zh, en string, s Section) {
	tables, plots := 0, 0
	return func(zh, en string, s Section) {
		n := len(t.Sections) + 1
		if s.Title = string([]rune("一二三四五六七八九十")[n-1]) + "、" + zh; w.en {
			s.Title = strconv.Itoa(n) + ". " + en
		}
		if s.Lines == nil {
			s.Lines = []string{}
		}
		for i := range s.Tables {
			tables++
			s.Tables[i].Title = w.say("表 %d  ", "Table %d. ", tables) + s.Tables[i].Title
		}
		for i := range s.Plots {
			plots++
			s.Plots[i].Title = w.say("图 %d  ", "Figure %d. ", plots) + s.Plots[i].Title
		}
		t.Sections = append(t.Sections, s)
	}
}

// stripNames names the rows of a strip chart: the last without a name is the
// record itself.
func (w writer) stripNames(list []string) []string {
	return names(list, func(s string) string {
		if s == "" {
			return w.say("监控数据中断", "No record")
		}
		return s
	})
}

// --- the fault report

func (f Fault) axis() axis {
	a, _ := timefmt.Parse(f.Start)
	b, _ := timefmt.Parse(f.End)
	return axis{a, b}
}

func (f Fault) strips(loc *time.Location) (Chart, []string) {
	a := f.axis()
	rows := ranking(f.events, a.from, a.to, f.now, nil)
	// As they fell, which the course of a fault is about.
	first := func(o Often) int {
		return slices.IndexFunc(f.events, func(e notify.Event) bool { return e.Subject == o.Name })
	}
	slices.SortFunc(rows, func(a, b Often) int { return first(a) - first(b) })
	return strips("alerts", a, rows, f.events, f.Gaps, f.now, loc)
}

// Charts are the charts of the report.
func (f Fault) Charts(loc *time.Location) []Chart {
	out := []Chart{}
	if c, _ := f.strips(loc); len(c.Strips) > 0 {
		out = append(out, c)
	}
	for i, c := range f.curves {
		if c.empty() {
			continue
		}
		a := axis{c.From, c.From.Add(time.Duration(len(c.Values[0])) * c.Step)}
		down := a.gaps(f.Gaps)
		for _, e := range f.events {
			if s, ok := a.span(since(e), until(e, f.now), SpanDown); ok && e.Subject == c.Subject && IsOutage(e) {
				down = append(down, s)
			}
		}
		out = append(out, c.lines("curve-"+strconv.Itoa(i), down, loc))
	}
	return out
}

func (f Fault) plots(w writer) []Plot {
	var out []Plot
	if c, list := f.strips(w.loc); len(c.Strips) > 0 {
		out = append(out, Plot{Chart: c.ID, Title: w.say("断开时段", "When it was down"), Names: w.stripNames(list)})
	}
	for i, c := range f.curves {
		if c.empty() {
			continue
		}
		p := Plot{Chart: "curve-" + strconv.Itoa(i), Title: w.say("%s Ping 延迟", "%s, ping time", c.Subject), Names: []string{w.say("延迟", "Ping time")}}
		if c.Unit == "bps" {
			p.Title, p.Names = w.say("%s 流量", "%s, traffic", c.Subject), []string{w.say("下载", "Download"), w.say("上传", "Upload")}
		}
		out = append(out, p)
	}
	return out
}

func (f Fault) withdrawn() bool { return slices.Contains(f.Open, OpenWithdraw) }

// silent: the record itself stopped when the fault began.
func (f Fault) silent() bool { return len(f.Suspects) == 1 && f.Suspects[0].Rule == RuleNoRecord }

func (f Fault) written() (cause, action, remark, who string) {
	if f.Note == nil {
		return "", "", "", ""
	}
	return strings.TrimSpace(f.Note.Cause), strings.TrimSpace(f.Note.Action), strings.TrimSpace(f.Note.Remark), f.Note.By
}

// subjects are how many different ones the alerts are about.
func (f Fault) subjects() int {
	all := map[string]bool{}
	for _, a := range f.Alerts {
		all[a.Subject] = true
	}
	return len(all)
}

// opening is what happened, in a sentence.
func (f Fault) opening(w writer) string {
	g := f.Fault
	what := g.Subject + " " + w.category(g.Category)
	switch {
	case g.Line:
		what = w.say("外网线路 %s 断开", "Internet line %s went down", g.Subject)
	case g.Outage && f.subjects() > 1:
		what = w.say("%s 等 %d 个对象断开", "%s and %d in all went down", g.Subject, f.subjects())
	case !g.Outage:
		what = w.say("%s 出现%s告警", "%s raised an alert (%s)", g.Subject, w.category(g.Category))
	}
	from := w.say("%s ", "%s ", w.date(w.day(g.Since))) + w.clock(g.Since)
	till := w.clock(g.Until)
	if w.day(g.Until) != w.day(g.Since) {
		till = w.date(w.day(g.Until)) + " " + till
	}
	switch {
	case f.silent():
		return w.say("%s，监控数据中断，无法判断 %s 是否断开。", "%s: the record had stopped, whether %s was down is not known.", from, g.Subject)
	case g.Until == "":
		return w.say("%s，%s，截至报告生成时尚未恢复，已持续 %s。", "%s: %s. It was not over when this report was made, after %s.", from, what, w.lasted(g.Seconds))
	case f.withdrawn():
		return w.say("%s，%s。告警于 %s 因监控目标移除而结束，设备是否恢复未知。", "%s: %s. The alert ended at %s because its target was removed; whether the device answers is not known.", from, what, till)
	}
	return w.say("%s，%s，%s 恢复，持续 %s。", "%s: %s. It was over at %s, after %s.", from, what, till, w.lasted(g.Seconds))
}

// Text writes a fault report.
func (f Fault) Text(lang string, loc *time.Location) Text {
	w := newWriter(lang, loc)
	g := f.Fault
	if d := w.day(g.Since); d == w.day(f.End) {
		w.today = d
	}
	cause, action, remark, who := f.written()
	end := w.say("未恢复", "not over")
	if g.Until != "" {
		end = w.long(g.Until)
	}
	out := Text{Title: w.say("网络故障报告", "Network fault report"), Info: &Table{Rows: [][]string{
		{w.say("赛事名称", "Event"), f.Event, w.say("故障对象", "Subject"), g.Subject},
		{w.say("开始时间", "Began"), w.long(g.Since), w.say("恢复时间", "Over"), end},
		{w.say("持续时间", "Lasted"), w.lasted(g.Seconds), w.say("故障类型", "Kind"), w.what(g.Category, g.Line)},
		{w.say(writtenBy[0], writtenBy[1]), who, w.say("生成时间", "Made"), f.now.In(loc).Format(time.DateTime)},
	}}}
	add := w.sections(&out)
	why := names(f.Suspects, w.suspect)
	if len(why) == 0 {
		why = []string{w.say("现有记录不足以判断原因", "the records do not show a cause")}
	}

	hit := ""
	switch {
	case len(f.Devices) > 0 && len(f.Seats) > 0:
		hit = w.say("本次故障影响设备 %d 台、选手座位 %d 个。", "Devices affected: %d; seats: %d.", len(f.Devices), len(f.Seats))
	case len(f.Devices) > 0:
		hit = w.say("本次故障影响设备 %d 台。", "Devices affected: %d.", len(f.Devices))
	case len(f.Seats) > 0:
		hit = w.say("本次故障影响选手座位 %d 个。", "Seats affected: %d.", len(f.Seats))
	}
	told := ""
	if i := slices.IndexFunc(f.Alerts, func(a Alert) bool { return a.ID == g.ID }); i >= 0 {
		a, _ := timefmt.Parse(f.Alerts[i].Since)
		b, err := timefmt.Parse(f.Alerts[i].OpenedAt)
		if err == nil && !b.Before(a) {
			told = w.say("监控系统在故障开始 %s后发出告警。", "The alert was raised %s after it began.", w.lasted(b.Sub(a).Seconds()))
		}
	}
	reason, done := w.say("故障原因：", "Cause: ")+w.closed(cause), w.say("处置情况：", "Action: ")+w.closed(action)
	if cause == "" {
		reason = w.say("初步判断：", "Suspected: ") + w.closed(why[0])
		if f.silent() {
			reason = ""
		}
	}
	if action == "" {
		done = w.say("处置情况尚未填写。", "What was done has not been written down.")
	}
	add("概述", "Summary", Section{Lines: []string{w.text(f.opening(w), hit, told), w.text(reason, done)}})

	// What was affected.
	scope := Table{Title: w.say("影响范围", "What was affected")}
	row := func(t *Table, zh, en, v string) { t.Rows = append(t.Rows, []string{w.say(zh, en), v}) }
	if len(f.Devices) > 0 {
		row(&scope, "网络设备", "Devices", w.some(names(f.Devices, func(d Named) string { return d.Name }), 12))
	}
	if len(f.Seats) > 0 {
		row(&scope, "选手座位", "Seats", w.some(names(f.Seats, w.seat), 20))
	}
	if len(f.Lines) > 0 {
		row(&scope, "外网线路", "Internet lines", w.join(f.Lines))
	}
	if len(scope.Rows) > 0 {
		add("影响范围", "Scope", Section{Tables: []Table{scope}})
	} else {
		add("影响范围", "Scope", Section{Lines: []string{w.say("现有记录未显示受影响网络设备、选手座位或外网线路。", "The records show no device, seat or Internet line that was affected.")}})
	}

	// How it went.
	when := Table{Title: w.say("告警记录", "Alerts"), Head: []string{w.say("对象", "Subject"), w.say("类型", "Kind"), w.say("开始时间", "Began"), w.say("恢复时间", "Over"), w.say("持续时间", "Lasted")}}
	for i, a := range f.Alerts {
		if i == textEntries {
			break
		}
		till := w.say("未恢复", "not over")
		if a.Until != "" {
			till = w.at(a.Until)
			if a.Resolution == notify.TransitionWithdrawn {
				till = w.say("%s（目标移除）", "%s (target removed)", till)
			}
		}
		when.Rows = append(when.Rows, []string{a.Subject, w.what(a.Category, slices.Contains(f.Lines, a.Subject) && a.Category == notify.CategoryInfra), w.at(a.Since), till, w.lasted(a.Seconds)})
	}
	course := Section{Tables: []Table{when}, Plots: f.plots(w)}
	if n := len(f.Alerts) - textEntries; n > 0 {
		course.Lines = append(course.Lines, w.say("告警共 %d 条，表中列出前 %d 条。", "Of %d alerts the first %d are listed.", len(f.Alerts), textEntries))
	}
	if len(f.Probes) > 0 {
		or := func(s string) string {
			if s == "" {
				return w.say("无记录", "no record")
			}
			return w.at(s)
		}
		t := Table{Title: w.say("断开前后 Ping 记录", "Pings around it"), Head: []string{w.say("对象", "Subject"), w.say("最后响应", "Last answer"), w.say("首次无响应", "First lost"), w.say("恢复响应", "Answering again"), w.say("探测间隔", "Every")}}
		for _, p := range f.Probes {
			t.Rows = append(t.Rows, []string{p.Subject, or(p.LastOK), or(p.FirstLost), or(p.Back), w.say("%s 秒", "%s s", strconv.FormatFloat(p.EveryS, 'f', -1, 64))})
		}
		course.Tables = append(course.Tables, t)
	}
	if len(f.Entries) > 0 {
		course.Tables = append(course.Tables, w.entries(f.Entries))
		if f.Total > textEntries {
			course.Lines = append(course.Lines, w.say("相关事件共 %d 条，表中列出 %d 条，其余见监控系统时间线。", "Of %d events %d are listed, the others are on the timeline.", f.Total, min(len(f.Entries), textEntries)))
		}
	} else {
		course.Lines = append(course.Lines, w.say("故障前后没有其他事件记录。", "No other events were recorded around it."))
	}
	add("故障经过", "Course", course)

	known := Table{Title: w.say("原因与处置", "Cause and action")}
	row(&known, "初步判断", "Suspected", strings.Join(why, "\n"))
	or := func(s, zh, en string) string {
		if s == "" {
			return w.say(zh, en)
		}
		return s
	}
	row(&known, "确认原因", "Confirmed cause", or(cause, "待确认", "to be confirmed"))
	row(&known, "处置措施", "Action", or(action, "待填写", "to be written down"))
	if remark != "" {
		row(&known, "备注", "Remark", remark)
	}
	if f.Note != nil && f.Note.At != "" {
		row(&known, "填写时间", "Written", w.long(f.Note.At))
	}
	add("原因与处置", "Cause and action", Section{Tables: []Table{known}})

	var left []string
	for _, o := range f.Open {
		switch o {
		case OpenRunning:
			left = append(left, w.say("故障尚未恢复。", "The fault is not over."))
		case OpenWithdraw:
			left = append(left, w.say("部分告警因监控目标移除而结束，需确认设备是否恢复。", "An alert ended because its target was removed; whether the device answers is to be checked."))
		case OpenCause:
			left = append(left, w.say("故障原因待确认。", "The cause is to be confirmed."))
		case OpenAction:
			left = append(left, w.say("处置措施待填写。", "What was done is to be written down."))
		}
	}
	if len(left) == 0 {
		left = []string{w.say("无。", "None.")}
	}
	add("遗留问题", "Left open", Section{Lines: listed(left)})

	about := []string{w.text(w.say("本报告时间以监控系统为准，非设备自身时钟。", "Times are those of the monitor, not of the devices."), w.precision(f.Entries))}
	if len(f.Devices)+len(f.Seats) > 0 {
		about = append(about, w.say("影响范围按报告生成时网络拓扑和座位接口统计，包含下级设备。", "What was affected goes by the cabling and the seat ports when the report was made, with the devices below."))
	}
	if len(f.Alerts) > 1 {
		about = append(about, w.say("开始时间相差 60 秒以内告警归为同一次故障，仅表示同时发生，不表示因果关系。", "Alerts that began within 60 s of each other are one fault; that says only that they happened together."))
	}
	about = append(about, w.record(f.Gaps, f.Missing)...)
	if slices.Contains(f.Open, OpenMissing) && len(f.Missing) == 0 {
		about = append(about, w.say("监控数据是否完整未知。", "Whether the record is complete is not known."))
	}
	add("说明", "Notes", Section{Lines: listed(about)})
	return out.mapped(short)
}

// precision tells how far off the times of the events may be, by what they are.
func (w writer) precision(list []Entry) string {
	most := map[string]int{}
	var kinds []string
	for i, x := range list {
		if i == textEntries {
			break
		}
		k := w.atKind(x.AtKind)
		if _, ok := most[k]; !ok {
			kinds = append(kinds, k)
		}
		most[k] = max(most[k], x.PrecisionS)
	}
	if len(kinds) == 0 {
		return ""
	}
	return w.say("相关事件时间误差：", "The events may be off by: ") + strings.Join(names(kinds, func(k string) string {
		return w.say("%s不超过 %d 秒", "%s, up to %d s", k, most[k])
	}), w.say("，", "; ")) + w.say("。", ".")
}

// record tells what the record lacks.
func (w writer) record(gaps []Gap, missing []string) []string {
	var out, list []string
	for i, g := range gaps {
		if i == textEntries {
			list = append(list, w.say("另有 %d 段", "%d more", len(gaps)-i))
			break
		}
		what := w.say("监控服务停止", "the monitor was stopped")
		if g.Reason == GapPrometheus {
			what = w.say("数据库无记录", "nothing was recorded")
		}
		list = append(list, w.say("%s 至 %s %s（误差 %d 秒）", "%s to %s %s (to %d s)", w.at(g.From), w.at(g.To), what, g.PrecisionS))
	}
	if len(list) > 0 {
		out = append(out, w.say("监控数据中断时段：%s。数据中断不代表设备断开。", "Without a record: %s. That says nothing about the devices.", strings.Join(list, w.say("；", "; "))))
	}
	if s := w.missing(missing); s != "" {
		out = append(out, w.say("以下数据不完整：%s。", "Incomplete: %s.", s))
	}
	return out
}

// --- the day report

func (d Day) axis() axis {
	a, _ := timefmt.Parse(d.Start)
	b, _ := timefmt.Parse(d.End)
	return axis{a, b}
}

func (d Day) strips(loc *time.Location) (Chart, []string) {
	return strips("faults", d.axis(), d.Often, d.events, d.Gaps, d.now, loc)
}

// Charts are the charts of the report.
func (d Day) Charts(loc *time.Location) []Chart {
	out := []Chart{}
	if c, _ := d.strips(loc); len(c.Strips) > 0 {
		out = append(out, c)
	}
	for i, l := range d.Lines {
		if len(l.Traffic.Values) == 0 || l.Traffic.empty() {
			continue
		}
		down := d.axis().gaps(d.Gaps)
		for _, e := range d.events {
			if s, ok := d.axis().span(since(e), until(e, d.now), SpanDown); ok && isLine(e) && e.Subject == l.Name {
				down = append(down, s)
			}
		}
		out = append(out, l.Traffic.lines("line-"+strconv.Itoa(i), down, loc))
	}
	return out
}

// opening is how the day went.
func (d Day) opening(w writer) string {
	till := w.say("24:00", "24:00")
	if d.Partial {
		till = w.clock(d.End)
	}
	when := w.say("%s 00:00 至 %s，", "%s 00:00 to %s: ", w.date(d.Day), till)
	var out []string
	over := ""
	if len(d.Running) == 0 {
		over = w.say("均已恢复，", " all over,")
	}
	switch {
	case d.Outages > 0:
		out = append(out, when+w.say("网络共发生故障 %s，%s当日累计 %s。", "faults: %s,%s %s in the day.", w.began(d.Outages, d.Carried), over, w.lasted(d.OutageS)))
	case d.Carried > 0:
		out = append(out, when+w.say("未发生新故障；前一日 %d 次故障延续至当日，%s当日累计 %s。", "no new faults; %d of the day before went on into this one,%s %s in the day.", d.Carried, over, w.lasted(d.OutageS)))
	default:
		out = append(out, when+w.say("未发生设备或线路断开。", "no device or line went down."))
	}
	if n := len(d.Running); n > 0 {
		out = append(out, w.say("截至统计结束，仍有 %d 次故障未恢复。", "%d were not over at the end.", n))
	}
	switch {
	case d.Complete == nil:
		out = append(out, w.say("监控数据是否完整未知。", "Whether the record is complete is not known."))
	case *d.Complete < 0.95:
		out = append(out, w.say("监控数据仅覆盖统计时段 %s，以上结论只适用于有数据时段。", "Only %s of the time was recorded; the above goes for that part.", percent(*d.Complete, 1)))
	}
	return w.text(out...)
}

// Text writes a day report.
func (d Day) Text(lang string, loc *time.Location) Text {
	w := newWriter(lang, loc)
	w.today = d.Day
	span := "00:00 " + w.say("至", "to") + " 24:00"
	if d.Partial {
		span = w.say("00:00 至 %s（当日未结束）", "00:00 to %s (the day is not over)", w.clock(d.End))
	}
	out := Text{Title: w.say("网络运行日报", "Network day report"), Info: &Table{Rows: [][]string{
		{w.say("赛事名称", "Event"), d.Event, w.say("统计日期", "Day"), w.date(d.Day)},
		{w.say("统计时段", "Period"), span, w.say("时区", "Time zone"), d.Zone},
		{w.say(writtenBy[0], writtenBy[1]), "", w.say("生成时间", "Made"), d.now.In(loc).Format(time.DateTime)},
	}}}
	add := w.sections(&out)

	// The summary.
	var facts, fell []string
	if g := d.Longest; g != nil {
		which := w.say("故障对象", "It was")
		if len(d.Faults) > 1 {
			which = w.say("其中最长一次", "The longest was")
		}
		what := g.Subject + " " + w.category(g.Category)
		if g.Line {
			what = w.say("外网线路 %s 断开", "Internet line %s", g.Subject)
		}
		if g.Until == "" {
			facts = append(facts, w.say("%s：%s，%s 开始，尚未恢复，已持续 %s。", "%s %s, from %s and not over after %s.", which, what, w.at(g.Since), d.lastedInDay(w, *g)))
		} else {
			facts = append(facts, w.say("%s：%s，%s 开始，持续 %s。", "%s %s, from %s, for %s.", which, what, w.at(g.Since), d.lastedInDay(w, *g)))
		}
	}
	lineTimes, lineCarried, lineS := 0, 0, 0.0
	for _, l := range d.Lines {
		lineTimes += l.Outages
		lineCarried += l.Carried
		lineS += l.DownS
		if l.Outages+l.Carried > 0 {
			fell = append(fell, w.say("%s 断开 %s，累计 %s", "%s down %s times, %s in all", l.Name, w.began(l.Outages, l.Carried), w.lasted(l.DownS)))
		}
	}
	switch {
	case len(fell) > 0:
		facts = append(facts, w.say("外网线路 %s。", "Internet lines: %s.", strings.Join(fell[:min(len(fell), 3)], w.say("；", "; "))))
	case len(d.Lines) > 0:
		facts = append(facts, w.say("%d 条外网线路均未断开。", "None of the %d Internet lines went down.", len(d.Lines)))
	}
	switch {
	case len(d.SeatLoss) > 0:
		facts = append(facts, w.say("选手终端丢包率最高为 %s，%s。", "The most loss of a player was that of %s, %s.", w.seat(d.SeatLoss[0].Seat), loss(d.SeatLoss[0].Loss)))
	case d.Seats > 0:
		facts = append(facts, w.say("%d 个选手座位均无丢包。", "None of %d seats lost a ping.", d.Seats))
	}
	line, player, whole := unknown, w.say("无数据", "no data"), w.say("未知", "not known")
	if len(d.Lines) > 0 {
		if line = w.began(lineTimes, lineCarried); lineS > 0 {
			line += w.say("，累计 %s", ", %s in all", w.lasted(lineS))
		}
	}
	if d.Seats > 0 {
		if player = "0%"; len(d.SeatLoss) > 0 {
			player = loss(d.SeatLoss[0].Loss) + w.say("（%s）", " (%s)", w.seat(d.SeatLoss[0].Seat))
		}
	}
	if d.Complete != nil {
		whole = percent(*d.Complete, 1)
	}
	aps := w.times(d.APOutages)
	if d.APBrief > 0 {
		aps += w.say("，另有短时断开 %d 次", ", and %d brief ones", d.APBrief)
	}
	add("概述", "Summary", Section{Lines: slices.DeleteFunc([]string{d.opening(w), w.text(facts...)}, func(s string) bool { return s == "" }), Tables: []Table{{Title: w.say("主要指标", "Key figures"), Rows: [][]string{
		{w.say("故障次数", "Faults"), w.began(d.Outages, d.Carried), w.say("故障当日累计", "Time in the day"), w.lasted(d.OutageS)},
		{w.say("外网断开", "Internet down"), line, w.say("AP 断开", "AP outages"), aps},
		{w.say("选手最高丢包率", "Most player loss"), player, w.say("监控数据完整度", "Record complete"), whole},
	}}}})

	// The faults.
	strip, list := d.strips(loc)
	faults := Section{}
	if len(strip.Strips) > 0 {
		title := w.say("断开时段", "When it was down")
		if len(d.Often) == 0 {
			title = w.say("监控数据中断时段", "When nothing was recorded")
		} else if n := len(d.Often); n > mostStrips {
			title = w.say("断开时段（累计时间最长 %d 个对象）", "When it was down (the %d longest)", mostStrips)
		}
		faults.Plots = []Plot{{Chart: strip.ID, Title: title, Names: w.stripNames(list)}}
	}
	open := map[string]bool{}
	for _, g := range d.Unwritten {
		open[g.ID] = true
	}
	if len(d.Faults) == 0 {
		faults.Lines = []string{w.say("统计时段内无故障记录。", "No faults were recorded.")}
	} else {
		if n := len(d.Faults); n > mostRows {
			faults.Lines = append(faults.Lines, w.say("故障共 %d 次，表中列出最近 %d 次。", "Of %d faults the last %d are listed.", n, mostRows))
		}
		t := Table{Title: w.say("故障明细", "Faults"), Head: []string{w.say("开始时间", "Began"), w.say("对象", "Subject"), w.say("类型", "Kind"), w.say("持续时间", "Lasted"), w.say("处置记录", "Action")}}
		for _, g := range slices.Backward(d.Faults[:min(len(d.Faults), mostRows)]) {
			lasted, done := d.lastedInDay(w, g), w.say("已填写", "written")
			if g.Until == "" {
				lasted = w.say("%s，未恢复", "%s, not over", lasted)
			}
			if open[g.ID] {
				done = w.say("未填写", "not written")
			}
			name := g.Subject
			if n := len(g.Alerts); n > 1 {
				name = w.say("%s 等 %d 条告警", "%s and %d alerts in all", name, n)
			}
			t.Rows = append(t.Rows, []string{w.at(g.Since), name, w.what(g.Category, g.Line), lasted, done})
		}
		faults.Tables = []Table{t}
		many := slices.DeleteFunc(slices.Clone(d.Often), func(o Often) bool { return o.Times < 2 })
		if len(many) > 0 {
			slices.SortStableFunc(many, func(a, b Often) int { return b.Times - a.Times })
			t := Table{Title: w.say("多次断开对象", "Down more than once"), Head: []string{w.say("对象", "Subject"), w.say("类型", "Kind"), w.say("断开次数", "Times"), w.say("累计时长", "In all")}}
			for _, o := range many[:min(len(many), 10)] {
				t.Rows = append(t.Rows, []string{o.Name, w.what(o.Category, o.Line), strconv.Itoa(o.Times), w.lasted(o.Seconds)})
			}
			faults.Tables = append(faults.Tables, t)
		}
	}
	add("故障情况", "Faults", faults)

	// The lines.
	lines, over := Section{}, 0
	if len(d.Lines) == 0 {
		lines.Lines = []string{w.say("无外网线路。", "There are no Internet lines.")}
	} else {
		t := Table{Title: w.say("外网线路运行情况", "Internet lines"), Head: []string{w.say("线路", "Line"), w.say("可用率", "Up"), w.say("断开", "Down"), w.say("下载峰值 / 平均", "Download peak / mean"), w.say("上传峰值 / 平均", "Upload peak / mean")}}
		both := func(peak, mean *float64) string {
			if peak == nil {
				return w.rate(nil)
			}
			return w.rate(peak) + " / " + w.rate(mean)
		}
		for i, l := range d.Lines {
			up := unknown
			if l.Up != nil {
				up = percent(*l.Up, 2)
			}
			down := w.began(l.Outages, l.Carried)
			if l.DownS > 0 {
				down += w.say("，%s", ", %s", w.lasted(l.DownS))
			}
			t.Rows = append(t.Rows, []string{l.Name, up, down, both(l.PeakIn, l.MeanIn), both(l.PeakOut, l.MeanOut)})
			over = max(over, l.PeakOverS)
			if len(l.Traffic.Values) > 0 && !l.Traffic.empty() {
				lines.Plots = append(lines.Plots, Plot{Chart: "line-" + strconv.Itoa(i), Title: w.say("%s 流量", "%s, traffic", l.Name), Names: []string{w.say("下载", "Download"), w.say("上传", "Upload")}})
			}
		}
		lines.Tables = []Table{t}
	}
	add("外网线路", "Internet lines", lines)

	// The players.
	switch {
	case len(d.SeatLoss) > 0:
		t := Table{Title: w.say("选手终端丢包率", "Loss of the players"), Head: []string{w.say("序号", "No."), w.say("座位", "Seat"), w.say("平均丢包率", "Mean loss")}}
		for i, s := range d.SeatLoss {
			t.Rows = append(t.Rows, []string{strconv.Itoa(i + 1), w.seat(s.Seat), loss(s.Loss)})
		}
		add("选手网络", "Players", Section{Lines: []string{w.say("共统计选手座位 %d 个，表中列出丢包率最高 %d 个。", "Of %d seats the %d that lost the most are listed.", d.Seats, len(d.SeatLoss))}, Tables: []Table{t}})
	case d.Seats > 0:
		add("选手网络", "Players", Section{Lines: []string{w.say("共统计选手座位 %d 个，均无丢包。", "None of %d seats lost a ping.", d.Seats)}})
	default:
		add("选手网络", "Players", Section{Lines: []string{w.say("统计时段内无选手终端数据。", "There are no data of players.")}})
	}

	if len(d.Others) > 0 {
		t := Table{Title: w.say("其他告警次数", "Other alerts"), Head: []string{w.say("类型", "Kind"), w.say("次数", "Times")}}
		for _, k := range slices.Sorted(maps.Keys(d.Others)) {
			t.Rows = append(t.Rows, []string{w.category(k), strconv.Itoa(d.Others[k])})
		}
		add("其他告警", "Other alerts", Section{Tables: []Table{t}})
	}

	about := func(list []Group) string {
		list = slices.Clone(list)
		slices.Reverse(list) // as they came
		return w.some(names(list, func(g Group) string { return w.say("%s（%s）", "%s (%s)", g.Subject, w.at(g.Since)) }), 10)
	}
	var left []string
	if len(d.Running) > 0 {
		left = append(left, w.say("以下故障尚未恢复：%s。", "Not over: %s.", about(d.Running)))
	}
	if len(d.Unwritten) > 0 {
		left = append(left, w.say("以下故障尚未填写处置记录：%s。", "What was done is not written down for: %s.", about(d.Unwritten)))
	}
	if len(left) == 0 {
		left = []string{w.say("无。", "None.")}
	}
	add("待处理事项", "To do", Section{Lines: listed(left)})

	notes := w.record(d.Gaps, d.Missing)
	notes = append(notes, w.say("上下级设备在 60 秒内先后断开，按一次故障统计。累计时长只计当日，不计监控数据中断时段，重叠部分不重复累计；前一日延续故障不计入当日次数。", "Devices on one branch that went down within 60 s are one fault. Times in all are those within the day, without the time nothing was recorded, and time that overlaps is counted once; what began the day before is not one of the faults of the day."))
	if len(d.Lines) > 0 {
		s := w.say("线路可用率按断开告警起止时间计算，不计监控数据中断时段。", "The share a line was up goes by its alerts, without the time nothing was recorded.")
		if over > 0 {
			s = w.text(s, w.say("流量峰值取相邻两次读数（约 %d 秒）之间的速率，图中每点为所在时段峰值。", "The highest rates are those between two reads in a row, about %d s; a point of a chart is the highest of its span.", over))
		}
		notes = append(notes, s)
	}
	if d.Seats > 0 {
		notes = append(notes, w.say("选手丢包率只统计终端连接时段；连续 10 秒以上无应答视为断开（拔线、交换机断电等），断开时段及前后各 1 分钟不计入；座位按当日地址使用记录对应。选手终端断开不计为网络故障。", "Loss is counted while a PC or phone was connected. More than 10 s without any answer count as disconnected (cable out, switch off), and so does the minute before and after; seats go by the addresses they had at the time. A player who disconnects is no fault."))
	}
	add("说明", "Notes", Section{Lines: listed(notes)})
	return out.mapped(short)
}
