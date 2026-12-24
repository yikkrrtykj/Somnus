package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

type alertAPI struct {
	feishubot.API
	chats   []feishubot.Chat
	chatErr error
	sendErr error
	lookups int
	sent    []string
}

func (a *alertAPI) Chats(context.Context) ([]feishubot.Chat, error) {
	a.lookups++
	return a.chats, a.chatErr
}

func (a *alertAPI) Send(_ context.Context, chat, _ string, card map[string]any) error {
	if a.sendErr != nil {
		return a.sendErr
	}
	head := card["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
	a.sent = append(a.sent, chat+" "+head)
	return nil
}

// Only the app is filled in: it posts the alerts to its group. A webhook
// still goes first.
func TestAlertsByTheAppAlone(t *testing.T) {
	agg := wsconfig.Default()
	agg.Notifications.Feishu.Enabled = true
	if ch, err := channelOf(agg, "ev", nil); err != nil || ch.Enabled {
		t.Fatalf("nothing filled in: %+v %v", ch, err)
	}
	api := &alertAPI{chats: []feishubot.Chat{{ID: "oc_aaaaaaaaaa", Name: "赛事网络"}, {ID: "oc_bbbbbbbbbb", Name: "别的群"}}}
	made := 0
	s := &appSender{newAPI: func(bool, string, string) feishubot.API { made++; return api }}
	sender := &notify.HTTPSender{App: s.post, Client: &http.Client{}}
	app := notify.App{ID: "cli_a1b2c3d4e5", Secret: "s", Chat: "赛事网络"}
	card := notify.Card(notify.Message{Kind: "test", Workspace: "ev"})
	ctx := context.Background()
	for range 2 {
		if err := sender.Post(ctx, notify.AppEndpoint(app), "", card); err != nil {
			t.Fatal(err)
		}
	}
	if made != 1 || api.lookups != 1 || len(api.sent) != 2 || api.sent[0] != "oc_aaaaaaaaaa 【测试通知】ev" {
		t.Fatalf("clients %d lookups %d sent %q", made, api.lookups, api.sent)
	}

	// Its delivery is bound to the app and the group, not to the secret.
	fp := notify.TargetFingerprint("ev", notify.AppEndpoint(app))
	other, renewed := app, app
	other.Chat, renewed.Secret = "别的群", "new"
	if fp == "" || fp == notify.TargetFingerprint("ev", notify.AppEndpoint(other)) || fp != notify.TargetFingerprint("ev", notify.AppEndpoint(renewed)) {
		t.Fatal("fingerprint")
	}

	code := func(want string, retry, uncertain bool) {
		t.Helper()
		var de *notify.DeliveryError
		err := sender.Post(ctx, notify.AppEndpoint(app), "", card)
		if !errors.As(err, &de) || de.Code != want || de.Retry != retry || de.Uncertain != uncertain {
			t.Fatalf("got %+v, want %s retry=%v uncertain=%v", err, want, retry, uncertain)
		}
	}
	reset := &net.OpError{Op: "read", Err: errors.New("connection reset")}
	api.sendErr = &feishubot.Error{Op: "send", HTTP: 200, Code: 230020}
	code("feishu_230020", true, false)
	api.sendErr = &feishubot.Error{Op: "send", Cause: reset}
	code("transport_ambiguous", false, true)
	api.sendErr = &feishubot.Error{Op: "send", Cause: &net.OpError{Op: "dial", Err: errors.New("refused")}}
	code("connect", true, false)
	api.sendErr = &feishubot.Error{Op: "send", HTTP: 502, Msg: "response not JSON"}
	code("http_502", false, true)
	// The token is asked for before anything is posted.
	api.sendErr = &feishubot.Error{Op: "token", Cause: reset}
	code("transport_ambiguous", true, false)
	api.sendErr = &feishubot.Error{Op: "token", HTTP: 200, Code: 10014}
	code("feishu_10014", false, false)
	// Taken out of the group: the name is looked up again next time.
	api.sendErr = &feishubot.Error{Op: "send", HTTP: 400, Code: 230002}
	code("feishu_230002", false, false)
	api.chats = api.chats[1:]
	code("feishu_chat_not_found", false, false)
}

// Nothing but the app is filled in on the page: it can be applied, and the
// alerts go out by the app until a webhook is set.
func TestAlertChannelPrefersTheWebhook(t *testing.T) {
	b := newBlankInstall(t, http.NotFound)
	ctx := context.Background()
	secret := func(v string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"$secret": map[string]string{"value": v}})
		return raw
	}
	// Only a draft: an applied one would have the bot call Feishu.
	saved := func(edit func(*wsconfig.Notifications)) wsconfig.Aggregate {
		t.Helper()
		agg := wsconfig.Default()
		agg.Notifications.Feishu.Enabled = true
		agg.Notifications.FeishuBot = &wsconfig.FeishuBot{Enabled: true, AppID: "cli_a1b2c3d4e5", Chat: "赛事网络", AppSecret: secret("abcdefghijklmnop0123456789ABCDEF")}
		edit(&agg.Notifications)
		body, _ := json.Marshal(agg)
		d, err := b.a.ConfigSvc.SaveDraft(ctx, b.guard, blankWS, wsconfig.SaveDraftRequest{Body: body})
		if err != nil {
			t.Fatal(err)
		}
		if pf, err := b.a.ConfigSvc.RunPreflight(ctx, b.guard, blankWS, d.ID); err != nil || !pf.OK {
			t.Fatalf("preflight: %+v %v", pf.Checks, err)
		}
		var stored string
		if err := b.a.Store.Reader().QueryRowContext(ctx, `SELECT body FROM config_drafts WHERE workspace_id=? AND id=?`, blankWS, d.ID).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		out, err := wsconfig.DecodeStrict([]byte(stored))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	agg := saved(func(*wsconfig.Notifications) {})
	if ch, err := channelOf(agg, blankWS, b.a.sealer()); err != nil || !ch.Enabled || ch.Endpoint.Host() != "" {
		t.Fatalf("app only: %+v %v", ch, err)
	}
	agg.Notifications.FeishuBot.Enabled = false
	if ch, _ := channelOf(agg, blankWS, b.a.sealer()); ch.Enabled {
		t.Fatal("an app that is off sends")
	}
	agg = saved(func(n *wsconfig.Notifications) { n.Feishu.Webhook = secret("abcdef123456") })
	if ch, _ := channelOf(agg, blankWS, b.a.sealer()); !ch.Enabled || ch.Endpoint.Host() != "open.feishu.cn" {
		t.Fatalf("webhook and app: %+v", ch)
	}
}
