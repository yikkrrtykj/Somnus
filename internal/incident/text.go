package incident

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Text is a report in words: the same report always gives the same words.
type Text struct {
	Title    string    `json:"title"`
	Sections []Section `json:"sections"`
}

// Section is one part of a report.
type Section struct {
	Title string   `json:"title"`
	Lines []string `json:"lines"`
}

// Lines are the sections as a card takes them.
func (t Text) Lines() []string {
	var out []string
	for _, s := range t.Sections {
		out = append(out, "# "+s.Title)
		out = append(out, s.Lines...)
	}
	return out
}

// Languages a report is written in.
var Languages = []string{"zh-CN", "en-US"}

type writer struct {
	en  bool
	loc *time.Location
	now time.Time
}

func (w writer) say(zh, en string, args ...any) string {
	if w.en {
		zh = en
	}
	return fmt.Sprintf(zh, args...)
}

func (w writer) at(s string) string {
	t, err := timefmt.Parse(s)
	if err != nil {
		return "—"
	}
	return t.In(w.loc).Format("01-02 15:04:05")
}

func (w writer) lasted(seconds float64) string {
	d := int(seconds + 0.5)
	h, m, s := d/3600, d%3600/60, d%60
	switch {
	case h > 0:
		return w.say("%d 小时 %d 分", "%d h %d min", h, m)
	case m > 0:
		return w.say("%d 分 %d 秒", "%d min %d s", m, s)
	}
	return w.say("%d 秒", "%d s", s)
}

func (w writer) join(list []string) string { return strings.Join(list, w.say("、", ", ")) }

// some names at most n of list and counts the rest.
func (w writer) some(list []string, n int) string {
	if len(list) <= n {
		return w.join(list)
	}
	return w.say("%s 等 %d 个", "%s and %d in all", w.join(list[:n]), len(list))
}

func (w writer) rate(bps *float64) string {
	if bps == nil {
		return w.say("无数据", "no data")
	}
	units := []string{"bps", "Kbps", "Mbps", "Gbps"}
	v, i := *bps, 0
	for ; v >= 1000 && i < len(units)-1; i++ {
		v /= 1000
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + units[i]
}

var categories = map[string][2]string{
	notify.CategoryInfra: {"断开", "outage"}, notify.CategoryAPICMP: {"AP 断开", "AP outage"}, notify.CategoryAPController: {"AP 控制器断开", "AP controller outage"},
	notify.CategoryISPBandwidth: {"外网带宽", "Internet bandwidth"}, notify.CategoryWANData: {"外网流量数据中断", "line traffic data missing"},
	notify.CategoryResource: {"设备资源", "device resources"}, notify.CategoryPortTraffic: {"接口流量", "port traffic"}, notify.CategoryNetwork: {"网络事件", "network event"},
}

func (w writer) category(c string) string {
	if x, ok := categories[c]; ok {
		return w.say(x[0], x[1])
	}
	return c
}

func (w writer) gap(g Gap) string {
	what := w.say("监控服务停止", "the monitor was stopped")
	if g.Reason == GapPrometheus {
		what = w.say("数据库没有记录", "nothing was recorded")
	}
	return w.say("%s 到 %s %s，误差 %d 秒，不代表设备断开", "%s to %s: %s, to %d s; says nothing about the devices", w.at(g.From), w.at(g.To), what, g.PrecisionS)
}

func (w writer) atKind(k string) string {
	switch k {
	case AtProbe:
		return w.say("探测时间", "time of the probe")
	case AtReceived:
		return w.say("服务器收到时间", "time received")
	}
	return w.say("发现时间", "time found")
}

var missing = map[string][2]string{
	"alerts_cut": {"告警超过 500 条，只含最近", "more than 500 alerts, the newest only"}, "switch_log": {"交换机日志没读到", "switch logs not read"},
	"switch_log_cut": {"接口记录过多，只含最近", "too many port events, the newest only"}, "topology": {"拓扑变化没读到", "topology changes not read"},
	"topology_cut": {"拓扑变化过多，只含最近", "too many topology changes, the newest only"}, "records": {"其他事件没读到", "other events not read"}, "records_cut": {"其他事件每类只含最近 200 条", "at most 200 other events of each kind"},
	"firewall": {"防火墙主备记录没读到", "firewall roles not read"}, "record_gaps": {"监控停机记录没读到", "gaps of the record not read"}, "probes": {"Ping 记录没读到", "ping record not read"},
	"wan": {"外网流量没读到", "line traffic not read"}, "seats": {"选手丢包没读到", "player loss not read"}, "notes": {"处置记录没读到", "notes not read"},
}

func (w writer) missing(list []string) string {
	var out []string
	for _, k := range list {
		if x, ok := missing[k]; ok {
			out = append(out, w.say(x[0], x[1]))
		}
	}
	return w.join(out)
}

// entry is one line of the timeline in words.
func (w writer) entry(x Entry) string {
	what := ""
	switch x.Kind {
	case KindAlert:
		what = w.say("%s：%s", "%s: %s", x.Subject, w.category(x.Category))
	case KindEnded:
		what = w.say("%s：%s 恢复", "%s: %s over", x.Subject, w.category(x.Category))
		if !w.en && strings.HasSuffix(w.category(x.Category), "断开") {
			what = x.Subject + "：恢复"
		}
		if x.Text == notify.TransitionWithdrawn {
			what = w.say("%s：%s 目标已移除，告警结束", "%s: %s ended, target removed", x.Subject, w.category(x.Category))
		}
	case KindPort:
		state := map[string][2]string{"up": {"连接", "up"}, "down": {"断开", "down"}, "administratively down": {"手动关闭", "shut down by hand"}, "err-disabled": {"被交换机关闭", "disabled by the switch"}}[x.To]
		what = w.say("%s %s ", "%s %s ", x.Subject, x.Port) + w.say(state[0], state[1])
		if x.Text != "" {
			what += "（" + x.Text + "）"
		}
	case KindLinkNew, KindLinkGone, KindLinkOld:
		name := map[string][2]string{KindLinkNew: {"新增连线", "new link"}, KindLinkGone: {"连线消失", "link gone"}, KindLinkOld: {"连线过期", "link expired"}}[x.Kind]
		what = w.say(name[0], name[1]) + " " + x.From + " ↔ " + x.To
	case KindFirewallHA:
		what = w.say("防火墙主机切换 %s → %s", "active firewall %s → %s", x.From, x.To)
	case KindGap:
		return w.gap(Gap{From: x.At, To: x.Until, Reason: x.Text, PrecisionS: x.PrecisionS})
	case "ap_channel":
		what = w.say("%s 换信道 %s → %s", "%s changed channel %s → %s", x.Subject, x.From, x.To)
	case "ap_restarted":
		what = w.say("%s 重启", "%s restarted", x.Subject)
	case "ap_upgraded":
		what = w.say("%s 升级 %s → %s", "%s upgraded %s → %s", x.Subject, x.From, x.To)
	case "restarted":
		what = w.say("%s 重启", "%s restarted", x.Subject)
	case "config_changed":
		what = w.say("%s 改配置", "%s: configuration changed", x.Subject)
	case "new_device":
		what = w.say("%s 新上线", "%s is new", x.Subject)
	case "moved":
		what = w.say("%s 换接口 %s → %s", "%s moved %s → %s", x.Subject, x.From, x.To)
	default:
		what = x.Subject + " " + x.Kind
	}
	return w.say("%s %s（%s，误差 %d 秒内）", "%s %s (%s, within %d s)", w.at(x.At), what, w.atKind(x.AtKind), x.PrecisionS)
}

func (w writer) suspect(s Suspect) string {
	switch s.Rule {
	case RuleUpstream:
		return w.say("%s：疑似上级 %s 断开", "%s: probably because %s above it was down", s.Subject, s.By)
	case RulePortDown:
		return w.say("%s：疑似链路或供电中断，%s 在 %s 断开", "%s: probably the cable or the power, %s went down at %s", s.Subject, s.By, w.at(s.At))
	case RulePortShut:
		return w.say("%s：疑似接口被手动关闭，%s，%s", "%s: probably its port was shut down by hand, %s at %s", s.Subject, s.By, w.at(s.At))
	case RulePortErr:
		return w.say("%s：疑似接口被交换机保护关闭，%s，%s", "%s: probably the switch disabled its port, %s at %s", s.Subject, s.By, w.at(s.At))
	case RuleLinePort:
		return w.say("%s：疑似运营商线路或接口断开，防火墙接口已断开", "%s: probably the provider's line or the cable, the firewall interface was down", s.Subject)
	case RuleAPChannel:
		return w.say("%s：疑似换信道引起短断 %s", "%s: probably a change of channel %s", s.Subject, s.By)
	case RuleAPRestart:
		return w.say("%s：疑似 AP 重启", "%s: probably the AP restarted", s.Subject)
	case RuleAPUpgrade:
		return w.say("%s：疑似 AP 升级 %s", "%s: probably the AP was upgraded %s", s.Subject, s.By)
	case RuleNoRecord:
		return w.say("监控数据中断，不判断设备", "the record itself stopped, nothing is said about the devices")
	}
	return s.Rule
}

func names[T any](list []T, f func(T) string) []string {
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = f(x)
	}
	return out
}

func newWriter(lang string, loc *time.Location) writer { return writer{en: lang == "en-US", loc: loc} }

const textEntries = 20

// Text writes a fault report.
func (f Fault) Text(lang string, loc *time.Location) Text {
	w := newWriter(lang, loc)
	g := f.Fault
	state := w.say("已恢复", "over")
	if g.Until == "" {
		state = w.say("未恢复", "not over")
	}
	out := Text{Title: w.say("故障报告 %s %s %s", "Fault report %s %s, %s", g.Subject, w.at(g.Since), state)}
	add := func(zh, en string, lines ...string) {
		out.Sections = append(out.Sections, Section{Title: w.say(zh, en), Lines: lines})
	}

	var when []string
	for _, a := range f.Alerts {
		end := w.say("未恢复", "not over")
		if a.Until != "" {
			end = w.say("%s 恢复", "over %s", w.at(a.Until))
			if a.Resolution == notify.TransitionWithdrawn {
				end = w.say("%s 目标已移除，告警结束", "ended %s, target removed", w.at(a.Until))
			}
		}
		when = append(when, w.say("%s %s：%s 开始，%s 发出告警，%s，持续 %s（误差 %d 秒内）", "%s %s: began %s, alerted %s, %s, lasted %s (within %d s)",
			a.Subject, w.category(a.Category), w.at(a.Since), w.at(a.OpenedAt), end, w.lasted(a.Seconds), a.PrecisionS))
	}
	if len(when) > textEntries {
		when = append(when[:textEntries], w.say("另有 %d 条告警", "%d more alerts", len(f.Alerts)-textEntries))
	}
	if len(f.Alerts) > 1 {
		when = append(when, w.say("以上开始时间相差 60 秒内，只表示同时发生", "All began within 60 s of each other; that says no more than that they happened together"))
	}
	add("起止", "Time", when...)

	hit := []string{}
	if len(f.Devices) > 0 {
		hit = append(hit, w.say("设备：%s（按当前拓扑）", "Devices: %s (by the present cabling)", w.some(names(f.Devices, func(d Named) string { return d.Name }), 12)))
	}
	if len(f.Seats) > 0 {
		hit = append(hit, w.say("座位：%s（按当前座位接口）", "Seats: %s (by the present seat ports)", w.some(names(f.Seats, func(s Seat) string { return fmt.Sprintf("%d-%d", s.Team, s.Seat) }), 20)))
	}
	if len(f.Lines) > 0 {
		hit = append(hit, w.say("外网线路：%s", "Internet lines: %s", w.join(f.Lines)))
	}
	add("影响", "Affected", append(hit, w.say("业务影响未知", "Effect on services: not known"))...)

	var proof []string
	for _, p := range f.Probes {
		or := func(s string) string {
			if s == "" {
				return w.say("无记录", "no record")
			}
			return w.at(s)
		}
		proof = append(proof, w.say("%s Ping 每 %s 秒一次：最后有回应 %s，首次无回应 %s，重新有回应 %s", "%s, a ping every %s s: last answer %s, first lost %s, answering again %s",
			p.Subject, strconv.FormatFloat(p.EveryS, 'f', -1, 64), or(p.LastOK), or(p.FirstLost), or(p.Back)))
	}
	for i, x := range f.Entries {
		if i == textEntries {
			break
		}
		proof = append(proof, w.entry(x))
	}
	if f.Total > textEntries {
		proof = append(proof, w.say("相关记录共 %d 条，其余见时间线", "%d records in all, the others are on the timeline", f.Total))
	}
	if len(proof) == 0 {
		proof = []string{w.say("没有相关记录", "No records")}
	}
	add("证据", "Evidence", proof...)

	why := names(f.Suspects, w.suspect)
	if len(why) == 0 {
		why = []string{w.say("原因未知，没有符合规则的证据", "Not known: no record meets a rule")}
	}
	add("疑似原因", "Suspected cause", why...)

	cause, action, remark := w.say("未确认", "Not confirmed"), w.say("未记录", "Not recorded"), ""
	if n := f.Note; n != nil {
		who := w.at(n.At)
		if n.By != "" {
			who = n.By + " " + who
		}
		if s := strings.TrimSpace(n.Cause); s != "" {
			cause = w.say("%s（%s）", "%s (%s)", s, who)
		}
		if s := strings.TrimSpace(n.Action); s != "" {
			action = w.say("%s（%s）", "%s (%s)", s, who)
		}
		remark = strings.TrimSpace(n.Remark)
	}
	add("确认原因", "Confirmed cause", cause)
	add("实际处置", "What was done", action)
	if remark != "" {
		add("备注", "Remark", remark)
	}

	var left []string
	for _, o := range f.Open {
		switch o {
		case OpenRunning:
			left = append(left, w.say("故障未恢复", "The fault is not over"))
		case OpenWithdraw:
			left = append(left, w.say("有告警因目标移除结束，设备是否恢复未知", "An alert ended because its target was removed; whether it answers is not known"))
		case OpenGap:
			for _, g := range f.Gaps {
				left = append(left, w.gap(g))
			}
		case OpenMissing:
			if s := w.missing(f.Missing); s != "" {
				left = append(left, w.say("数据不全：%s", "Incomplete: %s", s))
			} else {
				left = append(left, w.say("监控停机记录未知", "Whether the record has gaps is not known"))
			}
		case OpenCause:
			left = append(left, w.say("原因待确认", "The cause is to be confirmed"))
		case OpenAction:
			left = append(left, w.say("处置待填写", "What was done is to be written down"))
		}
	}
	if len(left) == 0 {
		left = []string{w.say("无", "Nothing")}
	}
	add("遗留", "Left open", left...)
	return out
}

func (w writer) group(g Group) string {
	if g.Until == "" {
		return w.say("%s %s，%s 开始，未恢复", "%s %s, since %s, not over", g.Subject, w.category(g.Category), w.at(g.Since))
	}
	return w.say("%s %s，%s 开始，持续 %s", "%s %s, began %s, lasted %s", g.Subject, w.category(g.Category), w.at(g.Since), w.lasted(g.Seconds))
}

// Text writes a day report.
func (d Day) Text(lang string, loc *time.Location) Text {
	w := newWriter(lang, loc)
	out := Text{Title: w.say("日报 %s", "Day report %s", d.Day)}
	add := func(zh, en string, lines ...string) {
		out.Sections = append(out.Sections, Section{Title: w.say(zh, en), Lines: lines})
	}
	share := func() string {
		if d.Complete == nil {
			return w.say("数据完整度未知", "Whether the record is complete is not known")
		}
		// Rounded down: 100 % is the whole day.
		return w.say("数据完整度 %s%%", "Record complete to %s%%", strconv.FormatFloat(float64(int(*d.Complete*1000))/10, 'f', -1, 64))
	}
	span := w.say("%s 到 %s（%s）", "%s to %s (%s)", w.at(d.Start), w.at(d.End), d.Zone)
	if d.Partial {
		span += w.say("，当天未结束", ", the day is not over")
	}
	var data []string
	if d.Complete == nil || *d.Complete < 0.95 {
		data = append(data, share(), span)
	} else {
		data = append(data, span, share())
	}
	for i, g := range d.Gaps {
		if i == textEntries {
			data = append(data, w.say("另有 %d 段", "%d more", len(d.Gaps)-i))
			break
		}
		data = append(data, w.gap(g))
	}
	if s := w.missing(d.Missing); s != "" {
		data = append(data, w.say("数据不全：%s", "Incomplete: %s", s))
	}
	add("数据", "Record", data...)

	faults := []string{w.say("故障 %d 次，合计 %s", "%d faults, %s in all", d.Outages, w.lasted(d.OutageS))}
	if d.Longest != nil {
		faults = append(faults, w.say("最长：", "Longest: ")+w.group(*d.Longest))
	}
	for i, g := range d.Running {
		if i == textEntries {
			faults = append(faults, w.say("另有 %d 个未恢复", "%d more are not over", len(d.Running)-i))
			break
		}
		faults = append(faults, w.say("未恢复：", "Not over: ")+w.group(g))
	}
	add("故障", "Faults", faults...)

	var lines []string
	for _, l := range d.Lines {
		s := w.say("%s：断开 %d 次，合计 %s", "%s: down %d times, %s in all", l.Name, l.Outages, w.lasted(l.DownS))
		if l.PeakOverS > 0 {
			s += w.say("；峰值下载 %s，上传 %s（%d 秒平均）", "; peak download %s, upload %s (means of %d s)", w.rate(l.PeakIn), w.rate(l.PeakOut), l.PeakOverS)
		}
		lines = append(lines, s)
	}
	if len(lines) == 0 {
		lines = []string{w.say("没有外网线路", "No Internet lines")}
	}
	add("外网线路", "Internet lines", lines...)

	seats := names(d.SeatLoss, func(s SeatLoss) string {
		return w.say("%d 队 %d 号：丢包 %s%%", "Team %d seat %d: %s%% lost", s.Team, s.Seat.Seat, strconv.FormatFloat(max(0.01, s.Loss*100), 'f', 2, 64))
	})
	if len(seats) == 0 {
		seats = []string{w.say("没有丢包记录", "No loss recorded")}
	} else {
		seats = append(seats, w.say("按当前座位地址计算，只算电脑有回应时段", "By the present addresses of the seats, while the PC answered"))
	}
	add("选手丢包最多", "Players with the most loss", seats...)
	add("AP", "APs", w.say("断开 %d 次，短断 %d 次", "%d outages, %d brief ones", d.APOutages, d.APBrief))

	var others []string
	for _, k := range slices.Sorted(maps.Keys(d.Others)) {
		others = append(others, w.say("%s %d 次", "%s: %d", w.category(k), d.Others[k]))
	}
	if len(others) > 0 {
		add("其他告警", "Other alerts", others...)
	}
	if len(d.Unwritten) > 0 {
		var left []string
		for i, g := range d.Unwritten {
			if i == textEntries {
				left = append(left, w.say("另有 %d 个", "%d more", len(d.Unwritten)-i))
				break
			}
			left = append(left, w.group(g))
		}
		add("未填处置", "Not written down", left...)
	}
	return out
}
