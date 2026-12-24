package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// TestInfraKeepsPlanWhenStatusUnreadable: a Workspace whose status cannot
// be read keeps the infra plan it runs with; only a Workspace that is
// really inactive leaves the plan.
func TestInfraKeepsPlanWhenStatusUnreadable(t *testing.T) {
	dir := t.TempDir()
	infraFile := filepath.Join(dir, "infra.json")
	if err := os.WriteFile(infraFile, []byte(`{"workspaces":[{"workspace_id":"demo"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen = "127.0.0.1:0"
	cfg.PrometheusURL = "http://127.0.0.1:1"
	cfg.InfraEnabled = true
	cfg.InfraFile = infraFile
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), cfg, logging.New(io.Discard, slog.LevelWarn), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	status := map[string]bool{"demo": true}
	var readErr error
	a.activeCheck = func(_ context.Context, ws string) (bool, error) { return status[ws], readErr }

	a.applyInfraFile(context.Background())
	if got := a.Infra.Workspaces(); !slices.Equal(got, []string{"demo"}) {
		t.Fatalf("active Workspace not planned: %v", got)
	}
	readErr = errors.New("database is locked")
	a.applyInfraFile(context.Background())
	if got := a.Infra.Workspaces(); !slices.Equal(got, []string{"demo"}) {
		t.Fatalf("status read failure removed the infra plan: %v", got)
	}
	readErr, status["demo"] = nil, false
	a.applyInfraFile(context.Background())
	if got := a.Infra.Workspaces(); len(got) != 0 {
		t.Fatalf("inactive Workspace still planned: %v", got)
	}
}
