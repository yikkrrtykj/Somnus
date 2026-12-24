package app

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// The infra section as the pages write it from an empty draft: a firewall
// address, then a line with its name and bandwidth (web/e2e/
// config-devices.spec.ts writes the same). The interface and the gateway
// are found, and the gateway and the line's own address are pinged, also
// right after a restart.
func TestLineFilledInByNameIsFoundAndPinged(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer prom.Close()
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	section := func(auto bool, line string) string {
		return fmt.Sprintf(`{"workspaces":[{"workspace_id":"w","firewall":{"name":"FW","vip":"10.0.0.254","ha_mode":"none","units":[]},
			"isp":{"auto_discovery":%t,"discovery_targets":["10.0.0.254"],"lines":[%s],"capacity":[{"isp":"eth0","down_mbps":500,"up_mbps":100,"source":"contract"}]},
			"gateways":[],"resources":[]}]}`, auto, line)
	}
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen = "127.0.0.1:0"
	cfg.PrometheusURL = prom.URL
	cfg.InfraEnabled, cfg.InfraFile = true, write("infra.json", section(true, `{"name":"eth0"}`))
	cfg.MonitorEnabled, cfg.MonitorFile = true, write("monitor.json", `{"workspaces":{"w":{"targets":[],"custom":{}}}}`)
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	open := func() *App {
		a, err := Open(ctx, cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	pings := func(a *App) string {
		a.applyInfraFile(ctx)
		a.applyMonitorFile(ctx)
		c, _ := a.Ping.Config("w")
		var out []string
		for _, x := range c.Targets {
			out = append(out, fmt.Sprintf("%s %s %s auto=%t", x.Job, x.Name, x.Address, x.Auto))
		}
		return strings.Join(out, "; ")
	}
	a := open()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', '2026-11-30T00:00:00Z')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := pings(a); got != "" {
		t.Fatalf("before the firewall was read: %s", got)
	}
	// A WatchGuard: physical names only, and a WAN address that is not a
	// public one.
	if !a.Infra.SubmitWAN("w", infra.WANReport{Target: "10.0.0.254", At: time.Now(), Complete: true, Confirmed: true, DeviceID: "fw", Ports: map[int]string{2: "p2", 3: "p3"},
		Interfaces: []snmp.IfRow{{IfIndex: 2, Name: "eth0", Descr: "eth0"}, {IfIndex: 3, Name: "eth1", Descr: "eth1"}},
		Evidence: snmp.WANEvidence{Addresses: []snmp.IPAddrRow{{Address: "192.168.100.2", IfIndex: 2, Mask: "255.255.255.0"}, {Address: "10.0.0.254", IfIndex: 3, Mask: "255.255.255.0"}},
			Routes: []snmp.DefaultRoute{{NextHop: "192.168.100.1", IfIndex: 2, Table: "cidr"}}}}) {
		t.Fatal("report not taken")
	}
	if err := a.Infra.Refresh(ctx, "w"); err != nil {
		t.Fatal(err)
	}
	const want = "infra-isp-ping eth0 192.168.100.1 auto=true; infra-wan-ping eth0 192.168.100.2 auto=true"
	if got := pings(a); got != want {
		t.Fatalf("found line: %q", got)
	}
	a.Close()
	a = open()
	defer a.Close()
	if got := pings(a); got != want {
		t.Fatalf("after a restart: %q", got)
	}
	// Not looked for any more: gone from the plan.
	write("infra.json", section(false, `{"name":"eth0"}`))
	if got := pings(a); got != "" {
		t.Fatalf("search switched off: %q", got)
	}
	// A typed address is pinged without the firewall being read.
	write("infra.json", section(false, `{"name":"eth0","wan_ip":"203.0.113.7"}`))
	if got := pings(a); got != "infra-wan-ping eth0 203.0.113.7 auto=true" {
		t.Fatalf("typed address: %q", got)
	}
}
