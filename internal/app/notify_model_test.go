package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// box is one simulated device; entities are "index class parent model".
type box struct {
	name, descr, oid string
	entities         []string
	// noChange: the agent has the ENTITY tables but no entLastChangeTime.
	noChange, firewall bool
	model              string
}

func (b box) table() map[string]snmptest.Value {
	str := func(s string) snmptest.Value { return snmptest.Value{Type: gosnmp.OctetString, Value: []byte(s)} }
	num := func(n int) snmptest.Value { return snmptest.Value{Type: gosnmp.Integer, Value: n} }
	t := map[string]snmptest.Value{
		"1.3.6.1.2.1.1.1.0": str(b.descr), "1.3.6.1.2.1.1.2.0": {Type: gosnmp.ObjectIdentifier, Value: "." + b.oid},
		"1.3.6.1.2.1.1.3.0": {Type: gosnmp.TimeTicks, Value: uint32(4000)}, "1.3.6.1.2.1.1.5.0": str(b.name), "1.3.6.1.2.1.2.1.0": num(1),
		"1.3.6.1.2.1.2.2.1.1.1": num(1), "1.3.6.1.2.1.2.2.1.2.1": str("Gi0/1"), "1.3.6.1.2.1.2.2.1.3.1": num(6),
		"1.3.6.1.2.1.2.2.1.7.1": num(1), "1.3.6.1.2.1.2.2.1.8.1": num(1), "1.3.6.1.2.1.31.1.1.1.1.1": str("Gi0/1"),
	}
	if len(b.entities) > 0 && !b.noChange {
		t["1.3.6.1.2.1.47.1.4.1.0"] = snmptest.Value{Type: gosnmp.TimeTicks, Value: uint32(100)}
	}
	for _, e := range b.entities {
		var i, class, in int
		var model string
		_, _ = fmt.Sscan(e, &i, &class, &in, &model)
		col := func(c int) string { return fmt.Sprintf("1.3.6.1.2.1.47.1.1.1.1.%d.%d", c, i) }
		t[col(4)], t[col(5)], t[col(13)], t[col(11)], t[col(7)] = num(in), num(class), str(model), str(fmt.Sprint(b.name, i)), str(fmt.Sprint("unit ", i))
	}
	return t
}

// Every device that V1 told the model of has it on its card, whatever the
// source: chassis, top-level entity, system description, product number.
// Without one the line stays empty, and the card is as fast as before.
func TestNewDeviceCardsTellTheModel(t *testing.T) {
	const cisco = "Cisco IOS Software, C2960X Software (C2960X-UNIVERSALK9-M), Version 15.0(2a)EX5"
	boxes := []box{
		{name: "single", descr: cisco, oid: "1.3.6.1.4.1.9.1.1208", entities: []string{"1 11 0", "1001 3 1 WS-C2960X-48FPS-L", "1003 6 1001 PWR-C2-640WAC"}, model: "WS-C2960X-48FPS-L"},
		{name: "stack", descr: cisco, oid: "1.3.6.1.4.1.9.1.1208", entities: []string{"1 11 0", "1001 3 1 C9300-48P", "2001 3 1 C9300-24T", "3001 3 1 C9300-48P"}, model: "C9300-48P / C9300-24T"},
		{name: "modular", descr: "Cisco NX-OS(tm) n7000", oid: "1.3.6.1.4.1.9.12.3.1.3.612", entities: []string{"149 3 0 N7K-C7010", "22 9 149 N7K-SUP2"}, model: "N7K-C7010"},
		{name: "top", descr: "Switch", oid: "1.3.6.1.4.1.4881.1.1.10", entities: []string{"1 1 0 S5750C-28GT4XS-H", "2 10 1 port"}, model: "S5750C-28GT4XS-H"},
		{name: "small", descr: "CBS350-24P-4G 24-Port Gigabit PoE Managed Switch", oid: "1.3.6.1.4.1.9.6.1.1004.28.5", model: "CBS350-24P-4G"},
		{name: "old", descr: "Cisco Internetwork Operating System Software", oid: "1.3.6.1.4.1.9.1.359", model: "catalyst2950t24"},
		{name: "hillstone", descr: "Hillstone Security Appliance SG-6000-E3965", oid: "1.3.6.1.4.1.28557.1.126", firewall: true, model: "SG-6000-E3965"},
		{name: "fortigate", oid: "1.3.6.1.4.1.12356.15", entities: []string{"1 3 0 FGT_501E"}, noChange: true, firewall: true, model: "FGT_501E"},
		{name: "nameless", descr: "Switch", oid: "1.3.6.1.4.1.4881.1.1.11"},
	}
	t.Setenv("MODEL_TEST_COMMUNITY", "public-test")
	var targets []map[string]any
	for i, b := range boxes {
		agent, err := snmptest.Listen(fmt.Sprintf("127.0.0.%d:0", 11+i), "public-test", b.table())
		if err != nil {
			t.Fatal(err)
		}
		defer agent.Close()
		at := netip.MustParseAddrPort(agent.Addr().String())
		kind, role, caps := "switch", "access", []string{"ifmib", "lag", "entity", "stackwise"}
		if b.firewall {
			kind, role, caps = "firewall", "firewall", []string{"ifmib"}
		}
		targets = append(targets, map[string]any{"address": at.Addr().String(), "port": at.Port(), "kind": kind, "role": role, "credential": "snmp", "capabilities": caps})
	}
	dir := t.TempDir()
	file, _ := json.Marshal(map[string]any{"workspaces": []any{map[string]any{"workspace_id": "w", "allowed_cidrs": []string{"127.0.0.0/24"},
		"credentials": map[string]any{"snmp": map[string]any{"version": "2c", "community_env": "MODEL_TEST_COMMUNITY"}}, "targets": targets}}})
	cfg := config.Default()
	cfg.DataDir, cfg.Listen, cfg.PrometheusURL = filepath.Join(dir, "data"), "127.0.0.1:0", "http://127.0.0.1:1"
	testutil.Database(t, cfg.DatabasePath())
	cfg.ShadowCollectionApproved, cfg.CollectionEnabled, cfg.CollectionFile = true, true, filepath.Join(dir, "collection.json")
	if err := os.WriteFile(cfg.CollectionFile, file, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', '2026-11-30T00:00:00Z')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { a.runCollection(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	ep, _ := notify.ParseWebhook("abcdef123456")
	cards := ""
	s := &notify.Service{Store: a.Store, Devices: a.alertDevices,
		Transport: cardFunc(func(c map[string]any) {
			cards += c["card"].(map[string]any)["elements"].([]any)[0].(map[string]any)["content"].(string) + "\n"
		}),
		Scopes:  func(context.Context) ([]notify.Scope, error) { return []notify.Scope{{ID: "w", Active: true}}, nil },
		Signals: func(string, time.Time) []notify.Signal { return nil },
		Channel: func(context.Context, string) (notify.Channel, error) {
			return notify.Channel{Enabled: true, Endpoint: ep, Timezone: "UTC", Rules: notify.Rules{Enabled: map[string]bool{notify.CategoryArrival: true}}}, nil
		}}
	seen := map[string]time.Time{}
	told := func(b box) bool { return strings.Contains(cards, b.name) }
	for end := time.Now().Add(80 * time.Second); len(seen) < len(boxes); time.Sleep(100 * time.Millisecond) {
		now := time.Now()
		if now.After(end) {
			t.Fatalf("cards for %d of %d devices: %s", len(seen), len(boxes), cards)
		}
		list, err := a.alertDevices(ctx, "w")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Tick(ctx, now); err != nil {
			t.Fatal(err)
		}
		for _, d := range list {
			for _, b := range boxes {
				if first, ok := seen[b.name]; d.Name == b.name && !ok {
					seen[b.name] = now
				} else if ok && d.Name == b.name && !told(b) && now.Sub(first) > 45*time.Second {
					t.Fatalf("no card of %s after %s", b.name, now.Sub(first))
				}
			}
		}
	}
	for end := time.Now().Add(45 * time.Second); time.Now().Before(end) && strings.Count(cards, "🖥") < len(boxes); time.Sleep(100 * time.Millisecond) {
		if err := s.Tick(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for i, b := range boxes {
		addr := fmt.Sprintf("127.0.0.%d", 11+i)
		one := "🖥 设备：" + b.name + "\n🌐 IP：" + addr + "\n🔧 型号：" + b.model + "\n"
		many := "🖥 " + b.name + " (" + addr + "、" + b.model + ")\n"
		if b.model == "" {
			many = "🖥 " + b.name + " (" + addr + ")\n"
		}
		if !strings.Contains(cards, one) && !strings.Contains(cards, many) {
			t.Errorf("%s: want model %q in\n%s", b.name, b.model, cards)
		}
	}
}
