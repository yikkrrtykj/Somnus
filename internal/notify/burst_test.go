package notify

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func burstSig(class, name string, st Status) Signal {
	cat := map[string]string{ClassDevice: CategoryInfra, ClassAP: CategoryAPICMP, ClassPlayer: CategoryPlayerPing, ClassISP: CategoryInfra}[class]
	return Signal{Key: cat + ":" + name, Category: cat, Class: class, Subject: name, Status: st, Detail: map[string]string{DetailAddress: "10.0.0.9"}}
}

func (r *recorder) texts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, p := range r.posts {
		card := p["card"].(map[string]any)
		out = append(out, card["header"].(map[string]any)["title"].(map[string]any)["content"].(string)+"\n"+
			card["elements"].([]any)[0].(map[string]any)["content"].(string))
	}
	r.posts = nil
	return out
}

func burstHarness(t *testing.T) *harness {
	h := newHarness(t, false)
	h.svc.BurstHold = BurstHold
	h.ch.Rules.Classes = map[string]ClassRule{ClassDevice: {}, ClassAP: {}, ClassPlayer: {}, ClassISP: {}}
	h.ch.Rules.Sustain, h.ch.Rules.Recover = 0, 0
	return h
}

// A room loses power: eight targets go down over four seconds, the ISP line
// too. The line keeps its own card, at once; the eight share one.
func TestBurstBecomesOneCard(t *testing.T) {
	h := burstHarness(t)
	set := func(n int, st Status) {
		h.sigs = []Signal{burstSig(ClassISP, "电信", st)}
		for i := range 8 {
			class := ClassDevice
			if i >= 6 {
				class = ClassAP
			}
			s := StatusOK
			if st == StatusOK || i < n {
				s = st
			}
			h.sigs = append(h.sigs, burstSig(class, fmt.Sprintf("SW-%d", i), s))
		}
	}
	// Four seconds prove an outage, so the later ones are failing already
	// when the first alerts.
	for _, c := range burstClasses {
		h.ch.Rules.Classes[c] = ClassRule{Sustain: 4 * time.Second}
	}
	at := t0
	for _, n := range []int{2, 4, 6, 8, 8, 8, 8, 8} {
		set(n, StatusProblem)
		at = h.ticks(t, at, 1)
	}
	if got := h.rec.texts(); len(got) != 1 || !strings.Contains(got[0], "ISP") {
		t.Fatalf("while waiting: %q", got)
	}
	at = h.ticks(t, at, 10)
	got := h.rec.texts()
	if len(got) != 1 || !strings.Contains(got[0], "8 个目标同时离线") || !strings.Contains(got[0], "设备 6") || !strings.Contains(got[0], "AP 2") ||
		!strings.Contains(got[0], "SW-0 (10.0.0.9)、SW-1") || !strings.Contains(got[0], "上级交换机") {
		t.Fatalf("summary: %q", got)
	}
	if n := h.count(t, `SELECT count(*) FROM alert_events WHERE resolved_at IS NULL`); n != 9 {
		t.Fatalf("%d open events, want each alert on its own", n)
	}
	if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='sent'`); n != 9 {
		t.Fatalf("%d deliveries settled", n)
	}
	if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE last_error='merged'`); n != 7 {
		t.Fatalf("%d marked as merged", n)
	}
	// All back together: one card again.
	set(0, StatusOK)
	h.ticks(t, at, 10)
	if got = h.rec.texts(); len(got) != 2 || !strings.Contains(strings.Join(got, "\n"), "8 个目标恢复") {
		t.Fatalf("recovery: %q", got)
	}
}

// Too few for a summary: nothing is waited for.
func TestFewFailuresKeepTheirCards(t *testing.T) {
	h := burstHarness(t)
	for i := range BurstMin - 1 {
		h.sigs = append(h.sigs, burstSig(ClassDevice, fmt.Sprintf("SW-%d", i), StatusProblem))
	}
	h.ticks(t, t0, 1)
	if got := h.rec.texts(); len(got) != BurstMin-1 || !strings.Contains(got[0], "设备离线告警") {
		t.Fatalf("%q", got)
	}
}

// The merged alerts end as their summary card does.
func TestBurstCardRetriedAndFailed(t *testing.T) {
	for _, c := range []struct {
		name  string
		fails int
		want  string
	}{{"sent at the second try", 1, "sent"}, {"never sent", 50, "failed"}} {
		h := burstHarness(t)
		for range c.fails {
			h.rec.fail = append(h.rec.fail, &DeliveryError{Code: "dns", Retry: true})
		}
		for i := range 30 {
			h.sigs = append(h.sigs, burstSig(ClassPlayer, fmt.Sprintf("P%02d", i), StatusProblem))
		}
		at := h.ticks(t, t0, 5)
		if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='pending'`); n != 30 {
			t.Fatalf("%s: %d still waiting after the first failure", c.name, n)
		}
		h.ticks(t, at, 60)
		if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state=?`, c.want); n != 30 {
			t.Fatalf("%s: %d of 30 %s", c.name, n, c.want)
		}
		if got := h.rec.texts(); !strings.Contains(got[0], "选手 30") || !strings.Contains(got[0], "P19") || strings.Contains(got[0], "P20") {
			t.Fatalf("%s: %q", c.name, got[0])
		}
	}
}

func TestBurstMessageKeepsTheEarliestStart(t *testing.T) {
	a := Message{Kind: "firing", Subject: "b", Since: t0.Add(3 * time.Second), At: t0.Add(4 * time.Second), Detail: map[string]string{DetailClass: ClassDevice, DetailDownstream: "3"}}
	b := Message{Kind: "firing", Subject: "a", Since: t0, At: t0.Add(5 * time.Second), Detail: map[string]string{DetailClass: ClassDevice, DetailDownstream: "x"}}
	m := burstMessage([]burstRow{{msg: a}, {msg: b}})
	if !m.Since.Equal(t0) || !m.At.Equal(b.At) || m.Burst.Downstream != 3 {
		t.Fatalf("%+v %+v", m, m.Burst)
	}
}

// Cards that waited together only because nothing was sent for a while (a
// restart, an unreadable channel) failed a minute apart: they are not one
// failure.
func TestBacklogIsNotOneBurst(t *testing.T) {
	h := burstHarness(t)
	for i := range 6 {
		h.sigs = append(h.sigs, burstSig(ClassDevice, fmt.Sprintf("SW-%d", i), StatusOK))
	}
	fail := func(from, to int, at time.Time) {
		for i := from; i < to; i++ {
			h.sigs[i].Status = StatusProblem
		}
		if err := h.svc.Evaluate(context.Background(), Scope{ID: "ws1", Active: true}, at); err != nil {
			t.Fatal(err)
		}
	}
	fail(0, 3, t0)
	fail(3, 6, t0.Add(time.Minute))
	h.ticks(t, t0.Add(70*time.Second), 3)
	got := h.rec.texts()
	if len(got) != 6 {
		t.Fatalf("want six cards, got %q", got)
	}
}

// The hourly clean-up runs between the summary card's result and the next
// dispatch: the alerts it stands for still take over that result.
func TestPruneKeepsTheSummaryItsAlertsWaitFor(t *testing.T) {
	h := burstHarness(t)
	for i := range 30 {
		h.sigs = append(h.sigs, burstSig(ClassPlayer, fmt.Sprintf("P%02d", i), StatusOK))
	}
	h.sigs[0].Status = StatusProblem
	at := h.ticks(t, t0, 1)
	for i := range h.sigs {
		h.sigs[i].Status = StatusProblem
	}
	for range 10 {
		at = h.ticks(t, at, 1)
		if h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='sent'`) > 0 {
			break
		}
	}
	if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='pending'`); n != 29 {
		t.Fatalf("%d alerts wait for the summary", n)
	}
	if _, err := h.svc.Prune(context.Background(), "ws1", 10); err != nil {
		t.Fatal(err)
	}
	h.ticks(t, at, 1)
	if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='failed'`); n != 0 {
		t.Fatalf("%d alerts marked as failed although the card was sent", n)
	}
}
