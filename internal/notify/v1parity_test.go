package notify

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func v1Rules() Rules {
	return Rules{Sustain: DefaultSustain, Recover: DefaultRecover, Withdraw: DefaultWithdraw, Classes: DefaultClasses(),
		Enabled: map[string]bool{CategoryInfra: true, CategoryAPICMP: true, CategoryResource: true, CategoryISPBandwidth: true, CategoryWANData: true}}
}

func classSig(key, cat, class string, st Status) Signal {
	return Signal{Key: key, Category: cat, Class: class, Subject: key, Status: st}
}

// V1 timing: a device alerts after 10 s offline and recovers at once; an
// ISP needs 10 s stable before its recovery; a stored event carries its
// class for the card.
func TestStepV1ClassTiming(t *testing.T) {
	r := v1Rules()
	st, tr, at := run(nil, classSig("core", CategoryInfra, ClassDevice, StatusProblem), t0, 11, r)
	if kinds(tr) != "firing" || tr[0].State.Detail["class"] != ClassDevice {
		t.Fatalf("device must fire after 10 s with its class: %q %+v", kinds(tr), tr)
	}
	_, tr, _ = run(st, classSig("core", CategoryInfra, ClassDevice, StatusOK), at, 1, r)
	if kinds(tr) != "resolved" {
		t.Fatalf("device recovery is immediate in V1, got %q", kinds(tr))
	}
	st, _, at = run(nil, classSig("isp", CategoryInfra, ClassISP, StatusProblem), t0, 11, r)
	st, tr, at = run(st, classSig("isp", CategoryInfra, ClassISP, StatusOK), at, 10, r)
	if len(tr) != 0 {
		t.Fatalf("ISP recovered before 10 s stable: %q", kinds(tr))
	}
	_, tr, _ = run(st, classSig("isp", CategoryInfra, ClassISP, StatusOK), at, 1, r)
	if kinds(tr) != "resolved" {
		t.Fatalf("ISP must recover after 10 s stable, got %q", kinds(tr))
	}
	// CPU: 300 s sustain.
	_, tr, _ = run(nil, classSig("cpu:sw", CategoryResource, ClassCPU, StatusProblem), t0, 300, r)
	if len(tr) != 0 {
		t.Fatalf("CPU fired before 300 s: %q", kinds(tr))
	}
}

// V1 DEVICE_DOWN_REQUIRE_SEEN_UP: a device never seen up does not alert;
// once seen up it does; an open alert (after a restart) is never gated.
func TestGateSeen(t *testing.T) {
	r := v1Rules()
	seen := map[string]bool{}
	down := []Signal{classSig("sw", CategoryInfra, ClassDevice, StatusProblem), classSig("bw", CategoryISPBandwidth, ClassISPBandwidth, StatusProblem)}
	g := GateSeen(nil, down, r, seen)
	if g[0].Status != StatusUnknown || g[1].Status != StatusProblem || down[0].Status != StatusProblem {
		t.Fatalf("gate: %+v (input must not change, bandwidth has no gate)", g)
	}
	GateSeen(nil, []Signal{classSig("sw", CategoryInfra, ClassDevice, StatusOK)}, r, seen)
	if g = GateSeen(nil, down, r, seen); g[0].Status != StatusProblem {
		t.Fatalf("seen device must alert: %+v", g[0])
	}
	open := map[string]State{"x": {Key: "x", Phase: PhaseFiring}}
	if g = GateSeen(open, []Signal{classSig("x", CategoryInfra, ClassDevice, StatusProblem)}, r, map[string]bool{}); g[0].Status != StatusProblem {
		t.Fatal("an open alert was gated")
	}
}

// V1 root cause: a suppressed problem never fires; when the upstream
// recovers while it is still down it fires with its own start. Unlike V1,
// which fired at once for devices still booting, it waits UpstreamGrace.
func TestStepSuppressedStaysPending(t *testing.T) {
	r := v1Rules()
	s := classSig("acc", CategoryInfra, ClassDevice, StatusProblem)
	s.Suppressed = true
	st, tr, at := run(nil, s, t0, 120, r)
	if len(tr) != 0 || st["acc"].Phase != PhasePending {
		t.Fatalf("suppressed problem fired: %q %+v", kinds(tr), st["acc"])
	}
	s.Suppressed = false
	st, tr, at = run(st, s, at, int(UpstreamGrace/2/time.Second)-1, r)
	if len(tr) != 0 {
		t.Fatalf("fired while devices below may still boot: %q", kinds(tr))
	}
	_, tr, _ = run(st, s, at, int(UpstreamGrace/time.Second), r)
	if kinds(tr) != "firing" || !tr[0].State.ProblemSince.Equal(t0) {
		t.Fatalf("want firing with the original start: %q %+v", kinds(tr), tr)
	}
}

// V1 resource hysteresis: between the recover and the alert threshold an
// open alert stays open (recovery clock restarts) and nothing new starts.
func TestStepHold(t *testing.T) {
	r := v1Rules()
	h := classSig("mem", CategoryResource, ClassMemory, StatusHold)
	if st, _, _ := run(nil, h, t0, 700, r); len(st) != 0 {
		t.Fatal("hold started an alert")
	}
	st, tr, at := run(nil, classSig("mem", CategoryResource, ClassMemory, StatusProblem), t0, 601, r)
	if kinds(tr) != "firing" {
		t.Fatalf("memory must fire after 600 s: %q", kinds(tr))
	}
	st, _, at = run(st, classSig("mem", CategoryResource, ClassMemory, StatusOK), at, 100, r)
	st, tr, at = run(st, h, at, 600, r)
	if len(tr) != 0 || st["mem"].Phase != PhaseFiring {
		t.Fatalf("hold must keep the alert open: %q %v", kinds(tr), st["mem"].Phase)
	}
	_, tr, _ = run(st, classSig("mem", CategoryResource, ClassMemory, StatusOK), at, 121, r)
	if kinds(tr) != "resolved" {
		t.Fatalf("want resolved after 120 s below the recover threshold: %q", kinds(tr))
	}
}

func TestCardV1Shapes(t *testing.T) {
	card := func(m Message) string {
		raw, _ := json.Marshal(Card(m))
		return string(raw)
	}
	at := t0.Add(13 * time.Second)
	down := card(Message{Kind: "firing", EventName: "总决赛", Category: CategoryInfra, Subject: "core-1", Since: t0, At: at, Timezone: "Asia/Tbilisi",
		Detail: map[string]string{"class": ClassDevice, "address": "10.0.0.1", "downstream": "3"}})
	for _, w := range []string{`【总决赛】🔴 设备离线告警`, `🖥 设备：core-1 (10.0.0.1)`, `🔴 状态：DOWN`, `⏳ 断线时间：13 秒`,
		`📉 下游 3 台设备同时不可达`, `⏰ 时间：2026-12-08 14:00:13`, `"red"`} {
		if !strings.Contains(down, w) {
			t.Fatalf("device card lacks %q: %s", w, down)
		}
	}
	cpu := card(Message{Kind: "firing", Category: CategoryResource, Subject: "sw1", Since: t0, At: at, Timezone: "UTC",
		Detail: map[string]string{"class": ClassCPU, "value": "82.5", "threshold": "70"}})
	for _, w := range []string{`🟠 交换机 CPU 高占用`, `🟠 状态：超过阈值`, `📊 当前 CPU：**82.5%**`, `⚙️ 告警阈值：70%`, `5 分钟平均值`, `"orange"`} {
		if !strings.Contains(cpu, w) {
			t.Fatalf("cpu card lacks %q: %s", w, cpu)
		}
	}
	bw := card(Message{Kind: "resolved", Category: CategoryISPBandwidth, Subject: "电信", Since: t0, At: t0.Add(2 * time.Hour), Timezone: "UTC",
		Detail: map[string]string{"class": ClassISPBandwidth, "direction": "in", "value": "40.0", "rate": "40.0 Mbps", "threshold": "90"}})
	for _, w := range []string{`🟢 外网 ISP 带宽恢复`, `📶 方向：下载`, `🟢 状态：已恢复`, `📈 当前：40.0 Mbps`, `⏳ 恢复耗时：2 小时 0 分`} {
		if !strings.Contains(bw, w) {
			t.Fatalf("bandwidth card lacks %q: %s", w, bw)
		}
	}
	over := card(Message{Kind: "firing", Category: CategoryISPBandwidth, Subject: "电信", Since: t0, At: at, Timezone: "UTC",
		Detail: map[string]string{"class": ClassISPBandwidth, "direction": "in", "value": "131.2", "rate": "131.2 Mbps", "threshold": "90"}})
	for _, w := range []string{`🟠 外网 ISP 带宽超限`, `🟠 状态：带宽超限`, `📈 当前：131.2 Mbps`, `⏳ 持续时间：13 秒`, `"orange"`} {
		if !strings.Contains(over, w) {
			t.Fatalf("bandwidth card lacks %q: %s", w, over)
		}
	}
	for _, c := range []struct {
		kind string
		want []string
	}{{"firing", []string{`🔴 AP 控制器连接失败`, `📡 控制器：192.0.2.5`, `🔴 状态：DOWN`, `⏳ 断线时间：2 分 0 秒`, `ℹ️ 不影响 AP 工作，AP 掉线另行告警。`}},
		{"resolved", []string{`🟢 AP 控制器连接恢复`, `📡 控制器：192.0.2.5`, `🟢 状态：UP`, `⏳ 恢复耗时：2 分 0 秒`}}} {
		got := card(Message{Kind: c.kind, Category: CategoryAPController, Subject: "192.0.2.5", Since: t0, At: t0.Add(2 * time.Minute), Detail: map[string]string{"class": ClassAPController}})
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Fatalf("controller card lacks %q: %s", w, got)
			}
		}
	}
	if strings.Contains(over+bw, "%") || strings.Contains(over, "阈值") {
		t.Fatalf("the bandwidth card shows a percentage or the limit: %s", over)
	}
	if strings.Contains(bw, "告警阈值") || strings.Contains(card(Message{Kind: "resolved", Category: CategoryInfra, Subject: "x", Since: t0, At: at,
		Detail: map[string]string{"downstream": "2"}}), "下游") {
		t.Fatalf("a recovery card shows firing-only lines: %s", bw)
	}
}

// #221：新增的资源类告警经过真实 SQLite 存储触发和恢复（旧的 category CHECK
// 会让整个事务回滚），恢复卡片里的“当前 CPU”是恢复时的采样值，不是异常期间的旧值。
func TestServiceResourceAlertStoresAndRecoversWithLatestValue(t *testing.T) {
	h := newHarness(t, false)
	h.ch.Rules.Enabled[CategoryResource] = true
	h.ch.Rules.Classes = DefaultClasses()
	cpu := func(st Status, v string) []Signal {
		return []Signal{{Key: CategoryResource + ":cpu:sw1", Category: CategoryResource, Class: ClassCPU, Subject: "sw1", Status: st,
			Detail: map[string]string{DetailValue: v, DetailThreshold: "70"}}}
	}
	h.sigs = cpu(StatusProblem, "82.5")
	at := h.ticks(t, t0, 301)
	if len(h.rec.posts) != 1 || h.count(t, `SELECT count(*) FROM alert_events WHERE category='device_resource' AND resolved_at IS NULL`) != 1 {
		t.Fatalf("cpu alert not stored and fired once: %d posts", len(h.rec.posts))
	}
	h.sigs = cpu(StatusOK, "50.0")
	h.ticks(t, at, 121)
	if len(h.rec.posts) != 2 || h.count(t, `SELECT count(*) FROM alert_events WHERE resolution='recovered'`) != 1 {
		t.Fatalf("cpu alert not recovered once: %d posts", len(h.rec.posts))
	}
	raw, _ := json.Marshal(h.rec.posts[1])
	if s := string(raw); !strings.Contains(s, "50.0%") || strings.Contains(s, "82.5") {
		t.Fatalf("recovery card must show the recovery value: %s", s)
	}
}

// A signal with nothing to watch starts no alert and ends an open one
// without a recovery card.
func TestVoidEndsAnAlertQuietly(t *testing.T) {
	rules := Rules{Classes: DefaultClasses(), Withdraw: DefaultWithdraw, Enabled: map[string]bool{CategoryNetwork: true}}
	sig := func(st Status) []Signal {
		return []Signal{{Key: "network:lag:po", Category: CategoryNetwork, Class: ClassNetLAG, Status: st}}
	}
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	if st, tr := Step(nil, sig(StatusVoid), rules, at); len(st) != 0 || len(tr) != 0 {
		t.Fatalf("%+v %+v", st, tr)
	}
	st, _ := Step(nil, sig(StatusProblem), rules, at)
	st, tr := Step(st, sig(StatusProblem), rules, at.Add(6*time.Second))
	if len(tr) != 1 || tr[0].Kind != TransitionFiring {
		t.Fatalf("%+v", tr)
	}
	if st, tr = Step(st, sig(StatusVoid), rules, at.Add(8*time.Second)); len(st) != 0 || len(tr) != 1 || tr[0].Kind != TransitionWithdrawn {
		t.Fatalf("%+v %+v", st, tr)
	}
}
