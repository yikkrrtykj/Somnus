package wsconfig_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// V2.0-E E3: the Feishu webhook is validated before sealing (an arbitrary
// host can never be stored), stays sealed, and pre-flight validates the
// alert rules.
func TestNotificationSecretsAndPreflight(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	for _, hook := range []string{"https://127.0.0.1/open-apis/bot/v2/hook/abcdef123456", "http://open.feishu.cn/open-apis/bot/v2/hook/abcdef123456", "https://evil.example/x"} {
		b := body(t, func(m map[string]any) {
			m["notifications"] = map[string]any{"feishu": map[string]any{"enabled": true,
				"webhook": map[string]any{"$secret": map[string]any{"value": hook}}}}
		})
		if _, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{Body: b}); err == nil || strings.Contains(err.Error(), "127.0.0.1") {
			t.Fatalf("webhook %s accepted or echoed: %v", hook, err)
		}
	}
	good := body(t, func(m map[string]any) {
		m["notifications"] = map[string]any{"feishu": map[string]any{"enabled": true, "language": "en-US", "mentions": []any{"all"},
			"categories": []any{"infra", "player_ping"}, "sustain_seconds": 30,
			"webhook":     map[string]any{"$secret": map[string]any{"value": "https://open.feishu.cn/open-apis/bot/v2/hook/TOKEN-PLAINTEXT-1"}},
			"sign_secret": map[string]any{"$secret": map[string]any{"value": "SIGN-PLAINTEXT"}}}}
	})
	d, pf := f.draftAndPreflight(t, good)
	if !pf.OK {
		t.Fatalf("good notification: %+v", pf.Checks)
	}
	raw, _ := json.Marshal(d)
	if strings.Contains(string(raw), "PLAINTEXT") {
		t.Fatal("notification secret leaked")
	}
	_, sealed, _ := f.loadDraftSealed(t, d.ID)
	hook, ok, err := wsconfig.OpenField(testSealer{}, "ev", wsconfig.PathFeishuWebhook, sealed.Notifications.Feishu.Webhook)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if ep, err := notify.ParseWebhook(hook); err != nil || ep.Host() != "open.feishu.cn" {
		t.Fatalf("stored webhook: %v", err)
	}

	bad := body(t, func(m map[string]any) {
		m["notifications"] = map[string]any{"feishu": map[string]any{"enabled": true, "language": "fr", "mentions": []any{"<at>"},
			"categories": []any{"infra", "infra"}, "recover_seconds": 5}}
	})
	_, pf = f.draftAndPreflight(t, bad)
	got := map[string]bool{}
	for _, c := range pf.Checks {
		got[c.Reason] = true
	}
	for _, want := range []string{"notify_language_invalid", "notify_mention_invalid", "notify_category_invalid", "notify_period_invalid", "notify_webhook_not_set"} {
		if !got[want] {
			t.Fatalf("missing %s in %+v", want, pf.Checks)
		}
	}
	if pf.OK {
		t.Fatal("bad notification passed")
	}
}

// A site saved while the player alert existed still loads, checks, applies
// and saves again; nothing evaluates it any more.
func TestSavedPlayerAlertStaysUsable(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	f.exec.Drivers["collection"] = f.drv
	old := func(period int) json.RawMessage {
		return body(t, func(m map[string]any) {
			m["notifications"] = map[string]any{"feishu": map[string]any{"enabled": true, "categories": []any{"infra", "player_ping"},
				"known_categories": []any{"infra", "ap_icmp", "ap_controller", "isp_bandwidth", "wan_data", "device_resource", "network", "new_device", "player_ping"},
				"sustain_seconds":  period, "webhook": map[string]any{"$secret": map[string]any{"value": "https://open.feishu.cn/open-apis/bot/v2/hook/abcdef123456"}}}}
		})
	}
	for i, period := range []int{30, 40} {
		d, pf := f.draftAndPreflight(t, old(period))
		if !pf.OK {
			t.Fatalf("revision %d: %+v", i+1, pf.Checks)
		}
		if _, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: i + 1, RequestKey: "old-list-0" + string(rune('1'+i))}); err != nil {
			t.Fatal(err)
		}
		f.exec.RunDue(ctx)
		f.exec.RunDue(ctx)
		agg, _, err := f.svc.Active(ctx, "ev")
		if err != nil || agg.Notifications.Feishu.SustainSeconds != period {
			t.Fatalf("revision %d: %+v %v", i+1, agg.Notifications.Feishu, err)
		}
		n := agg.Notifications.Feishu
		if r := wsconfig.ValidateNotification(n); len(r) != 0 {
			t.Fatalf("the saved list is refused: %v", r)
		}
		if on := notify.EffectiveCategories(n.Categories, n.KnownCategories); !slices.Equal(on, []string{notify.CategoryInfra, notify.CategoryPortTraffic}) {
			t.Fatalf("evaluated: %v", on)
		}
	}
}

func TestValidateNotificationKnownCategories(t *testing.T) {
	ok := wsconfig.Notification{Categories: []string{notify.CategoryInfra}, KnownCategories: notify.Categories}
	if r := wsconfig.ValidateNotification(ok); len(r) != 0 {
		t.Fatalf("valid known list rejected: %v", r)
	}
	for _, known := range [][]string{{"nope"}, {notify.CategoryInfra, notify.CategoryInfra}} {
		n := wsconfig.Notification{KnownCategories: known}
		if r := wsconfig.ValidateNotification(n); !slices.Contains(r, "notify_category_invalid") {
			t.Fatalf("known %v: %v", known, r)
		}
	}
}

// #231：网络事件规则（V1 alerts.syslog_alert_types 等）逐项校验。
func TestValidateNotificationNetworkEventRules(t *testing.T) {
	ok := wsconfig.Notification{NetworkEventKinds: &[]string{"mac_flap", "storm_control"},
		GatewayMACs: []string{"0011.2233.4455", "aa:bb:cc:dd:ee:ff"}, GatewayUplinkPorts: []string{"Gi1/0/48", "Po1"},
		MACFlapWindowSeconds: 60, MACFlapThreshold: 3}
	if r := wsconfig.ValidateNotification(ok); len(r) != 0 {
		t.Fatalf("valid rules rejected: %v", r)
	}
	cases := map[string]wsconfig.Notification{
		"notify_network_kind_invalid":       {NetworkEventKinds: &[]string{"mac_flap", "mac_flap"}},
		"notify_gateway_mac_invalid":        {GatewayMACs: []string{"not-a-mac"}},
		"notify_uplink_port_invalid":        {GatewayUplinkPorts: []string{"Gi1/0/1 Gi1/0/2"}},
		"notify_mac_flap_window_invalid":    {MACFlapWindowSeconds: 5},
		"notify_mac_flap_threshold_invalid": {MACFlapThreshold: 101},
	}
	for want, n := range cases {
		if r := wsconfig.ValidateNotification(n); !slices.Contains(r, want) {
			t.Errorf("%s: got %v", want, r)
		}
	}
	if r := wsconfig.ValidateNotification(wsconfig.Notification{NetworkEventKinds: &[]string{"syslog"}}); !slices.Contains(r, "notify_network_kind_invalid") {
		t.Fatalf("unknown kind accepted: %v", r)
	}
}

// An empty network event list (every kind off) survives saving; an absent
// one stays absent and means the defaults.
func TestNetworkEventKindsEmptyListIsKept(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kinds *[]string
		empty bool
	}{{"all off", &[]string{}, true}, {"defaults", nil, false}} {
		a := wsconfig.Default()
		a.Notifications.Feishu.NetworkEventKinds = tc.kinds
		raw, err := wsconfig.Encode(a)
		if err != nil {
			t.Fatal(err)
		}
		back, err := wsconfig.Decode(wsconfig.SchemaVersion, raw)
		if err != nil {
			t.Fatal(err)
		}
		got := back.Notifications.Feishu.EventKinds()
		if tc.empty && (got == nil || len(got) != 0) {
			t.Fatalf("%s: kinds = %#v after %s", tc.name, got, raw)
		}
		if !tc.empty && (got != nil || strings.Contains(string(raw), "network_event_kinds")) {
			t.Fatalf("%s: kinds = %#v after %s", tc.name, got, raw)
		}
	}
}
