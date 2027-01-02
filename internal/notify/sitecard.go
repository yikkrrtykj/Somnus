package notify

import (
	"fmt"
	"strconv"
	"strings"
)

// Cards whose lines the table of classCards has no words for: a line, device
// or AP that keeps dropping, the loss and latency of a line, and the monitor
// itself.

const (
	DetailLoss    = "loss"    // percent
	DetailLatency = "latency" // ms
	DetailOver    = "over"    // which of them is over its limit
	DetailTotal   = "total"
	DetailStopped = "stopped" // why no Ping data arrives:
)

const (
	StoppedPrometheus = "prometheus"
	StoppedProbe      = "probe"
	StoppedMonitor    = "monitor"
	StoppedData       = "data"
)

// flapText are the words for one class that keeps dropping (flap.go).
type flapText struct {
	firing, still, resolved string
	subject                 string
	drops, down             string
	note                    string
}

var flapCards = map[string]map[string]flapText{
	"zh-CN": {
		ClassISP:    {"🔴 外网 ISP 反复断线", "🔴 外网 ISP 仍未恢复", "🟢 外网 ISP 恢复稳定", "🌐 ISP", "🔁 已断线", "⏳ 累计断线", "ℹ️ 稳定 5 分钟后再发恢复，期间断线不再逐条发送；2 分钟未恢复再提醒一次。"},
		ClassDevice: {"🔴 设备反复掉线", "🔴 设备仍未恢复", "🟢 设备恢复稳定", "🖥 设备", "🔁 已掉线", "⏳ 累计掉线", ""},
		ClassAP:     {"🔴 AP 反复掉线", "🔴 AP 仍未恢复", "🟢 AP 恢复稳定", "📶 AP", "🔁 已掉线", "⏳ 累计掉线", ""},
	},
	"en-US": {
		ClassISP:    {"🔴 ISP keeps dropping", "🔴 ISP still down", "🟢 ISP stable again", "🌐 ISP", "🔁 Dropped", "⏳ Down in all", ""},
		ClassDevice: {"🔴 Device keeps dropping", "🔴 Device still offline", "🟢 Device stable again", "🖥 Device", "🔁 Dropped", "⏳ Down in all", ""},
		ClassAP:     {"🔴 AP keeps dropping", "🔴 AP still offline", "🟢 AP stable again", "📶 AP", "🔁 Dropped", "⏳ Down in all", ""},
	},
}

// flapCard is the card of a drop in a row of drops: that it keeps dropping,
// that the last drop is not over, or that it has held.
func flapCard(m Message, lang, colon string, t map[string]string) (title, template string, lines []string, ok bool) {
	drops, down := flapOf(m.Detail)
	ct, ok := flapCards[lang][m.Detail[DetailClass]]
	if !ok || drops == 0 {
		return "", "", nil, false
	}
	line := func(label, v string) { lines = append(lines, label+colon+v) }
	line(ct.subject, cardSubject(m))
	last := m.At.Sub(m.Since)
	title, template = ct.resolved, "green"
	note := ct.note
	if note == "" {
		note = t["flap_note"]
	}
	switch {
	case m.Still:
		title, template, note = ct.still, "red", t["still_note"]
		line("⏳ "+t["outage"], cardDuration(last, t))
	case m.Kind == "firing":
		title, template = ct.firing, "red"
		down += last
	default:
		note = ""
	}
	line(ct.drops, fmt.Sprintf(siteWords[lang]["drops_n"], drops))
	if !m.Still {
		line(ct.down, cardDuration(down, t))
	}
	if n := m.Detail[DetailDownstream]; n != "" && n != "0" && m.Kind == "firing" {
		lines = append(lines, fmt.Sprintf(t["downstream"], escape(n)))
	}
	if why := t[m.Detail[DetailCause]]; m.Detail[DetailCause] != "" && why != "" {
		line("🔎 "+t["why"], strings.TrimSpace(why+" "+escape(m.Detail[DetailCauseText])))
	}
	if note != "" {
		lines = append(lines, note)
	}
	return title, template, lines, true
}

// cardSubject names what the card is about, with its address.
func cardSubject(m Message) string {
	subject := escape(m.Subject)
	if a := m.Detail[DetailAddress]; a != "" && a != m.Subject {
		subject += " (" + escape(a) + ")"
	}
	return subject
}

type siteText struct {
	firing, resolved string
	subject          string
	note             string
	warn             bool
}

var siteCards = map[string]map[string]siteText{
	"zh-CN": {
		ClassISPQuality:   {"🟠 外网 ISP 丢包或延迟过高", "🟢 外网 ISP 丢包和延迟恢复", "🌐 ISP", "", true},
		ClassMonitorDisk:  {"🟠 监控服务器磁盘快满", "🟢 监控服务器磁盘空间恢复", "🖥 服务器", "💡 写满后监控会停，请清理磁盘。", true},
		ClassMonitorData:  {"🔴 监控数据停止更新", "🟢 监控数据恢复更新", "🖥 服务器", "⚠️ 恢复前，设备掉线不会告警。", false},
		ClassMonitorClock: {"🔴 监控服务器时间不对", "🟢 监控服务器时间恢复", "🖥 服务器", "💡 请校准服务器时间，时间不对时座位和交换机信息不更新。", false},
	},
	"en-US": {
		ClassISPQuality:   {"🟠 ISP loss or latency high", "🟢 ISP loss and latency recovered", "🌐 ISP", "", true},
		ClassMonitorDisk:  {"🟠 Monitor server disk nearly full", "🟢 Monitor server disk has room again", "🖥 Server", "💡 Monitoring stops when the disk is full. Free some space.", true},
		ClassMonitorData:  {"🔴 Monitoring data stopped", "🟢 Monitoring data is back", "🖥 Server", "⚠️ Until then devices that go offline raise no alert.", false},
		ClassMonitorClock: {"🔴 Monitor server clock is wrong", "🟢 Monitor server clock is right again", "🖥 Server", "💡 Set the server clock. Until then seats and switch details do not update.", false},
	},
}

var siteWords = map[string]map[string]string{
	"zh-CN": {
		"drops_n": "%d 次", "lasted": "⏳ 持续", "since": "⏳ 开始时间",
		DetailLoss: "📊 丢包", DetailLatency: "📊 延迟", "limit": "⚙️ 告警门槛", "free": "📊 剩余空间", "free_n": "%s GB，共 %s GB", "why": "📋 原因", "behind": "📋 比已有记录早", "behind_n": "%s 小时",
		StoppedPrometheus: "Prometheus 连不上", StoppedProbe: "Ping 探测程序停止", StoppedMonitor: "监控程序停止计算", StoppedData: "没有收到新数据",
	},
	"en-US": {
		"drops_n": "%d times", "lasted": "⏳ Lasted", "since": "⏳ Since",
		DetailLoss: "📊 Loss", DetailLatency: "📊 Latency", "limit": "⚙️ Limits", "free": "📊 Free space", "free_n": "%s GB of %s GB", "why": "📋 Reason", "behind": "📋 Behind the stored data by", "behind_n": "%s hours",
		StoppedPrometheus: "Prometheus does not answer", StoppedProbe: "the Ping probe has stopped", StoppedMonitor: "the monitor has stopped computing", StoppedData: "no new data arrives",
	},
}

func siteCard(m Message, lang, colon string, t map[string]string) (title, template string, lines []string, ok bool) {
	if title, template, lines, ok = flapCard(m, lang, colon, t); ok {
		return title, template, lines, true
	}
	class := m.Detail[DetailClass]
	ct, ok := siteCards[lang][class]
	if !ok {
		return "", "", nil, false
	}
	w := siteWords[lang]
	line := func(label, v string) { lines = append(lines, label+colon+v) }
	line(ct.subject, cardSubject(m))
	firing := m.Kind == "firing"
	title, template = ct.resolved, "green"
	if firing {
		title, template = ct.firing, map[bool]string{true: "orange", false: "red"}[ct.warn]
	}
	switch class {
	case ClassISPQuality:
		over := strings.Split(m.Detail[DetailOver], ",")
		for _, k := range []string{DetailLoss, DetailLatency} {
			v := m.Detail[k]
			if v == "" {
				continue
			}
			v = escape(v) + map[string]string{DetailLoss: "%", DetailLatency: " ms"}[k]
			if firing && (over[0] == k || len(over) > 1) {
				v = "**" + v + "**"
			}
			line(w[k], v)
		}
		if l := m.Detail[DetailThreshold]; l != "" && firing {
			line(w["limit"], escape(l))
		}
	case ClassMonitorDisk:
		line(w["free"], fmt.Sprintf(w["free_n"], escape(m.Detail[DetailValue]), escape(m.Detail[DetailTotal])))
	case ClassMonitorData:
		if why := w[m.Detail[DetailStopped]]; why != "" && firing {
			line(w["why"], why)
		}
	case ClassMonitorClock:
		if h, err := strconv.Atoi(m.Detail[DetailValue]); err == nil && firing {
			line(w["behind"], fmt.Sprintf(w["behind_n"], strconv.Itoa(h)))
		}
	}
	switch {
	case firing:
		line(w["since"], cardTime(m.Since, m.Timezone))
	default:
		line(w["lasted"], cardDuration(m.At.Sub(m.Since), t))
	}
	if firing && ct.note != "" {
		lines = append(lines, ct.note)
	}
	return title, template, lines, true
}
