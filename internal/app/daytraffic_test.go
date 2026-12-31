package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// Where a part of the traffic of a day could not be read, the report says so
// beside what was read, instead of giving the rest as the whole day.
func TestDayTellsOfTrafficNotRead(t *testing.T) {
	loc := notify.Location("")
	day := time.Now().In(loc).AddDate(0, 0, -1)
	noon := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, loc)
	var broken atomic.Bool
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		start, _ := strconv.ParseFloat(r.FormValue("start"), 64)
		if !strings.Contains(r.FormValue("query"), "ifHC") || start == 0 {
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
			return
		}
		if broken.Load() && start >= float64(noon.Unix()) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"status":"error","errorType":"timeout","error":"query timed out"}`)
			return
		}
		end, _ := strconv.ParseFloat(r.FormValue("end"), 64)
		step, _ := strconv.ParseFloat(r.FormValue("step"), 64)
		var values []string
		for at := start; at <= end; at += step {
			values = append(values, fmt.Sprintf(`[%.0f,"8000000"]`, at))
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[%s]}]}}`, strings.Join(values, ","))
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
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen, cfg.PrometheusURL = "127.0.0.1:0", prom.URL
	cfg.InfraEnabled, cfg.InfraFile = true, write("infra.json", `{"workspaces":[{"workspace_id":"w","firewall":{"name":"FW","vip":"10.0.0.254","ha_mode":"none","units":[]},
		"isp":{"auto_discovery":true,"discovery_targets":["10.0.0.254"],"lines":[{"name":"eth0"}],"capacity":[]},"gateways":[],"resources":[]}]}`)
	cfg.MonitorEnabled, cfg.MonitorFile = true, write("monitor.json", `{"workspaces":{"w":{"targets":[],"custom":{}}}}`)
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, err := Open(ctx, cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := a.Store.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
			t.Fatal(err)
		}
	}
	const since = "2026-01-01T00:00:00.000000000Z"
	exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', ?)`, since)
	exec(`INSERT INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at) VALUES ('w', 'fw', 'firewall', 'firewall', 'verified', 'active', 'FW', ?, ?)`, since, since)
	exec(`INSERT INTO management_addresses (workspace_id, device_id, address, source, valid_from) VALUES ('w', 'fw', '10.0.0.254', 'snmp', ?)`, since)
	exec(`INSERT INTO ports (workspace_id, device_id, id, name_key, display_name, kind, state, created_at, updated_at) VALUES ('w', 'fw', 'p2', 'eth0', 'eth0', 'physical', 'present', ?, ?)`, since, since)
	exec(`INSERT INTO port_index_map (workspace_id, device_id, port_id, if_index, boot_epoch, valid_from) VALUES ('w', 'fw', 'p2', 2, 'b', ?)`, since)
	a.applyInfraFile(ctx)
	if !a.Infra.SubmitWAN("w", infra.WANReport{Target: "10.0.0.254", At: time.Now(), Complete: true, Confirmed: true, DeviceID: "fw", Ports: map[int]string{2: "p2"},
		Interfaces: []snmp.IfRow{{IfIndex: 2, Name: "eth0", Descr: "eth0"}}, Evidence: snmp.WANEvidence{Addresses: []snmp.IPAddrRow{{Address: "192.168.100.2", IfIndex: 2, Mask: "255.255.255.0"}}}}) {
		t.Fatal("report not taken")
	}
	if err := a.Infra.Refresh(ctx, "w"); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE infra_wan_inventory SET body = json_set(body, '$.lines[0].valid_from', ?, '$.history', json('[]'))`, since)
	read := func() incident.Day {
		t.Helper()
		_, body, err := a.Incidents.Day(ctx, "w", day.Format(time.DateOnly))
		if err != nil {
			t.Fatal(err)
		}
		var d incident.Day
		if err := json.Unmarshal(body.Report, &d); err != nil {
			t.Fatal(err)
		}
		if len(d.Lines) != 1 || d.Lines[0].PeakIn == nil || *d.Lines[0].PeakIn != 8e6 {
			t.Fatalf("%+v", d.Lines)
		}
		return d
	}
	if d := read(); slices.ContainsFunc(d.Missing, func(s string) bool { return strings.HasPrefix(s, "wan") }) {
		t.Errorf("a whole day: %v", d.Missing)
	}
	broken.Store(true)
	if d := read(); !slices.Contains(d.Missing, "wan_part") {
		t.Errorf("half a day: %v", d.Missing)
	}
}
