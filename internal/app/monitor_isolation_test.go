package app

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// A players section that one Workspace gets wrong must hold back only that
// Workspace: the others still apply their plan.
func TestMonitorPlanErrorStaysInItsWorkspace(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer prom.Close()
	dir := t.TempDir()
	monitorFile := filepath.Join(dir, "monitor.json")
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen = "127.0.0.1:0"
	cfg.PrometheusURL = prom.URL
	cfg.MonitorEnabled = true
	cfg.MonitorFile = monitorFile
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Store.Write(context.Background(), func(tx *sql.Tx) error {
		for _, id := range []string{"good", "bad"} {
			if _, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES (?, ?, 'live', 'active', '2026-11-30T00:00:00Z')`, id, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	body := `{"workspaces":{
		"good":{"targets":[{"job":"infra-core-ping","address":"192.0.2.1","name":"core"}],"custom":{}},
		"bad":{"targets":[{"job":"infra-core-ping","address":"192.0.2.2","name":"core"}],"custom":{},"players":{"no_such_field":1}}}}`
	if err := os.WriteFile(monitorFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	a.applyMonitorFile(context.Background())
	if pc, ok := a.Ping.Config("good"); !ok || len(pc.Targets) != 1 {
		t.Fatalf("a valid Workspace was frozen by another Workspace's bad plan: %+v %v", pc.Targets, ok)
	}
	if _, ok := a.Ping.Config("bad"); ok {
		t.Fatal("the rejected plan was applied")
	}
	if l, _ := a.Loaded.Get("ping", "bad"); l.Error != "monitor_plan_rejected" {
		t.Fatalf("bad Workspace error = %+v", l)
	}
	if l, _ := a.Loaded.Get("ping", "good"); l.Error != "" {
		t.Fatalf("good Workspace error = %+v", l)
	}
}
