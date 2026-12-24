package notify

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func (h *harness) mute(t *testing.T, r MuteRequest, at time.Time) Mute {
	t.Helper()
	m, err := h.svc.AddMute(context.Background(), "ws1", "u1", r, at)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Under a mute an alert is recorded and not sent. What is over before the
// mute ends is told by neither card; what is still open is told then.
func TestMuteHoldsCardsAndTellsWhatIsLeft(t *testing.T) {
	h := newHarness(t, false)
	h.mute(t, MuteRequest{Scope: MuteAll, Reason: "布场", Minutes: 10}, t0)
	h.sigs = []Signal{sig("a", CategoryInfra, StatusProblem), sig("b", CategoryInfra, StatusProblem)}
	at := h.ticks(t, t0, 90)
	h.sigs = []Signal{sig("a", CategoryInfra, StatusOK), sig("b", CategoryInfra, StatusProblem)}
	at = h.ticks(t, at, 90)
	if len(h.rec.posts) != 0 {
		t.Fatalf("%d cards were sent under the mute", len(h.rec.posts))
	}
	events, err := h.svc.Between(context.Background(), "ws1", t0, at)
	if err != nil || len(events) != 2 || events[0].Delivery != DeliverySuppressedMuted || events[1].Delivery != DeliverySuppressedMuted {
		t.Fatalf("history: %+v %v", events, err)
	}
	if n := h.count(t, `SELECT count(*) FROM alert_events WHERE resolved_at IS NOT NULL`); n != 1 {
		t.Fatalf("%d alerts recovered, want 1", n)
	}
	at = h.ticks(t, t0.Add(10*time.Minute), 5)
	if len(h.rec.posts) != 1 || !strings.Contains(fmt.Sprint(h.rec.posts[0]), "b") {
		t.Fatalf("want the card of b after the mute, got %d", len(h.rec.posts))
	}
	// Told now, so its recovery is told too.
	h.sigs = []Signal{sig("b", CategoryInfra, StatusOK)}
	h.ticks(t, at, 90)
	if len(h.rec.posts) != 2 {
		t.Fatalf("want the recovery of b, got %d cards", len(h.rec.posts))
	}
}

func TestMuteScopes(t *testing.T) {
	d := map[string]string{DetailDeviceID: "dev-1", DetailAddress: "10.0.0.9"}
	for _, c := range []struct {
		scope, value string
		want         bool
	}{
		{MuteAll, "", true}, {MuteCategory, CategoryInfra, true}, {MuteCategory, CategoryAPICMP, false},
		{MuteDevice, "dev-1", true}, {MuteDevice, "10.0.0.9", true}, {MuteDevice, "dev-2", false},
		{MuteAlert, "infra:x", true}, {MuteAlert, "infra:y", false}, {"other", "", false},
	} {
		if got := (Mute{Scope: c.scope, Value: c.value}).covers(CategoryInfra, "infra:x", d); got != c.want {
			t.Errorf("%s %q: %v", c.scope, c.value, got)
		}
	}
	if (Mute{Scope: MuteDevice}).covers(CategoryArrival, "", nil) {
		t.Error("a device mute covers a card without a device")
	}
}

func TestMuteRequestsAreChecked(t *testing.T) {
	h := newHarness(t, false)
	ctx := context.Background()
	for _, r := range []MuteRequest{
		{Scope: MuteAll}, {Scope: MuteAll, Minutes: 7*24*60 + 1}, {Scope: "x", Value: "y", Minutes: 5}, {Scope: MuteDevice, Minutes: 5},
		{Scope: MuteCategory, Value: "player_ping", Minutes: 5},
	} {
		if _, err := h.svc.AddMute(ctx, "ws1", "u1", r, t0); err == nil {
			t.Errorf("%+v was taken", r)
		}
	}
	h.mute(t, MuteRequest{Scope: MuteDevice, Value: "dev-1", Minutes: 5}, t0)
	m := h.mute(t, MuteRequest{Scope: MuteDevice, Value: "dev-1", Label: "OB-01", Minutes: 30}, t0)
	list, err := h.svc.Mutes(ctx, "ws1", t0.Add(6*time.Minute))
	if err != nil || len(list) != 1 || list[0].ID != m.ID || list[0].Label != "OB-01" {
		t.Fatalf("%+v %v", list, err)
	}
	if err := h.svc.EndMute(ctx, "ws1", "u1", m.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.EndMute(ctx, "ws1", "u1", m.ID); err == nil {
		t.Fatal("a mute ended twice")
	}
}

func TestAckIsRecordedOnly(t *testing.T) {
	h := newHarness(t, false)
	h.sigs = []Signal{sig("a", CategoryInfra, StatusProblem)}
	at := h.ticks(t, t0, 90)
	events, _ := h.svc.Events(context.Background(), "ws1", 10)
	if err := h.svc.Ack(context.Background(), "ws1", "u1", events[0].ID, true, at); err != nil {
		t.Fatal(err)
	}
	events, _ = h.svc.Events(context.Background(), "ws1", 10)
	if events[0].AckedAt == nil || events[0].ResolvedAt != nil || len(h.rec.posts) != 1 {
		t.Fatalf("%+v, %d cards", events[0], len(h.rec.posts))
	}
	if err := h.svc.Ack(context.Background(), "ws1", "u1", events[0].ID, false, at); err != nil {
		t.Fatal(err)
	}
	if events, _ = h.svc.Events(context.Background(), "ws1", 10); events[0].AckedAt != nil {
		t.Fatal("still acknowledged")
	}
}

// A port has to stay over its limit for a minute, and below it for one.
func TestPortTrafficAlert(t *testing.T) {
	h := newHarness(t, false)
	h.ch.Rules = Rules{Sustain: DefaultSustain, Recover: DefaultRecover, Classes: DefaultClasses(), Withdraw: time.Hour, Enabled: map[string]bool{CategoryPortTraffic: true}}
	at := func(status Status, value string) []Signal {
		return []Signal{{Key: "port_traffic:p1:out", Category: CategoryPortTraffic, Class: ClassPortTraffic, Subject: "OB-01 Gi1/0/24", Status: status,
			Detail: map[string]string{DetailAddress: "10.0.0.24", DetailDeviceID: "d1", DetailPortID: "p1", DetailDirection: "out", DetailThreshold: "150", DetailValue: value, DetailPortDesc: "直播推流"}}}
	}
	h.sigs = at(StatusProblem, "186.4")
	now := h.ticks(t, t0, 50)
	h.sigs = at(StatusOK, "120")
	now = h.ticks(t, now, 5)
	if len(h.rec.posts) != 0 {
		t.Fatal("a peak of 50 seconds alerted")
	}
	h.sigs = at(StatusProblem, "186.4")
	now = h.ticks(t, now, 65)
	if len(h.rec.posts) != 1 {
		t.Fatalf("%d cards", len(h.rec.posts))
	}
	card := fmt.Sprint(h.rec.posts[0])
	for _, want := range []string{"接口流量超限", "接口：OB-01 Gi1/0/24 (10.0.0.24)", "描述：直播推流", "方向：发送", "当前：**186.4 Mbps**", "告警阈值：150 Mbps"} {
		if !strings.Contains(card, want) {
			t.Errorf("the card lacks %q:\n%s", want, card)
		}
	}
	h.sigs = at(StatusOK, "120")
	h.ticks(t, now, 65)
	if len(h.rec.posts) != 2 || !strings.Contains(fmt.Sprint(h.rec.posts[1]), "接口流量恢复") {
		t.Fatalf("no recovery: %d cards", len(h.rec.posts))
	}
}
