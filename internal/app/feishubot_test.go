package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

type botAPI struct {
	mu      sync.Mutex
	msgs    []feishubot.Message
	err     error
	reads   int
	replies []string // message id + card title
	cards   []map[string]any
	sent    []string // chat id + card title
}

func (f *botAPI) Chats(context.Context) ([]feishubot.Chat, error) { return nil, nil }
func (f *botAPI) Messages(context.Context, string) ([]feishubot.Message, error) {
	f.reads++
	return f.msgs, f.err
}
func (f *botAPI) Reply(_ context.Context, id string, card map[string]any) error {
	title := card["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
	f.replies = append(f.replies, id+" "+title)
	f.cards = append(f.cards, card)
	return nil
}

func (f *botAPI) Send(_ context.Context, chat, _ string, card map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	title := card["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
	f.sent = append(f.sent, chat+" "+title)
	return nil
}

func botMsg(id string, at int64, text string) feishubot.Message {
	raw, _ := json.Marshal(map[string]string{"text": "@_user_1 " + text})
	return feishubot.Message{ID: id, Type: "text", SenderType: "user", Content: string(raw), CreateTime: at,
		Mentions: []feishubot.Mention{{Key: "@_user_1"}}}
}

func TestBotRunnerAnswersAndFollowsConfig(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	bot := &wsconfig.FeishuBot{Enabled: true, AppID: "cli_a1b2c3d4e5", Chat: "oc_aaaaaaaaaa", AppSecret: json.RawMessage(`{"$secret":{}}`)}
	agg := wsconfig.Default()
	agg.Basics.EventName = "SG"
	agg.Notifications.FeishuBot = bot
	var apis []*botAPI
	var logs []string
	r := &botRunner{
		scopes: func(context.Context) ([]string, error) { return []string{"ev"}, nil },
		config: func(context.Context, string) (wsconfig.Aggregate, error) { return agg, nil },
		open:   func(string, string, json.RawMessage) (string, bool, error) { return "secretsecretsecret", true, nil },
		network: func(string, time.Time) feishubot.Network {
			return feishubot.Network{At: now, Devices: []feishubot.Device{{Name: "core-1", State: feishubot.StateUp}}}
		},
		uplinks: func(string, time.Time) ([]feishubot.Uplink, bool) { return nil, true },
		fiber: func(string, time.Time) []feishubot.FiberDevice {
			return []feishubot.FiberDevice{{Name: "core-1", Ports: []feishubot.FiberPort{{Sensor: "Te1/1/1", DBm: -3, OK: true, Port: feishubot.PortUp}}}}
		},
		newAPI: func(bool, string, string) feishubot.API { a := &botAPI{}; apis = append(apis, a); return a },
		warn:   func(msg string, args ...any) { logs = append(logs, msg+fmt.Sprint(args...)) },
		now:    func() time.Time { return now },
		loc:    time.UTC,
		bots:   map[string]*botState{},
	}
	ctx := context.Background()
	r.tick(ctx) // first read only skips the group's history
	if len(apis) != 1 || apis[0].reads != 1 || len(apis[0].replies) != 0 {
		t.Fatalf("baseline: %+v", apis)
	}
	api := apis[0]
	api.msgs = []feishubot.Message{botMsg("om_1", 1, "SG 网络巡检"), botMsg("om_2", 2, "SG 帮助"), botMsg("om_3", 3, "SG 光功率巡检"),
		botMsg("om_4", 4, "SG 重启"), botMsg("om_5", 5, "OTHER 网络巡检"), botMsg("om_6", 6, "SG 上联冗余巡检")}
	r.tick(ctx)
	want := []string{"om_1 【SG】 网络巡检", "om_2 【SG】 机器人帮助", "om_3 【SG】 光功率巡检", "om_4 【SG】 机器人帮助", "om_6 【SG】 上联冗余巡检"}
	if strings.Join(api.replies, "|") != strings.Join(want, "|") {
		t.Fatalf("replies %q", api.replies)
	}
	r.tick(ctx)
	if len(api.replies) != 5 || len(apis) != 1 {
		t.Fatal("a command is answered once and the client is kept")
	}

	// A failing read backs off and is logged once.
	api.err = errors.New("code 99991400")
	r.tick(ctx)
	reads := api.reads
	r.tick(ctx)
	if api.reads != reads || len(logs) != 1 {
		t.Fatalf("backoff: reads %d→%d logs %q", reads, api.reads, logs)
	}
	now = now.Add(time.Minute)
	api.err = nil
	r.tick(ctx)
	if api.reads != reads+1 || len(logs) != 2 || !strings.Contains(logs[1], "works again") {
		t.Fatalf("recovery: %d %q", api.reads, logs)
	}

	// A changed group gets a new client; a disabled bot drops it.
	bot.Chat = "oc_bbbbbbbbbb"
	r.tick(ctx)
	if len(apis) != 2 {
		t.Fatalf("new chat kept the old client")
	}
	bot.Enabled = false
	r.tick(ctx)
	if len(r.bots) != 0 {
		t.Fatal("disabled bot still polled")
	}
	bot.Enabled = true
	r.open = func(string, string, json.RawMessage) (string, bool, error) {
		return "", false, errors.New("sealed by another key")
	}
	r.tick(ctx)
	if len(r.bots) != 0 {
		t.Fatal("an unreadable secret started a bot")
	}
}

func TestNetworkOfUsesInfrastructureTargets(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	later := now.Add(time.Minute).Format(time.RFC3339Nano)
	earlier := now.Add(-time.Minute).Format(time.RFC3339Nano)
	res := func(group, name, addr, state, until string, counted bool) ping.Result {
		r := ping.Result{State: state, InfraCounted: counted}
		r.Group, r.Name, r.Address, r.Scope = group, name, addr, "ok"
		if until != "" {
			r.ValidUntil = &until
		}
		return r
	}
	v := &ping.View{ValidUntil: later, Targets: []ping.Result{
		res(ping.GroupCore, "core-1", "10.0.0.1", "up", later, true),
		res(ping.GroupDistribution, "dist-1", "10.0.0.2", "down", later, true),
		res(ping.GroupStage, "stage-1", "10.0.0.3", "up", earlier, true),
		res(ping.GroupServer, "srv", "10.0.0.4", "degraded", later, true),
		res(ping.GroupISP, "isp-1", "1.1.1.1", "up", later, true),
		res(ping.GroupPlayer, "p1", "10.9.0.1", "up", later, true),
		res(ping.GroupCore, "spare", "10.0.0.9", "up", later, false),
	}}
	stacks := []collect.StackStatus{{Address: "10.0.0.1", Ring: 1, Expected: 2, At: now.Add(-time.Minute), Period: 5 * time.Minute,
		Members: []snmp.StackMember{{Number: 1, Role: 1, State: 4}, {Number: 2, Role: 4, State: 4}}}}
	n := networkOf(v, stacks, now)
	got := map[string]string{}
	for _, d := range n.Devices {
		got[d.Name] = d.State
	}
	if len(n.Devices) != 4 || got["core-1"] != feishubot.StateUp || got["dist-1"] != feishubot.StateDown ||
		got["stage-1"] != feishubot.StateUnknown || got["srv"] != feishubot.StateUp {
		t.Fatalf("devices %+v", n.Devices)
	}
	if len(n.Stacks) != 1 || n.Stacks[0].Name != "core-1" || !n.Stacks[0].Healthy() {
		t.Fatalf("stacks %+v", n.Stacks)
	}
	// A read kept after the target stopped answering is not shown healthy.
	stacks[0].At = now.Add(-20 * time.Minute)
	if st := networkOf(v, stacks, now).Stacks[0]; st.StaleFor != 5*time.Minute || st.Healthy() {
		t.Fatalf("stale stack %+v", st)
	}
	// A view past its validity makes every device unknown.
	v.ValidUntil = earlier
	for _, d := range networkOf(v, nil, now).Devices {
		if d.State != feishubot.StateUnknown {
			t.Fatalf("stale view: %+v", d)
		}
	}
	if n := networkOf(nil, nil, now); len(n.Devices) != 0 {
		t.Fatal("no view, no devices")
	}
}

func TestFiberOfNamesAndPortStates(t *testing.T) {
	if collect.PortUp != feishubot.PortUp || collect.PortDown != feishubot.PortDown || collect.PortUnknown != feishubot.PortUnknown {
		t.Fatal("port state values differ between collect and feishubot")
	}
	var r ping.Result
	r.Name, r.Address = "core-1", "10.0.0.1"
	v := &ping.View{Targets: []ping.Result{r}}
	now := time.Unix(10000, 0)
	got := fiberOf(v, []collect.OpticsStatus{
		{Address: "10.0.0.1", At: now.Add(-time.Minute), Ports: []collect.OpticPort{{Sensor: "Te1/1/1", DBm: -20, OK: true, Port: collect.PortDown}}},
		{Address: "10.0.0.2", Failed: true},
		{Address: "10.0.0.3", At: now.Add(-20 * time.Minute), Period: 5 * time.Minute, Ports: []collect.OpticPort{{Sensor: "Te1/1/1", DBm: -3, OK: true, Port: collect.PortUp}}},
	}, now)
	if len(got) != 3 || got[0].Name != "core-1" || got[0].Failed || got[0].Ports[0].Port != feishubot.PortDown || got[0].Ports[0].DBm != -20 || !got[1].Failed || got[1].Name != "" {
		t.Fatalf("fiberOf: %+v", got)
	}
	// A read kept after the target stopped answering counts as not read.
	if !got[2].Failed || len(got[2].Ports) != 0 {
		t.Fatalf("stale optics: %+v", got[2])
	}
}

func TestUplinksOfKeepsStates(t *testing.T) {
	if topology.UplinkHealthy != feishubot.UplinkHealthy || topology.UplinkDegraded != feishubot.UplinkDegraded || topology.UplinkUnknown != feishubot.UplinkUnknown {
		t.Fatal("uplink state values differ between topology and feishubot")
	}
	got := uplinksOf([]topology.UplinkRow{{Name: "a", Address: "10.0.0.2", Aggregate: "Po1", Members: []string{"x", "y"}, Active: []string{"x"}, State: topology.UplinkDegraded}})
	if len(got) != 1 || got[0].State != feishubot.UplinkDegraded || got[0].Aggregate != "Po1" || len(got[0].Active) != 1 {
		t.Fatalf("uplinksOf: %+v", got)
	}
}

// A configuration read that fails for a moment keeps the running bot: its
// poller is not rebuilt (which would skip the group's history), so a
// command sent meanwhile is still answered. Only a missing configuration
// removes it.
func TestBotRunnerKeepsBotWhenConfigReadFails(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	agg := wsconfig.Default()
	agg.Basics.EventName = "SG"
	agg.Notifications.FeishuBot = &wsconfig.FeishuBot{Enabled: true, AppID: "cli_a1b2c3d4e5", Chat: "oc_aaaaaaaaaa", AppSecret: json.RawMessage(`{"$secret":{}}`)}
	var readErr error
	var apis []*botAPI
	r := &botRunner{
		scopes:  func(context.Context) ([]string, error) { return []string{"ev"}, nil },
		config:  func(context.Context, string) (wsconfig.Aggregate, error) { return agg, readErr },
		open:    func(string, string, json.RawMessage) (string, bool, error) { return "secretsecretsecret", true, nil },
		network: func(string, time.Time) feishubot.Network { return feishubot.Network{At: now} },
		uplinks: func(string, time.Time) ([]feishubot.Uplink, bool) { return nil, true },
		fiber:   func(string, time.Time) []feishubot.FiberDevice { return nil },
		newAPI:  func(bool, string, string) feishubot.API { a := &botAPI{}; apis = append(apis, a); return a },
		warn:    func(string, ...any) {},
		now:     func() time.Time { return now },
		loc:     time.UTC,
		bots:    map[string]*botState{},
	}
	ctx := context.Background()
	r.tick(ctx)
	readErr = errors.New("database is locked")
	r.tick(ctx)
	apis[0].msgs = []feishubot.Message{botMsg("om_1", 1, "SG 帮助")}
	readErr = nil
	r.tick(ctx)
	if len(apis) != 1 || len(apis[0].replies) != 1 {
		t.Fatalf("a failed read rebuilt the bot (%d clients) or lost the command (%q)", len(apis), apis[0].replies)
	}
	// The inspection card follows the Workspace's zone, also when only the
	// zone changed: the bot is not rebuilt for it.
	if got := r.zone(r.bots["ev"]); got != time.UTC {
		t.Fatalf("no zone set: %v", got)
	}
	agg.Basics.Timezone = "Asia/Tbilisi"
	r.tick(ctx)
	if got := r.zone(r.bots["ev"]); got.String() != "Asia/Tbilisi" || len(apis) != 1 {
		t.Fatalf("zone %v, %d clients", got, len(apis))
	}
	readErr = apperr.New(apperr.CodeNotFound, "workspace not found")
	r.tick(ctx)
	if len(r.bots) != 0 {
		t.Fatal("a Workspace without configuration kept its bot")
	}
}

// A multi-page network inspection is one reply with page buttons; a press
// from this Workspace's app turns the page, another app's press does not.
func TestBotRunnerPagesInspection(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	agg := wsconfig.Default()
	agg.Basics.EventName = "SG"
	agg.Notifications.FeishuBot = &wsconfig.FeishuBot{Enabled: true, AppID: "cli_a1b2c3d4e5", Chat: "oc_aaaaaaaaaa", AppSecret: json.RawMessage(`{"$secret":{}}`)}
	devs := make([]feishubot.Device, 80)
	for i := range devs {
		devs[i] = feishubot.Device{Name: fmt.Sprintf("sw-%02d", i), Address: fmt.Sprintf("10.0.0.%d", i+1), State: feishubot.StateUp}
	}
	var apis []*botAPI
	r := &botRunner{
		scopes:  func(context.Context) ([]string, error) { return []string{"ev"}, nil },
		config:  func(context.Context, string) (wsconfig.Aggregate, error) { return agg, nil },
		open:    func(string, string, json.RawMessage) (string, bool, error) { return "secretsecretsecret", true, nil },
		network: func(string, time.Time) feishubot.Network { return feishubot.Network{At: now, Devices: devs} },
		uplinks: func(string, time.Time) ([]feishubot.Uplink, bool) { return nil, true },
		fiber:   func(string, time.Time) []feishubot.FiberDevice { return nil },
		newAPI:  func(bool, string, string) feishubot.API { a := &botAPI{}; apis = append(apis, a); return a },
		warn:    func(string, ...any) {},
		now:     func() time.Time { return now },
		loc:     time.UTC,
		bots:    map[string]*botState{},
		pager:   feishubot.NewPager(func() time.Time { return now }),
	}
	ctx := context.Background()
	r.tick(ctx)
	apis[0].msgs = []feishubot.Message{botMsg("om_1", 1, "SG 网络巡检")}
	r.tick(ctx)
	if len(apis[0].replies) != 1 || !strings.Contains(apis[0].replies[0], "（1/") {
		t.Fatalf("replies %q", apis[0].replies)
	}
	raw, _ := json.Marshal(apis[0].cards[0])
	m := regexp.MustCompile(`"session":"([^"]+)"`).FindSubmatch(raw)
	if m == nil {
		t.Fatalf("no page button: %s", raw)
	}
	session := string(m[1])
	press := feishubot.CardAction{AppID: "cli_a1b2c3d4e5", ChatID: "oc_aaaaaaaaaa",
		Value: map[string]string{"action": feishubot.ActionPage, "ws": "ev", "session": session, "page": "2"}}
	if resp := r.handleCard(ctx, press); resp["card"] == nil {
		t.Fatalf("page press: %v", resp)
	}
	press.AppID = "cli_other00000"
	if resp := r.handleCard(ctx, press); resp["card"] != nil || resp["toast"] == nil {
		t.Fatalf("another app turned the page: %v", resp)
	}
}
