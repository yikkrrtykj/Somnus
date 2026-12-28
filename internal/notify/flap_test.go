package notify

import (
	"strings"
	"testing"
	"time"
)

// A line that keeps dropping: two drops are told as usual, then one card, and
// one more once it has held. Every drop is in the history with its own times.
func TestFlappingLine(t *testing.T) {
	h := newHarness(t, false)
	h.ch.Rules.Classes = DefaultClasses()
	var cards []string
	h.svc.Transport = transportFunc(func(c map[string]any) error {
		card := c["card"].(map[string]any)
		cards = append(cards, card["header"].(map[string]any)["title"].(map[string]any)["content"].(string)+"\n"+
			card["elements"].([]any)[0].(map[string]any)["content"].(string))
		return nil
	})
	line := func(st Status) {
		h.sigs = []Signal{{Key: "infra:isp", Category: CategoryInfra, Class: ClassISP, Subject: "ISP-A", Status: st}}
	}
	line(StatusOK)
	at := h.ticks(t, t0, 5)
	drop := func(n int) {
		for range n {
			line(StatusProblem)
			at = h.ticks(t, at, 20)
			line(StatusOK)
			at = h.ticks(t, at, 40)
		}
	}
	titles := func() string {
		var out []string
		for _, c := range cards {
			out = append(out, strings.SplitN(c, "\n", 2)[0])
		}
		return strings.Join(out, "|")
	}
	drop(5)
	if got, want := titles(), "🔴 外网 ISP 告警|🟢 外网 ISP 恢复|🔴 外网 ISP 告警|🟢 外网 ISP 恢复|🔴 外网 ISP 反复断线"; got != want {
		t.Fatalf("cards while it drops:\n%s\nwant\n%s", got, want)
	}
	if !strings.Contains(cards[4], "已断线：3 次") || !strings.Contains(cards[4], "累计断线：50 秒") {
		t.Fatal(cards[4])
	}
	at = h.ticks(t, at, int(flapStable/time.Second))
	if len(cards) != 6 || !strings.HasPrefix(cards[5], "🟢 外网 ISP 恢复稳定") || !strings.Contains(cards[5], "已断线：5 次") || !strings.Contains(cards[5], "累计断线：1 分 40 秒") {
		t.Fatal(cards[5:])
	}
	if n := h.count(t, `SELECT count(*) FROM alert_events WHERE resolution='recovered'`); n != 5 {
		t.Fatalf("%d drops in the history", n)
	}
	// Half an hour later it is an ordinary outage again.
	at = at.Add(30 * time.Minute)
	h.ticks(t, at, 1)
	drop(1)
	if len(cards) != 8 || !strings.HasPrefix(cards[6], "🔴 外网 ISP 告警") || !strings.HasPrefix(cards[7], "🟢 外网 ISP 恢复\n") {
		t.Fatal(titles())
	}
	if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='pending'`); n != 0 {
		t.Fatalf("%d cards left over", n)
	}
}

func TestSiteCards(t *testing.T) {
	msg := func(kind, class string, d map[string]string) Message {
		d[DetailClass] = class
		return Message{Kind: kind, Subject: "Somnus", Since: t0, At: t0.Add(90 * time.Second), Detail: d}
	}
	for _, c := range []struct {
		m    Message
		want string
	}{
		{msg("firing", ClassMonitorDisk, map[string]string{DetailValue: "3.2", DetailTotal: "98.0"}), "剩余空间：3.2 GB，共 98.0 GB"},
		{msg("firing", ClassMonitorData, map[string]string{DetailStopped: StoppedProbe}), "原因：Ping 探测程序停止"},
		{msg("firing", ClassMonitorClock, map[string]string{DetailValue: "8760"}), "8760 小时"},
		{msg("firing", ClassISPQuality, map[string]string{DetailLoss: "30.0", DetailLatency: "12.0", DetailOver: DetailLoss, DetailThreshold: "5% / 50 ms"}), "丢包：**30.0%**\n📊 延迟：12.0 ms\n⚙️ 告警门槛：5% / 50 ms"},
		{msg("resolved", ClassISPQuality, map[string]string{DetailLoss: "0.0", DetailLatency: "12.0"}), "持续：1 分 30 秒"},
	} {
		for _, lang := range []string{"zh-CN", "en-US"} {
			c.m.Language = lang
			body := Card(c.m)["card"].(map[string]any)["elements"].([]any)[0].(map[string]any)["content"].(string)
			if lang == "zh-CN" && !strings.Contains(body, c.want) || strings.Contains(body, "%!") {
				t.Errorf("%s: %s", lang, body)
			}
		}
	}
}
