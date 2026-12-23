package notify

import (
	"fmt"
	"strings"
)

// netCardText is V1's network syslog card wording
// (alertmanager-feishu-bridge.py build_network_syslog_card,
// network_syslog.py titles and hints, feishu_bridge/alert_reason.py).
type netClassText struct{ firing, resolved string }

var netClasses = map[string]map[string]netClassText{
	"zh-CN": {
		ClassNetInterconnect: {"🟠 接入口疑似串线", "🟢 接入口疑似串线恢复"},
		ClassNetMACFlap:      {"🟠 普通 MAC 频繁漂移", "🟢 MAC 漂移恢复"},
		ClassNetGatewayMAC:   {"🟠 网关 MAC 异常移动", "🟢 网关 MAC 恢复正常"},
		ClassNetErrDisable:   {"🟠 接口被保护关闭", "🟢 接口保护恢复"},
		ClassNetBPDU:         {"🟠 BPDU 保护触发", "🟢 BPDU 保护恢复"},
		ClassNetLoopback:     {"🟠 端口检测到回环", "🟢 端口回环恢复"},
		ClassNetStorm:        {"🟠 广播/组播风暴", "🟢 广播/组播风暴恢复"},
		ClassNetDuplicateIP:  {"🟠 IP 地址冲突", "🟢 IP 地址冲突已停止"},
		ClassNetPower:        {"🟠 交换机电源异常", "🟢 交换机电源恢复"},
		ClassNetFan:          {"🟠 交换机风扇异常", "🟢 交换机风扇恢复"},
		ClassNetStack:        {"🟠 交换机堆叠异常", "🟢 交换机堆叠恢复"},
		ClassNetLAG:          {"🟠 链路聚合告警", "🟢 链路聚合恢复"},
	},
	"en-US": {
		ClassNetInterconnect: {"🟠 Access ports likely cross-patched", "🟢 Access port cross-patch cleared"},
		ClassNetMACFlap:      {"🟠 MAC address flapping", "🟢 MAC flapping stopped"},
		ClassNetGatewayMAC:   {"🟠 Gateway MAC moved unexpectedly", "🟢 Gateway MAC back to normal"},
		ClassNetErrDisable:   {"🟠 Port shut down by protection", "🟢 Port protection cleared"},
		ClassNetBPDU:         {"🟠 BPDU guard triggered", "🟢 BPDU guard cleared"},
		ClassNetLoopback:     {"🟠 Loopback detected on port", "🟢 Port loopback cleared"},
		ClassNetStorm:        {"🟠 Broadcast / multicast storm", "🟢 Broadcast / multicast storm cleared"},
		ClassNetDuplicateIP:  {"🟠 IP address conflict", "🟢 IP address conflict stopped"},
		ClassNetPower:        {"🟠 Switch power supply problem", "🟢 Switch power supply back to normal"},
		ClassNetFan:          {"🟠 Switch fan problem", "🟢 Switch fan back to normal"},
		ClassNetStack:        {"🟠 Switch stack problem", "🟢 Switch stack back to normal"},
		ClassNetLAG:          {"🟠 Port-channel problem", "🟢 Port-channel back to normal"},
	},
}

var netText = map[string]map[string]string{
	"zh-CN": {
		"device": "🖥 设备", "port": "🔌 接口", "local": "🔌 本地接口", "peer": "🔁 对端", "reason": "📋 原因",
		"mac": "🔗 MAC", "vlan": "🏷 VLAN", "normal": "✅ 正常上联", "unusual": "⚠️ 异常接口", "ports": "🔌 涉及接口",
		"moves": "🔁 %s 秒移动次数：%s 次", "hint": "🧭 判断", "errdisable": "🟠 状态：Err-disable",
		"recovered": "🟢 状态：已恢复", "took": "⏳ 恢复耗时", "unparsed": "未解析到", "unknown": "未知",
		"flap_reason":  "MAC flap（MAC地址漂移）",
		"flap_table":   "MAC flap（MAC地址漂移，交换机 MAC 表连续几次读到端口在变）",
		"hint_jump":    "关键网关 MAC 在正常上联和其他接口之间移动，可能存在二层环路、错误跳线或网关双主。",
		"hint_gateway": "关键网关 MAC 在统计窗口内频繁移动；若两端都是正常 HA 上联，先核对主备切换，否则检查二层环路、错误跳线或网关双主。",
		"hint_mac":     "同一个 MAC 在两个接口之间频繁学习，常见于二层环路、无线桥接、AP Mesh/第二网口或错误跳线。",
		"link-flap":    "链路频繁抖动", "bpduguard": "BPDU保护触发", "bpdu-guard": "BPDU保护触发",
		"loopback": "检测到二层环路", "loop-back": "检测到二层环路",
		"lag_ports": "🔌 异常接口", "lag_self": "%s（聚合口）", "lag_peer": "🔗 对端交换机", "lag_unknown": "未确认",
		"lag_down": "🔴 状态：聚合口整组断开", "lag_protocol": "🔴 状态：聚合口断开，但网线都是通的，多半是两边聚合配置不一致",
		"lag_degraded": "🟠 状态：少了备用线路，只剩 %s 在用",
		"ip":           "🌐 冲突的 IP", "other_mac": "🔗 另一台设备的 MAC", "part": "🔧 部件", "log": "📋 交换机日志",
		"member": "堆叠第 %s 台", "power": "电源", "fan": "风扇", "stack_port": "堆叠口",
		"hint_dup":        "有另一台设备用了这台交换机的 IP（常常就是网关地址），同网段的电脑可能时断时续。按这个 MAC 找到它，改掉它的 IP。",
		"hint_power":      "如果这台交换机有两个电源，现在可能只剩一个在供电。检查电源线、插座和电源模块。",
		"hint_fan":        "风扇停转后交换机可能过热。检查风扇模块和出风口。",
		"hint_member":     "这一台已经离开堆叠，接在它上面的设备会断网。检查它的电源和堆叠线。",
		"hint_stack_port": "堆叠线断了一边，堆叠还能工作，但少了备用路径，再断一根就会分裂。检查这个口的堆叠线。",
	},
	"en-US": {
		"device": "🖥 Device", "port": "🔌 Port", "local": "🔌 Local port", "peer": "🔁 Peer", "reason": "📋 Reason",
		"mac": "🔗 MAC", "vlan": "🏷 VLAN", "normal": "✅ Normal uplink", "unusual": "⚠️ Unexpected port", "ports": "🔌 Ports",
		"moves": "🔁 Moves in %s s: %s", "hint": "🧭 Assessment", "errdisable": "🟠 Status: err-disabled",
		"recovered": "🟢 Status: recovered", "took": "⏳ Recovered after", "unparsed": "not parsed", "unknown": "unknown",
		"flap_reason":  "MAC flap",
		"flap_table":   "MAC flap (the switch's MAC table showed the port changing read after read)",
		"hint_jump":    "A critical gateway MAC moved between its normal uplink and another port: likely a layer 2 loop, a wrong patch or a dual-active gateway.",
		"hint_gateway": "A critical gateway MAC moved often within the window; if both ends are normal HA uplinks, check the failover, otherwise a layer 2 loop, a wrong patch or a dual-active gateway.",
		"hint_mac":     "The same MAC is learned on two ports in turn, usually a layer 2 loop, a wireless bridge, an AP mesh / second port or a wrong patch.",
		"link-flap":    "link flapping", "bpduguard": "BPDU guard", "bpdu-guard": "BPDU guard",
		"loopback": "layer 2 loop", "loop-back": "layer 2 loop",
		"lag_ports": "🔌 Failed port", "lag_self": "%s (port-channel)", "lag_peer": "🔗 Peer switch", "lag_unknown": "not confirmed",
		"lag_down": "🔴 Status: the whole port-channel is down", "lag_protocol": "🔴 Status: the port-channel is down although its links are up; the two sides are probably configured differently",
		"lag_degraded": "🟠 Status: no spare link left, only %s in use",
		"ip":           "🌐 Address in conflict", "other_mac": "🔗 MAC of the other device", "part": "🔧 Part", "log": "📋 Switch log",
		"member": "stack member %s", "power": "power supply", "fan": "fan", "stack_port": "stack port",
		"hint_dup":        "Another device uses this switch's address (often the gateway), so computers on that network may drop in and out. Find the device by this MAC and change its address.",
		"hint_power":      "If this switch has two supplies, only one may be left. Check the power cord, the socket and the supply.",
		"hint_fan":        "The switch may overheat with a stopped fan. Check the fan module and the air outlet.",
		"hint_member":     "This switch left the stack, so everything plugged into it is offline. Check its power and its stack cables.",
		"hint_stack_port": "One side of the stack ring is open. The stack still works, but without its spare path: another break splits it. Check the stack cable on this port.",
	},
}

// errDisableReason keeps the switch's raw reason and adds V1's hint.
func errDisableReason(raw, lang string) string {
	t := netText[lang]
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return t["unknown"]
	}
	n := strings.Join(strings.FieldsFunc(strings.ToLower(raw), func(r rune) bool { return r == ' ' || r == '_' || r == '\t' }), "-")
	switch n {
	case "link-flap", "bpduguard", "bpdu-guard", "loopback", "loop-back":
		if lang == "zh-CN" {
			return raw + "（" + t[n] + "）"
		}
		return raw + " (" + t[n] + ")"
	}
	return raw
}

// netCard renders a network event card's title and lines (without the
// common time and mention lines). ok is false for other classes.
func netCard(m Message, lang, colon string, duration string) (title string, lines []string, ok bool) {
	class := m.Detail[DetailClass]
	ct, ok := netClasses[lang][class]
	if !ok {
		return "", nil, false
	}
	t := netText[lang]
	d := func(k string) string { return escape(m.Detail[k]) }
	line := func(label, v string) { lines = append(lines, label+colon+v) }
	firing := m.Kind == "firing"
	if firing {
		title = ct.firing
	} else {
		title = ct.resolved
	}
	dev := escape(m.Subject)
	if a := m.Detail[DetailAddress]; a != "" && a != m.Subject {
		dev += " (" + escape(a) + ")"
	}
	line(t["device"], dev)
	port := d("port")
	switch class {
	case ClassNetInterconnect:
		line(t["local"], port+" / VLAN "+d("local_vlan"))
		line(t["peer"], strings.TrimSpace(d("peer_device")+" "+d("peer_port"))+" / VLAN "+d("peer_vlan"))
	case ClassNetMACFlap, ClassNetGatewayMAC:
		if m.Detail["source"] == "mac_table" {
			line(t["reason"], t["flap_table"])
		} else {
			line(t["reason"], t["flap_reason"])
		}
		line(t["mac"], d("mac"))
		line(t["vlan"], d("vlan"))
		if n, u := d("normal_port"), d("abnormal_port"); n != "" && u != "" {
			line(t["normal"], n)
			line(t["unusual"], u)
		} else {
			line(t["ports"], d("port_a")+" ↔ "+d("port_b"))
		}
		if mv := d("moves"); mv != "" {
			lines = append(lines, fmt.Sprintf(t["moves"], d("window_seconds"), mv))
		}
		hint := t["hint_mac"]
		switch {
		case class == ClassNetGatewayMAC && d("normal_port") != "":
			hint = t["hint_jump"]
		case class == ClassNetGatewayMAC:
			hint = t["hint_gateway"]
		}
		line(t["hint"], hint)
	case ClassNetErrDisable:
		if port == "" {
			port = t["unknown"]
		}
		line(t["port"], port)
		if firing {
			lines = append(lines, t["errdisable"])
		}
		line(t["reason"], escape(errDisableReason(m.Detail["reason"], lang)))
	case ClassNetBPDU:
		if port == "" {
			port = t["unparsed"]
		}
		line(t["port"], port)
		if r := m.Detail["reason"]; r != "" {
			line(t["reason"], escape(errDisableReason(r, lang)))
		}
	case ClassNetDuplicateIP:
		line(t["ip"], d("ip")+" / "+port)
		line(t["other_mac"], d("mac"))
		if firing {
			line(t["hint"], t["hint_dup"])
		}
	case ClassNetLAG:
		ports := d("down_ports")
		if ports == "" {
			ports = fmt.Sprintf(t["lag_self"], port)
		} else {
			ports += " / " + port
		}
		line(t["lag_ports"], ports)
		peer := d("peer_device")
		if peer == "" {
			peer = t["lag_unknown"]
		}
		line(t["lag_peer"], peer)
		if firing {
			switch {
			case m.Detail["aggregate"] == "down" && m.Detail["down_ports"] == "":
				lines = append(lines, t["lag_protocol"])
			case m.Detail["aggregate"] == "down" || d("up_ports") == "":
				lines = append(lines, t["lag_down"])
			default:
				lines = append(lines, fmt.Sprintf(t["lag_degraded"], d("up_ports")))
			}
		}
	case ClassNetPower, ClassNetFan, ClassNetStack:
		part, hint := t["power"], t["hint_power"]
		switch {
		case class == ClassNetFan:
			part, hint = t["fan"], t["hint_fan"]
		case class == ClassNetStack && d("slot") != "":
			part, hint = t["stack_port"], t["hint_stack_port"]
		case class == ClassNetStack:
			part, hint = "", t["hint_member"]
		}
		if s := d("slot"); s != "" {
			part += " " + s
		}
		if mb := d("member"); mb != "" {
			part = strings.TrimSpace(fmt.Sprintf(t["member"], mb) + " " + part)
		}
		line(t["part"], part)
		if firing {
			if r := d("reason"); r != "" {
				line(t["log"], r)
			}
			line(t["hint"], hint)
		}
	default:
		if port == "" {
			port = t["unparsed"]
		}
		line(t["port"], port)
	}
	if !firing {
		lines = append(lines, t["recovered"])
		line(t["took"], duration)
	}
	return title, lines, true
}
