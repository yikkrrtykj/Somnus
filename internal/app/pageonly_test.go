package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// blankInstall is a Standalone server as the installer leaves it: every
// runtime on, empty files, target directories, one Workspace without any
// configuration. apply saves, checks and applies a configuration the way the
// pages do and waits until it runs.
type blankInstall struct {
	t     *testing.T
	a     *App
	dir   string
	guard auth.TxGuard
	n     int
}

const blankWS = "ev"

func newBlankInstall(t *testing.T, prom http.HandlerFunc) *blankInstall {
	t.Helper()
	if prom == nil {
		prom = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		}
	}
	srv := httptest.NewServer(prom)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	file := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	targets := func(name string) string {
		p := filepath.Join(dir, "targets", name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.Listen = "127.0.0.1:0"
	cfg.ShadowMode, cfg.DeployMode = false, "standalone"
	cfg.SyslogListen = "off"
	cfg.PrometheusURL = srv.URL
	cfg.ShutdownTimeout = config.Duration(5 * time.Second)
	cfg.MonitorEnabled, cfg.MonitorFile = true, file("monitor.json", `{"workspaces":{}}`)
	cfg.InfraEnabled, cfg.InfraFile = true, file("infra.json", `{"workspaces":[]}`)
	cfg.CollectionEnabled, cfg.CollectionFile = true, file("collection.json", `{"workspaces":[]}`)
	cfg.MonitorRefreshInterval, cfg.InfraRefreshInterval = config.Duration(time.Second), config.Duration(time.Second)
	cfg.MonitorCustomTargetDir, cfg.MonitorPlayerTargetDir = targets("custom"), targets("players")
	cfg.MonitorInfraTargetDir, cfg.InfraSNMPTargetDir, cfg.InfraAPTargetDir = targets("infra"), targets("snmp"), targets("ap")
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), cfg, logging.New(io.Discard, slog.LevelWarn), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan string, 1)
	go func() { done <- a.Serve(ctx, func(s string) { ready <- s }) }()
	<-ready
	t.Cleanup(func() {
		cancel()
		<-done
		a.Close()
	})
	bg := context.Background()
	adm, err := a.Auth.CreateUser(bg, "test", "admin", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Auth.Grant(bg, "test", adm, auth.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Workspaces.Create(bg, blankWS, "Event", workspace.DefaultSettings(), "test", "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	return &blankInstall{t: t, a: a, dir: dir, guard: a.Auth.TrustedGuard(adm, auth.ActionConfigWrite).WithStates(workspace.StateActive, workspace.StateDisabled)}
}

func (b *blankInstall) apply(edit func(*wsconfig.Aggregate)) {
	b.t.Helper()
	bg := context.Background()
	agg, rev, err := b.a.ConfigSvc.Active(bg, blankWS)
	if err != nil {
		b.t.Fatal(err)
	}
	edit(&agg)
	body, _ := json.Marshal(agg)
	d, err := b.a.ConfigSvc.SaveDraft(bg, b.guard, blankWS, wsconfig.SaveDraftRequest{Body: body})
	if err != nil {
		b.t.Fatal(err)
	}
	pf, err := b.a.ConfigSvc.RunPreflight(bg, b.guard, blankWS, d.ID)
	if err != nil || !pf.OK {
		b.t.Fatalf("preflight: %+v %v", pf.Checks, err)
	}
	b.n++
	req := wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: rev.Revision, RequestKey: fmt.Sprintf("blank-install-%d", b.n)}
	op, _, err := b.a.ConfigSvc.Apply(bg, b.guard, blankWS, req)
	// The previous apply returned when it ran; it may still wait for its
	// samples and holds the one slot until then (at most the verify window).
	for end := time.Now().Add(100 * time.Second); apperr.ReasonOf(err) == wsconfig.ReasonOperationInFlight && time.Now().Before(end); {
		time.Sleep(200 * time.Millisecond)
		op, _, err = b.a.ConfigSvc.Apply(bg, b.guard, blankWS, req)
	}
	if err != nil {
		b.t.Fatal(err)
	}
	last := ""
	defer func() {
		if b.t.Failed() {
			b.t.Log(last)
		}
	}()
	waitUntil(b.t, 40*time.Second, "the configuration does not take effect", func() bool {
		cur, err := b.a.ConfigSvc.GetOperation(bg, blankWS, op.ID)
		if err != nil {
			b.t.Fatal(err)
		}
		if cur.State == wsconfig.OpFailed {
			b.t.Fatalf("apply failed: %+v", cur)
		}
		// Running: loaded and published. Samples need devices, which these
		// tests do not always have.
		for _, m := range cur.Modules {
			if st := cur.Steps[m]; st.RuntimeLoaded != wsconfig.StepNotApplicable && (st.RuntimeLoaded != wsconfig.StepDone || st.Published != wsconfig.StepDone) {
				last = fmt.Sprintf("%s %+v", m, st)
				return false
			}
		}
		return true
	})
}
