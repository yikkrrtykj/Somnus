package notify

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A line that keeps dropping: two drops are told as usual, then one card, and
// one more once it has held. Every drop is in the history with its own times.
func TestFlappingLine(t *testing.T) {
	t.Parallel()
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

// flapHarness has the timings and the summary cards of a real site.
func flapHarness(t *testing.T) *harness {
	h := newHarness(t, false)
	h.svc.BurstHold = BurstHold
	h.ch.Rules.Classes = DefaultClasses()
	return h
}

// quiet passes n seconds in which nothing is to change, five at a time.
func (h *harness) quiet(t *testing.T, from time.Time, n int) time.Time {
	at := from
	for ; at.Before(from.Add(time.Duration(n) * time.Second)); at = at.Add(5 * time.Second) {
		h.ticks(t, at, 1)
	}
	return at
}

func titlesOf(cards []string) string {
	var out []string
	for _, c := range cards {
		out = append(out, strings.SplitN(c, "\n", 2)[0])
	}
	return strings.Join(out, "|")
}

// Devices and APs that keep dropping are told as lines are, each in its own
// words. The first drops go out as fast as ever, and one that does not end
// is told again, once.
func TestFlappingDeviceAndAP(t *testing.T) {
	for _, c := range []struct {
		class              string
		wait               int // seconds until a drop is told
		fire, back         string
		flaps, stuck, held string
	}{
		{ClassDevice, 10, "🔴 设备离线告警", "🟢 设备上线恢复", "🔴 设备反复掉线", "🔴 设备仍未恢复", "🟢 设备恢复稳定"},
		{ClassAP, 30, "🔴 AP 掉线告警", "🟢 AP 上线恢复", "🔴 AP 反复掉线", "🔴 AP 仍未恢复", "🟢 AP 恢复稳定"},
	} {
		t.Run(c.class, func(t *testing.T) {
			t.Parallel()
			h := flapHarness(t)
			set := func(st Status) { h.sigs = []Signal{burstSig(c.class, "X-1", st)} }
			set(StatusOK)
			at := h.ticks(t, t0, 5)
			for i := range 4 {
				set(StatusProblem)
				at = h.ticks(t, at, c.wait)
				if got := h.rec.texts(); len(got) != 0 {
					t.Fatalf("drop %d told too early: %q", i+1, got)
				}
				at = h.ticks(t, at, 1)
				got, want := h.rec.texts(), []string{c.fire, c.fire, c.flaps, ""}[i]
				if titlesOf(got) != want {
					t.Fatalf("drop %d: %q, want %q", i+1, got, want)
				}
				if i == 2 && (!strings.Contains(got[0], "X-1 (10.0.0.9)") || !strings.Contains(got[0], "已掉线：3 次") || !strings.Contains(got[0], "2 分钟未恢复再提醒一次")) {
					t.Fatal(got[0])
				}
				at = h.ticks(t, at, 20)
				set(StatusOK)
				at = h.ticks(t, at, 40)
				want = []string{c.back, c.back, "", ""}[i]
				if got := h.rec.texts(); titlesOf(got) != want {
					t.Fatalf("after drop %d: %q, want %q", i+1, got, want)
				}
			}
			// The fifth does not end.
			set(StatusProblem)
			at = h.ticks(t, at, c.wait+int(flapStuck/time.Second))
			if got := h.rec.texts(); len(got) != 0 {
				t.Fatalf("reminded too early: %q", got)
			}
			// A restart in between changes nothing.
			h.svc = &Service{Store: h.svc.Store, Transport: h.rec, Scopes: h.svc.Scopes, Channel: h.svc.Channel, Signals: h.svc.Signals, BurstHold: BurstHold}
			at = h.ticks(t, at, 3)
			got := h.rec.texts()
			if titlesOf(got) != c.stuck || !strings.Contains(got[0], "已掉线：5 次") || !strings.Contains(got[0], "断线时间：2 分") {
				t.Fatalf("still down: %q", got)
			}
			at = h.quiet(t, at, 600)
			if got := h.rec.texts(); len(got) != 0 {
				t.Fatalf("reminded twice: %q", got)
			}
			set(StatusOK)
			at = h.quiet(t, h.ticks(t, at, 15), int(flapStable/time.Second)-20)
			if got := h.rec.texts(); len(got) != 0 {
				t.Fatalf("told before it held: %q", got)
			}
			h.ticks(t, at, 20)
			if got := h.rec.texts(); titlesOf(got) != c.held || !strings.Contains(got[0], "已掉线：5 次") {
				t.Fatalf("%q", got)
			}
			if n := h.count(t, `SELECT count(*) FROM alert_events WHERE resolution='recovered'`); n != 5 {
				t.Fatalf("%d drops in the history", n)
			}
			if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='pending'`); n != 0 {
				t.Fatalf("%d cards left over", n)
			}
		})
	}
}

// The third drop has a card of its own, but one that says it comes and goes:
// when it stays away the group hears of that too. The same goes for a line.
func TestLastDropOfARowIsToldAgain(t *testing.T) {
	t.Parallel()
	for class, want := range map[string]string{ClassDevice: "🔴 设备反复掉线|🔴 设备仍未恢复", ClassISP: "🔴 外网 ISP 反复断线|🔴 外网 ISP 仍未恢复"} {
		h := flapHarness(t)
		set := func(st Status) { h.sigs = []Signal{burstSig(class, "X-1", st)} }
		set(StatusOK)
		at := h.ticks(t, t0, 5)
		for range 2 {
			set(StatusProblem)
			at = h.ticks(t, at, 20)
			set(StatusOK)
			at = h.ticks(t, at, 40)
		}
		h.rec.texts()
		set(StatusProblem)
		at = h.ticks(t, at, 100)
		// Nobody knows how it is: that is not "still down".
		set(StatusUnknown)
		at = h.ticks(t, at, 60)
		if got := h.rec.texts(); titlesOf(got) != strings.Split(want, "|")[0] {
			t.Fatalf("%s: %q", class, got)
		}
		set(StatusProblem)
		h.ticks(t, at, 5)
		if got := h.rec.texts(); titlesOf(got) != strings.Split(want, "|")[1] {
			t.Fatalf("%s: %q", class, got)
		}
	}
}

// A mute keeps the reminder back until it ends.
func TestStillDownWaitsForTheMute(t *testing.T) {
	t.Parallel()
	h := flapHarness(t)
	set := func(st Status) { h.sigs = []Signal{burstSig(ClassDevice, "X-1", st)} }
	set(StatusOK)
	at := h.ticks(t, t0, 5)
	for range 2 {
		set(StatusProblem)
		at = h.ticks(t, at, 20)
		set(StatusOK)
		at = h.ticks(t, at, 40)
	}
	set(StatusProblem)
	at = h.ticks(t, at, 20)
	h.rec.texts()
	if _, err := h.svc.AddMute(t.Context(), "ws1", "admin", MuteRequest{Scope: MuteDevice, Value: "10.0.0.9", Minutes: 10}, at); err != nil {
		t.Fatal(err)
	}
	at = h.quiet(t, at, 590)
	if got := h.rec.texts(); len(got) != 0 {
		t.Fatalf("muted: %q", got)
	}
	h.ticks(t, at, 20)
	if got := h.rec.texts(); titlesOf(got) != "🔴 设备仍未恢复" {
		t.Fatalf("%q", got)
	}
}

// A trunk that keeps dropping takes eight devices with it every time: they
// share every card, and one device that drops on its own does not hold up
// or join the card of others.
func TestFlappingTogether(t *testing.T) {
	t.Parallel()
	h := flapHarness(t)
	set := func(st Status) {
		h.sigs = nil
		for i := range 8 {
			h.sigs = append(h.sigs, burstSig(ClassDevice, fmt.Sprintf("SW-%d", i), st))
		}
	}
	var all []string
	run := func(at time.Time, n int) time.Time {
		at = h.ticks(t, at, n)
		all = append(all, h.rec.texts()...)
		return at
	}
	set(StatusOK)
	at := run(t0, 5)
	for range 4 {
		set(StatusProblem)
		at = run(at, 30)
		set(StatusOK)
		at = run(at, 40)
	}
	if got, want := titlesOf(all), "🔴 8 个目标同时离线|🟢 8 个目标恢复|🔴 8 个目标同时离线|🟢 8 个目标恢复|🔴 8 个目标同时离线"; got != want {
		t.Fatalf("%s\nwant\n%s", got, want)
	}
	if !strings.Contains(all[4], "反复掉线：8 个") || strings.Contains(all[2], "反复掉线") {
		t.Fatal(all[4])
	}
	all = nil
	// The fifth stays: the eight do not begin in the same second.
	for i := range h.sigs {
		h.sigs[i].Status = StatusProblem
		if i%3 == 2 {
			at = run(at, 1)
		}
	}
	at = run(at, 150)
	if got := titlesOf(all); got != "🔴 8 个目标仍未恢复" {
		t.Fatal(got)
	}
	all = nil
	// Six others fail while the eight come back: a card of their own, at once.
	others := make([]Signal, 0, 6)
	for i := range 6 {
		others = append(others, burstSig(ClassDevice, fmt.Sprintf("NEW-%d", i), StatusOK))
	}
	h.sigs = append(h.sigs, others...)
	at = run(at, 2)
	for i := range h.sigs {
		h.sigs[i].Status = map[bool]Status{true: StatusOK, false: StatusProblem}[i < 8]
	}
	at = run(at, 20)
	if got := titlesOf(all); got != "🔴 6 个目标同时离线" {
		t.Fatal(got)
	}
	all = nil
	h.quiet(t, at, int(flapStable/time.Second))
	run(at.Add(flapStable), 1)
	if got := titlesOf(all); got != "🟢 8 个目标恢复稳定" {
		t.Fatal(got)
	}
}

// A device on its fourth drop is not told, and a room that fails in the same
// second still has its one card in time.
func TestFoldedDropDoesNotHoldUpOthers(t *testing.T) {
	t.Parallel()
	h := flapHarness(t)
	set := func(st, others Status) {
		h.sigs = []Signal{burstSig(ClassDevice, "X-1", st)}
		for i := range 6 {
			h.sigs = append(h.sigs, burstSig(ClassDevice, fmt.Sprintf("SW-%d", i), others))
		}
	}
	set(StatusOK, StatusOK)
	at := h.ticks(t, t0, 5)
	for range 3 {
		set(StatusProblem, StatusOK)
		at = h.ticks(t, at, 20)
		set(StatusOK, StatusOK)
		at = h.ticks(t, at, 40)
	}
	h.rec.texts()
	set(StatusProblem, StatusProblem)
	at = h.ticks(t, at, 16)
	if got := h.rec.texts(); titlesOf(got) != "🔴 6 个目标同时离线" || strings.Contains(got[0], "X-1") {
		t.Fatalf("%q", got)
	}
	set(StatusOK, StatusOK)
	h.ticks(t, at, 10)
	if got := h.rec.texts(); titlesOf(got) != "🟢 6 个目标恢复" {
		t.Fatalf("%q", got)
	}
}

// Why an AP was away is written to its alert when it is back; the row of
// drops it belongs to stays there. An outage too short to be told is no
// drop, but the AP has not held either.
func TestFlappingAPKeepsItsReason(t *testing.T) {
	t.Parallel()
	h := flapHarness(t)
	set := func(st Status, at time.Time) {
		s := burstSig(ClassAP, "AP-1", st)
		s.Detail = map[string]string{DetailAddress: "10.0.0.9", DetailDeviceID: "d", DetailMAC: "aa:bb:cc:00:11:22", "group": "ap", "reason": "icmp_failed"}
		s.Proven = st == StatusProblem
		s.Happened = []Happening{{At: at, Kind: "ap_restarted"}}
		h.sigs = []Signal{s, burstSig(ClassDevice, "other", StatusOK)}
	}
	set(StatusOK, t0)
	at := h.ticks(t, t0, 5)
	brief := func() {
		set(StatusProblem, at)
		at = h.ticks(t, at, 15)
		set(StatusOK, at.Add(-15*time.Second))
		at = h.ticks(t, at, 5)
	}
	for range 4 {
		brief()
	}
	for range 4 {
		began := at
		set(StatusProblem, began)
		at = h.ticks(t, at, 36)
		// Something else changes: the states are kept anew, with the details
		// of the signals, which know nothing of the row.
		h.sigs[1].Status = StatusProblem
		at = h.ticks(t, at, 4)
		set(StatusOK, began)
		at = h.ticks(t, at, 40)
	}
	if got, want := titlesOf(h.rec.texts()), "🔴 AP 掉线告警|🟢 AP 上线恢复|🔴 AP 掉线告警|🟢 AP 上线恢复|🔴 AP 反复掉线"; got != want {
		t.Fatalf("%s\nwant\n%s", got, want)
	}
	if n := h.count(t, `SELECT count(*) FROM alert_events WHERE json_extract(detail, '$.flaps')='4' AND json_extract(detail, '$.cause')='ap_restarted' AND json_extract(detail, '$.mac') IS NOT NULL`); n != 1 {
		t.Fatal("the fourth drop lost its place in the row, its reason or its MAC")
	}
	at = h.quiet(t, at, 120)
	brief()
	at = h.quiet(t, at, 240)
	if got := h.rec.texts(); len(got) != 0 {
		t.Fatalf("stable although it was away: %q", got)
	}
	h.ticks(t, at, 70)
	if got := h.rec.texts(); titlesOf(got) != "🟢 AP 恢复稳定" || !strings.Contains(got[0], "已掉线：4 次") || !strings.Contains(got[0], "原因：AP 重启") {
		t.Fatalf("%q", got)
	}
}

func TestFlapCardsInBothLanguages(t *testing.T) {
	for _, class := range []string{ClassISP, ClassDevice, ClassAP} {
		for _, lang := range []string{"zh-CN", "en-US"} {
			for _, m := range []Message{{Kind: "firing"}, {Kind: "firing", Still: true}, {Kind: "resolved"}} {
				m.Language, m.Subject, m.Since, m.At = lang, "X", t0, t0.Add(150*time.Second)
				m.Detail = flap{drops: 4, down: time.Minute}.detail(map[string]string{DetailClass: class, DetailDownstream: "3"})
				card := Card(m)["card"].(map[string]any)
				title := card["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
				body := card["elements"].([]any)[0].(map[string]any)["content"].(string)
				if title == "" || strings.Contains(body, "%!") || strings.HasSuffix(strings.SplitN(body, "\n⏰", 2)[0], "\n") || (m.Kind == "firing") != strings.Contains(body, "ℹ️") {
					t.Errorf("%s %s %v: %s\n%s", class, lang, m.Still, title, body)
				}
				t.Logf("%s\n%s\n", title, body)
			}
		}
	}
}

// An outage that is told on its own is told once, however long it lasts: a
// first drop, and a second. Only what the row of drops keeps back, and the
// card that begins it, is followed by "still down".
func TestSingleOutageIsNotToldAgain(t *testing.T) {
	t.Parallel()
	for _, class := range []string{ClassDevice, ClassAP, ClassISP} {
		h := flapHarness(t)
		set := func(st Status) { h.sigs = []Signal{burstSig(class, "X-1", st)} }
		set(StatusOK)
		at := h.ticks(t, t0, 5)
		for drop := range 2 {
			set(StatusProblem)
			at = h.quiet(t, h.ticks(t, at, 35), 240)
			if got := h.rec.texts(); len(got) != 1 || strings.Contains(got[0], "仍未恢复") || strings.Contains(got[0], "反复") {
				t.Fatalf("%s, drop %d: %q", class, drop+1, got)
			}
			set(StatusOK)
			at = h.ticks(t, at, 15)
			if got := h.rec.texts(); len(got) != 1 || strings.Contains(got[0], "稳定") {
				t.Fatalf("%s, recovery %d: %q", class, drop+1, got)
			}
		}
	}
}
