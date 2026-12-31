package deploy

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// release231 is the published 2.3.1, the last release with the old names.
const release231 = "d89df7f1cf9a53ce42ad290b261247fb0da74d0c"

// oldRelease makes a package with the scripts, templates and names of 2.3.1,
// and its program, or another one.
func oldRelease(t *testing.T, version, program string) string {
	t.Helper()
	src := oldSource(t, release231)
	if program == "" {
		program = buildOld(t, src, version)
	}
	pkg := filepath.Join(t.TempDir(), "somnus-"+version)
	copyDir(t, filepath.Join(src, "deploy/v2"), filepath.Join(pkg, "deploy"))
	must(t, os.MkdirAll(filepath.Join(pkg, "bin"), 0o755))
	must(t, os.MkdirAll(filepath.Join(pkg, "docs"), 0o755))
	raw, err := os.ReadFile(program)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(pkg, "bin/monitor"), raw, 0o755))
	must(t, os.WriteFile(filepath.Join(pkg, "docs/RELEASE"), []byte("version="+version+"\n"), 0o644))
	addStandIns(t, pkg)
	writeSums(t, pkg)
	return pkg
}

// tree lists every file of an installation with what is in it, but for what
// changes by itself.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	changes := regexp.MustCompile(`/(releases|backups|keys|pre-rollback-[^/]*|deploy-state|prometheus-v3|recovery)(/|$)|/(deploy\.log|\.deploy\.lock|(monitor|somnus)\.db.*|\.owner.*|previous)$`)
	out := map[string]string{}
	must(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, root)
		if changes.MatchString(name) {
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
			t.Errorf("%s: %s changed:\n%s\nwas\n%s", what, name, other, body)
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

const operatorSettings = `# monitor-v2 stays in a remark
[Unit]
After=monitor-v2-prometheus.service
[Service]
Environment=MONITOR_V1_SNMP_COMMUNITY=word MONITOR_LISTEN=127.0.0.1:9
ExecStart=
ExecStart=/opt/monitor-v2/current/bin/monitor serve -config /etc/monitor-v2/config.json
BindReadOnlyPaths=/etc/monitor-v2/extra:/opt/monitor-v2-notes
`

// venue is a server with 2.3.1 as somebody uses it.
func venue(t *testing.T, old string) stage {
	t.Helper()
	s := stage{t: t, root: t.TempDir()}
	s.ok(old, "install.sh", "--listen", freePort(t))
	put := func(name, body string) {
		t.Helper()
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(s.root, name)), 0o755))
		must(t, os.WriteFile(filepath.Join(s.root, name), []byte(body), 0o640))
	}
	put("etc/monitor-v2/collection.json", `{"workspaces": [{"credentials": {"a": {"community_file": "`+s.root+`/etc/monitor-v2/snmp/community-core"}}}]}`+"\n")
	put("etc/monitor-v2/snmp/community-core", "word\n")
	put("etc/monitor-v2/v2-scrape.env", "OLD=1\n")
	put("etc/systemd/system/monitor-v2.service.d/local.conf", operatorSettings)
	put("etc/cron.d/monitor", "0 4 * * * root /opt/monitor-v2/current/bin/monitor backup-create\n")
	put("var/lib/monitor-v2/targets/players/v2-player-ping-0123456789abcdef.json", "[]\n")
	put("var/lib/monitor-v2/targets/players/by-hand.json", "[]\n")
	put("var/lib/monitor-v2/prometheus/wal/00000001", "last hours")
	s.old("workspace-create", "-workspace", "before", "-name", "Before")
	return s
}

// old runs the program of an installation with the old names.
func (s stage) old(args ...string) string {
	s.t.Helper()
	cmd := exec.Command(filepath.Join(s.root, "opt/monitor-v2/current/bin/monitor"), append([]string{args[0], "-config", filepath.Join(s.root, "etc/monitor-v2/config.json")}, args[1:]...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return string(out)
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

func (s stage) absent(names ...string) {
	s.t.Helper()
	for _, name := range names {
		if list, _ := filepath.Glob(filepath.Join(s.root, name)); len(list) > 0 {
			s.t.Errorf("%s is there", list)
		}
	}
}

// The real 2.3.1 is renamed by the upgrade, with everything the operator
// added, and is as it was after the way back.
func TestTheNamesOf231AreRenamedAndBack(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two programs")
	}
	now := makePackage(t, "2.9.2")
	next := clonePackage(t, now, "2.9.3")
	old := oldRelease(t, "2.3.1", "")
	s := venue(t, old)
	was := tree(t, s.root)
	info := func(name string) os.FileInfo {
		t.Helper()
		st, err := os.Stat(filepath.Join(s.root, name))
		must(t, err)
		return st
	}
	key := info("var/lib/monitor-v2/keys")

	out := s.ok(now, "upgrade.sh")
	s.absent("opt/monitor-v2", "etc/monitor-v2", "var/lib/monitor-v2", "etc/systemd/system/monitor-v2*", "etc/somnus/prometheus/monitor-v2*", "var/lib/somnus/targets/*/v2-*", "var/lib/somnus/monitor.db*", "etc/somnus/monitor.json")
	if s.link("current") != "releases/2.9.2" || s.link("previous") != "releases/2.3.1" {
		t.Errorf("links %s, %s", s.link("current"), s.link("previous"))
	}
	if !os.SameFile(key, info("var/lib/somnus/keys")) {
		t.Error("the data was copied, not renamed")
	}
	if got := read(t, filepath.Join(s.root, "var/lib/somnus/targets/players/somnus-player-ping-0123456789abcdef.json")); got != "[]\n" {
		t.Errorf("target list %q", got)
	}
	for _, name := range []string{"config.json", "collection.json", "prometheus/prometheus.yml"} {
		if text := read(t, filepath.Join(s.root, "etc/somnus", name)); strings.Contains(text, "monitor") || !strings.Contains(text, s.root) {
			t.Errorf("%s:\n%s", name, text)
		}
	}
	settings := read(t, filepath.Join(s.root, "etc/systemd/system/somnus.service.d/local.conf"))
	if want := strings.NewReplacer("After=monitor-v2", "After=somnus", "MONITOR_V1_SNMP", "SOMNUS_SNMP", "MONITOR_LISTEN", "SOMNUS_LISTEN", "/etc/monitor-v2/", "/etc/somnus/",
		"/opt/monitor-v2/current/bin/monitor", "/opt/somnus/current/bin/somnus").Replace(operatorSettings); settings != want {
		t.Errorf("settings of the operator:\n%s", settings)
	}
	for _, want := range []string{"/etc/cron.d/monitor", "systemctl status somnus", "/opt/somnus/current/deploy/rollback.sh"} {
		if !strings.Contains(out, want) {
			t.Errorf("the upgrade does not name %s:\n%s", want, out)
		}
	}
	log := read(t, filepath.Join(s.root, "var/lib/somnus/deploy.log"))
	backup := regexp.MustCompile(`upgrade-done .* backup=(\S+)`).FindStringSubmatch(log)
	if backup == nil || !strings.HasPrefix(backup[1], s.root+"/var/lib/somnus/backups/") {
		t.Fatalf("deploy.log:\n%s", log)
	}
	s.somnus("backup-verify", "-dir", backup[1])
	s.somnus("workspace-create", "-workspace", "after", "-name", "After")

	// The scripts of 2.3.1 know nothing of it and change nothing.
	if out, err := s.script(old, "rollback.sh", "--level", "program"); err == nil || !strings.Contains(out, "missing configuration") {
		t.Fatalf("the old rollback.sh: %v\n%s", err, out)
	}
	if out, err := s.script(now, "rollback.sh", "--level", "program"); err == nil || !strings.Contains(out, "refused before stop") {
		t.Fatalf("rollback without the data: %v\n%s", err, out)
	}
	if s.link("current") != "releases/2.9.2" {
		t.Fatal("a refused rollback renamed something")
	}

	// Back, with the path of the backup as the log of 2.3.1 had it.
	before := strings.Replace(backup[1], "/var/lib/somnus/", "/var/lib/monitor-v2/", 1)
	s.ok(now, "rollback.sh", "--level", "data", "--with-program", "--backup", before)
	s.absent("opt/somnus", "etc/somnus", "var/lib/somnus", "etc/systemd/system/somnus*")
	sameTree(t, "after the rollback", was, tree(t, s.root))
	if out := s.old("workspace-create", "-workspace", "after", "-name", "After"); !strings.Contains(out, "after") {
		t.Errorf("a Workspace made after the backup is still there: %s", out)
	}
	if kept, _ := filepath.Glob(filepath.Join(s.root, "var/lib/monitor-v2/pre-rollback-*/somnus.db")); len(kept) != 1 {
		t.Errorf("replaced database %v", kept)
	}

	// Once more, and on to the release after that.
	s.ok(now, "upgrade.sh")
	s.ok(next, "upgrade.sh")
	s.absent("opt/monitor-v2", "etc/monitor-v2", "var/lib/monitor-v2", "opt/somnus/releases/2.3.1", "var/lib/somnus/prometheus")
	s.ok(next, "rollback.sh", "--level", "program")
	if s.link("current") != "releases/2.9.2" {
		t.Errorf("back to %s", s.link("current"))
	}
}

// Wherever the upgrade is cut off, and wherever the way back is, 2.3.1 comes
// back as it was.
func TestAnInterruptedRenameIsRecovered(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two programs")
	}
	now := makePackage(t, "2.9.2")
	old := oldRelease(t, "2.3.1", "")
	made := regexp.MustCompile(`(?m)^backup=(\S+)$`)
	back := func(s stage) (args []string) {
		s.t.Helper()
		for _, name := range []string{"somnus", "monitor-v2"} {
			raw, err := os.ReadFile(filepath.Join(s.root, "var/lib", name, "deploy-state/inflight"))
			if err == nil {
				list := made.FindAllStringSubmatch(string(raw), -1)
				return []string{"--level", "data", "--with-program", "--to", "2.3.1", "--backup", list[len(list)-1][1]}
			}
		}
		s.t.Fatal("no journal")
		return nil
	}
	check := func(s stage, was map[string]string, what string) {
		s.t.Helper()
		if s.absent("opt/somnus", "etc/somnus", "var/lib/somnus", "etc/systemd/system/somnus*", "var/lib/monitor-v2/deploy-state/inflight"); s.t.Failed() {
			s.t.FailNow()
		}
		sameTree(s.t, what, was, tree(s.t, s.root))
		s.old("workspace-create", "-workspace", "later", "-name", "Later")
	}
	for _, at := range []string{"stopped", "history_carried", "moving:somnus", "settings_copied", "settings_renamed", "settings_moved", "moved_prefix", "moved_etc", "moved_db", "moved", "switched", "migrated", "config_applied"} {
		t.Run("upgrade "+at, func(t *testing.T) {
			t.Parallel()
			s := venue(t, old)
			was := tree(t, s.root)
			s.killed(at, now, "upgrade.sh")
			for _, script := range []string{"upgrade.sh", "install.sh"} {
				if out, err := s.script(now, script); err == nil || !strings.Contains(out, "rollback.sh --level") && !strings.Contains(out, "upgrade.sh") {
					t.Fatalf("%s goes on: %v\n%s", script, err, out)
				}
			}
			s.ok(now, "rollback.sh", back(s)...)
			check(s, was, "cut off at "+at)
			s.ok(now, "upgrade.sh")
		})
	}
	for _, at := range []string{"stopped", "db_restored", "moving:monitor-v2", "settings_copied", "settings_renamed", "settings_moved", "moved_prefix", "moved_etc", "moved_db", "moved", "config_restored", "switched"} {
		t.Run("rollback "+at, func(t *testing.T) {
			t.Parallel()
			s := venue(t, old)
			was := tree(t, s.root)
			s.ok(now, "upgrade.sh")
			log := regexp.MustCompile(`upgrade-done .* backup=(\S+)`).FindStringSubmatch(read(t, filepath.Join(s.root, "var/lib/somnus/deploy.log")))
			args := []string{"--level", "data", "--with-program", "--to", "2.3.1", "--backup", log[1]}
			s.killed(at, now, "rollback.sh", args...)
			s.ok(now, "rollback.sh", args...)
			check(s, was, "cut off at "+at)
		})
	}
}

// What SQLite left beside the database when the server lost power goes along,
// and only the ping list the configuration names is renamed in it.
func TestTheDatabaseIsRenamedWithItsLog(t *testing.T) {
	lib, err := filepath.Abs("lib.sh")
	must(t, err)
	root := t.TempDir()
	for name, body := range map[string]string{"var/monitor.db": "db", "var/monitor.db-wal": "wal", "var/monitor.db-shm": "shm", "etc/monitor.json": "{}",
		"etc/config.json": `{"a": "` + root + `/etc/monitor.json", "b": "/srv/monitor.json"}`} {
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		must(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o600))
	}
	move := func(to string, want map[string]string) {
		t.Helper()
		// Twice: a move that was cut off is done again.
		cmd := exec.Command("bash", "-euo", "pipefail", "-c", `ROOT="$2" ETC_DIR=/etc DATA_DIR=/var; source "$1"; move_files "$3"; move_files "$3"`, "_", lib, root, to)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		got := map[string]string{}
		for _, dir := range []string{"var", "etc"} {
			list, err := os.ReadDir(filepath.Join(root, dir))
			must(t, err)
			for _, f := range list {
				got[dir+"/"+f.Name()] = strings.ReplaceAll(read(t, filepath.Join(root, dir, f.Name())), root, "")
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("to %s: %v", to, got)
		}
	}
	move("somnus", map[string]string{"var/somnus.db": "db", "var/somnus.db-wal": "wal", "var/somnus.db-shm": "shm", "etc/ping.json": "{}",
		"etc/config.json": `{"a": "/etc/ping.json", "b": "/srv/monitor.json"}`})
	move("monitor-v2", map[string]string{"var/monitor.db": "db", "var/monitor.db-wal": "wal", "var/monitor.db-shm": "shm", "etc/monitor.json": "{}",
		"etc/config.json": `{"a": "/etc/monitor.json", "b": "/srv/monitor.json"}`})
}

// What stands in the way of the new names is found before anything stops; a
// step that fails undoes the ones before it.
func TestARenameThatCannotBeDoneChangesNothing(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two programs")
	}
	now := makePackage(t, "2.9.2")
	old := oldRelease(t, "2.3.1", "")
	s := venue(t, old)
	was := tree(t, s.root)
	unchanged := func(what string) {
		t.Helper()
		sameTree(t, what, was, tree(t, s.root))
		s.absent("var/lib/monitor-v2/deploy-state/inflight")
	}

	if out, err := s.script(now, "install.sh"); err == nil || !strings.Contains(out, "2.3.1 is already installed") || !strings.Contains(out, "upgrade.sh") {
		t.Fatalf("install over 2.3.1: %v\n%s", err, out)
	}
	unchanged("install.sh")
	mine := filepath.Join(s.root, "opt/somnus")
	must(t, os.MkdirAll(filepath.Join(mine, "notes"), 0o755))
	if out, err := s.script(now, "upgrade.sh"); err == nil || !strings.Contains(out, "/opt/somnus is in the way") {
		t.Fatalf("somebody's folder: %v\n%s", err, out)
	}
	must(t, os.RemoveAll(mine))
	unchanged("a folder in the way")
	for _, name := range []string{"var/lib/monitor-v2/somnus.db", "etc/monitor-v2/ping.json"} {
		mine := filepath.Join(s.root, name)
		must(t, os.WriteFile(mine, []byte("mine"), 0o644))
		if out, err := s.script(now, "upgrade.sh"); err == nil || !strings.Contains(out, name+" is in the way") {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		must(t, os.Remove(mine))
		unchanged(name)
	}

	mock := t.TempDir()
	run := func(args ...string) (string, error) {
		return runScriptEnv(append(os.Environ(), "PATH="+mock+string(os.PathListSeparator)+os.Getenv("PATH")),
			filepath.Join(now, "deploy", args[0]), append([]string{"--root", s.root, "--no-systemd", "--no-user"}, args[1:]...)...)
	}
	must(t, os.WriteFile(filepath.Join(mock, "mv"), []byte("#!/usr/bin/env bash\ncase \"$*\" in *'/etc/somnus') echo 'mv: no' >&2; exit 1 ;; esac\nexec /bin/mv \"$@\"\n"), 0o755))
	if out, err := run("upgrade.sh"); err == nil || !strings.Contains(out, "nothing changed, 2.3.1 runs again") {
		t.Fatalf("a rename that fails: %v\n%s", err, out)
	}
	must(t, os.Remove(filepath.Join(mock, "mv")))
	unchanged("a rename that fails")

	// The data on a disk of its own: it stays where it is mounted.
	must(t, os.WriteFile(filepath.Join(mock, "mountpoint"), []byte("#!/usr/bin/env bash\ncase \"$*\" in *'/var/lib/monitor-v2') exit 0 ;; esac\nexit 1\n"), 0o755))
	if out, err := run("upgrade.sh"); err != nil {
		t.Fatalf("a mounted disk: %v\n%s", err, out)
	}
	if to, err := os.Readlink(filepath.Join(s.root, "var/lib/somnus")); err != nil || to != filepath.Join(s.root, "var/lib/monitor-v2") {
		t.Fatalf("%s %v", to, err)
	}
	s.somnus("workspace-create", "-workspace", "after", "-name", "After")
	backup := regexp.MustCompile(`upgrade-done .* backup=(\S+)`).FindStringSubmatch(read(t, filepath.Join(s.root, "var/lib/somnus/deploy.log")))
	if out, err := run("rollback.sh", "--level", "data", "--with-program", "--backup", backup[1]); err != nil {
		t.Fatalf("back on a mounted disk: %v\n%s", err, out)
	}
	unchanged("a mounted disk")
}

// The account keeps its number, and with it everything it owns.
func TestTheAccountIsRenamed(t *testing.T) {
	if testing.Short() {
		t.Skip("shell")
	}
	lib, err := filepath.Abs("lib.sh")
	must(t, err)
	mock, state := t.TempDir(), t.TempDir()
	// Accounts and groups are files with their number.
	for name, body := range map[string]string{
		"id":       `[ "$#" = 1 ] && { echo 0; exit; }; cat "$S/u-$2" 2>/dev/null`,
		"getent":   `cat "$S/g-$2" 2>/dev/null`,
		"usermod":  `mv "$S/u-$3" "$S/u-$2"`,
		"groupmod": `mv "$S/g-$3" "$S/g-$2"`,
		"userdel":  `rm "$S/u-$1" "$S/g-$1"`,
		"groupdel": `rm "$S/g-$1"`,
	} {
		must(t, os.WriteFile(filepath.Join(mock, name), []byte("#!/usr/bin/env bash\n"+body+"\n"), 0o755))
	}
	have := func() string {
		t.Helper()
		list, _ := filepath.Glob(filepath.Join(state, "*"))
		out := ""
		for _, f := range list {
			out += filepath.Base(f) + "=" + read(t, f) + " "
		}
		return out
	}
	move := func(from, to string) {
		t.Helper()
		cmd := exec.Command("bash", "-euo", "pipefail", "-c", `source "$1"; move_account "$2" "$3"`, "_", lib, from, to)
		cmd.Env = append(os.Environ(), "PATH="+mock+string(os.PathListSeparator)+os.Getenv("PATH"), "S="+state)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	for _, f := range []string{"u-monitor-v2", "g-monitor-v2"} {
		must(t, os.WriteFile(filepath.Join(state, f), []byte("997"), 0o644))
	}
	// One left by an installation that was removed, and a person called somnus.
	for _, f := range []string{"u-_somnus", "g-_somnus"} {
		must(t, os.WriteFile(filepath.Join(state, f), []byte("990"), 0o644))
	}
	must(t, os.WriteFile(filepath.Join(state, "u-somnus"), []byte("1000"), 0o644))
	for range 2 {
		move("monitor-v2", "somnus")
		if got := have(); got != "g-_somnus=997 u-_somnus=997 u-somnus=1000 " {
			t.Fatal(got)
		}
	}
	for range 2 {
		move("somnus", "monitor-v2")
		if got := have(); got != "g-monitor-v2=997 u-monitor-v2=997 u-somnus=1000 " {
			t.Fatal(got)
		}
	}
}

// 2.3.1 was uninstalled and its data kept: the new release goes on with it.
func TestInstallTakesTheDataOf231(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two programs")
	}
	now := makePackage(t, "2.9.2")
	old := oldRelease(t, "2.3.1", "")
	for _, at := range []string{"", "settings_copied", "settings_renamed", "settings_moved", "moved_etc", "moved_db"} {
		t.Run(fmt.Sprintf("cut off %q", at), func(t *testing.T) {
			s := venue(t, old)
			s.ok(old, "uninstall.sh")
			if at != "" {
				s.killed(at, now, "install.sh")
			}
			s.ok(now, "install.sh")
			s.absent("opt/monitor-v2", "etc/monitor-v2", "var/lib/monitor-v2", "etc/systemd/system/monitor-v2*")
			if _, err := s.try("workspace-create", "-workspace", "before", "-name", "x"); err == nil {
				t.Error("the data of before is not there")
			}
			if text := read(t, filepath.Join(s.root, "etc/systemd/system/somnus.service.d/local.conf")); !strings.Contains(text, "=/opt/somnus/current/bin/somnus serve") {
				t.Errorf("settings of the operator:\n%s", text)
			}
			if got := read(t, filepath.Join(s.root, "var/lib/somnus/prometheus-v3/wal/00000001")); got != "last hours" {
				t.Errorf("history %q", got)
			}
		})
	}
}
