package notify

import (
	"strings"
	"testing"
	"time"
)

func cardBody(t *testing.T, m Message) (string, string, string) {
	t.Helper()
	c := Card(m)["card"].(map[string]any)
	h := c["header"].(map[string]any)
	title := h["title"].(map[string]any)["content"].(string)
	body := c["elements"].([]any)[0].(map[string]any)["content"].(string)
	return h["template"].(string), title, body
}

func TestNetworkCardsUseV1Wording(t *testing.T) {
	since := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	base := Message{Workspace: "ws", Category: CategoryNetwork, Subject: "SW-A", Since: since, At: since, Timezone: "UTC"}

	m := base
	m.Kind = "firing"
	m.Detail = map[string]string{DetailClass: ClassNetInterconnect, DetailAddress: "192.0.2.10", "port": "Gi1/0/7",
		"local_vlan": "10", "peer_device": "SW-B", "peer_port": "Gi1/0/9", "peer_vlan": "20"}
	tpl, title, body := cardBody(t, m)
	for _, want := range []string{"🖥 设备：SW-A (192.0.2.10)", "🔌 本地接口：Gi1/0/7 / VLAN 10", "🔁 对端：SW-B Gi1/0/9 / VLAN 20", "⏰ 时间：2026-12-18 10:00:00"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %q", want, body)
		}
	}
	if tpl != "orange" || title != "🟠 接入口疑似串线" {
		t.Fatalf("%s %s", tpl, title)
	}

	m.Kind = "resolved"
	m.At = since.Add(150 * time.Second)
	tpl, title, body = cardBody(t, m)
	if tpl != "green" || title != "🟢 接入口疑似串线恢复" || !strings.Contains(body, "🟢 状态：已恢复\n⏳ 恢复耗时：2 分 30 秒") {
		t.Fatalf("%s %s %q", tpl, title, body)
	}

	m = base
	m.Kind = "firing"
	m.Detail = map[string]string{DetailClass: ClassNetGatewayMAC, "mac": "00:11:22:33:44:55", "vlan": "10",
		"normal_port": "Gi1/0/48", "abnormal_port": "Gi1/0/3", "moves": "1", "window_seconds": "60"}
	_, title, body = cardBody(t, m)
	for _, want := range []string{"📋 原因：MAC flap（MAC地址漂移）", "✅ 正常上联：Gi1/0/48", "⚠️ 异常接口：Gi1/0/3", "🔁 60 秒移动次数：1 次", "🧭 判断：关键网关 MAC 在正常上联"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %q", want, body)
		}
	}
	if title != "🟠 网关 MAC 异常移动" {
		t.Fatal(title)
	}

	m.Detail = map[string]string{DetailClass: ClassNetErrDisable, "port": "Gi1/0/6", "reason": "link-flap"}
	_, title, body = cardBody(t, m)
	if title != "🟠 接口被保护关闭" || !strings.Contains(body, "🟠 状态：Err-disable") || !strings.Contains(body, "📋 原因：link-flap（链路频繁抖动）") {
		t.Fatalf("%s %q", title, body)
	}

	m.Language = "en-US"
	m.Detail = map[string]string{DetailClass: ClassNetBPDU, "port": "Gi1/0/5", "reason": "bpduguard"}
	_, title, body = cardBody(t, m)
	if title != "🟠 BPDU guard triggered" || !strings.Contains(body, "📋 Reason: bpduguard (BPDU guard)") {
		t.Fatalf("%s %q", title, body)
	}
}
