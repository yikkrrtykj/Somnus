package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/discover"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// A range in the collection section is enough to monitor its switches:
// they reach SNMP collection, Ping and the infrastructure list, while the
// empty addresses reach none of them.
func TestFoundSwitchesAreMonitored(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer prom.Close()
	t.Setenv("DISCOVERY_TEST_COMMUNITY", "public-test")
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	collection := func(ranges string) string {
		return `{"workspaces":[{"workspace_id":"w","allowed_cidrs":["10.20.0.10/32"],"credentials":{"snmp":{"version":"2c","community_env":"DISCOVERY_TEST_COMMUNITY"}},
			"targets":[{"address":"10.20.0.10","kind":"switch","role":"core","credential":"snmp","capabilities":["ifmib"]}],
			"discovery":{"ranges":["` + ranges + `"],"credential":"snmp"}}]}`
	}
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen = "127.0.0.1:0"
	cfg.PrometheusURL = prom.URL
	cfg.ShadowCollectionApproved = true
	cfg.CollectionEnabled, cfg.CollectionFile = true, write("collection.json", collection("10.20.0.10-40"))
	cfg.InfraEnabled, cfg.InfraFile = true, write("infra.json", `{"workspaces":[{"workspace_id":"w","isp":{"auto_discovery":false,"discovery_targets":[],"wan_keywords":[],"lines":[]},
		"gateways":[{"name":"core","kind":"core","address":"10.20.0.10"},{"name":"SW-11","kind":"stage","address":"10.20.0.99"}],"resources":[]}]}`)
	cfg.MonitorEnabled, cfg.MonitorFile = true, write("monitor.json", `{"workspaces":{"w":{"targets":[{"job":"infra-core-ping","address":"10.20.0.10","name":"core"},
		{"job":"infra-dist-ping","address":"10.20.0.12","name":"named by hand"}],"custom":{}}}}`)
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', '2026-11-30T00:00:00Z')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Finder.Probe = func(_ context.Context, ip netip.Addr, _ snmp.Credentials) (discover.Identity, error) {
		switch ip.String() {
		case "10.20.0.11", "10.20.0.12", "172.16.4.2":
			return discover.Identity{Descr: "Ruijie Ethernet Switch", Name: "SW-" + ip.String()[strings.LastIndex(ip.String(), ".")+1:]}, nil
		}
		return discover.Identity{}, errors.New("no response")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.applyInfraFile(ctx)
	a.applyMonitorFile(ctx)
	a.applyCollectionFile(ctx)
	view := func() string {
		snmpT := map[string]bool{}
		for _, ts := range a.Collection.Targets("w") {
			snmpT[ts.Key.Target] = true
		}
		var gw, pings []string
		a.applyMu.Lock()
		for _, g := range a.last.infra["w"].Gateways {
			gw = append(gw, g.Name+"@"+g.Address)
		}
		a.applyMu.Unlock()
		pc, _ := a.Ping.Config("w")
		for _, x := range pc.Targets {
			pings = append(pings, x.Name+"@"+x.Address)
		}
		return fmt.Sprintf("snmp %d; infra %v; ping %v", len(snmpT), gw, pings)
	}
	before := "snmp 1; infra [core@10.20.0.10 SW-11@10.20.0.99]; ping [core@10.20.0.10 named by hand@10.20.0.12]"
	if got := view(); got != before {
		t.Fatalf("before the sweep: %s", got)
	}
	done := make(chan struct{})
	go func() { a.Finder.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	wait := func(want string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); view() != want; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("got  %s\nwant %s", view(), want)
			}
		}
	}
	// A name already used by another device gets the address.
	wait("snmp 3; infra [core@10.20.0.10 SW-11@10.20.0.99 SW-11 (10.20.0.11)@10.20.0.11 SW-12@10.20.0.12]; " +
		"ping [core@10.20.0.10 named by hand@10.20.0.12 SW-11@10.20.0.11]")
	if n := len(a.last.collection["w"].Targets); n != 1 {
		t.Fatalf("found switches were written into the configuration: %d targets", n)
	}
	if a.discoveryOnlySwept("w") {
		t.Fatal("a Workspace with devices listed by hand counts as range only")
	}

	// A stage range: the same switch, now with the stage switches.
	write("collection.json", strings.Replace(collection("10.20.0.10-40"), `"ranges":`, `"stage_ranges":["10.20.0.11"],"ranges":`, 1))
	a.applyFoundSwitches(ctx)
	stage := func() (kind string, group bool) {
		a.applyMu.Lock()
		for _, g := range a.last.infra["w"].Gateways {
			if g.Address == "10.20.0.11" {
				kind = g.Kind
			}
		}
		a.applyMu.Unlock()
		pc, _ := a.Ping.Config("w")
		for _, x := range pc.Targets {
			group = group || x.Address == "10.20.0.11" && x.Stage
		}
		return kind, group
	}
	if kind, group := stage(); kind != "stage" || !group {
		t.Fatalf("stage range: kind %q, stage group %v", kind, group)
	}

	// Another event, another network.
	write("collection.json", collection("172.16.4.0/28"))
	a.applyFoundSwitches(ctx)
	wait("snmp 2; infra [core@10.20.0.10 SW-11@10.20.0.99 SW-2@172.16.4.2]; ping [core@10.20.0.10 named by hand@10.20.0.12 SW-2@172.16.4.2]")
}

// Three Workspaces: "hand" lists its switch by hand on the infrastructure
// page, "range" has nothing but an address range that covers it, and "off"
// has neither.
func TestRangeOnlyWorkspaceIsMonitoredAndLeavesOthersDevices(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer prom.Close()
	t.Setenv("DISCOVERY_TEST_COMMUNITY", "public-test")
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen = "127.0.0.1:0"
	cfg.PrometheusURL = prom.URL
	cfg.ShadowCollectionApproved = true
	cfg.CollectionEnabled, cfg.CollectionFile = true, write("collection.json", `{"workspaces":[{"workspace_id":"range","allowed_cidrs":[],
		"credentials":{"snmp":{"version":"2c","community_env":"DISCOVERY_TEST_COMMUNITY"}},"targets":[],"discovery":{"ranges":["10.20.0.10-40"],"credential":"snmp"}}]}`)
	cfg.InfraEnabled, cfg.InfraFile = true, write("infra.json", `{"workspaces":[{"workspace_id":"hand","isp":{"auto_discovery":false,"discovery_targets":[],"wan_keywords":[],"lines":[]},
		"gateways":[{"name":"stage","kind":"stage","address":"10.20.0.12"}],"resources":[]}]}`)
	cfg.MonitorEnabled, cfg.MonitorFile = true, write("monitor.json", `{"workspaces":{"hand":{"targets":[{"job":"infra-dist-ping","address":"10.20.0.13","name":"pinged"}],"custom":{}}}}`)
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('hand','h','live','active','2026-11-30T00:00:00Z'),
			('range','r','live','active','2026-11-30T00:00:00Z'),('off','o','live','active','2026-11-30T00:00:00Z')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Finder.Probe = func(_ context.Context, ip netip.Addr, _ snmp.Credentials) (discover.Identity, error) {
		switch ip.String() {
		case "10.20.0.11", "10.20.0.12", "10.20.0.13":
			return discover.Identity{Descr: "Ruijie Ethernet Switch", Name: "SW-" + ip.String()[strings.LastIndex(ip.String(), ".")+1:]}, nil
		}
		return discover.Identity{}, errors.New("no response")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.applyInfraFile(ctx)
	a.applyMonitorFile(ctx)
	a.applyCollectionFile(ctx)
	view := func(ws string) string {
		var gw, pings []string
		a.applyMu.Lock()
		for _, g := range a.last.infra[ws].Gateways {
			gw = append(gw, g.Address)
		}
		a.applyMu.Unlock()
		pc, _ := a.Ping.Config(ws)
		for _, x := range pc.Targets {
			pings = append(pings, x.Address)
		}
		return fmt.Sprintf("snmp %d infra %v ping %v", len(a.Collection.Targets(ws)), gw, pings)
	}
	done := make(chan struct{})
	go func() { a.Finder.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for end := time.Now().Add(10 * time.Second); !strings.Contains(view("range"), "ping [10.20.0.11]"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("range only: %s", view("range"))
		}
	}
	if got := view("range"); !strings.Contains(got, "infra [10.20.0.11] ping [10.20.0.11]") || strings.HasPrefix(got, "snmp 0") {
		t.Errorf("range only: %s", got)
	}
	if got := view("hand"); got != "snmp 0 infra [10.20.0.12] ping [10.20.0.13]" {
		t.Errorf("by hand: %s", got)
	}
	if got := view("off"); got != "snmp 0 infra [] ping []" {
		t.Errorf("off: %s", got)
	}
	// Its own monitor section stays "off" for the configuration checks.
	if l, _ := a.Loaded.Get("ping", "range"); l.Configured || !a.pingOnlyFound("range") || a.pingOnlyFound("hand") {
		t.Errorf("loaded %+v", l)
	}
}
