package v2deploy

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// 2.3.2 brought Prometheus 3, whose data the Prometheus of the releases before
// is not made to read. The history goes along into a folder of its own, and the
// one of the old release stays as it is: going back finds it there, whichever
// script does it and wherever an upgrade was cut off.
func TestHistoryIsKeptForTheReleaseBefore(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	now := makeStandaloneMockPackage(t, "2.9.2")
	next := clonePackage(t, now, "2.9.3")
	old := clonePackage(t, now, "2.9.1")
	unit := filepath.Join(old, "deploy/systemd/monitor-v2-prometheus.service")
	must(t, os.WriteFile(unit, []byte(strings.ReplaceAll(read(t, unit), "@DATA@/prometheus-v3", "@DATA@/prometheus")), 0o644))
	writeSums(t, old)

	s := stage{t: t, root: t.TempDir()}
	s.ok(old, "install.sh", "--mode", "standalone")
	data := filepath.Join(s.root, "var/lib/monitor-v2")
	was, is := filepath.Join(data, "prometheus"), filepath.Join(data, "prometheus-v3")
	if _, err := os.Stat(is); !os.IsNotExist(err) {
		t.Fatalf("the old release has the new folder: %v", err)
	}
	put := func(dir, name, body string) {
		t.Helper()
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	block := func(dir, id string) {
		t.Helper()
		put(dir, id+"/meta.json", id)
		put(dir, id+"/chunks/000001", "chunks of "+id)
	}
	const first, second, third = "01KD0000000000000000000001", "01KD0000000000000000000002", "01KD0000000000000000000003"
	block(was, first)
	put(was, "wal/00000001", "last hours")
	put(was, "chunks_head/000001", "head")
	put(was, "queries.active", "x")
	put(was, "lock", "")
	inode := func(path string) uint64 {
		t.Helper()
		st, err := os.Stat(path)
		must(t, err)
		return st.Sys().(*syscall.Stat_t).Ino
	}
	has := func(dir, name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	reads := func(dir string) {
		t.Helper()
		got := read(t, filepath.Join(s.root, "etc/systemd/system/monitor-v2-prometheus.service"))
		if !strings.Contains(got, "--storage.tsdb.path="+dir+" ") || !strings.Contains(got, "ReadWritePaths="+dir+"\n") {
			t.Fatalf("Prometheus does not use %s:\n%s", dir, got)
		}
	}
	untouched := func() {
		t.Helper()
		if read(t, filepath.Join(was, first, "chunks/000001")) != "chunks of "+first || read(t, filepath.Join(was, "wal/00000001")) != "last hours" {
			t.Fatal("the history of the old release changed")
		}
	}
	// tool puts a stand-in for a program in front of the real one.
	mock := t.TempDir()
	run := func(pkg, name string, args ...string) (string, error) {
		return runScriptEnv(append(os.Environ(), "PATH="+mock+string(os.PathListSeparator)+os.Getenv("PATH")),
			filepath.Join(pkg, "deploy", name), append([]string{"--root", s.root, "--no-systemd", "--no-user"}, args...)...)
	}
	tool := func(name, body string) {
		t.Helper()
		must(t, os.WriteFile(filepath.Join(mock, name), []byte("#!/usr/bin/env bash\n"+body+"\n"), 0o755))
	}

	// Without the room for it nothing is stopped.
	tool("df", `printf 'Filesystem 1024-blocks Used Available Capacity Mounted\n/dev/x 9 9 900000 9%% /\n'`)
	out, err := run(now, "upgrade.sh")
	if err == nil || !strings.Contains(out, "878 MB free; service left running") || s.link("current") != "releases/2.9.1" || has(data, "deploy-state/inflight") || has(is, "") {
		t.Fatalf("no room: %v\n%s", err, out)
	}
	must(t, os.Remove(filepath.Join(mock, "df")))

	// It fails half way: the old release goes on, nothing is left behind.
	tool("cp", `case "$*" in *"/wal "*) exit 1 ;; esac; exec /bin/cp "$@"`)
	out, err = run(now, "upgrade.sh")
	if err == nil || !strings.Contains(out, "2.9.1 runs again") || s.link("current") != "releases/2.9.1" || has(data, "deploy-state/inflight") || has(is, "") || has(is+".tmp", "") {
		t.Fatalf("a copy that fails: %v\n%s", err, out)
	}
	reads(was)
	untouched()

	// A disk without links: the blocks are copied.
	tool("cp", `case "$1" in -al) exit 1 ;; esac; exec /bin/cp "$@"`)
	if out, err := run(now, "upgrade.sh"); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	must(t, os.Remove(filepath.Join(mock, "cp")))
	if read(t, filepath.Join(is, first, "meta.json")) != first || inode(filepath.Join(is, first, "meta.json")) == inode(filepath.Join(was, first, "meta.json")) {
		t.Fatal("the blocks are not copied")
	}
	if out, err := run(now, "rollback.sh", "--level", "program"); err != nil {
		t.Fatalf("rollback: %v\n%s", err, out)
	}

	// Blocks are linked, what is still written to is not.
	s.ok(now, "upgrade.sh")
	reads(is)
	if inode(filepath.Join(is, first, "chunks/000001")) != inode(filepath.Join(was, first, "chunks/000001")) {
		t.Error("a block takes its room twice")
	}
	if read(t, filepath.Join(is, "wal/00000001")) != "last hours" || inode(filepath.Join(is, "wal/00000001")) == inode(filepath.Join(was, "wal/00000001")) || !has(is, "chunks_head/000001") {
		t.Error("the last hours are not a copy")
	}
	if has(is, "lock") || has(is, "queries.active") || has(is+".tmp", "") {
		t.Error("files of the running program were taken along")
	}

	// The new release goes on in its folder; the way back is the old one, with
	// the script of the old release as well.
	block(is, second)
	put(is, "wal/00000001", "newer")
	if out, err := run(old, "rollback.sh", "--level", "program"); err != nil {
		t.Fatalf("rollback by the old script: %v\n%s", err, out)
	}
	reads(was)
	untouched()
	if has(was, second) || !has(is, second) {
		t.Error("the folders are mixed up")
	}

	// Up again: what the old release measured since, and the blocks from before
	// the rollback.
	block(was, third)
	put(was, "wal/00000001", "last hours")
	s.ok(now, "upgrade.sh")
	for _, id := range []string{first, second, third} {
		if !has(is, id+"/meta.json") {
			t.Errorf("block %s is missing after the second upgrade", id)
		}
	}
	if got := read(t, filepath.Join(is, "wal/00000001")); got != "last hours" {
		t.Errorf("the last hours are %q", got)
	}
	s.ok(now, "rollback.sh", "--level", "program")
	reads(was)
	s.ok(now, "upgrade.sh")

	// With the release after that nothing reads the old folder any more.
	s.ok(next, "upgrade.sh")
	reads(is)
	if has(was, "") || !has(is, first) {
		t.Error("the history of the removed release stays, or the one in use is gone")
	}
	if log := read(t, filepath.Join(data, "deploy.log")); strings.Count(log, "history carried over") != 4 || !strings.Contains(log, "removed old history prometheus\n") {
		t.Errorf("deploy.log:\n%s", log)
	}

	// Installed over the data of an old release that was uninstalled.
	must(t, os.Rename(is, was))
	s.ok(next, "uninstall.sh")
	s.ok(next, "install.sh", "--mode", "standalone")
	reads(is)
	if !has(is, first) || !has(was, first) {
		t.Error("installing again lost the history")
	}
}
