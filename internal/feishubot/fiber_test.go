package feishubot

import (
	"fmt"
	"strings"
	"testing"
)

func TestFiberCardsSummaryAndDetails(t *testing.T) {
	devs := []FiberDevice{
		{Name: "core", Address: "10.0.0.1", Ports: []FiberPort{
			{Sensor: "Te1/1/1 Rx", DBm: -3, OK: true, Port: PortUp},
			{Sensor: "Te1/1/2 Rx", DBm: -18.456, OK: true, Port: PortUp},
			{Sensor: "Te1/1/3 Rx", DBm: -27, OK: true, Port: PortUnknown},
			{Sensor: "Te1/1/4 Rx", DBm: -30, OK: true, Port: PortDown},
			{Sensor: "Te1/1/5 Rx", DBm: -40, OK: true, Port: PortUp},
			{Sensor: "Te1/1/6 Rx", OK: false},
		}},
		{Name: "edge", Address: "10.0.0.2", Failed: true, Reason: "timeout"},
		{Name: "new", Address: "10.0.0.3", Failed: true, Reason: "waiting"},
		{Name: "old", Address: "10.0.0.4", Failed: true},
	}
	cards := FiberCards(devs, "zh-CN", "SG")
	if len(cards) != 2 {
		t.Fatalf("%d cards", len(cards))
	}
	title, body := cardBody(cards[0])
	if title != "【SG】 光功率巡检" || cards[0]["header"].(map[string]any)["template"] != colorOrange {
		t.Fatalf("summary header: %q %v", title, cards[0]["header"])
	}
	for _, want := range []string{"**检查设备：** 4 台", "已检查光功率：** 3 项", "未接线/无入光：** 2 项", "发现异常：** 2 项", "发现 2 项低于 -15 dBm", "未读取成功：2 台（edge (10.0.0.2)：SNMP 无响应、old (10.0.0.4)：数据过期）", "等待首次读取：1 台（new (10.0.0.3)）"} {
		if !strings.Contains(body, want) {
			t.Errorf("summary misses %q:\n%s", want, body)
		}
	}
	title, body = cardBody(cards[1])
	if title != "【SG】 光功率异常明细 1" || cards[1]["header"].(map[string]any)["template"] != colorRed {
		t.Fatalf("detail header: %q", title)
	}
	crit, warn := strings.Index(body, "严重（< -25 dBm）"), strings.Index(body, "警告（-25 至 -15 dBm）")
	if crit < 0 || warn < crit || !strings.Contains(body, "Te1/1/3 Rx：`-27.00 dBm`") || !strings.Contains(body, "`-18.46 dBm`") || !strings.HasSuffix(body, "✅ 明细结束") {
		t.Fatalf("details:\n%s", body)
	}
}

func TestFiberCardsAllGoodAndPaging(t *testing.T) {
	good := FiberCards([]FiberDevice{{Name: "a", Ports: []FiberPort{{Sensor: "x", DBm: -5, OK: true, Port: PortUp}}}}, "en-US", "")
	if len(good) != 1 || good[0]["header"].(map[string]any)["template"] != colorGreen {
		t.Fatalf("good: %v", good)
	}
	if _, b := cardBody(good[0]); !strings.Contains(b, "nothing below -15 dBm") {
		t.Fatalf("good body: %s", b)
	}
	var ports []FiberPort
	for i := 0; i < FiberPerCard*(MaxCards-1)+5; i++ {
		ports = append(ports, FiberPort{Sensor: fmt.Sprintf("Gi1/0/%03d", i), DBm: -20, OK: true})
	}
	cards := FiberCards([]FiberDevice{{Name: "big", Ports: ports}}, "zh-CN", "")
	if len(cards) != MaxCards {
		t.Fatalf("%d cards", len(cards))
	}
	if _, b := cardBody(cards[1]); !strings.HasSuffix(b, "下页继续…") || cards[1]["header"].(map[string]any)["template"] != colorOrange {
		t.Fatalf("page 1: %s", b)
	}
	if _, b := cardBody(cards[MaxCards-1]); !strings.HasSuffix(b, "另有 5 项未展开。") {
		t.Fatalf("last page: %s", b)
	}
}
