package app

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// A V1 import run stored before #184 loses its nested secret the next time
// the instance starts, with one system audit entry per cleaned run.
func TestOpenScrubsLegacyImportSecrets(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(ctx, cfg, logging.New(io.Discard, slog.LevelWarn), ModeMigrate)
	if err != nil {
		t.Fatal(err)
	}
	testutil.Workspace(t, a.Store, "w1")
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO import_runs (workspace_id, id, source, inputs, report, created_at) VALUES ('w1', 'imp_old', 'v1', '{}',
			'{"deferred_values":{"isp.links":[{"name":"Telecom","api_token":"LINKTOKENSECRET"}]},"conversion":{}}', '2026-12-10T00:00:00.000000000Z')`)
		return err
	})
	a.Close()
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	a, err = Open(ctx, cfg, logging.New(&logs, slog.LevelWarn), ModeMigrate)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var report string
	var audits int
	err = a.Store.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT report FROM import_runs WHERE workspace_id='w1' AND id='imp_old'`).Scan(&report); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT count(*) FROM audit_log WHERE action='workspace.import.scrub' AND workspace_id='w1' AND object='imp_old' AND actor='system'`).Scan(&audits)
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(report, "LINKTOKENSECRET") || !strings.Contains(report, "Telecom") {
		t.Fatalf("report after start = %s", report)
	}
	if audits != 1 {
		t.Fatalf("scrub audit entries = %d", audits)
	}
	if _, err := a.Auth.VerifyAuditChain(ctx); err != nil {
		t.Fatalf("audit chain: %v", err)
	}
	if !strings.Contains(logs.String(), "removed credential-looking values") || strings.Contains(logs.String(), "LINKTOKENSECRET") {
		t.Fatalf("logs = %s", logs.String())
	}
}
