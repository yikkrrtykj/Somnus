// Package v2deploy tests the V2 deployment scripts end to end in a staging
// root (--root, --no-systemd, --no-user): install, idempotent re-install,
// tampered package, upgrade with backup, program and data rollback and
// uninstall. The real binary is built twice with two versions.
package v2deploy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	_ "modernc.org/sqlite"
)

func repoRoot(t *testing.T) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// makePackage builds a release package directory like build-release.sh.
func makePackage(t *testing.T, version string) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	root := repoRoot(t)
	pkg := filepath.Join(t.TempDir(), "monitor-v2-"+version)
	must(t, os.MkdirAll(filepath.Join(pkg, "bin"), 0o755))
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-X main.version="+version, "-o", filepath.Join(pkg, "bin", "monitor"), "./cmd/monitor")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	src := filepath.Join(root, "deploy", "v2")
	must(t, filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		dst := filepath.Join(pkg, "deploy", rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, _ := d.Info()
		return os.WriteFile(dst, raw, info.Mode().Perm())
	}))
	writeSums(t, pkg)
	return pkg
}

func writeSums(t *testing.T, pkg string) {
	var lines []string
	must(t, filepath.WalkDir(pkg, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(path) == "SHA256SUMS" {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		rel, _ := filepath.Rel(pkg, path)
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+rel)
		return nil
	}))
	sort.Strings(lines)
	must(t, os.WriteFile(filepath.Join(pkg, "SHA256SUMS"), []byte(strings.Join(lines, "\n")+"\n"), 0o644))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type stage struct {
	t    *testing.T
	root string
}

func (s stage) script(pkg, name string, args ...string) (string, error) {
	cmd := exec.Command("bash", append([]string{filepath.Join(pkg, "deploy", name), "--root", s.root, "--no-systemd", "--no-user"}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (s stage) ok(pkg, name string, args ...string) string {
	s.t.Helper()
	out, err := s.script(pkg, name, args...)
	if err != nil {
		s.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return out
}

func (s stage) try(args ...string) (string, error) {
	cmd := exec.Command(filepath.Join(s.root, "opt/monitor-v2/current/bin/monitor"), append([]string{args[0], "-config", filepath.Join(s.root, "etc/monitor-v2/config.json")}, args[1:]...)...)
	cmd.Env = append(os.Environ(), "MONITOR_DATA_DIR="+filepath.Join(s.root, "var/lib/monitor-v2"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (s stage) monitor(args ...string) string {
	s.t.Helper()
	out, err := s.try(args...)
	if err != nil {
		s.t.Fatalf("monitor %v: %v\n%s", args, err, out)
	}
	return out
}

func (s stage) link(name string) string {
	target, err := os.Readlink(filepath.Join(s.root, "opt/monitor-v2", name))
	if err != nil {
		return ""
	}
	return target
}

func read(t *testing.T, path string) string {
	raw, err := os.ReadFile(path)
	must(t, err)
	return string(raw)
}

func TestDeployLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary twice")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum not available")
	}
	v1, v2 := makePackage(t, "2.0.0-rc.test1"), makePackage(t, "2.0.0-rc.test2")
	s := stage{t: t, root: t.TempDir()}
	data := filepath.Join(s.root, "var/lib/monitor-v2")
	cfgPath := filepath.Join(s.root, "etc/monitor-v2/config.json")

	// Install: shadow mode, loopback, 1 s compute, V2 scrape profile.
	s.ok(v1, "install.sh", "--mode", "shadow")
	if s.link("current") != "releases/2.0.0-rc.test1" {
		t.Fatalf("current: %q", s.link("current"))
	}
	cfg := read(t, cfgPath)
	for _, want := range []string{`"shadow_mode": true`, `"127.0.0.1:8080"`, `"monitor_refresh_interval": "1s"`} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("config lacks %s:\n%s", want, cfg)
		}
	}
	if !strings.Contains(read(t, filepath.Join(s.root, "etc/monitor-v2/v2-scrape.env")), "PLAYER_PING_SCRAPE_INTERVAL=2s") {
		t.Fatal("scrape profile not installed")
	}
	if _, err := os.Stat(filepath.Join(data, "monitor.db")); err != nil {
		t.Fatal("database not migrated")
	}
	if info, _ := os.Stat(data); info.Mode().Perm() != 0o700 {
		t.Fatalf("data dir mode %v", info.Mode())
	}

	// Idempotent: a re-install keeps an edited configuration.
	must(t, os.WriteFile(cfgPath, []byte(strings.Replace(cfg, "127.0.0.1:8080", "127.0.0.1:8099", 1)), 0o640))
	s.ok(v1, "install.sh")
	if !strings.Contains(read(t, cfgPath), "8099") {
		t.Fatal("re-install overwrote the configuration")
	}
	// A different version is an upgrade, not an install.
	if out, err := s.script(v2, "install.sh"); err == nil || !strings.Contains(out, "upgrade.sh") {
		t.Fatalf("install over another version: %v %s", err, out)
	}
	// A tampered package is refused before anything changes.
	bad := makePackage(t, "2.0.0-rc.test9")
	must(t, os.WriteFile(filepath.Join(bad, "deploy", "config.example.json"), []byte(`{"shadow_mode": false}`), 0o644))
	if out, err := s.script(bad, "upgrade.sh"); err == nil || !strings.Contains(out, "checksum") {
		t.Fatalf("tampered package: %v %s", err, out)
	}

	s.monitor("workspace-create", "-workspace", "before", "-name", "Before")

	// Sampling profile: planned read-only, refused in shadow mode, applied
	// only with the explicit cut-over flag (dry run here: no Docker).
	v1dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(v1dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(v1dir, ".env"), []byte("PLAYER_PING_SCRAPE_INTERVAL=5s\n"), 0o644))
	plan := s.ok(v1, "scrape-profile.sh", "plan", "--v1-dir", v1dir)
	if !strings.Contains(plan, "PLAYER_PING_SCRAPE_INTERVAL    5s           2s") {
		t.Fatalf("plan:\n%s", plan)
	}
	if out, err := s.script(v1, "scrape-profile.sh", "apply", "--v1-dir", v1dir); err == nil || !strings.Contains(out, "confirm-cutover") {
		t.Fatalf("unconfirmed apply: %v %s", err, out)
	}
	if out, err := s.script(v1, "scrape-profile.sh", "apply", "--v1-dir", v1dir, "--confirm-cutover"); err == nil || !strings.Contains(out, "shadow mode") {
		t.Fatalf("apply in shadow mode: %v %s", err, out)
	}
	shadowOff := strings.Replace(read(t, cfgPath), `"shadow_mode": true`, `"shadow_mode": false`, 1)
	must(t, os.WriteFile(cfgPath, []byte(shadowOff), 0o640))
	out := s.ok(v1, "scrape-profile.sh", "apply", "--v1-dir", v1dir, "--confirm-cutover", "--dry-run")
	if !strings.Contains(out, "--env-file "+filepath.Join(v1dir, ".env")+" --env-file "+filepath.Join(s.root, "etc/monitor-v2/v2-scrape.env")+" up -d --no-deps prometheus bigscreen") {
		t.Fatalf("apply command:\n%s", out)
	}
	must(t, os.WriteFile(cfgPath, []byte(strings.Replace(shadowOff, `"shadow_mode": false`, `"shadow_mode": true`, 1)), 0o640))
	if raw := read(t, filepath.Join(v1dir, ".env")); raw != "PLAYER_PING_SCRAPE_INTERVAL=5s\n" {
		t.Fatal("V1 environment file changed")
	}

	// Upgrade: backup first, previous kept.
	out = s.ok(v2, "upgrade.sh")
	if s.link("current") != "releases/2.0.0-rc.test2" || s.link("previous") != "releases/2.0.0-rc.test1" {
		t.Fatalf("links after upgrade: %s %s\n%s", s.link("current"), s.link("previous"), out)
	}
	log := read(t, filepath.Join(data, "deploy.log"))
	backup := ""
	for _, f := range strings.Fields(log) {
		if strings.HasPrefix(f, "backup=") {
			backup = strings.TrimPrefix(f, "backup=")
		}
	}
	if backup == "" || !strings.Contains(log, "upgrade-done") {
		t.Fatalf("deploy log:\n%s", log)
	}
	if got := s.ok(v2, "upgrade.sh"); !strings.Contains(got, "nothing to do") {
		t.Fatalf("repeated upgrade: %s", got)
	}

	// Program rollback (same schema).
	s.ok(v2, "rollback.sh", "--level", "program")
	if s.link("current") != "releases/2.0.0-rc.test1" {
		t.Fatalf("program rollback: %s", s.link("current"))
	}

	// Data rollback: a Workspace created after the backup disappears; the
	// replaced database is kept aside.
	s.monitor("workspace-create", "-workspace", "after", "-name", "After")
	s.ok(v2, "rollback.sh", "--level", "data", "--backup", backup)
	list, _ := filepath.Glob(filepath.Join(data, "pre-rollback-*", "monitor.db"))
	if len(list) != 1 {
		t.Fatalf("previous database not kept: %v", list)
	}
	if _, err := s.script(v2, "rollback.sh", "--level", "data", "--backup", filepath.Join(s.root, "nope")); err == nil {
		t.Fatal("missing backup accepted")
	}
	if out := s.monitor("workspace-create", "-workspace", "after", "-name", "After"); !strings.Contains(out, "after") {
		t.Fatalf("restored database still has the later Workspace: %s", out)
	}
	if _, err := s.try("workspace-create", "-workspace", "before", "-name", "x"); err == nil {
		t.Fatal("the Workspace from before the backup is missing in the restored database")
	}

	// Uninstall keeps data and configuration; purge needs confirmation.
	if out, err := s.script(v2, "uninstall.sh", "--purge-data"); err == nil || !strings.Contains(out, "confirm-host") {
		t.Fatalf("unconfirmed purge: %v %s", err, out)
	}
	s.ok(v2, "uninstall.sh")
	if _, err := os.Stat(filepath.Join(s.root, "opt/monitor-v2")); !os.IsNotExist(err) {
		t.Fatal("program not removed")
	}
	for _, keep := range []string{cfgPath, filepath.Join(data, "monitor.db"), backup} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("uninstall removed %s", keep)
		}
	}
	// Re-install over kept data works and keeps the configuration.
	s.ok(v1, "install.sh", "--mode", "shadow")
	if !strings.Contains(read(t, cfgPath), "8099") {
		t.Fatal("re-install after uninstall overwrote the configuration")
	}
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	must(t, filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, info.Mode().Perm())
	}))
}

func clonePackage(t *testing.T, srcPkg, newVersion string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "monitor-v2-"+newVersion)
	copyDir(t, srcPkg, dst)
	must(t, os.MkdirAll(filepath.Join(dst, "docs"), 0o755))
	must(t, os.WriteFile(filepath.Join(dst, "docs", "RELEASE"), []byte("version="+newVersion+"\n"), 0o644))
	writeSums(t, dst)
	return dst
}

func makeStandaloneMockPackage(t *testing.T, version string) string {
	t.Helper()
	pkg := makePackage(t, version)
	mockBin := "#!/usr/bin/env bash\nexit 0\n"
	for _, name := range []string{"prometheus", "promtool", "somnus-probe", "somnus-snmp", "snmp_exporter"} {
		must(t, os.WriteFile(filepath.Join(pkg, "bin", name), []byte(mockBin), 0o755))
	}
	must(t, os.WriteFile(filepath.Join(pkg, "deploy", "standalone", "snmp-upstream.yml"), []byte("modules:\n  if_mib:\n    walk:\n      - 1.3.6.1.2.1.2.2\n"), 0o644))
	writeSums(t, pkg)
	return pkg
}

func runScriptEnv(env []string, scriptPath string, args ...string) (string, error) {
	cmd := exec.Command("bash", append([]string{scriptPath}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestStandaloneInstallScrapeProfileAndSystemdVerify(t *testing.T) {
	if testing.Short() {
		t.Skip("builds monitor binary")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum not available")
	}

	// Missing standalone exporter binaries must fail closed in standalone mode.
	shadowOnlyPkg := makePackage(t, "2.0.0-rc.shadowonly")
	root := t.TempDir()
	s := stage{t: t, root: root}
	if out, err := s.script(shadowOnlyPkg, "install.sh", "--mode", "standalone"); err == nil || !strings.Contains(out, "missing standalone components") {
		t.Fatalf("expected standalone install without exporters to fail closed: err=%v out=%s", err, out)
	}
	// E-R01 counter-examples: a package without promtool or the upstream
	// SNMP modules used to install "validated" (checks were skipped) and
	// SNMP Exporter then answered every scrape with "Unknown module".
	for _, drop := range []string{"bin/promtool", "deploy/standalone/snmp-upstream.yml"} {
		pkg := makeStandaloneMockPackage(t, "2.0.0-rc.incomplete")
		must(t, os.Remove(filepath.Join(pkg, filepath.FromSlash(drop))))
		writeSums(t, pkg)
		s = stage{t: t, root: t.TempDir()}
		out, err := s.script(pkg, "install.sh", "--mode", "standalone")
		if err == nil || !strings.Contains(out, "missing standalone components") {
			t.Fatalf("standalone install without %s must fail closed: err=%v out=%s", drop, err, out)
		}
		if _, err := os.Stat(filepath.Join(s.root, "opt", "monitor-v2", "current")); err == nil {
			t.Fatalf("incomplete package (%s) was installed", drop)
		}
	}
	// An upstream file without the modules the published jobs request is
	// rejected before any service starts.
	{
		pkg := makeStandaloneMockPackage(t, "2.0.0-rc.nomodule")
		must(t, os.WriteFile(filepath.Join(pkg, "deploy", "standalone", "snmp-upstream.yml"), []byte("modules:\n  other_mib:\n    walk: []\n"), 0o644))
		writeSums(t, pkg)
		s = stage{t: t, root: t.TempDir()}
		out, err := s.script(pkg, "install.sh", "--mode", "standalone")
		if err == nil || !strings.Contains(out, "SNMP module if_mib missing") {
			t.Fatalf("standalone install without if_mib must fail: err=%v out=%s", err, out)
		}
	}

	var reloadHits atomic.Int32
	promReloadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/-/reload" {
			reloadHits.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer promReloadSrv.Close()
	promListen := strings.TrimPrefix(promReloadSrv.URL, "http://")

	standalonePkg := makeStandaloneMockPackage(t, "2.0.0-rc.standalone1")
	s = stage{t: t, root: t.TempDir()}
	s.ok(standalonePkg, "install.sh",
		"--mode", "standalone",
		"--prom-listen", promListen,
		"--probe-listen", "127.0.0.1:29115",
		"--snmp-listen", "127.0.0.1:29116",
		"--somnus-snmp-listen", "127.0.0.1:29117",
		"--ping-listen", "127.0.0.1:29120",
	)

	etc := filepath.Join(s.root, "etc/monitor-v2")
	data := filepath.Join(s.root, "var/lib/monitor-v2")
	unitDir := filepath.Join(s.root, "etc/systemd/system")

	cfgText := read(t, filepath.Join(etc, "config.json"))
	for _, want := range []string{
		`"deploy_mode": "standalone"`,
		`"shadow_mode": false`,
		`"prometheus_url": "http://` + promListen + `"`,
		`"monitor_custom_target_dir"`,
		`"monitor_player_target_dir"`,
		`"monitor_infra_target_dir"`,
		`"infra_snmp_target_dir"`,
		`"infra_ap_target_dir": "` + data + `/targets/ap"`,
	} {
		if !strings.Contains(cfgText, want) {
			t.Fatalf("standalone config missing %s:\n%s", want, cfgText)
		}
	}
	// Sending is switched on the Feishu page, not in this file.
	if strings.Contains(cfgText, "notifications_enabled") {
		t.Fatalf("standalone config carries a notification switch:\n%s", cfgText)
	}
	// The console serves the venue LAN on V1's port; everything behind it
	// stays on loopback.
	if !strings.Contains(cfgText, `"listen": "0.0.0.0:8088"`) {
		t.Fatalf("standalone install does not serve the LAN:\n%s", cfgText)
	}
	for name, want := range map[string]string{
		"monitor-v2-prometheus.service":    "--web.listen-address=" + promListen,
		"monitor-v2-probe.service":         "/current/bin/somnus-probe --listen 127.0.0.1:29115\n",
		"monitor-v2-snmp-exporter.service": "--web.listen-address=127.0.0.1:29116",
		"monitor-v2-snmp.service":          "/current/bin/somnus-snmp --listen 127.0.0.1:29117\n",
		"monitor-v2.service":               "\nEnvironment=MONITOR_PROBE=127.0.0.1:29115\nEnvironment=MONITOR_PROMETHEUS=" + promListen + "\n",
	} {
		if unit := read(t, filepath.Join(unitDir, name)); !strings.Contains(unit, want) {
			t.Fatalf("%s lacks %q:\n%s", name, want, unit)
		}
	}
	// E-R01: every installed file must load with the real parsers. rc.1
	// wrote monitor.json as {"workspaces": []}, which the monitor rejected on
	// every reload, and shipped without the collection runtime, so infra
	// device Ping could never be bound to a device on a fresh install.
	loaded, err := config.Load(filepath.Join(etc, "config.json"), func(string) string { return "" })
	if err != nil {
		t.Fatalf("installed standalone config.json does not load: %v", err)
	}
	if !loaded.CollectionEnabled || loaded.CollectionFile != filepath.Join(etc, "collection.json") {
		t.Fatalf("standalone install must enable the collection runtime: %+v", loaded)
	}
	parse := func(name string, fn func(f *os.File) error) {
		f, err := os.Open(filepath.Join(etc, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := fn(f); err != nil {
			t.Fatalf("installed %s is rejected by its parser: %v", name, err)
		}
	}
	parse("monitor.json", func(f *os.File) error { _, err := ping.ParseFile(f); return err })
	parse("infra.json", func(f *os.File) error { _, err := infra.ParseFile(f); return err })
	parse("collection.json", func(f *os.File) error { _, err := collect.ParseFile(f, collect.OSEnv()); return err })

	promCfg := read(t, filepath.Join(etc, "prometheus/prometheus.yml"))
	for _, want := range []string{promListen, "127.0.0.1:29115", "127.0.0.1:29116", "127.0.0.1:29117", "127.0.0.1:29120", filepath.Join(etc, "prometheus/monitor-v2.rules.yml")} {
		if !strings.Contains(promCfg, want) {
			t.Fatalf("prometheus.yml missing %s", want)
		}
	}
	for _, reqFile := range []string{
		filepath.Join(etc, "monitor.json"),
		filepath.Join(etc, "infra.json"),
		filepath.Join(etc, "prometheus/monitor-v2.rules.yml"),
		filepath.Join(etc, "snmp/upstream.yml"),
		filepath.Join(etc, "snmp/modules.yml"),
		filepath.Join(etc, "snmp/auth.yml"),
	} {
		if _, err := os.Stat(reqFile); err != nil {
			t.Fatalf("missing standalone file %s: %v", reqFile, err)
		}
	}
	if info, err := os.Stat(filepath.Join(etc, "snmp/auth.yml")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected snmp/auth.yml mode 0600, got err=%v mode=%v", err, info.Mode())
	}

	// Nothing deletes from the stored history over HTTP.
	if strings.Contains(read(t, filepath.Join(unitDir, "monitor-v2-prometheus.service")), "--web.enable-admin-api") {
		t.Error("Prometheus serves its admin API")
	}

	unitNames := []string{
		"monitor-v2.service",
		"monitor-v2-prometheus.service",
		"monitor-v2-probe.service",
		"monitor-v2-snmp-exporter.service",
		"monitor-v2-snmp.service",
	}
	for _, name := range unitNames {
		if _, err := os.Stat(filepath.Join(unitDir, name)); err != nil {
			t.Fatalf("missing unit %s: %v", name, err)
		}
	}

	// Standalone scrape-profile works without --v1-dir, reloads via HTTP, and refuses revert.
	planOut := s.ok(standalonePkg, "scrape-profile.sh", "plan")
	if !strings.Contains(planOut, "infra-isp-ping") || !strings.Contains(planOut, "isolated Standalone stack") {
		t.Fatalf("unexpected standalone scrape-profile plan output:\n%s", planOut)
	}
	s.ok(standalonePkg, "scrape-profile.sh", "apply")
	if reloadHits.Load() != 1 {
		t.Fatalf("expected 1 Prometheus reload hit, got %d", reloadHits.Load())
	}
	if out, err := s.script(standalonePkg, "scrape-profile.sh", "revert"); err == nil || !strings.Contains(out, "V1 docker-compose") {
		t.Fatalf("expected standalone revert rejection, err=%v out=%s", err, out)
	}

	// Real systemd-analyze verify against rendered unit templates.
	if saPath, err := exec.LookPath("systemd-analyze"); err == nil {
		curUser, uErr := user.Current()
		must(t, uErr)
		verifyDir := t.TempDir()
		var verifyUnits []string
		_, lookupErr := user.Lookup("monitor-v2")
		for _, name := range unitNames {
			txt := read(t, filepath.Join(unitDir, name))
			if lookupErr != nil {
				txt = strings.ReplaceAll(txt, "User=monitor-v2", "User="+curUser.Username)
				txt = strings.ReplaceAll(txt, "Group=monitor-v2", "Group="+curUser.Username)
			}
			dst := filepath.Join(verifyDir, name)
			must(t, os.WriteFile(dst, []byte(txt), 0o644))
			verifyUnits = append(verifyUnits, dst)
		}
		args := append([]string{"verify", "--man=no", "--generators=no", "--recursive-errors=no"}, verifyUnits...)
		out, vErr := exec.Command(saPath, args...).CombinedOutput()
		if vErr != nil {
			t.Fatalf("systemd-analyze verify failed: %v\n%s", vErr, out)
		}
	}

	// Uninstall removes all 4 units while keeping data/config.
	s.ok(standalonePkg, "uninstall.sh")
	for _, name := range unitNames {
		if _, err := os.Stat(filepath.Join(unitDir, name)); !os.IsNotExist(err) {
			t.Fatalf("expected unit %s to be removed on uninstall", name)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "monitor.db")); err != nil {
		t.Fatalf("expected monitor.db preserved after non-purge uninstall: %v", err)
	}

	// Purge uninstall requires external verified backup + confirm-host and exports keys.
	s.ok(standalonePkg, "install.sh", "--mode", "standalone")
	backupJSON := s.monitor("backup-create")
	var backupResp struct {
		Path string `json:"path"`
	}
	must(t, json.Unmarshal([]byte(backupJSON), &backupResp))
	if backupResp.Path == "" {
		t.Fatalf("empty backup path in %s", backupJSON)
	}
	hostName, err := os.Hostname()
	must(t, err)
	if out, err := s.script(standalonePkg, "uninstall.sh", "--purge-data", "--confirm-host", hostName, "--backup", backupResp.Path); err == nil || !strings.Contains(out, "outside the data directory") {
		t.Fatalf("expected purge with inside-data backup to fail: err=%v out=%s", err, out)
	}
	extBackup := filepath.Join(t.TempDir(), "ext-backup")
	copyDir(t, backupResp.Path, extBackup)
	s.ok(standalonePkg, "uninstall.sh", "--purge-data", "--confirm-host", hostName, "--backup", extBackup)
	if info, err := os.Stat(extBackup + ".keys"); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("expected exported backup keys dir at %s.keys with 0700, got err=%v", extBackup, err)
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("expected data dir removed after confirmed purge")
	}
}

func TestCrossVersionUpgradeRollbackPreStopAndLock(t *testing.T) {
	if testing.Short() {
		t.Skip("builds monitor binary")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum not available")
	}
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock not available")
	}

	var readyzHits atomic.Int32
	readySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			readyzHits.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer readySrv.Close()
	listenAddr := strings.TrimPrefix(readySrv.URL, "http://")

	pkg1 := makePackage(t, "2.0.0-rc.e1")
	pkg2 := clonePackage(t, pkg1, "2.0.0-rc.e2")
	pkg3 := clonePackage(t, pkg1, "2.0.0-rc.e3")

	root := t.TempDir()
	etc := filepath.Join(root, "etc/monitor-v2")
	data := filepath.Join(root, "var/lib/monitor-v2")
	must(t, os.MkdirAll(etc, 0o750))
	must(t, os.MkdirAll(data, 0o700))

	cfgPath := filepath.Join(etc, "config.json")
	must(t, os.WriteFile(cfgPath, []byte(`{
  "deploy_mode": "shadow",
  "listen": "`+listenAddr+`",
  "data_dir": "`+data+`",
  "shadow_mode": true,
  "notifications_enabled": false
}
`), 0o640))

	// Seed genuine Schema 17 DB via internal/storage.CreateAtVersion and populate legacy workspace row.
	dbPath := filepath.Join(data, "monitor.db")
	must(t, storage.CreateAtVersion(context.Background(), dbPath, 17))
	db, err := sql.Open("sqlite", dbPath)
	must(t, err)
	_, err = db.Exec(`INSERT INTO workspaces (id, name, mode, status, config_revision, created_at) VALUES ('legacy-ws', 'Legacy WS', 'live', 'active', 0, '2026-12-01T00:00:00Z')`)
	must(t, err)
	_, err = db.Exec(`INSERT OR IGNORE INTO workspace_lifecycle (workspace_id, state, generation, updated_at, updated_by) VALUES ('legacy-ws', 'active', 1, '2026-12-08T00:00:00Z', 'seed')`)
	must(t, err)
	must(t, db.Close())

	// Pre-migration read-only schema-check must report 17 -> 20 cleanly and create no WAL/SHM.
	scCmd := exec.Command(filepath.Join(pkg1, "bin", "monitor"), "schema-check", "-config", cfgPath)
	scOut, err := scCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("schema-check failed on schema 17 DB: %v\n%s", err, scOut)
	}
	var sc struct {
		Exists         bool `json:"exists"`
		SchemaVersion  int  `json:"schema_version"`
		BinarySchema   int  `json:"binary_schema"`
		Compatible     bool `json:"compatible"`
		NeedsMigration bool `json:"needs_migration"`
		SchemaTooNew   bool `json:"schema_too_new"`
	}
	must(t, json.Unmarshal(scOut, &sc))
	if !sc.Exists || sc.SchemaVersion != 17 || sc.BinarySchema != storage.LatestSchemaVersion() || !sc.Compatible || !sc.NeedsMigration || sc.SchemaTooNew {
		t.Fatalf("unexpected schema-check output for schema 17 DB: %+v", sc)
	}
	for _, extra := range []string{dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(extra); !os.IsNotExist(err) {
			t.Fatalf("read-only schema-check unexpectedly created %s", extra)
		}
	}

	// Install pkg1 over seeded Schema 17 DB: migrates cleanly 17 -> 20 keeping legacy-ws.
	s := stage{t: t, root: root}
	s.ok(pkg1, "install.sh", "--mode", "shadow")

	db, err = sql.Open("sqlite", dbPath)
	must(t, err)
	var wsName string
	must(t, db.QueryRow(`SELECT name FROM workspaces WHERE id = 'legacy-ws'`).Scan(&wsName))
	if wsName != "Legacy WS" {
		t.Fatalf("legacy-ws missing/corrupted after 17->20 migration: %q", wsName)
	}
	var dummy int
	must(t, db.QueryRow(`SELECT COUNT(*) FROM notification_deliveries WHERE lifecycle_generation >= 0`).Scan(&dummy))
	if _, err := db.Exec(`SELECT completeness, metrics_included FROM workspace_archives LIMIT 1`); err != nil {
		t.Fatalf("schema 19 archive columns missing after upgrade migration: %v", err)
	}
	must(t, db.Close())

	// Prepare mock systemctl in PATH so systemd-enabled upgrade/rollback flows run without root.
	mockBin := t.TempDir()
	sysLog := filepath.Join(t.TempDir(), "systemctl.log")
	mockSys := "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> \"" + sysLog + "\"\nexit 0\n"
	must(t, os.WriteFile(filepath.Join(mockBin, "systemctl"), []byte(mockSys), 0o755))
	testEnv := append(os.Environ(), "PATH="+mockBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Upgrade pkg1 -> pkg2 using effective_listen from config.json (no --listen passed).
	readyzHits.Store(0)
	upOut, err := runScriptEnv(testEnv, filepath.Join(pkg2, "deploy", "upgrade.sh"), "--root", root, "--no-user")
	if err != nil {
		t.Fatalf("upgrade.sh with mock systemctl failed: %v\n%s", err, upOut)
	}
	if readyzHits.Load() < 1 {
		t.Fatalf("expected wait_ready to hit effective_listen %s/readyz", listenAddr)
	}
	if s.link("current") != "releases/2.0.0-rc.e2" || s.link("previous") != "releases/2.0.0-rc.e1" {
		t.Fatalf("unexpected links after upgrade: cur=%s prev=%s", s.link("current"), s.link("previous"))
	}

	deployLog := read(t, filepath.Join(data, "deploy.log"))
	backupDir := ""
	for _, f := range strings.Fields(deployLog) {
		if strings.HasPrefix(f, "backup=") {
			backupDir = strings.TrimPrefix(f, "backup=")
		}
	}
	if backupDir == "" {
		t.Fatalf("backup path missing from deploy.log:\n%s", deployLog)
	}

	// Mutate schema version > binary (latest+1) and verify BOTH upgrade.sh and rollback.sh fail BEFORE systemctl stop.
	s.monitor("workspace-create", "-workspace", "post-upgrade", "-name", "PostUpgrade")
	db, err = sql.Open("sqlite", dbPath)
	must(t, err)
	_, err = db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, storage.LatestSchemaVersion()+1))
	must(t, err)
	must(t, db.Close())

	must(t, os.WriteFile(sysLog, nil, 0o644))
	if out, err := runScriptEnv(testEnv, filepath.Join(pkg3, "deploy", "upgrade.sh"), "--root", root, "--no-user"); err == nil {
		t.Fatalf("expected upgrade.sh to fail on a newer schema:\n%s", out)
	}
	if out, err := runScriptEnv(testEnv, filepath.Join(pkg2, "deploy", "rollback.sh"), "--root", root, "--no-user", "--level", "program"); err == nil {
		t.Fatalf("expected program rollback to fail on a newer schema:\n%s", out)
	}
	if got := read(t, sysLog); strings.Contains(got, "stop") {
		t.Fatalf("pre-stop schema check failed to guard systemctl stop:\n%s", got)
	}

	// Restore the binary's schema version and verify data rollback with missing/tampered backup also fails BEFORE stop.
	db, err = sql.Open("sqlite", dbPath)
	must(t, err)
	_, err = db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, storage.LatestSchemaVersion()))
	must(t, err)
	must(t, db.Close())

	tamperedBackup := filepath.Join(t.TempDir(), "tampered-backup")
	copyDir(t, backupDir, tamperedBackup)
	must(t, os.WriteFile(filepath.Join(tamperedBackup, "manifest.json"), []byte(`{"tampered":true}`), 0o644))

	must(t, os.WriteFile(sysLog, nil, 0o644))
	if _, err := runScriptEnv(testEnv, filepath.Join(pkg2, "deploy", "rollback.sh"), "--root", root, "--no-user", "--level", "data", "--backup", filepath.Join(root, "does-not-exist")); err == nil {
		t.Fatal("expected missing backup to fail")
	}
	if out, err := runScriptEnv(testEnv, filepath.Join(pkg2, "deploy", "rollback.sh"), "--root", root, "--no-user", "--level", "data", "--backup", tamperedBackup); err == nil {
		t.Fatalf("expected tampered backup to fail:\n%s", out)
	}
	if got := read(t, sysLog); strings.Contains(got, "stop") {
		t.Fatalf("tampered/missing backup stopped running service:\n%s", got)
	}

	// Valid data rollback --with-program succeeds, preserves pre-rollback-*, rolls current back, checks readyz.
	readyzHits.Store(0)
	rbOut, err := runScriptEnv(testEnv, filepath.Join(pkg2, "deploy", "rollback.sh"), "--root", root, "--no-user", "--level", "data", "--backup", backupDir, "--with-program")
	if err != nil {
		t.Fatalf("valid data rollback --with-program failed: %v\n%s", err, rbOut)
	}
	if readyzHits.Load() < 1 {
		t.Fatalf("expected rollback wait_ready to hit effective_listen %s/readyz", listenAddr)
	}
	if s.link("current") != "releases/2.0.0-rc.e1" {
		t.Fatalf("expected program rolled back to e1, got %s", s.link("current"))
	}
	preList, _ := filepath.Glob(filepath.Join(data, "pre-rollback-*", "monitor.db"))
	if len(preList) != 1 {
		t.Fatalf("expected 1 preserved pre-rollback DB copy, got %v", preList)
	}
	// post-upgrade workspace should be reverted; legacy-ws must still exist.
	if out := s.monitor("workspace-create", "-workspace", "post-upgrade", "-name", "PostUpgrade2"); !strings.Contains(out, "post-upgrade") {
		t.Fatalf("post-upgrade workspace still existed after data rollback: %s", out)
	}
	if _, err := s.try("workspace-create", "-workspace", "legacy-ws", "-name", "x"); err == nil {
		t.Fatal("legacy-ws unexpectedly missing after data rollback")
	}

	// Deploy lock contention: while .deploy.lock is held, install/upgrade/rollback/uninstall fail before stopping.
	must(t, os.WriteFile(sysLog, nil, 0o644))
	lockFile, err := os.OpenFile(filepath.Join(data, ".deploy.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	must(t, err)
	must(t, syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	for _, check := range []struct {
		pkg  string
		args []string
	}{
		{pkg1, []string{"install.sh", "--mode", "shadow", "--root", root, "--no-user"}},
		{pkg3, []string{"upgrade.sh", "--root", root, "--no-user"}},
		{pkg2, []string{"rollback.sh", "--root", root, "--no-user", "--level", "program"}},
		{pkg2, []string{"uninstall.sh", "--root", root, "--no-user"}},
	} {
		out, err := runScriptEnv(testEnv, filepath.Join(check.pkg, "deploy", check.args[0]), check.args[1:]...)
		if err == nil || !strings.Contains(out, ".deploy.lock") {
			_ = lockFile.Close()
			t.Fatalf("expected lock contention failure for %v, got err=%v out=%s", check.args, err, out)
		}
	}
	_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
	must(t, lockFile.Close())
	if got := read(t, sysLog); strings.Contains(got, "stop") {
		t.Fatalf("lock-blocked scripts invoked systemctl stop:\n%s", got)
	}
}

// The server binds the low port of switch syslog and nothing more; the ICMP
// socket is the probe's, which has nothing else.
func TestUnitPrivileges(t *testing.T) {
	for name, capability := range map[string]string{"monitor-v2.service": "CAP_NET_BIND_SERVICE", "monitor-v2-probe.service": "CAP_NET_RAW"} {
		unit := read(t, "systemd/"+name)
		for _, want := range []string{"CapabilityBoundingSet=" + capability + "\n", "AmbientCapabilities=" + capability + "\n", "NoNewPrivileges=yes\n"} {
			if !strings.Contains(unit, want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
		if n := strings.Count(unit, "CAP_"); n != 2 {
			t.Errorf("%s names %d capabilities, want the one in each of the two lines", name, n)
		}
	}
	// They end or are killed: they are started again, however often.
	for _, name := range []string{"monitor-v2-probe.service", "monitor-v2-snmp.service"} {
		unit := read(t, "systemd/"+name)
		for _, want := range []string{"\nRestart=always\n", "\nRestartSec=1s\n", "\nStartLimitIntervalSec=0\n"} {
			if !strings.Contains(unit, want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
	// somnus-snmp needs no privilege at all.
	if unit := read(t, "systemd/monitor-v2-snmp.service"); strings.Contains(unit, "CAP_") || !strings.Contains(unit, "\nCapabilityBoundingSet=\n") {
		t.Errorf("monitor-v2-snmp.service has a privilege:\n%s", unit)
	}
	// Nothing of Somnus stops with them.
	for _, name := range []string{"monitor-v2.service", "monitor-v2-prometheus.service"} {
		for _, tie := range []string{"Requires=", "BindsTo=", "PartOf="} {
			if strings.Contains(read(t, "systemd/"+name), tie) {
				t.Errorf("%s has %s", name, tie)
			}
		}
	}
}

// TestBlackboxGivesWayToTheProbe goes from a release with Blackbox to one with
// somnus-probe, fails there once, and goes back: the installed address stays,
// exactly one of the two services is there, and it is the enabled one.
// somnus-snmp, which came later still, is there with the new release only.
func TestBlackboxGivesWayToTheProbe(t *testing.T) {
	if testing.Short() {
		t.Skip("builds monitor binary")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	at := strings.TrimPrefix(srv.URL, "http://")

	now := makeStandaloneMockPackage(t, "2.2.90")
	old := clonePackage(t, now, "2.2.80")
	oldUnit := "[Service]\nUser=@USER@\nExecStart=@PREFIX@/current/bin/blackbox_exporter --config.file=@ETC@/blackbox/config.yml --web.listen-address=@BLACKBOX_LISTEN@\n"
	must(t, os.WriteFile(filepath.Join(old, "deploy/systemd/monitor-v2-blackbox.service"), []byte(oldUnit), 0o644))
	must(t, os.Remove(filepath.Join(old, "deploy/systemd/monitor-v2-probe.service")))
	must(t, os.Rename(filepath.Join(old, "bin/somnus-probe"), filepath.Join(old, "bin/blackbox_exporter")))
	must(t, os.Remove(filepath.Join(old, "deploy/systemd/monitor-v2-snmp.service")))
	must(t, os.Remove(filepath.Join(old, "bin/somnus-snmp")))
	tmpl := filepath.Join(old, "deploy/standalone/prometheus.yml.tmpl")
	must(t, os.WriteFile(tmpl, []byte(strings.ReplaceAll(read(t, tmpl), "@PROBE_LISTEN@", "@BLACKBOX_LISTEN@")), 0o644))
	// The installer of that release did not know the program that came later.
	installer := filepath.Join(old, "deploy/install.sh")
	must(t, os.WriteFile(installer, []byte(strings.ReplaceAll(read(t, installer), "  check_probe \"$PKG\"\n", "")), 0o755))
	writeSums(t, old)

	s := stage{t: t, root: t.TempDir()}
	s.ok(old, "install.sh", "--mode", "standalone", "--listen", at, "--prom-listen", at, "--blackbox-listen", at, "--snmp-listen", at)
	units := filepath.Join(s.root, "etc/systemd/system")
	bbConfig := filepath.Join(s.root, "etc/monitor-v2/blackbox/config.yml")
	must(t, os.MkdirAll(filepath.Dir(bbConfig), 0o750))
	must(t, os.WriteFile(bbConfig, []byte("modules: {}\n"), 0o644))

	mock := t.TempDir()
	sysLog, fail := filepath.Join(mock, "log"), filepath.Join(mock, "fail")
	must(t, os.WriteFile(filepath.Join(mock, "systemctl"), []byte("#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >>'"+sysLog+
		"'\ncase \"$*\" in 'enable --now monitor-v2-probe'*) [ ! -e '"+fail+"' ] ;; esac\n"), 0o755))
	env := append(os.Environ(), "PATH="+mock+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := func(pkg, name string, args ...string) (string, error) {
		must(t, os.WriteFile(sysLog, nil, 0o644))
		return runScriptEnv(env, filepath.Join(pkg, "deploy", name), append([]string{"--root", s.root, "--no-user"}, args...)...)
	}
	expect := func(release, here, gone string) {
		t.Helper()
		if got := s.link("current"); got != "releases/"+release {
			t.Fatalf("current is %s, want %s", got, release)
		}
		if unit := read(t, filepath.Join(units, "monitor-v2-"+here+".service")); !strings.Contains(unit, "="+at+"\n") && !strings.Contains(unit, "--listen "+at+"\n") {
			t.Fatalf("%s left its address %s:\n%s", here, at, unit)
		}
		if _, err := os.Stat(filepath.Join(units, "monitor-v2-"+gone+".service")); !os.IsNotExist(err) {
			t.Fatalf("the unit of %s is still there: %v", gone, err)
		}
		if prom := read(t, filepath.Join(s.root, "etc/monitor-v2/prometheus/prometheus.yml")); !strings.Contains(prom, at) || strings.Contains(prom, "@") {
			t.Fatal("prometheus.yml does not ask at the installed address")
		}
		log := read(t, sysLog)
		_, err := os.Stat(filepath.Join(units, "monitor-v2-snmp.service"))
		if own := here == "probe"; own != (err == nil) || own != strings.Contains(log[strings.LastIndex(log, "enable --now"):], "monitor-v2-snmp.service") {
			t.Fatalf("somnus-snmp with %s: %v\n%s", release, err, log)
		}
		off, on := strings.LastIndex(log, "disable --now monitor-v2-"+gone+".service"), strings.LastIndex(log, "enable --now monitor-v2-"+here+".service")
		if off < 0 || on < off || strings.Count(log[on:], "monitor-v2-"+gone) > 0 {
			t.Fatalf("want %s stopped for good, then %s enabled:\n%s", gone, here, log)
		}
	}

	must(t, os.WriteFile(fail, nil, 0o644))
	if out, err := run(now, "upgrade.sh", "--somnus-snmp-listen", at); err == nil || !strings.Contains(out, "2.2.80 restored") {
		t.Fatalf("an upgrade whose probe does not start: %v\n%s", err, out)
	}
	expect("2.2.80", "blackbox", "probe")
	must(t, os.Remove(fail))
	if out, err := run(now, "upgrade.sh", "--somnus-snmp-listen", at); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	expect("2.2.90", "probe", "blackbox")
	if out, err := run(now, "rollback.sh", "--level", "program"); err != nil {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	expect("2.2.80", "blackbox", "probe")
	if read(t, bbConfig) != "modules: {}\n" {
		t.Fatal("the configuration Blackbox reads is gone")
	}
	if out, err := run(now, "upgrade.sh", "--somnus-snmp-listen", at); err != nil {
		t.Fatalf("second upgrade: %v\n%s", err, out)
	}
	expect("2.2.90", "probe", "blackbox")
	if out, err := run(now, "uninstall.sh"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if left, _ := filepath.Glob(filepath.Join(units, "monitor-v2*")); len(left) != 0 {
		t.Fatalf("units left behind: %v", left)
	}
}
