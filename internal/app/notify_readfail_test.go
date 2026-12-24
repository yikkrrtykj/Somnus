package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// Only a Workspace without an applied configuration falls back to the
// default categories; any other read failure is returned so evaluation and
// delivery skip or retry instead of treating it as "channel off".
func TestAlertChannelReadFailureIsNotDefault(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen = "127.0.0.1:0"
	cfg.PrometheusURL = "http://127.0.0.1:1"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), cfg, logging.New(io.Discard, slog.LevelWarn), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	ch, err := a.alertChannel(context.Background(), "no-such-workspace")
	if err != nil || ch.Enabled {
		t.Fatalf("missing configuration must give the default, disabled channel: %+v %v", ch, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.alertChannel(ctx, "no-such-workspace"); err == nil {
		t.Fatal("a failed configuration read was turned into the default channel")
	}
}
