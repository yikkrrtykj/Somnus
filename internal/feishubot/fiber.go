package feishubot

import (
	"fmt"
	"sort"
	"strings"
)

// Optical power thresholds (V1 FIBER_WARN_DBM, FIBER_CRITICAL_DBM,
// FIBER_NO_SIGNAL_DBM).
const (
	FiberWarnDBM     = -15.0
	FiberCriticalDBM = -25.0
	FiberNoSignalDBM = -35.0
	// FiberPerCard is how many failing sensors one detail card lists.
	FiberPerCard = 30
)

// Port states of a sensor's interface.
const (
	PortUnknown = 0
	PortUp      = 1
	PortDown    = 2
)

// FiberPort is one dBm sensor. OK is false when the device gave no usable
// value; Port is the state of the interface the sensor belongs to.
type FiberPort struct {
	Sensor string
	DBm    float64
	OK     bool
	Port   int
}

// FiberDevice is one device's optical power read. Failed means its
// sensors could not be read.
type FiberDevice struct {
	Name, Address string
	Failed        bool
	// Reason says why (collect.OpticsStatus.Reason).
	Reason string
	Ports  []FiberPort
}

type fiberTexts struct {
	title, details, checked, sensors, inactive, issues, result, ok, failed string
	critical, warning, item, end, next, more, unknownPort, sep             string
	// waiting: devices no read has ended of yet. reasons: why a read failed.
	waiting, because, old string
	reasons               map[string]string
}

var fiberZH = fiberTexts{
	title: "光功率巡检", details: "光功率异常明细 %d",
	checked: "**检查设备：** %d 台", sensors: "✅ **已检查光功率：** %d 项", inactive: "⏭️ **未接线/无入光：** %d 项（已忽略）",
	issues: "⚠️ **发现异常：** %d 项", result: "结果：发现 %d 项低于 %g dBm", ok: "结果：未发现低于 %g dBm 的光功率",
	failed: "未读取成功：%d 台（%s）", critical: "🚨 **严重（< %g dBm）**", warning: "⚠️ **警告（%g 至 %g dBm）**",
	item: "• **%s**\n  %s：`%.2f dBm`", end: "✅ 明细结束", next: "下页继续…", more: "另有 %d 项未展开。", unknownPort: "未知接口", sep: "、",
	waiting: "等待首次读取：%d 台（%s）", because: "%s：%s", old: "数据过期",
	reasons: map[string]string{"timeout": "SNMP 无响应", "refused": "SNMP 端口不通", "slow": "读取超时", "budget": "读取超时", "protocol": "SNMP 回复异常", "transport": "网络异常"},
}

var fiberEN = fiberTexts{
	title: "Fiber inspection", details: "Fiber details %d",
	checked: "**Devices checked:** %d", sensors: "✅ **Optics checked:** %d", inactive: "⏭️ **Not connected / no light:** %d (ignored)",
	issues: "⚠️ **Problems:** %d", result: "Result: %d below %g dBm", ok: "Result: nothing below %g dBm",
	failed: "Not read: %d (%s)", critical: "🚨 **Critical (< %g dBm)**", warning: "⚠️ **Warning (%g to %g dBm)**",
	item: "• **%s**\n  %s: `%.2f dBm`", end: "✅ End of details", next: "Continued on the next card…", more: "%d more not shown.", unknownPort: "unknown port", sep: ", ",
	waiting: "Waiting for the first read: %d (%s)", because: "%s: %s", old: "out of date",
	reasons: map[string]string{"timeout": "no SNMP answer", "refused": "SNMP port closed", "slow": "read timed out", "budget": "read timed out", "protocol": "bad SNMP answer", "transport": "network error"},
}

type fiberIssue struct {
	critical bool
	device   string
	sensor   string
	dbm      float64
}

// FiberCards renders the full-network optical power inspection (V1
// build_fiber_audit_cards): a summary card, then the sensors below
// FiberWarnDBM, critical first, FiberPerCard to a card. Sensors with no
// value are skipped; a sensor whose port is not up, or at or below
// FiberNoSignalDBM, counts as not connected.
func FiberCards(devices []FiberDevice, lang, event string) []map[string]any {
	t := pick(lang, fiberZH, fiberEN)
	checked, inactive := 0, 0
	var issues []fiberIssue
	var failed, waiting []string
	for _, d := range devices {
		where := location(d.Name, d.Address)
		if d.Failed && d.Reason == "waiting" {
			waiting = append(waiting, where)
			continue
		}
		if d.Failed {
			why := t.reasons[d.Reason]
			if why == "" && d.Reason == "" {
				why = t.old
			}
			if why != "" {
				where = fmt.Sprintf(t.because, where, why)
			}
			failed = append(failed, where)
			continue
		}
		for _, p := range d.Ports {
			if !p.OK {
				continue
			}
			if (p.Port != PortUnknown && p.Port != PortUp) || p.DBm <= FiberNoSignalDBM {
				inactive++
				continue
			}
			checked++
			if p.DBm < FiberWarnDBM {
				name := p.Sensor
				if strings.TrimSpace(name) == "" {
					name = t.unknownPort
				}
				issues = append(issues, fiberIssue{critical: p.DBm < FiberCriticalDBM, device: where, sensor: name, dbm: p.DBm})
			}
		}
	}
	summary := []string{fmt.Sprintf(t.checked, len(devices)), fmt.Sprintf(t.sensors, checked)}
	if inactive > 0 {
		summary = append(summary, fmt.Sprintf(t.inactive, inactive))
	}
	if len(issues) > 0 {
		summary = append(summary, fmt.Sprintf(t.issues, len(issues)), fmt.Sprintf(t.result, len(issues), FiberWarnDBM))
	} else {
		summary = append(summary, fmt.Sprintf(t.ok, FiberWarnDBM))
	}
	if len(failed) > 0 {
		sort.Strings(failed)
		summary = append(summary, fmt.Sprintf(t.failed, len(failed), strings.Join(failed[:min(8, len(failed))], t.sep)))
	}
	if len(waiting) > 0 {
		sort.Strings(waiting)
		summary = append(summary, fmt.Sprintf(t.waiting, len(waiting), strings.Join(waiting[:min(8, len(waiting))], t.sep)))
	}
	color := colorGreen
	if len(issues) > 0 || len(failed) > 0 {
		color = colorOrange
	}
	out := []map[string]any{card(event, t.title, color, strings.Join(summary, "\n"))}
	if len(issues) == 0 {
		return out
	}
	sort.SliceStable(issues, func(i, j int) bool {
		a, b := issues[i], issues[j]
		if a.critical != b.critical {
			return a.critical
		}
		if a.device != b.device {
			return a.device < b.device
		}
		return a.sensor < b.sensor
	})
	max := FiberPerCard * (MaxCards - 1)
	more := 0
	if len(issues) > max {
		more = len(issues) - max
		issues = issues[:max]
	}
	for off := 0; off < len(issues); off += FiberPerCard {
		chunk := issues[off:min(off+FiberPerCard, len(issues))]
		var lines []string
		section := -1
		red := false
		for _, it := range chunk {
			lvl := 1
			if it.critical {
				lvl = 0
				red = true
			}
			if lvl != section {
				section = lvl
				if it.critical {
					lines = append(lines, fmt.Sprintf(t.critical, FiberCriticalDBM))
				} else {
					lines = append(lines, fmt.Sprintf(t.warning, FiberCriticalDBM, FiberWarnDBM))
				}
			}
			lines = append(lines, fmt.Sprintf(t.item, it.device, it.sensor, it.dbm))
		}
		last := off+len(chunk) >= len(issues)
		switch {
		case last && more > 0:
			lines = append(lines, fmt.Sprintf(t.more, more))
		case last:
			lines = append(lines, t.end)
		default:
			lines = append(lines, t.next)
		}
		c := colorOrange
		if red {
			c = colorRed
		}
		out = append(out, card(event, fmt.Sprintf(t.details, off/FiberPerCard+1), c, strings.Join(lines, "\n")))
	}
	return out
}
