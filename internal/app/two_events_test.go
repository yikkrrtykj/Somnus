package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// A second event with the devices of the one that runs: it cannot be saved,
// says whose the devices are, and the running one is read as before. Once
// the first is off, the second takes the devices over, and back again.
func TestSecondEventOnTheSameDevices(t *testing.T) {
	b := newBlankInstall(t, nil)
	bg := context.Background()
	body := []byte(`{"schema_version":2,"basics":{"event_name":"A"},
		"collection":{"allowed_cidrs":["192.0.2.0/24"],"credentials":{"v1-snmp":{"version":"2c","community":{"$secret":{"value":"word"}}}},
			"targets":[{"address":"192.0.2.1","kind":"switch","role":"core","credential":"v1-snmp","capabilities":["ifmib"]},
				{"address":"192.0.2.254","kind":"firewall","role":"firewall","credential":"v1-snmp","capabilities":["ifmib","wan"]}]},
		"infra":{"gateways":[{"name":"Core","kind":"core","address":"192.0.2.1"}],"resources":[],"firewall":{"name":"FW","vip":"192.0.2.254","ha_mode":"none","units":[]},
			"isp":{"auto_discovery":true,"discovery_targets":["192.0.2.254"]}},
		"remote_ob":{"enabled":false,"mappings":[],"source":"v2-default"},"business_vlan":{"enabled":false,"mappings":[],"source":"v2-default"},
		"bigscreen":{"layout":"","stage_groups":[],"language":"zh-CN"}}`)
	b.applyBody(body, 1)
	files := func() string {
		var out strings.Builder
		for _, kind := range []string{"snmp", "infra"} {
			names, _ := filepath.Glob(filepath.Join(b.dir, "targets", kind, "*.json"))
			for _, n := range names {
				raw, err := os.ReadFile(n)
				if err != nil {
					t.Fatal(err)
				}
				if s := strings.TrimSpace(string(raw)); s != "[]" {
					out.WriteString(filepath.Base(n) + s + "\n")
				}
			}
		}
		return out.String()
	}
	first := files()
	if strings.Count(first, `"192.0.2.254"`) < 4 || !strings.Contains(first, `"ev"`) {
		t.Fatalf("the first event is not read: %s", first)
	}
	if _, err := b.a.Workspaces.Create(bg, "ev2", "Second", workspace.DefaultSettings(), "test", "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	try := func() wsconfig.PreflightRecord {
		d, err := b.a.ConfigSvc.SaveDraft(bg, b.guard, "ev2", wsconfig.SaveDraftRequest{Body: body})
		if err != nil {
			t.Fatal(err)
		}
		pf, err := b.a.ConfigSvc.RunPreflight(bg, b.guard, "ev2", d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if pf.OK {
			_, rev, err := b.a.ConfigSvc.Active(bg, "ev2")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := b.a.ConfigSvc.Apply(bg, b.guard, "ev2", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: rev.Revision, RequestKey: "second-event"}); err != nil {
				t.Fatal(err)
			}
		}
		return pf
	}
	pf := try()
	told := map[string]bool{}
	for _, c := range pf.Checks {
		if c.Status == wsconfig.CheckFail {
			told[c.Reason] = c.Params["workspace"] == "ev"
		}
	}
	if pf.OK || !told["infra_address_in_other_workspace"] || !told["collection_target_in_other_workspace"] {
		t.Fatalf("not refused, or not by whom: %+v", pf.Checks)
	}
	time.Sleep(3 * time.Second) // several rounds of the loops that write the files
	if got := files(); got != first {
		t.Fatalf("the refused event changed what is read:\n%s\nbefore:\n%s", got, first)
	}

	move := func(ws string, to string) {
		t.Helper()
		lc, err := b.a.Workspaces.GetLifecycle(bg, ws)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.a.Workspaces.Transition(bg, b.manage, ws, workspace.TransitionRequest{To: to, ExpectedGeneration: lc.Generation}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	move(blankWS, workspace.StateDisabled)
	if pf := try(); !pf.OK {
		t.Fatalf("refused though the first event is off: %+v", pf.Checks)
	}
	second := strings.ReplaceAll(first, `"ev"`, `"ev2"`)
	norm := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "ev2", "ev"), "\n", "") }
	waitUntil(t, 40*time.Second, "the second event does not take the devices over", func() bool {
		got := files()
		return strings.Count(got, `"192.0.2.254"`) == strings.Count(second, `"192.0.2.254"`) && !strings.Contains(got, `"ev"`) && norm(got) != ""
	})
	move("ev2", workspace.StateDisabled)
	move(blankWS, workspace.StateActive)
	waitUntil(t, 40*time.Second, "the first event is not read as before", func() bool { return files() == first })
}
