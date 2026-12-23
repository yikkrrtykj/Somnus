package wsconfig_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// A Feishu "确认删除" takes one switch out of the configuration through
// the normal transaction: its ICMP gateway, resource collection, SNMP
// and Ping targets go, every other entry and section stays, a repeat returns the
// recorded operation and an address the configuration does not name is
// refused.
func TestRemoveDevice(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	b := body(t, func(m map[string]any) {
		infra, _ := json.Marshal(map[string]any{
			"gateways": []any{
				map[string]any{"name": "core", "kind": "core", "address": "192.0.2.1"},
				map[string]any{"name": "dist-1", "kind": "distribution", "address": "192.0.2.21"},
				map[string]any{"name": "dist-2", "kind": "distribution", "address": "192.0.2.22"},
			},
			"resources": []any{map[string]any{"name": "dist-1", "address": "192.0.2.21", "vendor": "cisco"}},
		})
		m["infra"] = json.RawMessage(infra)
		m["monitor"] = json.RawMessage(`{"targets":[{"job":"infra-dist-ping","address":"192.0.2.21"},{"job":"infra-dist-ping","address":"192.0.2.22"}],"custom":{}}`)
	})
	d, pf := f.draftAndPreflight(t, b)
	if !pf.OK {
		t.Fatalf("base pre-flight: %+v", pf.Checks)
	}
	if _, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: 1, RequestKey: "req-base-1"}); err != nil {
		t.Fatal(err)
	}
	f.step(ctx, time.Second, 3)
	base, rev, _ := f.svc.Active(ctx, "ev")

	// The plan alone writes nothing.
	_, plan, err := wsconfig.PlanRemoveDevice(base, "192.0.2.21")
	if err != nil || plan.Gateways != 1 || plan.Resources != 1 || plan.Targets != 0 || plan.Pings != 1 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if _, r2, _ := f.svc.Active(ctx, "ev"); r2.Revision != rev.Revision {
		t.Fatal("the plan wrote a revision")
	}
	if _, _, err := wsconfig.PlanRemoveDevice(base, "192.0.2.99"); apperr.ReasonOf(err) != wsconfig.ReasonDeviceNotConfigured {
		t.Fatalf("unknown address: %v", err)
	}

	res, err := f.svc.RemoveDevice(ctx, f.g(), "ev", "192.0.2.21", rev.Revision, "feishu-delete-tok1")
	if err != nil || res.Operation == nil || res.Gateways != 1 || res.Resources != 1 {
		t.Fatalf("remove: %+v %v", res, err)
	}
	a, rev2, _ := f.svc.Active(ctx, "ev")
	if rev2.Revision != rev.Revision+1 {
		t.Fatalf("revision %d", rev2.Revision)
	}
	infra := string(a.Infra)
	if strings.Contains(infra, "192.0.2.21") || !strings.Contains(infra, "192.0.2.22") || !strings.Contains(infra, "192.0.2.1\"") {
		t.Fatalf("infra after removal: %s", infra)
	}
	// Left in the Ping list, the switch would go on being pinged and alerted.
	if ping := string(a.Monitor); strings.Contains(ping, "192.0.2.21") || !strings.Contains(ping, "192.0.2.22") {
		t.Fatalf("monitor after removal: %s", ping)
	}
	again, err := f.svc.RemoveDevice(ctx, f.g(), "ev", "192.0.2.21", rev.Revision, "feishu-delete-tok1")
	if err != nil || !again.Repeated || again.Operation.ID != res.Operation.ID {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	f.step(ctx, time.Second, 3)
	if _, err := f.svc.RemoveDevice(ctx, f.g(), "ev", "192.0.2.21", 0, "feishu-delete-tok2"); apperr.ReasonOf(err) != wsconfig.ReasonDeviceNotConfigured {
		t.Fatalf("second removal: %v", err)
	}
	if _, err := f.svc.RemoveDevice(ctx, f.g(), "ev", "192.0.2.22", rev.Revision, "feishu-delete-tok3"); apperr.ReasonOf(err) != wsconfig.ReasonRevisionConflict {
		t.Fatalf("stale revision: %v", err)
	}
}

// Real deletion needs the V2 account that performs it.
func TestFeishuBotDeleteSettings(t *testing.T) {
	cases := []struct {
		bot  wsconfig.FeishuBot
		want string
	}{
		{wsconfig.FeishuBot{DeleteApply: true}, "notify_bot_delete_as_not_set"},
		{wsconfig.FeishuBot{DeleteAs: "ops admin"}, "notify_bot_delete_as_invalid"},
		{wsconfig.FeishuBot{DeleteApply: true, DeleteAs: "ops"}, ""},
	}
	for _, c := range cases {
		got := strings.Join(wsconfig.ValidateFeishuBot(&c.bot), ",")
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c.bot, got)
		}
	}
}

// The SNMP target goes too, and the other targets keep every field.
func TestPlanRemoveDeviceCollection(t *testing.T) {
	a := wsconfig.Default()
	a.Collection = json.RawMessage(`{"allowed_cidrs":["192.0.2.0/24"],"credentials":{},"targets":[` +
		`{"address":"192.0.2.21","kind":"switch","role":"access","credential":"c","capabilities":["ifmib"]},` +
		`{"address":"192.0.2.22","kind":"switch","role":"access","credential":"c","capabilities":["ifmib","lag"],"inventory_period":"120s"}]}`)
	cand, res, err := wsconfig.PlanRemoveDevice(a, "192.0.2.21")
	if err != nil || res.Targets != 1 || res.Gateways != 0 {
		t.Fatalf("plan: %+v %v", res, err)
	}
	got := string(cand.Collection)
	if strings.Contains(got, "192.0.2.21") || !strings.Contains(got, `"inventory_period":"120s"`) || !strings.Contains(got, `"allowed_cidrs":["192.0.2.0/24"]`) {
		t.Fatalf("collection: %s", got)
	}
}
