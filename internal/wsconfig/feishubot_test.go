package wsconfig_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

func botBody(t *testing.T, bot map[string]any) json.RawMessage {
	return body(t, func(m map[string]any) {
		m["notifications"] = map[string]any{"feishu": map[string]any{}, "feishu_bot": bot}
	})
}

// The Feishu bot's app secret is validated, sealed, never echoed, and bound
// to its app id and host: changing either needs the secret again.
func TestFeishuBotSecretAndPreflight(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	secret := func(in map[string]any) map[string]any { return map[string]any{"$secret": in} }
	if _, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{Body: botBody(t, map[string]any{
		"enabled": true, "app_id": "cli_a1b2c3d4e5", "chat": "告警群", "app_secret": secret(map[string]any{"value": "bad secret!"})})}); err == nil {
		t.Fatal("a malformed app secret was stored")
	}
	good := botBody(t, map[string]any{"enabled": true, "app_id": "cli_a1b2c3d4e5", "chat": "告警群",
		"app_secret": secret(map[string]any{"value": "APPSECRETPLAINTEXT01"})})
	d, pf := f.draftAndPreflight(t, good)
	if !pf.OK {
		t.Fatalf("good bot: %+v", pf.Checks)
	}
	raw, _ := json.Marshal(d)
	if strings.Contains(string(raw), "APPSECRETPLAINTEXT01") {
		t.Fatal("bot secret leaked")
	}
	_, sealed, _ := f.loadDraftSealed(t, d.ID)
	v, ok, err := wsconfig.OpenField(testSealer{}, "ev", wsconfig.PathFeishuBotSecret, sealed.Notifications.FeishuBot.AppSecret)
	if err != nil || !ok || v != "APPSECRETPLAINTEXT01" {
		t.Fatalf("stored secret: %v %v", ok, err)
	}
	for _, change := range []map[string]any{{"app_id": "cli_zzzzzzzzzz"}, {"lark": true}} {
		bot := map[string]any{"enabled": true, "app_id": "cli_a1b2c3d4e5", "chat": "告警群", "app_secret": secret(map[string]any{"keep": true})}
		for k, v := range change {
			bot[k] = v
		}
		_, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{ID: d.ID, ExpectedVersion: d.Version, Body: botBody(t, bot)})
		if apperr.ReasonOf(err) != wsconfig.ReasonSecretKeepRebound {
			t.Fatalf("keep after %v: %v", change, err)
		}
	}
	bad := botBody(t, map[string]any{"enabled": true, "app_id": "a1b2", "chat": "oc_短"})
	_, pf = f.draftAndPreflight(t, bad)
	got := map[string]bool{}
	for _, c := range pf.Checks {
		got[c.Reason] = true
	}
	for _, want := range []string{"notify_bot_app_id_invalid", "notify_bot_chat_invalid", "notify_bot_secret_not_set"} {
		if !got[want] {
			t.Fatalf("missing %s in %+v", want, pf.Checks)
		}
	}
	if pf.OK {
		t.Fatal("bad bot passed")
	}
}

func TestValidateFeishuBot(t *testing.T) {
	if got := wsconfig.ValidateFeishuBot(nil); got != nil {
		t.Fatal(got)
	}
	if got := wsconfig.ValidateFeishuBot(&wsconfig.FeishuBot{}); len(got) != 0 {
		t.Fatalf("an empty disabled bot is fine: %v", got)
	}
	got := strings.Join(wsconfig.ValidateFeishuBot(&wsconfig.FeishuBot{Enabled: true, Chat: " 群"}), ",")
	if got != "notify_bot_chat_invalid,notify_bot_app_id_not_set,notify_bot_secret_not_set" {
		t.Fatalf("got %s", got)
	}
	if got := wsconfig.ValidateFeishuBot(&wsconfig.FeishuBot{Enabled: true}); !strings.Contains(strings.Join(got, ","), "notify_bot_chat_not_set") {
		t.Fatalf("got %v", got)
	}
	if got := wsconfig.ValidateFeishuBot(&wsconfig.FeishuBot{Chat: strings.Repeat("群", wsconfig.MaxBotChat+1)}); len(got) != 1 {
		t.Fatalf("long name: %v", got)
	}
}

// An aggregate without the bot encodes exactly as before.
func TestFeishuBotAbsentKeepsEncoding(t *testing.T) {
	var a wsconfig.Aggregate
	raw, err := json.Marshal(a.Notifications)
	if err != nil || strings.Contains(string(raw), "feishu_bot") {
		t.Fatalf("%s %v", raw, err)
	}
}
