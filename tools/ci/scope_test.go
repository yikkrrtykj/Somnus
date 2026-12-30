package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var v2Flags = []string{"v2_contracts", "v2_go", "v2_prometheus", "v2_snmp"}

func active(s scope) []string {
	out := []string{}
	for f, on := range s.flags {
		if on {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

func everyFlag() []string { return slices.Sorted(slices.Values(allFlags)) }

func wantFlags(t *testing.T, s scope, want []string) {
	t.Helper()
	if got := active(s); !slices.Equal(got, want) {
		t.Errorf("%v (%s): runs %v, want %v", s.changed, s.reason, got, want)
	}
}

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		name  string
		paths []string
		want  []string
	}{
		{"nothing changed", nil, []string{}},
		{"outside the product", []string{"README.md", "tools/x.md"}, []string{}},
		{"Go only", []string{"internal/ping/runtime.go", "cmd/monitor/main.go", "go.mod"}, v2Flags},
		{"documents only", []string{"docs/v2/RELEASE-GATES.md", "AGENTS.md"}, []string{"phase0_contracts", "v2_contracts"}},
		{"shared golden", []string{"fixtures/v2/b3-players/static-golden.json"}, v2Flags},
		{"the V2 workflow", []string{".github/workflows/v2.yml"}, v2Flags},
		{"the Phase 0 workflow", []string{".github/workflows/phase0.yml"}, []string{"phase0_contracts", "phase0_sqlite", "v2_contracts"}},
		{"the full qualification", []string{".github/workflows/full-qualification.yml"}, everyFlag()},
		{"another workflow", []string{".github/workflows/release.yml"}, []string{"v2_contracts"}},
		{"these tools", []string{"tools/ci/scope.go"}, everyFlag()},
		{"SQLite of Phase 0", []string{"tools/phase0/sqlite/wal_test.go"}, []string{"phase0_sqlite"}},
	} {
		t.Run(c.name, func(t *testing.T) { wantFlags(t, classify(c.paths, "test"), c.want) })
	}
}

func TestFrontendAndPackageFilesRunV2(t *testing.T) {
	for _, path := range []string{"web/src/App.tsx", "web/package.json", "package.json", "pnpm-lock.yaml", "vite.config.ts", "playwright.config.ts"} {
		wantFlags(t, classify([]string{path}, "test"), v2Flags)
	}
}

func TestAnUnknownTopLevelDirectoryRunsEverything(t *testing.T) {
	for _, path := range []string{"frontend/src/main.tsx", "pkg/collector/x.go", "librenms+grafana/target_utils.py"} {
		wantFlags(t, classify([]string{path}, "test"), everyFlag())
	}
}

func TestLeadingDotSlashIsDroppedAndDotFilesKeepTheirName(t *testing.T) {
	s := classify([]string{"./.github/workflows/v2.yml", "./.gitignore", ".gitignore"}, "test")
	wantFlags(t, s, v2Flags)
	if want := []string{".github/workflows/v2.yml", ".gitignore"}; !slices.Equal(s.changed, want) {
		t.Errorf("changed %v, want %v", s.changed, want)
	}
}

func from(env map[string]string, dir string) scope {
	return resolve(func(name string) string { return env[name] }, dir)
}

func TestAskedForEverything(t *testing.T) {
	wantFlags(t, from(map[string]string{"CALL_FORCE_ALL": "true"}, ""), everyFlag())
	wantFlags(t, from(map[string]string{"GITHUB_EVENT_NAME": "workflow_dispatch", "DISPATCH_MODE": "full"}, ""), everyFlag())
	wantFlags(t, from(map[string]string{"GITHUB_EVENT_NAME": "workflow_dispatch"}, ""), everyFlag())
}

type testRepo struct {
	t   *testing.T
	dir string
}

func (r testRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r testRepo) commit(message string, args ...string) string {
	r.git(append([]string{"commit", "-m", message}, args...)...)
	return r.git("rev-parse", "HEAD")
}

func (r testRepo) write(name, text string) {
	r.t.Helper()
	path := filepath.Join(r.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", name)
}

// newRepo has three commits: a document, nothing, and the document moved out
// of docs/ into internal/.
func newRepo(t *testing.T) (r testRepo, base, empty, moved string) {
	r = testRepo{t, t.TempDir()}
	r.git("init")
	r.git("config", "user.name", "CI Test")
	r.git("config", "user.email", "ci@example.invalid")
	r.git("config", "commit.gpgsign", "false")
	r.write("docs/v2/OLD.md", "# old\n")
	base = r.commit("base")
	empty = r.commit("empty", "--allow-empty")
	if err := os.MkdirAll(filepath.Join(r.dir, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.git("mv", "docs/v2/OLD.md", "internal/moved.go")
	return r, base, empty, r.commit("rename")
}

func TestNothingChangedAndAMovedFile(t *testing.T) {
	r, base, empty, moved := newRepo(t)
	none := from(map[string]string{"GITHUB_EVENT_NAME": "pull_request", "PR_BASE_SHA": base, "PR_HEAD_SHA": empty}, r.dir)
	wantFlags(t, none, []string{})
	if len(none.changed) != 0 {
		t.Errorf("changed %v", none.changed)
	}
	// Both ends count: the documents it left and the code it became.
	both := []string{"phase0_contracts", "v2_contracts", "v2_go", "v2_prometheus", "v2_snmp"}
	wantFlags(t, from(map[string]string{"GITHUB_EVENT_NAME": "pull_request", "PR_BASE_SHA": empty, "PR_HEAD_SHA": moved}, r.dir), both)
	wantFlags(t, from(map[string]string{"GITHUB_EVENT_NAME": "push", "PUSH_BEFORE_SHA": empty, "PUSH_AFTER_SHA": moved}, r.dir), both)
}

var auto = map[string]string{"GITHUB_EVENT_NAME": "workflow_dispatch", "DISPATCH_MODE": "auto"}

func TestAutoCountsEveryCommitSinceMain(t *testing.T) {
	r, base, _, _ := newRepo(t)
	r.git("update-ref", "refs/remotes/origin/main", base)
	r.write("docs/v2/NOTE.md", "# note\n")
	r.commit("doc")
	s := from(auto, r.dir)
	if s.reason != "workflow_dispatch(mode=auto:origin/main...HEAD)" {
		t.Error(s.reason)
	}
	wantFlags(t, s, []string{"phase0_contracts", "v2_contracts", "v2_go", "v2_prometheus", "v2_snmp"})
}

func TestAutoOnMainRunsEverything(t *testing.T) {
	r, _, _, moved := newRepo(t)
	r.git("update-ref", "refs/remotes/origin/main", moved)
	s := from(auto, r.dir)
	if s.reason != "fail-closed(workflow_dispatch auto: HEAD equals origin/main)" {
		t.Error(s.reason)
	}
	wantFlags(t, s, everyFlag())
}

func TestAutoWithoutMainRunsEverything(t *testing.T) {
	r, _, _, _ := newRepo(t)
	s := from(auto, r.dir)
	if !strings.HasPrefix(s.reason, "fail-closed(workflow_dispatch auto baseline unavailable:") {
		t.Error(s.reason)
	}
	wantFlags(t, s, everyFlag())
}

func TestAnUnknownChangeRunsEverything(t *testing.T) {
	r, _, _, _ := newRepo(t)
	for _, env := range []map[string]string{
		{"GITHUB_EVENT_NAME": "pull_request"},
		{"GITHUB_EVENT_NAME": "pull_request", "PR_BASE_SHA": "deadbeef", "PR_HEAD_SHA": "cafebabe"},
		{"GITHUB_EVENT_NAME": "push", "PUSH_BEFORE_SHA": zeroSHA, "PUSH_AFTER_SHA": "abc"},
		{"GITHUB_EVENT_NAME": "push", "PUSH_BEFORE_SHA": "deadbeef", "PUSH_AFTER_SHA": "cafebabe"},
		{"GITHUB_EVENT_NAME": "schedule"},
		{},
	} {
		s := from(env, r.dir)
		wantFlags(t, s, everyFlag())
		if !strings.Contains(s.reason, "fail-closed") {
			t.Errorf("%v: %s", env, s.reason)
		}
	}
}

func TestOutputsAreOneLineEach(t *testing.T) {
	s := classify([]string{"tools/phase0/sqlite/wal_test.go"}, "a\nv2_go=true\r\nb")
	want := "v2_go=false\nv2_prometheus=false\nv2_snmp=false\nv2_contracts=false\nphase0_contracts=false\nphase0_sqlite=true\nchanged_count=1\nscope_reason=a v2_go=true  b\n"
	if got := s.outputs(); got != want {
		t.Errorf("got %q", got)
	}
}

func TestScopeCommand(t *testing.T) {
	dir := t.TempDir()
	out, sum := filepath.Join(dir, "out"), filepath.Join(dir, "sum")
	if code := run([]string{"scope", "--github-output", out, "--summary", sum, "--files", "internal/ping/runtime.go"}); code != 0 {
		t.Fatal(code)
	}
	for path, want := range map[string]string{out: "v2_go=true\n", sum: "| `phase0_sqlite` | `false` |\n"} {
		if text, err := os.ReadFile(path); err != nil || !strings.Contains(string(text), want) {
			t.Errorf("%q %v", text, err)
		}
	}
	for _, args := range [][]string{{}, {"other"}, {"scope", "internal/ping/runtime.go"}, {"scope", "--unknown"}, {"gate"}, {"gate", "--mode", "other"}, {"pins"}, {"docs", "x"}} {
		if code := run(args); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}
