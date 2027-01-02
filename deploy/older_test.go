package deploy

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The published releases the upgrade is tested with: 2.3.2, which this release
// installs over, and 2.3.1, which it refuses.
const (
	release232 = "5a1bbc1fd0db77f01675246cfb07a1c59b629eb0"
	release231 = "d89df7f1cf9a53ce42ad290b261247fb0da74d0c"
)

// oldSource is the tree of an earlier commit. Without the commit in the local
// history the test skips, unless SOMNUS_REQUIRE_OLD=1 (CI), where it fails.
func oldSource(t *testing.T, commit string) string {
	t.Helper()
	root := repoRoot(t)
	if err := exec.Command("git", "-C", root, "cat-file", "-e", commit+"^{commit}").Run(); err != nil {
		if os.Getenv("SOMNUS_REQUIRE_OLD") == "1" {
			t.Fatalf("commit %s not available (fetch it before running): %v", commit, err)
		}
		t.Skipf("commit %s not in local history", commit)
	}
	src := t.TempDir()
	archive := exec.Command("bash", "-c", fmt.Sprintf("git -C %q archive %s | tar -x -C %q", root, commit, src))
	if out, err := archive.CombinedOutput(); err != nil {
		t.Fatalf("git archive: %v\n%s", err, out)
	}
	return src
}

// oldRelease makes a package with the scripts, templates, names and program of
// a published release.
func oldRelease(t *testing.T, version, commit string) string {
	t.Helper()
	src := oldSource(t, commit)
	program, scripts := "somnus", "deploy"
	if version == "2.3.1" {
		program, scripts = "monitor", "deploy/v2"
	}
	pkg := filepath.Join(t.TempDir(), "somnus-"+version)
	copyDir(t, filepath.Join(src, scripts), filepath.Join(pkg, "deploy"))
	for _, dir := range []string{"bin", "docs"} {
		must(t, os.MkdirAll(filepath.Join(pkg, dir), 0o755))
	}
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-X main.version="+version, "-o", filepath.Join(pkg, "bin", program), "./cmd/"+program)
	build.Dir = src
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", version, err, out)
	}
	must(t, os.WriteFile(filepath.Join(pkg, "docs/RELEASE"), []byte("version="+version+"\n"), 0o644))
	addStandIns(t, pkg)
	writeSums(t, pkg)
	return pkg
}

// tree lists every file below root but the ones skip names, with what is in it.
func tree(t *testing.T, root string, skip *regexp.Regexp) map[string]string {
	t.Helper()
	out := map[string]string{}
	must(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, root)
		if skip != nil && skip.MatchString(name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.IsDir():
			out[name] = "folder"
		case d.Type()&fs.ModeSymlink != 0:
			out[name], err = os.Readlink(path)
		default:
			out[name] = read(t, path)
		}
		return err
	}))
	return out
}

func sameTree(t *testing.T, what string, want, got map[string]string) {
	t.Helper()
	for name, body := range want {
		if other, ok := got[name]; !ok {
			t.Errorf("%s: %s is gone", what, name)
		} else if other != body {
			t.Errorf("%s: %s changed", what, name)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s: %s is new", what, name)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

// killed runs a script that dies at a point.
func (s stage) killed(at, pkg, name string, args ...string) {
	s.t.Helper()
	out, err := runScriptEnv(append(os.Environ(), "SOMNUS_DEPLOY_KILL_AT="+at), filepath.Join(pkg, "deploy", name),
		append([]string{"--root", s.root, "--no-systemd", "--no-user"}, args...)...)
	if err == nil || !strings.Contains(err.Error(), "killed") {
		s.t.Fatalf("%s did not die at %s: %v\n%s", name, at, err, out)
	}
}

func (s stage) put(name, body string) {
	s.t.Helper()
	must(s.t, os.MkdirAll(filepath.Dir(filepath.Join(s.root, name)), 0o755))
	must(s.t, os.WriteFile(filepath.Join(s.root, name), []byte(body), 0o640))
}

func (s stage) has(name string) bool {
	_, err := os.Lstat(filepath.Join(s.root, name))
	return err == nil
}

// lastBackup is the backup the last upgrade made.
func (s stage) lastBackup() string {
	s.t.Helper()
	list := regexp.MustCompile(`upgrade-done .* backup=(\S+)`).FindAllStringSubmatch(read(s.t, filepath.Join(s.root, "var/lib/somnus/deploy.log")), -1)
	if len(list) == 0 {
		s.t.Fatal("no upgrade in deploy.log")
	}
	return list[len(list)-1][1]
}

// rows hashes every row of every table of a database.
func rows(t *testing.T, path string) map[string]int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	must(t, err)
	defer db.Close()
	query := func(q string, args ...any) (out []string) {
		t.Helper()
		r, err := db.Query(q, args...)
		must(t, err)
		defer r.Close()
		for r.Next() {
			var v sql.NullString
			must(t, r.Scan(&v))
			out = append(out, v.String)
		}
		must(t, r.Err())
		return out
	}
	out := map[string]int{}
	for _, table := range query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`) {
		var cols []string
		for _, c := range query(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, table) {
			cols = append(cols, `quote("`+c+`")`)
		}
		for _, row := range query(`SELECT ` + strings.Join(cols, ` || '|' || `) + ` FROM "` + table + `"`) {
			sum := sha256.Sum256([]byte(row))
			out[table+" "+hex.EncodeToString(sum[:])]++
		}
	}
	return out
}

// holds fails when a row of before is not in the database any more.
func holds(t *testing.T, what string, before map[string]int, path string) {
	t.Helper()
	now := rows(t, path)
	var bad []string
	for row, n := range before {
		if now[row] < n {
			bad = append(bad, strings.Fields(row)[0])
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Fatalf("%s: rows lost or changed in %v", what, bad)
	}
}

func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := ln.Addr().String()
	must(t, ln.Close())
	return addr
}

// used232 is a server with 2.3.2 as somebody uses it.
func used232(t *testing.T, old string) stage {
	t.Helper()
	s := stage{t: t, root: t.TempDir()}
	s.ok(old, "install.sh", "--listen", freePort(t))
	s.put("etc/somnus/snmp/community-core", "word\n")
	s.put("etc/systemd/system/somnus.service.d/local.conf", "[Service]\nEnvironment=SOMNUS_SNMP_COMMUNITY=word\n")
	s.put("var/lib/somnus/prometheus-v3/01KD0000000000000000000001/meta.json", "block")
	s.put("var/lib/somnus/prometheus-v3/wal/00000001", "last hours")
	s.somnus("workspace-create", "-workspace", "before", "-name", "Before")
	s.somnus("load-fixture", "-file", filepath.Join(repoRoot(t), "fixtures/demo/workspace.json"))
	return s
}

// What changes by itself in an installation.
var byItself = regexp.MustCompile(`/(releases|backups|pre-rollback-[^/]*|deploy-state|recovery)(/|$)|/(deploy\.log|\.deploy\.lock|somnus\.db.*|\.owner.*|previous)$`)

// The published 2.3.2 is upgraded in place and comes back, by the scripts of
// either release and wherever an operation was cut off: every row, every
// setting and the history are there each time.
func TestUpgradeFrom232AndBack(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two programs")
	}
	old, now := oldRelease(t, "2.3.2", release232), makePackage(t, "2.9.2")
	db := func(s stage) string { return filepath.Join(s.root, "var/lib/somnus/somnus.db") }
	at := func(s stage, version string) {
		s.t.Helper()
		if got := s.link("current"); got != "releases/"+version || s.has("var/lib/somnus/deploy-state/inflight") {
			s.t.Fatalf("current is %s, want %s; journal %t", got, version, s.has("var/lib/somnus/deploy-state/inflight"))
		}
	}
	t.Run("in one go", func(t *testing.T) {
		t.Parallel()
		s := used232(t, old)
		before, was := rows(t, db(s)), tree(t, s.root, byItself)
		if len(before) < 50 {
			t.Fatalf("too little data to prove anything: %d rows", len(before))
		}
		s.ok(now, "upgrade.sh")
		at(s, "2.9.2")
		holds(t, "upgrade", before, db(s))
		for _, name := range []string{"/etc/somnus/snmp/community-core", "/etc/somnus/snmp/auth.yml", "/etc/somnus/config.json", "/etc/somnus/ping.json", "/etc/systemd/system/somnus.service.d/local.conf",
			"/var/lib/somnus/prometheus-v3/01KD0000000000000000000001/meta.json", "/var/lib/somnus/prometheus-v3/wal/00000001"} {
			if got := read(t, filepath.Join(s.root, name)); got != was[name] {
				t.Errorf("%s: %q", name, got)
			}
		}
		// The program alone goes back, with what was written since.
		s.somnus("workspace-create", "-workspace", "after", "-name", "After")
		s.ok(now, "rollback.sh", "--level", "program")
		at(s, "2.3.2")
		sameTree(t, "program rollback", was, tree(t, s.root, byItself))
		if _, err := s.try("workspace-create", "-workspace", "after", "-name", "x"); err == nil {
			t.Error("what was written after the upgrade is gone")
		}
		// Again, and back with the script of 2.3.2 and the data of then.
		s.ok(now, "upgrade.sh")
		backup := s.lastBackup()
		s.somnus("workspace-create", "-workspace", "later", "-name", "Later")
		s.ok(old, "rollback.sh", "--level", "data", "--with-program", "--backup", backup)
		at(s, "2.3.2")
		sameTree(t, "data rollback", was, tree(t, s.root, byItself))
		holds(t, "data rollback", before, db(s))
		s.somnus("workspace-create", "-workspace", "later", "-name", "Later")
	})
	for _, point := range []string{"stopped", "switched", "migrated", "config_applied"} {
		t.Run("upgrade cut off at "+point, func(t *testing.T) {
			t.Parallel()
			s := used232(t, old)
			before, was := rows(t, db(s)), tree(t, s.root, byItself)
			s.killed(point, now, "upgrade.sh")
			for _, pkg := range []string{old, now} {
				if out, err := s.script(pkg, "upgrade.sh"); err == nil || !strings.Contains(out, "recover first") && !strings.Contains(out, "nothing to do") {
					t.Fatalf("upgrade.sh goes on: %v\n%s", err, out)
				}
			}
			s.ok(now, "rollback.sh", "--level", "program", "--to", "2.3.2")
			at(s, "2.3.2")
			sameTree(t, point, was, tree(t, s.root, byItself))
			holds(t, point, before, db(s))
			s.ok(now, "upgrade.sh")
			at(s, "2.9.2")
		})
	}
	for _, point := range []string{"stopped", "db_restored", "config_restored", "switched"} {
		t.Run("rollback cut off at "+point, func(t *testing.T) {
			t.Parallel()
			s := used232(t, old)
			before, was := rows(t, db(s)), tree(t, s.root, byItself)
			s.ok(now, "upgrade.sh")
			args := []string{"--level", "data", "--with-program", "--to", "2.3.2", "--backup", s.lastBackup()}
			s.killed(point, now, "rollback.sh", args...)
			s.ok(now, "rollback.sh", args...)
			at(s, "2.3.2")
			sameTree(t, point, was, tree(t, s.root, byItself))
			holds(t, point, before, db(s))
		})
	}
	// The new release does not start: 2.3.2 runs again by itself.
	t.Run("does not start", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer srv.Close()
		addr := strings.TrimPrefix(srv.URL, "http://")
		s := stage{t: t, root: t.TempDir()}
		s.ok(old, "install.sh", "--listen", addr, "--prom-listen", addr, "--probe-listen", addr, "--snmp-listen", addr, "--somnus-snmp-listen", addr)
		s.somnus("workspace-create", "-workspace", "before", "-name", "Before")
		before, was := rows(t, db(s)), tree(t, s.root, byItself)
		mock := t.TempDir()
		tried := filepath.Join(mock, "tried")
		must(t, os.WriteFile(filepath.Join(mock, "systemctl"), []byte("#!/usr/bin/env bash\ncase \"$*\" in 'enable --now somnus-probe'*) [ -e '"+tried+"' ] || { : >'"+tried+"'; exit 1; } ;; esac\n"), 0o755))
		out, err := runScriptEnv(append(os.Environ(), "PATH="+mock+string(os.PathListSeparator)+os.Getenv("PATH")), filepath.Join(now, "deploy/upgrade.sh"), "--root", s.root, "--no-user")
		if err == nil || !strings.Contains(out, "2.3.2 restored") {
			t.Fatalf("%v\n%s", err, out)
		}
		at(s, "2.3.2")
		sameTree(t, "restored", was, tree(t, s.root, byItself))
		holds(t, "restored", before, db(s))
	})
	t.Run("drop-in search", func(t *testing.T) {
		t.Parallel()
		s := used232(t, old)
		const (
			runtime = "run/systemd/system/somnus.service.d/own.conf"
			local   = "etc/systemd/system/somnus.service.d/"
			vendor  = "usr/lib/systemd/system/"
			oldFile = "[Service]\nEnvironmentFile=-/etc/default/somnus-*.env\n"
			reset   = "[Service]\nEnvironmentFile=\n"
		)
		s.put("etc/default/somnus-a.env", "MONITOR_LISTEN=secret-word\n")
		check := func(wantOld bool) {
			t.Helper()
			out, err := s.script(now, "upgrade.sh", "--dry-run")
			if (err != nil) != wantOld || strings.Contains(out, "somnus-a.env:1: MONITOR_LISTEN") != wantOld || strings.Contains(out, "secret-word") {
				t.Fatalf("expected old setting %t, got %v", wantOld, err)
			}
		}
		s.put(runtime, oldFile)
		check(true)
		s.put(local+"own.conf", "[Service]\nEnvironment=SOMNUS_LISTEN=127.0.0.1:9\n")
		check(false)
		// A later filename clears the list even from a lower priority directory.
		s.put(local+"10-first.conf", oldFile)
		s.put(vendor+"somnus.service.d/20-last.conf", reset)
		check(false)
		s.put(vendor+"service.d/30-shared.conf", oldFile)
		check(true)
		s.put("run/systemd/system/service.d/30-shared.conf", reset)
		check(false)
		s.put("usr/local/lib/systemd/system/somnus-.service.d/40-prefix.conf", oldFile)
		check(true)
		s.put("etc/systemd/system/somnus-.service.d/40-prefix.conf", reset)
		check(false)
		// The more specific prefix wins within the same search directory.
		s.put("etc/systemd/system/somnus-snmp-.service.d/40-prefix.conf", oldFile)
		check(true)
		mask := filepath.Join(s.root, "etc/systemd/system/somnus-snmp-exporter.service.d/40-prefix.conf")
		must(t, os.MkdirAll(filepath.Dir(mask), 0o755))
		must(t, os.Symlink("/dev/null", mask))
		check(false)
		// A dangling, unmasked file cannot be checked. It must not be skipped.
		must(t, os.Symlink("missing", filepath.Join(s.root, local+"broken.conf")))
		if out, err := s.script(now, "upgrade.sh", "--dry-run"); err == nil || !strings.Contains(out, "broken.conf") {
			t.Fatal("unreadable drop-in did not stop the upgrade")
		}
	})
	t.Run("manager drop-ins", func(t *testing.T) {
		t.Parallel()
		s := used232(t, old)
		mock := t.TempDir()
		must(t, os.WriteFile(filepath.Join(mock, "systemctl"), []byte(`#!/bin/sh
[ "$1" = show ] || exit 1
[ "$STALE" != unavailable ] || exit 1
printf 'LoadState=loaded\nNeedDaemonReload=%s\nDropInPaths=%s\n' "$STALE" "$DROPS"
`), 0o755))
		s.put("outside/10-alias.conf", "[Service]\nEnvironmentFile="+s.root+"/etc/default/*.env\n")
		s.put("outside/20-clear.conf", "[Service]\nEnvironmentFile=\n")
		s.put("etc/default/test.env", "MONITOR_LISTEN=secret-word\n")
		first := s.root + "/outside/10-alias.conf"
		for _, tc := range []struct{ files, stale, want string }{
			{first, "no", "test.env:1: MONITOR_LISTEN"},
			{first + " " + s.root + "/outside/20-clear.conf", "no", ""},
			{"", "no", ""},
			{"", "yes", "daemon-reload"},
			{"", "unavailable", "Cannot verify drop-ins"},
			{`"/ambiguous path.conf"`, "no", "Cannot verify drop-ins"},
		} {
			env := append(os.Environ(), "PATH="+mock+string(os.PathListSeparator)+os.Getenv("PATH"), "DROPS="+tc.files, "STALE="+tc.stale)
			out, err := runScriptEnv(env, filepath.Join(now, "deploy/upgrade.sh"), "--dry-run", "--no-user",
				"--prefix", s.root+"/opt/somnus", "--etc", s.root+"/etc/somnus", "--data", s.root+"/var/lib/somnus", "--unit-dir", s.root+"/etc/systemd/system")
			if (err != nil) != (tc.want != "") || !strings.Contains(out, tc.want) || strings.Contains(out, "secret-word") {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		}
	})
	t.Run("EnvironmentFile glob", func(t *testing.T) {
		t.Parallel()
		s := used232(t, old)
		const drop = "etc/systemd/system/somnus.service.d/own.conf"
		s.put(drop, "[Service]\nEnvironmentFile=-/etc/default/somnus-*.env\n")
		s.put("etc/default/somnus-a.env", "SOMNUS_LISTEN=127.0.0.1:8089\n")
		s.put("etc/default/somnus-b.env", "# remark\n MONITOR_V1_SNMP_COMMUNITY =secret-word\n")
		mock := t.TempDir()
		must(t, os.WriteFile(filepath.Join(mock, "systemctl"), []byte("#!/bin/sh\nif [ \"$1\" = stop ]; then touch '"+mock+"/stopped'; fi\n"), 0o755))
		was := tree(t, s.root, regexp.MustCompile(`/\.deploy\.lock$`))
		out, err := runScriptEnv(append(os.Environ(), "PATH="+mock+string(os.PathListSeparator)+os.Getenv("PATH"), "SOMNUS_DEPLOY_KILL_AT=stopped"), filepath.Join(now, "deploy/upgrade.sh"), "--root", s.root, "--no-user")
		if err == nil || !strings.Contains(out, "somnus-b.env:2: MONITOR_V1_SNMP_COMMUNITY") || strings.Contains(out, "secret-word") {
			t.Fatalf("expected a refusal with only the setting name: %v", err)
		}
		if _, err := os.Stat(filepath.Join(mock, "stopped")); !os.IsNotExist(err) {
			t.Fatal("called systemctl stop")
		}
		sameTree(t, "refused", was, tree(t, s.root, regexp.MustCompile(`/\.deploy\.lock$`)))

		s.put("etc/default/somnus-b.env", "SOMNUS_SNMP_COMMUNITY=secret-word\n")
		s.put("etc/default/old.env", "MONITOR_LISTEN=127.0.0.1:9\n")
		s.put(`etc/default/somnus "private"/%.env`, "MONITOR_PROBE=127.0.0.1:9\n")
		for _, path := range []string{`-/etc/default/%p "private"/%%.env`, `-/etc/default/%N "private"/?.env`, `%E/default/somnus "private"/[a-z%%].env`} {
			s.put(drop, "[Service]\n EnvironmentFile = "+path+" \n")
			if out, err := s.script(now, "upgrade.sh", "--dry-run"); err == nil || !strings.Contains(out, "%.env:1: MONITOR_PROBE") {
				t.Errorf("failed to check %q", path)
			}
		}
		for _, path := range []string{"/etc/default/missing-*", "-/etc/default/%H.env", `-"/etc/default/broken`, `"-/etc/default/old.env"`, `-'/etc/default/old.env'`} {
			s.put(drop, "[Service]\nEnvironmentFile="+path+"\n")
			if out, err := s.script(now, "upgrade.sh", "--dry-run"); err == nil || !strings.Contains(out, "own.conf:2") || !strings.Contains(out, "EnvironmentFile") || strings.Contains(out, "MONITOR_LISTEN") {
				t.Errorf("no actionable refusal for %q", path)
			}
		}

		s.put("etc/default/somnus-a.env", "# MONITOR_DATA_DIR=unused\n; MONITOR_LISTEN=unused\nSOMNUS_SNMP_COMMUNITY=MONITOR_LISTEN\nNOTE=$(touch "+mock+"/executed)\n")
		s.put("etc/systemd/system/somnus.service.d/early.conf", "[Service]\nEnvironmentFile=/etc/default/old.env\nPassEnvironment=MONITOR_LISTEN\n")
		s.put("etc/systemd/system/somnus-unrelated.service.d/own.conf", "[Service]\nEnvironmentFile=/etc/default/old.env\n")
		s.put(drop, `[Service]
EnvironmentFile=
PassEnvironment=
Environment="NOTE=ignore MONITOR_LISTEN=unused"
EnvironmentFile=-/etc/default/missing-*
EnvironmentFile=-/etc/default/absent
EnvironmentFile=/etc/default/somnus-*.env
`)
		s.ok(now, "upgrade.sh")
		if _, err := os.Stat(filepath.Join(mock, "executed")); !os.IsNotExist(err) {
			t.Fatal("executed environment file contents")
		}
		s.ok(now, "rollback.sh", "--level", "program")
		at(s, "2.3.2")
	})
	// A name from before 2.3.2 in the operator's own settings, which 2.3.2 read:
	// it is named before anything stops.
	t.Run("old names in the settings", func(t *testing.T) {
		t.Parallel()
		s := used232(t, old)
		s.put("etc/default/own", "# MONITOR_LISTEN stays in a remark\nMONITOR_V1_SNMP_COMMUNITY=secret-word\n")
		s.put("etc/systemd/system/somnus.service.d/own.conf", "[Service]\nEnvironmentFile=-/etc/default/own\nEnvironment=\"MONITOR_LISTEN=127.0.0.1:9\"\n")
		was := tree(t, s.root, regexp.MustCompile(`/\.deploy\.lock$`))
		out, err := s.script(now, "upgrade.sh")
		if err == nil || !strings.Contains(out, "own.conf:3: MONITOR_LISTEN") || !strings.Contains(out, "etc/default/own:2: MONITOR_V1_SNMP_COMMUNITY") || strings.Contains(out, "secret-word") || strings.Contains(out, "own:1") {
			t.Fatalf("%v\n%s", err, out)
		}
		sameTree(t, "refused", was, tree(t, s.root, regexp.MustCompile(`/\.deploy\.lock$`)))
		s.put("etc/default/own", "SOMNUS_SNMP_COMMUNITY=secret-word\n")
		s.put("etc/systemd/system/somnus.service.d/own.conf", "[Service]\nEnvironmentFile=-/etc/default/own\n")
		s.ok(now, "upgrade.sh")
	})
}

// 2.3.1 is refused by every script and stays as it is, installed or with only
// its data left; over 2.3.2 it gets here, and nothing of it is left behind.
func TestRelease231GoesOver232(t *testing.T) {
	if testing.Short() {
		t.Skip("builds three programs")
	}
	older, old, now := oldRelease(t, "2.3.1", release231), oldRelease(t, "2.3.2", release232), makePackage(t, "2.9.2")
	venue := func(t *testing.T) stage {
		t.Helper()
		s := stage{t: t, root: t.TempDir()}
		s.ok(older, "install.sh", "--listen", freePort(t))
		s.put("var/lib/monitor-v2/prometheus/wal/00000001", "last hours")
		cmd := exec.Command(filepath.Join(s.root, "opt/monitor-v2/current/bin/monitor"), "workspace-create", "-config", filepath.Join(s.root, "etc/monitor-v2/config.json"), "-workspace", "before", "-name", "Before")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return s
	}
	refused := func(s stage, what string) {
		s.t.Helper()
		was := tree(s.t, s.root, nil)
		for _, args := range [][]string{{"install.sh"}, {"upgrade.sh"}, {"rollback.sh", "--level", "program"}, {"uninstall.sh"}, {"scrape-profile.sh", "plan"}} {
			if out, err := s.script(now, args[0], args[1:]...); err == nil || !strings.Contains(out, "upgrade to 2.3.2 first") || !strings.Contains(out, "先用 2.3.2 的安装包升级") {
				s.t.Fatalf("%s, %s: %v\n%s", what, args[0], err, out)
			}
			sameTree(s.t, what+", "+args[0], was, tree(s.t, s.root, nil))
		}
	}
	t.Run("installed", func(t *testing.T) {
		t.Parallel()
		s := venue(t)
		refused(s, "installed")
		// What is refused goes the way it is told.
		s.ok(old, "upgrade.sh")
		s.ok(now, "upgrade.sh")
		if s.link("current") != "releases/2.9.2" || s.link("previous") != "releases/2.3.2" {
			t.Errorf("links %s, %s", s.link("current"), s.link("previous"))
		}
		if _, err := s.try("workspace-create", "-workspace", "before", "-name", "x"); err == nil {
			t.Error("the data of 2.3.1 is gone")
		}
		if got := read(t, filepath.Join(s.root, "var/lib/somnus/prometheus-v3/wal/00000001")); got != "last hours" {
			t.Errorf("history %q", got)
		}
		for _, name := range []string{"opt/monitor-v2", "etc/monitor-v2", "var/lib/monitor-v2", "opt/somnus/releases/2.3.1", "var/lib/somnus/prometheus"} {
			if s.has(name) {
				t.Errorf("%s is left", name)
			}
		}
		// Back to 2.3.2, once more, and never past it.
		s.ok(now, "rollback.sh", "--level", "program")
		s.ok(now, "upgrade.sh")
		if out, err := s.script(now, "rollback.sh", "--level", "program", "--to", older); err == nil || !strings.Contains(out, "is older than 2.3.2") {
			t.Fatalf("back to 2.3.1: %v\n%s", err, out)
		}
	})
	t.Run("only its data", func(t *testing.T) {
		t.Parallel()
		s := venue(t)
		s.ok(older, "uninstall.sh")
		refused(s, "uninstalled")
		// Renamed, as the message says, it is a server without Somnus.
		for _, dir := range []string{"etc/", "var/lib/"} {
			must(t, os.Rename(filepath.Join(s.root, dir+"monitor-v2"), filepath.Join(s.root, dir+"monitor-old")))
		}
		s.ok(now, "install.sh")
	})
	// 2.3.2 was cut off while it renamed: it is finished with 2.3.2.
	for _, point := range []string{"moved_prefix", "moved_etc", "moved_db", "moved"} {
		t.Run("cut off at "+point, func(t *testing.T) {
			t.Parallel()
			s := venue(t)
			s.killed(point, old, "upgrade.sh")
			refused(s, point)
		})
	}
	t.Run("a backup of its own", func(t *testing.T) {
		t.Parallel()
		s := venue(t)
		cmd := exec.Command(filepath.Join(s.root, "opt/monitor-v2/current/bin/monitor"), "backup-create", "-config", filepath.Join(s.root, "etc/monitor-v2/config.json"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		s.ok(old, "upgrade.sh")
		s.ok(now, "upgrade.sh")
		list, _ := filepath.Glob(filepath.Join(s.root, "var/lib/somnus/backups/*/monitor.db.enc"))
		if len(list) == 0 {
			t.Fatal("no backup of 2.3.1")
		}
		if out, err := s.script(now, "rollback.sh", "--level", "data", "--backup", filepath.Dir(list[0])); err == nil || !strings.Contains(out, "refused before stop") {
			t.Fatalf("%v\n%s", err, out)
		}
		if out, err := s.try("backup-verify", "-dir", filepath.Dir(list[0])); err == nil || !strings.Contains(out, "restore it with 2.3.2") {
			t.Fatalf("%v\n%s", err, out)
		}
	})
	// A disk mounted under the old name keeps it; 2.3.2 points to it.
	t.Run("a mounted disk", func(t *testing.T) {
		t.Parallel()
		s := venue(t)
		mock := t.TempDir()
		must(t, os.WriteFile(filepath.Join(mock, "mountpoint"), []byte("#!/usr/bin/env bash\ncase \"$*\" in *'/var/lib/monitor-v2') exit 0 ;; esac\nexit 1\n"), 0o755))
		if out, err := runScriptEnv(append(os.Environ(), "PATH="+mock+string(os.PathListSeparator)+os.Getenv("PATH")), filepath.Join(old, "deploy/upgrade.sh"), "--root", s.root, "--no-systemd", "--no-user"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if to, err := os.Readlink(filepath.Join(s.root, "var/lib/somnus")); err != nil || to != filepath.Join(s.root, "var/lib/monitor-v2") {
			t.Fatalf("%s %v", to, err)
		}
		s.ok(now, "upgrade.sh")
		s.ok(now, "rollback.sh", "--level", "data", "--with-program", "--backup", s.lastBackup())
		s.ok(now, "upgrade.sh")
		if _, err := s.try("workspace-create", "-workspace", "before", "-name", "x"); err == nil {
			t.Error("the data is gone")
		}
	})
}
