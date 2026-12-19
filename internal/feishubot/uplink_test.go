package feishubot

import (
	"strings"
	"testing"
)

func TestUplinkCards(t *testing.T) {
	rows := []Uplink{
		{Name: "a", Address: "10.0.0.2", Aggregate: "Po1", Members: []string{"Te1/1/1", "Te2/1/1"}, Active: []string{"Te1/1/1", "Te2/1/1"}, State: UplinkHealthy},
		{Name: "b", Address: "10.0.0.3", Aggregate: "Po1", Members: []string{"Te1/1/1", "Te2/1/1"}, Active: []string{"Te1/1/1"}, State: UplinkDegraded},
		{Name: "d", Aggregate: "Po2", State: UplinkUnknown},
	}
	cards := UplinkCards(rows, true, "zh-CN", "SG")
	if len(cards) != 3 {
		t.Fatalf("%d cards", len(cards))
	}
	title, body := cardBody(cards[0])
	if title != "【SG】 上联冗余巡检" || cards[0]["header"].(map[string]any)["template"] != colorOrange {
		t.Fatalf("summary: %q", title)
	}
	for _, want := range []string{"已检查上联 Port-Channel：** 3 台", "聚合成员不足：** 1 台", "成员不可读：** 1 台", "结果：1 台需要检查上联冗余"} {
		if !strings.Contains(body, want) {
			t.Errorf("summary misses %q:\n%s", want, body)
		}
	}
	title, body = cardBody(cards[1])
	if title != "【SG】 上联巡检异常明细" || !strings.Contains(body, "**b (10.0.0.3)**\n  Po1 成员：Te1/1/1、Te2/1/1；当前在线：Te1/1/1") {
		t.Fatalf("details %q:\n%s", title, body)
	}
	title, body = cardBody(cards[2])
	if title != "【SG】 上联巡检待确认" || cards[2]["header"].(map[string]any)["template"] != colorBlue || !strings.Contains(body, "已识别 Po2") {
		t.Fatalf("pending %q:\n%s", title, body)
	}
}

func TestUplinkCardsEmptyAndNotReady(t *testing.T) {
	ok := UplinkCards([]Uplink{{Name: "a", Aggregate: "Po1", State: UplinkHealthy}}, true, "zh-CN", "")
	if len(ok) != 1 || ok[0]["header"].(map[string]any)["template"] != colorGreen {
		t.Fatalf("all ok: %v", ok)
	}
	if _, b := cardBody(UplinkCards(nil, true, "zh-CN", "")[0]); !strings.Contains(b, "普通单上联不属于异常") {
		t.Fatalf("empty: %s", b)
	}
	if _, b := cardBody(UplinkCards(nil, false, "en-US", "")[0]); !strings.Contains(b, "Topology data is not ready") {
		t.Fatalf("not ready: %s", b)
	}
}
