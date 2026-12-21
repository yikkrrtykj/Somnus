package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

func infraEvent(key, group, addr string, since time.Time, phase string) notify.Event {
	return notify.Event{Key: key, Category: notify.CategoryInfra, Subject: "dist-" + addr[len(addr)-2:], Phase: phase,
		ProblemSince: timefmt.Format(since), Detail: map[string]string{"group": group, "address": addr}}
}

// V1 mark_pending_delete_states: only distribution and stage switches that
// have been firing for 48 hours are marked; a kept switch waits another
// 48 hours; a switch that is no longer firing loses its mark; the marks
// survive a restart.
func TestPendingStoreScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feishu_pending.json")
	s := newPendingStore(path)
	now := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	old, young := now.Add(-49*time.Hour), now.Add(-47*time.Hour)
	events := []notify.Event{
		infraEvent("infra:d|10.0.0.21", ping.GroupDistribution, "10.0.0.21", old, notify.PhaseFiring),
		infraEvent("infra:d|10.0.0.22", ping.GroupStage, "10.0.0.22", old, notify.PhaseFiring),
		infraEvent("infra:d|10.0.0.23", ping.GroupDistribution, "10.0.0.23", young, notify.PhaseFiring),
		infraEvent("infra:c|10.0.0.24", ping.GroupCore, "10.0.0.24", old, notify.PhaseFiring),
		infraEvent("infra:d|10.0.0.25", ping.GroupDistribution, "10.0.0.25", old, notify.PhaseRecovering),
	}
	s.scan("ev", events, true, now)
	list := s.list("ev")
	if len(list) != 2 || list[0].Address != "10.0.0.21" || list[1].Address != "10.0.0.22" || list[0].Token == "" || list[0].Token == list[1].Token {
		t.Fatalf("pending: %+v", list)
	}
	// Restart: the same marks and tokens.
	if again := newPendingStore(path).list("ev"); len(again) != 2 || again[0].Token != list[0].Token {
		t.Fatalf("reloaded: %+v", again)
	}
	// Keep: snoozed for 48 hours, then asked again with a new token.
	if _, c := s.claim("ev", list[0].Key, "wrong", false); c != claimExpired {
		t.Fatal("a wrong token was accepted")
	}
	s.settle("ev", list[0].Key, list[0].Token, true, now)
	s.scan("ev", events, true, now.Add(47*time.Hour))
	if got := s.list("ev"); len(got) != 2 || got[0].Address == "10.0.0.21" && got[0].Token == list[0].Token {
		t.Fatalf("after keep: %+v", got) // .23 is now old enough
	}
	for _, p := range s.list("ev") {
		if p.Address == "10.0.0.21" {
			t.Fatal("a kept switch was asked again within 48 hours")
		}
	}
	s.scan("ev", events, true, now.Add(49*time.Hour))
	found := false
	for _, p := range s.list("ev") {
		if p.Address == "10.0.0.21" {
			found = p.Token != list[0].Token
		}
	}
	if !found {
		t.Fatal("a kept switch was not asked again after 48 hours")
	}
	// Back online (no longer firing): every mark goes.
	s.scan("ev", nil, true, now.Add(50*time.Hour))
	if len(s.list("ev")) != 0 || len(newPendingStore(path).list("ev")) != 0 {
		t.Fatal("marks kept after the switches recovered")
	}
}

type removeCall struct {
	ws, address, as, operator, key string
	dry                            bool
}

func pendingRunner(t *testing.T, now *time.Time) (*botRunner, *botAPI, *[]removeCall) {
	t.Helper()
	api := &botAPI{}
	calls := &[]removeCall{}
	var mu sync.Mutex
	r := &botRunner{
		pending: newPendingStore(filepath.Join(t.TempDir(), "p.json")),
		events: func(context.Context, string) ([]notify.Event, error) {
			return []notify.Event{infraEvent("infra:d|10.0.0.21", ping.GroupDistribution, "10.0.0.21", now.Add(-49*time.Hour), notify.PhaseFiring)}, nil
		},
		pingState: func(string, string, time.Time) string { return pingDownNow },
		remove: func(_ context.Context, ws, address, as, operator, key string, dry bool) (wsconfig.RemoveResult, error) {
			mu.Lock()
			*calls = append(*calls, removeCall{ws, address, as, operator, key, dry})
			mu.Unlock()
			return wsconfig.RemoveResult{Gateways: 1}, nil
		},
		warn: func(string, ...any) {},
		now:  func() time.Time { return *now },
		loc:  time.UTC,
		bots: map[string]*botState{"ev": {api: api, appID: "cli_a1", chat: "oc_aaaaaaaaaa", lang: "zh-CN", event: "SG", dryRun: true, deleteAs: "ops"}},
		ctx:  context.Background(),
	}
	return r, api, calls
}

func respText(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }

// A newly pending switch is put to the group once; "待删除设备" lists it.
func TestCheckPendingSendsOnce(t *testing.T) {
	now := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	r, api, _ := pendingRunner(t, &now)
	r.checkPending(context.Background(), "ev", r.bots["ev"])
	now = now.Add(2 * time.Minute)
	r.checkPending(context.Background(), "ev", r.bots["ev"])
	if len(api.sent) != 1 || !strings.Contains(api.sent[0], "oc_aaaaaaaaaa 【SG】 设备待删除确认") {
		t.Fatalf("sent %q", api.sent)
	}
	cards := r.answer("ev", r.bots["ev"], feishubot.Request{Kind: feishubot.KindPending}, now)
	if len(cards) != 1 || !strings.Contains(respText(cards[0]), "retire_delete") {
		t.Fatalf("list: %s", respText(map[string]any{"c": cards}))
	}
}

func pressValue(r *botRunner, action string) map[string]string {
	p := r.pending.list("ev")[0]
	return map[string]string{"action": action, "ws": "ev", "key": p.Key, "token": p.Token}
}

func TestHandleCardKeepDeleteAndGuards(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	r, _, calls := pendingRunner(t, &now)
	r.checkPending(ctx, "ev", r.bots["ev"])

	// Another app, a wrong token or another Workspace: nothing happens.
	v := pressValue(r, feishubot.ActionDelete)
	if s := respText(r.handleCard(ctx, feishubot.CardAction{AppID: "cli_other", Value: v})); !strings.Contains(s, "已失效") {
		t.Fatalf("other app: %s", s)
	}
	bad := map[string]string{"action": feishubot.ActionDelete, "ws": "ev", "key": v["key"], "token": "nope"}
	if s := respText(r.handleCard(ctx, feishubot.CardAction{AppID: "cli_a1", Value: bad})); !strings.Contains(s, "已失效") || len(*calls) != 0 {
		t.Fatalf("wrong token: %s", s)
	}
	if r.handleCard(ctx, feishubot.CardAction{Value: map[string]string{"action": "inspection_page"}}) != nil {
		t.Fatal("an unrelated button was answered")
	}

	// Dry run: says what would be removed, writes nothing, stays pending.
	s := respText(r.handleCard(ctx, feishubot.CardAction{AppID: "cli_a1", Operator: "ou_1", Value: v}))
	if !strings.Contains(s, "演练") || len(*calls) != 1 || !(*calls)[0].dry || len(r.pending.list("ev")) != 1 {
		t.Fatalf("dry run: %s %+v", s, *calls)
	}
	// The setting turns real deletion on: the dry-run card's buttons stop
	// counting (that card promised no change) and a new card is sent.
	r.bots["ev"].dryRun = false
	now = now.Add(2 * time.Minute)
	r.checkPending(ctx, "ev", r.bots["ev"])
	if s := respText(r.handleCard(ctx, feishubot.CardAction{AppID: "cli_a1", Value: v})); !strings.Contains(s, "已失效") || len(*calls) != 1 {
		t.Fatalf("old dry-run card after the switch: %s", s)
	}
	if api := r.bots["ev"].api.(*botAPI); len(api.sent) != 2 || r.pending.list("ev")[0].DryRun {
		t.Fatalf("new card: %q", api.sent)
	}
	// Real: removed as the configured user, idempotent key from the token.
	v = pressValue(r, feishubot.ActionDelete)
	s = respText(r.handleCard(ctx, feishubot.CardAction{AppID: "cli_a1", Operator: "ou_1", Value: v}))
	c := (*calls)[1]
	if !strings.Contains(s, "已确认删除") || c.dry || c.as != "ops" || c.operator != "ou_1" || c.address != "10.0.0.21" || c.key != "feishu-delete-"+v["token"] {
		t.Fatalf("delete: %s %+v", s, c)
	}
	if len(r.pending.list("ev")) != 0 {
		t.Fatal("a deleted switch stays pending")
	}
	// The old card's buttons are dead now.
	if s := respText(r.handleCard(ctx, feishubot.CardAction{AppID: "cli_a1", Value: v})); !strings.Contains(s, "已失效") {
		t.Fatalf("repeat: %s", s)
	}
}

func TestHandleCardKeepOnlineAndSlow(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	r, _, _ := pendingRunner(t, &now)
	r.checkPending(ctx, "ev", r.bots["ev"])
	if s := respText(r.handleCard(ctx, feishubot.CardAction{Value: pressValue(r, feishubot.ActionKeep)})); !strings.Contains(s, "已保留") || len(r.pending.list("ev")) != 0 {
		t.Fatalf("keep: %s", s)
	}

	// Back online: never deleted. Unknown (stale view, probe error):
	// not deleted either, and the card stays usable.
	r2, _, calls2 := pendingRunner(t, &now)
	r2.bots["ev"].dryRun = false
	r2.checkPending(ctx, "ev", r2.bots["ev"])
	r2.pingState = func(string, string, time.Time) string { return pingUnknown }
	if s := respText(r2.handleCard(ctx, feishubot.CardAction{Value: pressValue(r2, feishubot.ActionDelete)})); !strings.Contains(s, "暂时无法确认") || len(*calls2) != 0 {
		t.Fatalf("unknown: %s", s)
	}
	r2.pingState = func(string, string, time.Time) string { return pingUpNow }
	if s := respText(r2.handleCard(ctx, feishubot.CardAction{Value: pressValue(r2, feishubot.ActionDelete)})); !strings.Contains(s, "当前在线") || len(*calls2) != 0 {
		t.Fatalf("online: %s", s)
	}

	// A removal slower than Feishu waits: the card says it is running and
	// the result follows in the group.
	r3, api3, _ := pendingRunner(t, &now)
	r3.bots["ev"].dryRun = false
	r3.checkPending(ctx, "ev", r3.bots["ev"])
	release := make(chan struct{})
	r3.remove = func(context.Context, string, string, string, string, string, bool) (wsconfig.RemoveResult, error) {
		<-release
		return wsconfig.RemoveResult{}, apperr.Reasoned(apperr.CodeConflict, wsconfig.ReasonPreflightFailed, "x", nil)
	}
	sent := len(api3.sent)
	press := pressValue(r3, feishubot.ActionDelete)
	if s := respText(r3.handleCard(ctx, feishubot.CardAction{Value: press})); !strings.Contains(s, "正在删除") {
		t.Fatalf("slow: %s", s)
	}
	// While it runs, a "保留" or a second delete with the same card does
	// not count.
	keep := map[string]string{"action": feishubot.ActionKeep, "ws": "ev", "key": press["key"], "token": press["token"]}
	if s := respText(r3.handleCard(ctx, feishubot.CardAction{Value: keep})); !strings.Contains(s, "正在删除") || !strings.Contains(s, `"error"`) {
		t.Fatalf("keep during delete: %s", s)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		api3.mu.Lock()
		n := len(api3.sent)
		api3.mu.Unlock()
		if n > sent || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	api3.mu.Lock()
	defer api3.mu.Unlock()
	if len(api3.sent) != sent+1 || !strings.Contains(api3.sent[sent], "设备待删除确认") {
		t.Fatalf("result not sent: %q", api3.sent)
	}
	// The failed deletion released the card: it can be pressed again.
	if _, c := r3.pending.claim("ev", press["key"], press["token"], false); c != claimOK {
		t.Fatalf("not released: %d", c)
	}
}

func TestPingStateOf(t *testing.T) {
	now := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	later := timefmt.Format(now.Add(time.Minute))
	res := func(addr, state string) ping.Result {
		r := ping.Result{State: state}
		r.Address, r.Scope, r.ValidUntil = addr, "ok", &later
		return r
	}
	v := &ping.View{ValidUntil: later, Targets: []ping.Result{res("10.0.0.21", "up"), res("10.0.0.22", "down"), res("10.0.0.23", "error")}}
	for addr, want := range map[string]string{"10.0.0.21": pingUpNow, "10.0.0.22": pingDownNow, "10.0.0.23": pingUnknown, "10.0.0.24": pingUnknown} {
		if got := pingStateOf(v, addr, now); got != want {
			t.Errorf("%s: %s", addr, got)
		}
	}
	if pingStateOf(v, "10.0.0.22", now.Add(time.Hour)) != pingUnknown || pingStateOf(nil, "10.0.0.22", now) != pingUnknown {
		t.Fatal("a stale view is not unknown")
	}
}

// A failed save of the pending marks is reported, not dropped.
func TestPendingStoreReportsFailedSave(t *testing.T) {
	dir := t.TempDir()
	s := newPendingStore(filepath.Join(dir, "missing", "feishu_pending.json"))
	var got []string
	s.warn = func(msg string, args ...any) { got = append(got, msg) }
	s.mu.Lock()
	s.persistLocked()
	s.mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("failed save not reported: %v", got)
	}
}
