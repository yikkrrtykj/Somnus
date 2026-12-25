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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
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
	sent  *sentCards
	guard auth.TxGuard
	// manage switches events on and off.
	manage auth.TxGuard
	n      int
	addr   string
}

const blankWS = "ev"

// sentCards stands in for Feishu.
type sentCards struct {
	mu    sync.Mutex
	cards []string
}

func (s *sentCards) Post(_ context.Context, _ notify.Endpoint, _ string, card map[string]any) error {
	raw, _ := json.Marshal(card)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = append(s.cards, string(raw))
	return nil
}

func (s *sentCards) with(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cards {
		if strings.Contains(c, text) {
			return true
		}
	}
	return false
}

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
	testutil.Database(t, cfg.DatabasePath())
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
	// Nothing a test does may reach Feishu.
	sent := &sentCards{}
	a.Notify.Transport = sent
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan string, 1)
	go func() { done <- a.Serve(ctx, func(s string) { ready <- s }) }()
	addr := <-ready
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
	return &blankInstall{t: t, a: a, addr: addr, dir: dir, sent: sent, manage: a.Auth.TrustedGuard(adm, auth.ActionWorkspaceManage), guard: a.Auth.TrustedGuard(adm, auth.ActionConfigWrite).WithStates(workspace.StateActive, workspace.StateDisabled)}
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
	b.applyBody(body, rev.Revision)
}

func (b *blankInstall) applyBody(body []byte, revision int) {
	b.t.Helper()
	bg := context.Background()
	d, err := b.a.ConfigSvc.SaveDraft(bg, b.guard, blankWS, wsconfig.SaveDraftRequest{Body: body})
	if err != nil {
		b.t.Fatal(err)
	}
	pf, err := b.a.ConfigSvc.RunPreflight(bg, b.guard, blankWS, d.ID)
	if err != nil || !pf.OK {
		b.t.Fatalf("preflight: %+v %v", pf.Checks, err)
	}
	b.n++
	// The change before it may still be waiting for its samples: it is refused
	// until that is settled, at the latest when its window ends.
	var op wsconfig.Operation
	waitUntil(b.t, wsconfig.VerifyWindow+30*time.Second, "the change before this one is not settled", func() bool {
		op, _, err = b.a.ConfigSvc.Apply(bg, b.guard, blankWS, wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: revision, RequestKey: fmt.Sprintf("blank-install-%d", b.n)})
		if apperr.ReasonOf(err) == wsconfig.ReasonOperationInFlight {
			return false
		}
		if err != nil {
			b.t.Fatal(err)
		}
		return true
	})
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
