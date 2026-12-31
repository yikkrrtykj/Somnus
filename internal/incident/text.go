package incident

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Text is a report in words: the same report always gives the same words. A
// report saved by 2.2.8 has a title and sections of lines only.
type Text struct {
	Title string `json:"title"`
	// Info is what the report is about: a table without a head.
	Info     *Table    `json:"info,omitempty"`
	Sections []Section `json:"sections"`
}

// Section is one part of a report: its paragraphs, then its tables, then its
// charts.
type Section struct {
	Title  string   `json:"title"`
	Lines  []string `json:"lines"`
	Tables []Table  `json:"tables,omitempty"`
	Plots  []Plot   `json:"plots,omitempty"`
}

// Plot names a chart and its lines or strips.
type Plot struct {
	Chart string   `json:"chart"`
	Title string   `json:"title"`
	Names []string `json:"names"`
}

// Table is a table. Without a head every other cell names the one after it.
type Table struct {
	Title string     `json:"title,omitempty"`
	Head  []string   `json:"head,omitempty"`
	Rows  [][]string `json:"rows"`
}

// mapped is the text with f applied to all of its words.
func (t Text) mapped(f func(string) string) Text {
	all := func(list []string) []string {
		if list == nil {
			return nil
		}
		return names(list, f)
	}
	table := func(t Table) Table {
		return Table{f(t.Title), all(t.Head), names(t.Rows, all)}
	}
	t.Title = f(t.Title)
	if t.Info != nil {
		x := table(*t.Info)
		t.Info = &x
	}
	t.Sections = slices.Clone(t.Sections)
	for i := range t.Sections {
		s := &t.Sections[i]
		s.Title, s.Lines = f(s.Title), all(s.Lines)
		if s.Tables != nil {
			s.Tables = names(s.Tables, table)
		}
		if s.Plots != nil {
			s.Plots = names(s.Plots, func(p Plot) Plot { return Plot{p.Chart, f(p.Title), all(p.Names)} })
		}
	}
	return t
}

// Lines are all the words of a report, a heading marked by "# ".
func (t Text) Lines() []string {
	out := []string{t.Title}
	sheet := func(t Table) {
		if t.Title != "" {
			out = append(out, t.Title)
		}
		for _, r := range t.Rows {
			out = append(out, strings.Join(r, " | "))
		}
	}
	if t.Info != nil {
		sheet(*t.Info)
	}
	for _, s := range t.Sections {
		out = append(append(out, "# "+s.Title), s.Lines...)
		for _, x := range s.Tables {
			sheet(x)
		}
		for _, p := range s.Plots {
			out = append(out, p.Title+" "+strings.Join(p.Names, " "))
		}
	}
	return out
}

var iface = regexp.MustCompile(`(?i)\b(GigabitEthernet|TenGigabitEthernet|TwentyFiveGigE|HundredGigE|FortyGigabitEthernet|TwoGigabitEthernet|FiveGigabitEthernet|FastEthernet|Port-channel)(\d)`)

var shortIface = map[string]string{"gigabitethernet": "Gi", "tengigabitethernet": "Te", "twentyfivegige": "Twe", "hundredgige": "Hu", "fortygigabitethernet": "Fo", "twogigabitethernet": "Tw", "fivegigabitethernet": "Fi", "fastethernet": "Fa", "port-channel": "Po"}

// short writes the names of interfaces as the pages do: Te1/1/1.
func short(s string) string {
	return iface.ReplaceAllStringFunc(s, func(m string) string {
		x := iface.FindStringSubmatch(m)
		return shortIface[strings.ToLower(x[1])] + x[2]
	})
}

// Languages a report is written in.
var Languages = []string{"zh-CN", "en-US"}

type writer struct {
	en  bool
	loc *time.Location
	// today is the day the report is about: its times stand without a date.
	today string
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
	if t = t.In(w.loc); w.today == t.Format(time.DateOnly) {
		return t.Format("15:04:05")
	}
	return t.Format("01-02 15:04:05")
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
	notify.CategoryISPBandwidth: {"外网带宽、丢包或延迟", "Internet bandwidth, loss or latency"}, notify.CategoryWANData: {"监控或外网流量数据中断", "monitoring or line traffic data missing"},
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
	"wan": {"外网流量没读到", "line traffic not read"}, "wan_part": {"部分时段外网流量没读到", "part of the line traffic not read"}, "seats": {"选手丢包没读到", "player loss not read"}, "fault_seats": {"受影响座位没读到", "affected seats not read"}, "notes": {"处置记录没读到", "notes not read"},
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

// entry is what a line of the timeline tells, in words.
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
	return what
}

func (w writer) entries(list []Entry) Table {
	t := Table{Title: w.say("相关事件", "Events"), Head: []string{w.say("时间", "Time"), w.say("事件", "Event"), w.say("时间依据", "Time taken from")}}
	for i, x := range list {
		if i == textEntries {
			break
		}
		t.Rows = append(t.Rows, []string{w.at(x.At), w.entry(x), w.atKind(x.AtKind)})
	}
	return t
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

func names[T, V any](list []T, f func(T) V) []V {
	out := make([]V, len(list))
	for i, x := range list {
		out[i] = f(x)
	}
	return out
}

func newWriter(lang string, loc *time.Location) writer { return writer{en: lang == "en-US", loc: loc} }

const textEntries = 20
