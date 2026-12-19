package feishubot

import (
	"fmt"
	"strings"
)

// Uplink audit states (topology.UplinkHealthy and friends).
const (
	UplinkHealthy  = "healthy"
	UplinkDegraded = "degraded"
	UplinkUnknown  = "unknown"
	// UplinkDetailMax is how many switches one detail card lists (V1: 50).
	UplinkDetailMax = 50
)

// Uplink is one switch whose upstream path runs over an aggregate.
type Uplink struct {
	Name, Address, Aggregate string
	Members, Active          []string
	State                    string
}

type uplinkTexts struct {
	title, checked, degraded, unknown, allOK, needCheck, unreadOnly, none, noTopo string
	detailTitle, detail, noMembers, noActive, more, end, sep                      string
	pendTitle, pend, pendEnd                                                      string
}

var uplinkZH = uplinkTexts{
	title: "上联冗余巡检", checked: "✅ **已检查上联 Port-Channel：** %d 台", degraded: "⚠️ **聚合成员不足：** %d 台",
	unknown: "ℹ️ **Port-Channel 成员不可读：** %d 台", allOK: "结果：已配置的 Port-Channel 均正常",
	needCheck: "结果：%d 台需要检查上联冗余", unreadOnly: "结果：%d 台已识别 Port-Channel，但成员关系不可读",
	none:        "当前拓扑未识别到上联 Port-Channel；普通单上联不属于异常。",
	noTopo:      "拓扑数据还没有就绪（拓扑未开启或还没算出来），暂时无法巡检上联。",
	detailTitle: "上联巡检异常明细", detail: "%s 成员：%s；当前在线：%s", noMembers: "未读取到成员", noActive: "无",
	more: "另有 %d 台未展开", end: "✅ 明细结束", sep: "、",
	pendTitle: "上联巡检待确认", pend: "已识别 %s，但成员或聚合状态暂时读不到。",
	pendEnd: "这些设备的上联冗余状态暂时无法确认，未计为单上联异常。",
}

var uplinkEN = uplinkTexts{
	title: "Uplink redundancy", checked: "✅ **Uplink port-channels checked:** %d", degraded: "⚠️ **Not enough members up:** %d",
	unknown: "ℹ️ **Members not readable:** %d", allOK: "Result: every configured port-channel is healthy",
	needCheck: "Result: %d switches need an uplink check", unreadOnly: "Result: %d switches have a port-channel whose members are not readable",
	none:        "No uplink port-channel found in the topology; a single uplink is not a fault.",
	noTopo:      "Topology data is not ready (topology off or not computed yet), so uplinks cannot be checked.",
	detailTitle: "Uplink details", detail: "%s members: %s; up: %s", noMembers: "no members read", noActive: "none",
	more: "%d more not shown", end: "✅ End of details", sep: ", ",
	pendTitle: "Uplinks to confirm", pend: "%s found, but its member or aggregate state could not be read.",
	pendEnd: "Their uplink redundancy cannot be confirmed yet and is not counted as a fault.",
}

// UplinkCards renders the uplink redundancy inspection (V1
// build_uplink_audit_cards). ready is false when no topology view exists.
func UplinkCards(rows []Uplink, ready bool, lang, event string) []map[string]any {
	t := uplinkZH
	if lang == "en-US" {
		t = uplinkEN
	}
	if !ready {
		return []map[string]any{card(event, t.title, colorOrange, t.noTopo)}
	}
	var issues, unknown []Uplink
	for _, r := range rows {
		switch r.State {
		case UplinkDegraded:
			issues = append(issues, r)
		case UplinkUnknown:
			unknown = append(unknown, r)
		}
	}
	result := t.allOK
	switch {
	case len(issues) > 0:
		result = fmt.Sprintf(t.needCheck, len(issues))
	case len(unknown) > 0:
		result = fmt.Sprintf(t.unreadOnly, len(unknown))
	}
	summary := []string{fmt.Sprintf(t.checked, len(rows)), fmt.Sprintf(t.degraded, len(issues)), fmt.Sprintf(t.unknown, len(unknown))}
	if len(rows) == 0 {
		summary = append(summary, t.none)
	} else {
		summary = append(summary, result)
	}
	color := colorOrange
	if len(rows) > 0 && len(issues) == 0 && len(unknown) == 0 {
		color = colorGreen
	}
	out := []map[string]any{card(event, t.title, color, strings.Join(summary, "\n"))}
	if len(issues) > 0 {
		var lines []string
		for _, r := range issues[:min(UplinkDetailMax, len(issues))] {
			members, active := strings.Join(r.Members, t.sep), strings.Join(r.Active, t.sep)
			if members == "" {
				members = t.noMembers
			}
			if active == "" {
				active = t.noActive
			}
			lines = append(lines, "• **"+location(r.Name, r.Address)+"**\n  "+fmt.Sprintf(t.detail, r.Aggregate, members, active))
		}
		if len(issues) > UplinkDetailMax {
			lines = append(lines, fmt.Sprintf(t.more, len(issues)-UplinkDetailMax))
		}
		lines = append(lines, t.end)
		out = append(out, card(event, t.detailTitle, colorOrange, strings.Join(lines, "\n")))
	}
	if len(unknown) > 0 {
		var lines []string
		for _, r := range unknown[:min(UplinkDetailMax, len(unknown))] {
			lines = append(lines, "• **"+location(r.Name, r.Address)+"**\n  "+fmt.Sprintf(t.pend, r.Aggregate))
		}
		if len(unknown) > UplinkDetailMax {
			lines = append(lines, fmt.Sprintf(t.more, len(unknown)-UplinkDetailMax))
		}
		lines = append(lines, t.pendEnd)
		out = append(out, card(event, t.pendTitle, colorBlue, strings.Join(lines, "\n")))
	}
	return out
}
