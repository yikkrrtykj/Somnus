package app

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// V2.0-E E3: each category comes from its own Ping group; a result past
// its valid_until, out of scope or without a verdict is unknown.
func TestPingSignalsIsolationAndValidity(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	future, past := timefmt.Format(now.Add(5*time.Second)), timefmt.Format(now.Add(-time.Second))
	res := func(key, group, state, scope string, until *string) ping.Result {
		return ping.Result{Target: ping.Target{Key: key, Group: group, Name: key, Scope: scope, Team: 1, Seat: 2}, State: state, ValidUntil: until}
	}
	v := &ping.View{ValidUntil: future, Targets: []ping.Result{
		res("core", ping.GroupCore, "down", "ok", &future),
		res("p1", ping.GroupPlayer, "down", "ok", &future),
		res("ap1", ping.GroupAP, "up", "ok", &future),
		res("isp", ping.GroupISP, "down", "ok", &past),
		res("srv", ping.GroupServer, "down", "held_by_other_workspace", &future),
		res("fw", ping.GroupFirewallVIP, "degraded", "ok", &future),
		res("x", ping.GroupStage, "unknown", "ok", &future),
	}}
	got := map[string]notify.Signal{}
	for _, s := range pingSignals(v, now) {
		got[s.Key] = s
	}
	want := map[string][2]string{
		"infra:core":  {notify.CategoryInfra, "problem"},
		"ap_icmp:ap1": {notify.CategoryAPICMP, "ok"}, "infra:isp": {notify.CategoryInfra, "unknown"},
		"infra:srv": {notify.CategoryInfra, "unknown"}, "infra:fw": {notify.CategoryInfra, "ok"}, "infra:x": {notify.CategoryInfra, "unknown"},
		"isp_bandwidth:quality:isp": {notify.CategoryISPBandwidth, "unknown"},
	}
	for k, w := range want {
		s, ok := got[k]
		if !ok || s.Category != w[0] || string(s.Status) != w[1] {
			t.Fatalf("%s: got %+v want %v", k, s, w)
		}
	}
	// V1: a device added on the Ping page itself raises no alert.
	own := res("custom:1", ping.GroupCustom, "down", "ok", &future)
	own.Origin = ping.OriginCustom
	// Nor the outside address of the firewall, answered before or not.
	if s := pingSignals(&ping.View{ValidUntil: future, Targets: []ping.Result{own, res("nas", ping.GroupCustom, "down", "ok", &future), res("wan", ping.GroupWAN, "down", "ok", &future)}}, now); len(s) != 1 || s[0].Key != "infra:nas" {
		t.Fatalf("custom signals %+v", s)
	}
	// The screens still say up: a lost probe counts for the alerts already.
	lost := res("sw", ping.GroupStage, "up", "ok", &future)
	lost.Lost = true
	if s := pingSignals(&ping.View{ValidUntil: future, Targets: []ping.Result{lost}}, now); len(s) != 1 || s[0].Status != notify.StatusProblem || s[0].Detail["reason"] != "newest_probe_failed" {
		t.Fatalf("lost probe: %+v", s)
	}
	// A player offline shows on the event screen only.
	if len(got) != len(want) {
		t.Fatalf("signals %+v", got)
	}
	// An expired view makes every target unknown.
	v.ValidUntil = past
	for _, s := range pingSignals(v, now) {
		if s.Status != notify.StatusUnknown {
			t.Fatalf("expired view produced %s for %s", s.Status, s.Key)
		}
	}
}

func TestChannelDefaultsAndDisabledWithoutWebhook(t *testing.T) {
	agg := wsconfig.Default()
	ch, err := channelOf(agg, "ws", nil)
	if err != nil || ch.Enabled {
		t.Fatalf("default channel must be off: %+v %v", ch, err)
	}
	if !ch.Rules.Enabled[notify.CategoryInfra] || !ch.Rules.Enabled[notify.CategoryAPICMP] || !ch.Rules.Enabled[notify.CategoryAPController] {
		t.Fatalf("default categories: %v", ch.Rules.Enabled)
	}
	agg.Notifications.Feishu.Enabled = true // no webhook: evaluation only
	if ch, _ = channelOf(agg, "ws", nil); ch.Enabled {
		t.Fatal("enabled without webhook")
	}
}

// A category list saved before the V1-parity alerts existed still
// evaluates them; one saved with every category known is taken as is.
func TestChannelEnablesNewCategoriesForOlderSavedList(t *testing.T) {
	agg := wsconfig.Default()
	agg.Notifications.Feishu.Categories = []string{notify.CategoryInfra, "player_ping"}
	ch, err := channelOf(agg, "ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{notify.CategoryInfra, notify.CategoryISPBandwidth, notify.CategoryWANData, notify.CategoryResource} {
		if !ch.Rules.Enabled[c] {
			t.Errorf("%s off for an older saved list: %v", c, ch.Rules.Enabled)
		}
	}
	if ch.Rules.Enabled["player_ping"] {
		t.Errorf("the retired player alert is on: %v", ch.Rules.Enabled)
	}
	if ch.Rules.Enabled[notify.CategoryAPICMP] || ch.Rules.Enabled[notify.CategoryAPController] {
		t.Errorf("a category the user left out came back: %v", ch.Rules.Enabled)
	}
	agg.Notifications.Feishu.KnownCategories = notify.Categories
	if ch, _ = channelOf(agg, "ws", nil); ch.Rules.Enabled[notify.CategoryISPBandwidth] {
		t.Errorf("a new category the user turned off came back: %v", ch.Rules.Enabled)
	}
}

func TestNewNotifyStandaloneOptInAndLifecycle(t *testing.T) {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws1")
	ep, err := notify.ParseWebhook("abcdef123456")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ShadowMode = false
	cfg.DeployMode = "standalone"
	cfg.NotificationsEnabled = false

	a := &App{Config: cfg, Store: st, Logger: logging.New(io.Discard, slog.LevelInfo)}
	a.newNotify()
	if _, ok := a.Notify.Transport.(notify.Refuse); !ok {
		t.Fatalf("expected Refuse transport when notifications_enabled=false, got %T", a.Notify.Transport)
	}
	a.Notify.Channel = func(context.Context, string) (notify.Channel, error) {
		return notify.Channel{Enabled: true, Endpoint: ep, Language: "zh-CN", Rules: notify.Rules{}}, nil
	}
	d, err := a.Notify.Test(context.Background(), "ws1", "admin", time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if d.State != notify.DeliverySuppressedDisabled {
		t.Fatalf("want suppressed_disabled when NotificationsEnabled=false, got %+v", d)
	}

	cfg.NotificationsEnabled = true
	a2 := &App{Config: cfg, Store: st, Logger: logging.New(io.Discard, slog.LevelInfo)}
	a2.newNotify()
	if _, ok := a2.Notify.Transport.(*notify.HTTPSender); !ok {
		t.Fatalf("expected HTTPSender when shadow=false and notifications_enabled=true, got %T", a2.Notify.Transport)
	}
	lc, err := a2.notifyLifecycle(context.Background(), "ws1")
	if err != nil || lc.State == "" || lc.Generation < 1 {
		t.Fatalf("notifyLifecycle failed: %+v err=%v", lc, err)
	}
}

// Restored data brings its Feishu switch along: nothing is sent on it until
// a person says so, also after a restart.
func TestRestoredDataSendsNothingUntilConfirmed(t *testing.T) {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws1")
	ctx := context.Background()
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`PRAGMA application_id = 0x4d563252`) // as backup-restore leaves it
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ep, err := notify.ParseWebhook("abcdef123456")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ShadowMode, cfg.DeployMode = false, "standalone"
	posts := 0
	start := func() *App {
		a := &App{Config: cfg, Store: st, Logger: logging.New(io.Discard, slog.LevelInfo)}
		a.newNotify()
		a.Notify.Transport = postFunc(func() { posts++ })
		a.Notify.Channel = func(context.Context, string) (notify.Channel, error) {
			return notify.Channel{Enabled: true, Endpoint: ep, Language: "zh-CN"}, nil
		}
		if err := a.holdRestored(ctx); err != nil {
			t.Fatal(err)
		}
		return a
	}
	for range 2 {
		a := start()
		d, err := a.Notify.Test(ctx, "ws1", "admin", time.Now())
		if err != nil || d.State != notify.DeliverySuppressedDisabled || a.Notify.Sending() != "held" || posts != 0 {
			t.Fatalf("restored data sent: %+v %v sending=%s posts=%d", d, err, a.Notify.Sending(), posts)
		}
	}
	a := start()
	if err := a.resumeSending(ctx); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*App{a, start()} {
		if d, err := a.Notify.Test(ctx, "ws1", "admin", time.Now()); err != nil || d.State != notify.DeliverySent || a.Notify.Sending() != "on" {
			t.Fatalf("confirmed data does not send: %+v %v", d, err)
		}
	}
	if posts != 2 {
		t.Fatalf("posts = %d", posts)
	}
}

type postFunc func()

func (f postFunc) Post(context.Context, notify.Endpoint, string, map[string]any) error {
	f()
	return nil
}

// A switch or firewall that is typed in and answers Ping before SNMP reads
// it is listed for the new device cards as such; what is in the inventory,
// does not answer, or is no device of its own is not.
func TestUnreadDevices(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	future := timefmt.Format(now.Add(5 * time.Second))
	res := func(name, group, addr, state string) ping.Result {
		return ping.Result{Target: ping.Target{Key: name, Group: group, Name: name, Address: addr, Scope: "ok"}, State: state, ValidUntil: &future}
	}
	bound := res("bound", ping.GroupCore, "10.0.0.2", "up")
	bound.DeviceID = "d2"
	own := res("own", ping.GroupStage, "10.0.0.3", "up")
	own.Origin = ping.OriginCustom
	v := &ping.View{ValidUntil: future, Targets: []ping.Result{
		res("new", ping.GroupStage, "10.0.0.1", "up"), bound, own,
		res("read", ping.GroupDistribution, "10.0.0.4", "up"), res("off", ping.GroupDistribution, "10.0.0.5", "down"),
		res("unit", ping.GroupFirewallUnit, "10.0.0.6", "up"), res("server", ping.GroupServer, "10.0.0.7", "up"), res("ap", ping.GroupAP, "10.0.0.8", "up"),
	}}
	got := unreadDevices(v, map[string]bool{"10.0.0.4": true}, now)
	if len(got) != 1 || got[0] != (notify.Device{ID: "at:10.0.0.1", Name: "new", Address: "10.0.0.1", Unread: true}) {
		t.Fatalf("unread devices: %+v", got)
	}
	v.ValidUntil = timefmt.Format(now.Add(-time.Second))
	if got := unreadDevices(v, nil, now); len(got) != 0 {
		t.Fatalf("an old view lists %+v", got)
	}
}

// While nothing at all is read, the lines are not blamed for it. When only the
// pings stopped, a line without traffic data is a fault of its own.
func TestStoppedMonitorBlamesNoLine(t *testing.T) {
	line := notify.Signal{Key: "wan_data:1", Class: notify.ClassWANData, Status: notify.StatusProblem}
	port := notify.Signal{Key: "infra:1", Class: notify.ClassDevice, Status: notify.StatusProblem}
	self := func(st notify.Status, why string) notify.Signal {
		return notify.Signal{Class: notify.ClassMonitorData, Status: st, Detail: map[string]string{notify.DetailStopped: why}}
	}
	for _, c := range []struct {
		self notify.Signal
		want notify.Status
	}{
		{self(notify.StatusProblem, notify.StoppedPrometheus), notify.StatusUnknown},
		{self(notify.StatusProblem, notify.StoppedMonitor), notify.StatusUnknown},
		{self(notify.StatusProblem, notify.StoppedProbe), notify.StatusProblem},
		{self(notify.StatusOK, ""), notify.StatusProblem},
	} {
		out := blameMonitor([]notify.Signal{line, port, c.self})
		if out[0].Status != c.want || out[1].Status != notify.StatusProblem || out[2].Status != c.self.Status {
			t.Errorf("%v: %+v", c.self.Detail, out)
		}
	}
}
