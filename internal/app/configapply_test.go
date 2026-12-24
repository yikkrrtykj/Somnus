package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// TestC4ManagedSectionDrivesRealRuntimes applies a monitor section through
// the configuration transaction into the real Ping, players and topology
// runtimes of a serving app (a fake Prometheus answers with empty vectors):
// the operation reaches Applied only after each module loaded exactly that
// revision and published a view computed after the load (a module the
// revision leaves off has nothing to publish); the runtime file
// stays authoritative for the Workspaces it names; the runtime applied
// revision is recorded per module.
func TestC4ManagedSectionDrivesRealRuntimes(t *testing.T) {
	// The fake Prometheus answers every Ping request with live samples of
	// the managed core target (Sampled needs a sample taken after the load,
	// C-R03); other requests get empty vectors.
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.FormValue("query")
		if !strings.Contains(q, "probe_success") {
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
			return
		}
		now := float64(time.Now().UnixMilli()) / 1000
		var vals []string
		for i := 10; i >= 0; i-- {
			vals = append(vals, fmt.Sprintf(`[%.3f,"%s"]`, now-float64(i), "%s"))
		}
		series := func(name, extra, v string) string {
			return fmt.Sprintf(`{"metric":{"__name__":"%s","job":"infra-core-ping","target_ip":"192.0.2.1"%s},"values":[%s]}`, name, extra,
				strings.ReplaceAll(strings.Join(vals, ","), "%s", v))
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[`+
			series("probe_success", "", "1")+","+series("probe_icmp_duration_seconds", `,"phase":"rtt"`, "0.002")+","+series("up", "", "1")+`]}}`)
	}))
	defer prom.Close()
	dir := t.TempDir()
	monitorFile := filepath.Join(dir, "monitor.json")
	if err := os.WriteFile(monitorFile, []byte(`{"workspaces":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen = "127.0.0.1:0"
	cfg.ShutdownTimeout = config.Duration(5 * time.Second)
	cfg.PrometheusURL = prom.URL
	cfg.MonitorEnabled = true
	cfg.MonitorFile = monitorFile
	cfg.MonitorRefreshInterval = config.Duration(time.Second)
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), cfg, logging.New(io.Discard, slog.LevelWarn), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	fixture, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "v2", "demo", "workspace.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.LoadFixture(context.Background(), fixture, time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := make(chan string, 1)
	go func() { done <- a.Serve(ctx, func(s string) { ready <- s }) }()
	<-ready
	defer func() {
		cancel()
		<-done
	}()
	if _, ok := a.Ping.Config("demo"); ok {
		t.Fatal("demo runs Ping without any configuration")
	}

	adm, err := a.Auth.CreateUser(context.Background(), "test", "admin", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Auth.Grant(context.Background(), "test", adm, auth.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	g := a.Auth.TrustedGuard(adm, auth.ActionConfigWrite).WithStates(workspace.StateActive, workspace.StateDisabled)
	act, rev, err := a.ConfigSvc.Active(context.Background(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	act.Monitor = json.RawMessage(`{"targets":[{"job":"infra-core-ping","address":"192.0.2.1","name":"core"}],"custom":{}}`)
	body, _ := json.Marshal(act)
	d, err := a.ConfigSvc.SaveDraft(context.Background(), g, "demo", wsconfig.SaveDraftRequest{Body: body})
	if err != nil {
		t.Fatal(err)
	}
	pf, err := a.ConfigSvc.RunPreflight(context.Background(), g, "demo", d.ID)
	if err != nil || !pf.OK {
		t.Fatalf("preflight: %+v %v", pf.Checks, err)
	}
	op, _, err := a.ConfigSvc.Apply(context.Background(), g, "demo", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: rev.Revision, RequestKey: "c4-real-runtime-1"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		cur, err := a.ConfigSvc.GetOperation(context.Background(), "demo", op.ID)
		if err != nil {
			t.Fatal(err)
		}
		if cur.State == wsconfig.OpApplied {
			// Ping published a view computed after the load; the revision
			// configures no players or topology, so they load (off) and are
			// verified only once nothing of theirs is published (C-R03:
			// revocation confirmed; no sample applies).
			if st := cur.Steps["ping"]; st.RuntimeLoaded != wsconfig.StepDone || st.Published != wsconfig.StepDone || st.Sampled != wsconfig.StepDone || !st.Verified {
				t.Fatalf("ping step: %+v", st)
			}
			for _, m := range []string{"players", "topology"} {
				if st := cur.Steps[m]; st.RuntimeLoaded != wsconfig.StepDone || st.Published != wsconfig.StepDone || st.Sampled != wsconfig.StepNotApplicable || !st.Verified {
					t.Fatalf("%s step: %+v", m, st)
				}
			}
			break
		}
		if cur.State != wsconfig.OpPending && cur.State != wsconfig.OpApplying || time.Now().After(deadline) {
			t.Fatalf("operation did not apply: %+v", cur)
		}
		time.Sleep(200 * time.Millisecond)
	}
	pc, ok := a.Ping.Config("demo")
	if !ok || len(pc.Targets) != 1 || pc.Targets[0].Address != "192.0.2.1" {
		t.Fatalf("ping runtime config: %+v %v", pc, ok)
	}
	rr, err := a.ConfigSvc.RuntimeRevisions(context.Background(), "demo")
	if err != nil || len(rr) != 3 || rr[0].AppliedRevision != op.ToRevision {
		t.Fatalf("runtime revisions: %+v %v", rr, err)
	}

	// Fail-closed windows (C5) and real failure recovery (C4): the window
	// store fails, so the new target never becomes effective; the load
	// fails definitely, the operation is Failed and the affected modules
	// are restored as a new revision, which applies once the store works.
	setSync := func(f func(context.Context, []ping.Config, time.Time) error) {
		a.applyMu.Lock()
		a.windowSync = f
		a.applyMu.Unlock()
	}
	setSync(func(context.Context, []ping.Config, time.Time) error { return errors.New("database or disk is full") })
	act2, rev2, _ := a.ConfigSvc.Active(context.Background(), "demo")
	act2.Monitor = json.RawMessage(`{"targets":[{"job":"infra-core-ping","address":"192.0.2.11","name":"core"}],"custom":{}}`)
	body2, _ := json.Marshal(act2)
	d2, _ := a.ConfigSvc.SaveDraft(context.Background(), g, "demo", wsconfig.SaveDraftRequest{Body: body2})
	pf2, _ := a.ConfigSvc.RunPreflight(context.Background(), g, "demo", d2.ID)
	op2, _, err := a.ConfigSvc.Apply(context.Background(), g, "demo", wsconfig.ApplyRequest{DraftID: d2.ID, PreflightID: pf2.ID, ExpectedRevision: rev2.Revision, RequestKey: "c5-window-fail-1"})
	if err != nil {
		t.Fatal(err)
	}
	waitState := func(id string, want ...string) wsconfig.Operation {
		t.Helper()
		end := time.Now().Add(40 * time.Second)
		for {
			cur, err := a.ConfigSvc.GetOperation(context.Background(), "demo", id)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range want {
				if cur.State == w {
					return cur
				}
			}
			if time.Now().After(end) {
				t.Fatalf("operation %s stuck: %+v", id, cur)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	failed := waitState(op2.ID, wsconfig.OpFailed)
	if failed.ErrorReason != "runtime_load_failed" || failed.Steps["ping"].Error != "window_sync_failed" {
		t.Fatalf("failed op: %+v", failed)
	}
	if pc, _ := a.Ping.Config("demo"); len(pc.Targets) != 1 || pc.Targets[0].Address != "192.0.2.1" {
		t.Fatalf("a target without persisted windows became effective: %+v", pc.Targets)
	}
	setSync(nil)
	ops, _ := a.ConfigSvc.Operations(context.Background(), "demo", 5)
	if ops[0].Kind != "recovery" || ops[0].ParentID != op2.ID {
		t.Fatalf("recovery op: %+v", ops[0])
	}
	rec := waitState(ops[0].ID, wsconfig.OpRecovered, wsconfig.OpRecoveryFailed)
	if rec.State != wsconfig.OpRecovered || rec.ToRevision != op2.ToRevision+1 {
		t.Fatalf("recovery: %+v", rec)
	}
	if pc, _ := a.Ping.Config("demo"); pc.Targets[0].Address != "192.0.2.1" {
		t.Fatalf("recovered runtime: %+v", pc.Targets)
	}
	if rr, _ := a.ConfigSvc.RuntimeRevisions(context.Background(), "demo"); rr[0].AppliedRevision != rec.ToRevision {
		t.Fatalf("runtime revision after recovery: %+v", rr)
	}

	// A Workspace status that cannot be read is not "inactive": every
	// runtime keeps the plan it runs with and the loaded revision reports
	// the failure instead of looking revoked.
	setActive := func(f func(context.Context, string) (bool, error)) {
		a.applyMu.Lock()
		a.activeCheck = f
		a.applyMu.Unlock()
	}
	setActive(func(context.Context, string) (bool, error) { return false, errors.New("database is locked") })
	a.applyMonitorFile(context.Background())
	if pc, ok := a.Ping.Config("demo"); !ok || len(pc.Targets) != 1 || pc.Targets[0].Address != "192.0.2.1" {
		t.Fatalf("status read failure removed the ping plan: %+v %v", pc.Targets, ok)
	}
	for _, m := range []string{"ping", "players", "topology"} {
		if l, _ := a.Loaded.Get(m, "demo"); l.Error != ReasonActiveCheckFailed {
			t.Fatalf("%s: status read failure not reported: %+v", m, l)
		}
	}
	setActive(nil)
	a.applyMonitorFile(context.Background())
	if l, _ := a.Loaded.Get("ping", "demo"); l.Error != "" {
		t.Fatalf("error kept after the status read recovered: %+v", l)
	}

	// A managed section the runtime rejects keeps the previous entry and
	// reports the failure for that revision (never a partial plan).
	bad := map[string]wsconfig.Managed{"demo": {Revision: 99, Monitor: json.RawMessage(`{"targets":[{"job":"infra-core-ping","address":"bad"}],"custom":{}}`)}}
	cfgs, revs, errs := a.composeMonitor(context.Background(), nil, bad)
	if len(cfgs) != 1 || cfgs[0].Targets[0].Address != "192.0.2.1" || errs["demo"] != "monitor_rejected" || revs["demo"] != 99 {
		t.Fatalf("rejected section: %+v %v %v", cfgs, revs, errs)
	}
	// The runtime file stays authoritative for the Workspaces it names when
	// no section is managed.
	file := []ping.Config{{WorkspaceID: "other", Targets: []ping.TargetFile{{Job: "infra-core-ping", Address: "192.0.2.20"}}}}
	cfgs, _, _ = a.composeMonitor(context.Background(), file, map[string]wsconfig.Managed{"other": {Revision: 1}})
	if len(cfgs) != 1 || cfgs[0].WorkspaceID != "other" {
		t.Fatalf("file entry lost: %+v", cfgs)
	}

	// C-R03: a managed configuration that cannot be read is never "not
	// managed": the file is not used for the managed Workspace, every
	// runtime keeps its plan and the loaded Workspaces carry
	// managed_read_failed until a read succeeds again.
	if err := os.WriteFile(monitorFile, []byte(`{"workspaces":{"demo":{"targets":[{"job":"infra-core-ping","address":"192.0.2.99","name":"file"}],"custom":{}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	execSQL := func(q string) {
		t.Helper()
		if err := a.Store.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	execSQL(`ALTER TABLE workspace_config RENAME TO workspace_config_unreadable`)
	a.applyMonitorFile(context.Background())
	if pc, _ := a.Ping.Config("demo"); len(pc.Targets) != 1 || pc.Targets[0].Address != "192.0.2.1" {
		t.Fatalf("DB read failure fell back to the file: %+v", pc.Targets)
	}
	if l, _ := a.Loaded.Get("ping", "demo"); l.Error != ReasonManagedReadFailed {
		t.Fatalf("read failure not reported: %+v", l)
	}
	execSQL(`ALTER TABLE workspace_config_unreadable RENAME TO workspace_config`)
	// An undecodable active revision keeps the current plan as well.
	execSQL(`UPDATE workspace_config SET body='{"schema_version":2,"unknown":1}' WHERE workspace_id='demo' AND revision=(SELECT config_revision FROM workspaces WHERE id='demo')`)
	a.applyMonitorFile(context.Background())
	if pc, _ := a.Ping.Config("demo"); len(pc.Targets) != 1 || pc.Targets[0].Address != "192.0.2.1" {
		t.Fatalf("undecodable revision fell back to the file: %+v", pc.Targets)
	}
	if l, _ := a.Loaded.Get("ping", "demo"); l.Error != ReasonManagedUndecodable {
		t.Fatalf("undecodable revision not reported: %+v", l)
	}
}

// Applying the switches alone (collection section) puts them on the
// infrastructure list and into Ping with that load, not at the next reload.
func TestAppliedSwitchesReachEveryPlan(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer prom.Close()
	t.Setenv("DERIVE_TEST_COMMUNITY", "public-test")
	dir := t.TempDir()
	write := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(`{"workspaces":[]}`), 0o600); err != nil {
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
	cfg.CollectionEnabled, cfg.CollectionFile = true, write("collection.json")
	cfg.InfraEnabled, cfg.InfraFile = true, write("infra.json")
	cfg.MonitorEnabled, cfg.MonitorFile = true, filepath.Join(dir, "monitor.json")
	if err := os.WriteFile(cfg.MonitorFile, []byte(`{"workspaces":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, err := Open(ctx, cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	fixture, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "v2", "demo", "workspace.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.LoadFixture(ctx, fixture, time.Now()); err != nil {
		t.Fatal(err)
	}
	adm, err := a.Auth.CreateUser(ctx, "test", "admin", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Auth.Grant(ctx, "test", adm, auth.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	g := a.Auth.TrustedGuard(adm, auth.ActionConfigWrite).WithStates(workspace.StateActive, workspace.StateDisabled)
	act, rev, err := a.ConfigSvc.Active(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	act.Collection = json.RawMessage(`{"allowed_cidrs":["10.9.0.0/24"],"credentials":{"snmp":{"version":"2c","community_env":"DERIVE_TEST_COMMUNITY"}},"targets":[
		{"address":"10.9.0.1","kind":"switch","role":"core","credential":"snmp","capabilities":["ifmib","fdb"]},
		{"address":"10.9.0.31","kind":"switch","role":"stage","credential":"snmp","capabilities":["ifmib"]}]}`)
	act.Infra = json.RawMessage(`{"gateways":[],"resources":[]}`)
	act.Monitor = json.RawMessage(`{"targets":[],"custom":{},"loss_pct":7,"rtt_ms":123}`)
	body, _ := json.Marshal(act)
	d, err := a.ConfigSvc.SaveDraft(ctx, g, "demo", wsconfig.SaveDraftRequest{Body: body})
	if err != nil {
		t.Fatal(err)
	}
	pf, err := a.ConfigSvc.RunPreflight(ctx, g, "demo", d.ID)
	if err != nil || !pf.OK {
		t.Fatalf("preflight: %+v %v", pf.Checks, err)
	}
	if _, _, err := a.ConfigSvc.Apply(ctx, g, "demo", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: rev.Revision, RequestKey: "derive-plans-1"}); err != nil {
		t.Fatal(err)
	}
	// The quality thresholds are set once, in the monitor section: loaded
	// with it, the infrastructure has them at once too.
	if err := a.configDrivers()["ping"].Load(ctx, "demo", rev.Revision+1, false); err != nil {
		t.Fatal(err)
	}
	a.applyMu.Lock()
	q := a.last.infra["demo"].ICMP.Quality
	a.applyMu.Unlock()
	if q.RTTMs == nil || *q.RTTMs != 123 || q.LossPct == nil || *q.LossPct != 7 {
		t.Fatalf("infrastructure without the thresholds: %+v", q)
	}
	if err := a.configDrivers()["collection"].Load(ctx, "demo", rev.Revision+1, false); err != nil {
		t.Fatal(err)
	}
	a.applyMu.Lock()
	gw := a.last.infra["demo"].Gateways
	core := a.last.collection["demo"].Targets[0]
	a.applyMu.Unlock()
	pc, _ := a.Ping.Config("demo")
	if len(gw) != 2 || gw[0].Kind != "core" || gw[1].Kind != "stage" || len(pc.Targets) != 2 || pc.Targets[0].Job != "infra-core-ping" || !pc.Targets[1].Stage {
		t.Fatalf("gateways %+v\npings %+v", gw, pc.Targets)
	}
	if !core.Capabilities["arp"] {
		t.Fatalf("core without ARP: %v", core.Capabilities)
	}
}
