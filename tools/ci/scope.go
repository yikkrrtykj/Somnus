package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// The groups of jobs, those of ci.yml and those of phase0.yml, in the order
// they are written.
var (
	ciFlags     = []string{"go", "prometheus", "snmp", "contracts"}
	phase0Flags = []string{"phase0_contracts", "phase0_sqlite"}
	allFlags    = slices.Concat(ciFlags, phase0Flags)
)

const zeroSHA = "0000000000000000000000000000000000000000"

var (
	goPrefixes = []string{"cmd/", "internal/", "api/", "deploy/", "fixtures/", "probe/", "tools/"}
	goExact    = []string{"go.mod", "go.sum"}

	knownTopLevelDirs = []string{".github", "api", "cmd", "deploy", "docs", "fixtures", "internal", "probe", "tools", "web"}

	frontendPackageFiles = []string{
		"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
		"pnpm-workspace.yaml", "tsconfig.json", "tsconfig.base.json",
	}

	contractDocs = []string{"AGENTS.md", "docs/PROJECT_CONTEXT.md"}
)

// scope says which groups of jobs a change needs, and why.
type scope struct {
	flags   map[string]bool
	changed []string
	reason  string
}

func normalizePath(raw string) string {
	path := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	for strings.HasPrefix(path, "./") {
		path = path[2:]
	}
	return path
}

// everything runs all jobs: asked for, or the change is not known.
func everything(reason string, changed []string) scope {
	s := scope{flags: map[string]bool{}, changed: changed, reason: reason}
	for _, f := range allFlags {
		s.flags[f] = true
	}
	return s
}

func hasAnyPrefix(path string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(path, p) })
}

func pathParts(path string) []string {
	var parts []string
	if strings.HasPrefix(path, "/") {
		parts = append(parts, "/")
	}
	for _, p := range strings.Split(path, "/") {
		if p != "" && p != "." {
			parts = append(parts, p)
		}
	}
	return parts
}

func isFrontendOrPackage(path string) bool {
	if strings.HasPrefix(path, "web/") || slices.Contains(frontendPackageFiles, path) {
		return true
	}
	return len(pathParts(path)) == 1 && hasAnyPrefix(path, []string{"vite.config.", "playwright.config."})
}

func isUnknownTopLevelDir(path string) bool {
	parts := pathParts(path)
	return len(parts) >= 2 && !slices.Contains(knownTopLevelDirs, parts[0])
}

func classify(paths []string, reason string) scope {
	s := scope{flags: map[string]bool{}, reason: reason}
	for _, p := range paths {
		if p = normalizePath(p); p != "" {
			s.changed = append(s.changed, p)
		}
	}
	slices.Sort(s.changed)
	s.changed = slices.Compact(s.changed)
	group := func(flags []string) {
		for _, f := range flags {
			s.flags[f] = true
		}
	}
	for _, path := range s.changed {
		// A product directory nobody listed here runs everything.
		common := strings.HasPrefix(path, "tools/ci/") || path == ".github/workflows/full-qualification.yml" || isUnknownTopLevelDir(path)
		if common || path == ".github/workflows/ci.yml" {
			group(ciFlags)
		}
		if common || path == ".github/workflows/phase0.yml" {
			group(phase0Flags)
		}
		product := hasAnyPrefix(path, goPrefixes) && !strings.HasPrefix(path, "tools/phase0/")
		if product || slices.Contains(goExact, path) || isFrontendOrPackage(path) {
			group(ciFlags)
		}
		docs := strings.HasPrefix(path, "docs/") || slices.Contains(contractDocs, path)
		if docs || (strings.HasPrefix(path, ".github/workflows/") && strings.HasSuffix(path, ".yml")) {
			s.flags["contracts"] = true
		}
		if docs {
			s.flags["phase0_contracts"] = true
		}
		if strings.HasPrefix(path, "tools/phase0/sqlite/") {
			s.flags["phase0_sqlite"] = true
		}
	}
	return s
}

func git(dir string, limit time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s failed (%w): %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.ToValidUTF8(string(out), "\uFFFD"), nil
}

// changedFiles names both ends of a moved file.
func changedFiles(dir string, revs ...string) ([]string, error) {
	out, err := git(dir, 30*time.Second, append([]string{"diff", "--no-renames", "--name-only", "-z"}, revs...)...)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range strings.Split(out, "\x00") {
		if n != "" {
			names = append(names, normalizePath(n))
		}
	}
	return names, nil
}

func short(sha string) string {
	return sha[:min(7, len(sha))]
}

// resolve reads the change from what GitHub says of the event. Whatever it
// cannot tell runs everything.
func resolve(getenv func(string) string, dir string) scope {
	env := func(name string) string { return strings.TrimSpace(getenv(name)) }
	if strings.ToLower(env("CALL_FORCE_ALL")) == "true" {
		return everything("workflow_call(force_all=true)", nil)
	}
	known := func(sha string) bool { return sha != "" && sha != zeroSHA }
	switch event := env("GITHUB_EVENT_NAME"); event {
	case "workflow_dispatch":
		mode := strings.ToLower(env("DISPATCH_MODE"))
		if mode == "" {
			mode = "full"
		}
		if mode != "auto" {
			return everything(fmt.Sprintf("workflow_dispatch(mode=%s)", mode), nil)
		}
		unavailable := func(err error) scope {
			return everything(fmt.Sprintf("fail-closed(workflow_dispatch auto baseline unavailable: %v)", err), nil)
		}
		head, err := git(dir, 15*time.Second, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return unavailable(err)
		}
		main, err := git(dir, 15*time.Second, "rev-parse", "--verify", "origin/main")
		if err != nil {
			return unavailable(err)
		}
		if head == main {
			return everything("fail-closed(workflow_dispatch auto: HEAD equals origin/main)", nil)
		}
		changed, err := changedFiles(dir, "origin/main...HEAD")
		if err != nil {
			return unavailable(err)
		}
		return classify(changed, "workflow_dispatch(mode=auto:origin/main...HEAD)")
	case "pull_request":
		base, head := env("PR_BASE_SHA"), env("PR_HEAD_SHA")
		if !known(base) || !known(head) {
			return everything("fail-closed(pull_request missing base/head SHA)", nil)
		}
		changed, err := changedFiles(dir, base+"..."+head)
		if err != nil {
			return everything(fmt.Sprintf("fail-closed(pull_request git diff failed: %v)", err), nil)
		}
		return classify(changed, fmt.Sprintf("pull_request(%s...%s)", short(base), short(head)))
	case "push":
		before, after := env("PUSH_BEFORE_SHA"), env("PUSH_AFTER_SHA")
		if !known(before) || !known(after) {
			return everything("fail-closed(push missing or zero before/after SHA)", nil)
		}
		changed, err := changedFiles(dir, before, after)
		if err != nil {
			return everything(fmt.Sprintf("fail-closed(push git diff failed: %v)", err), nil)
		}
		return classify(changed, fmt.Sprintf("push(%s..%s)", short(before), short(after)))
	default:
		if event == "" {
			event = "unset"
		}
		return everything(fmt.Sprintf("fail-closed(unhandled event: %s)", event), nil)
	}
}

// outputs are the lines for GITHUB_OUTPUT: one per name, whatever the reason
// holds.
func (s scope) outputs() string {
	var b strings.Builder
	for _, f := range allFlags {
		fmt.Fprintf(&b, "%s=%t\n", f, s.flags[f])
	}
	fmt.Fprintf(&b, "changed_count=%d\n", len(s.changed))
	fmt.Fprintf(&b, "scope_reason=%s\n", strings.NewReplacer("\r", " ", "\n", " ").Replace(s.reason))
	return b.String()
}

func (s scope) summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "### CI Scope Classification\n\n- Reason: `%s`\n- Changed files: `%d`\n\n| Flag | Run |\n| --- | --- |\n", s.reason, len(s.changed))
	for _, f := range allFlags {
		fmt.Fprintf(&b, "| `%s` | `%t` |\n", f, s.flags[f])
	}
	if len(s.changed) > 0 {
		b.WriteString("\nChanged paths (up to 50):\n\n")
		for _, p := range s.changed[:min(50, len(s.changed))] {
			fmt.Fprintf(&b, "- `%s`\n", p)
		}
		if n := len(s.changed) - 50; n > 0 {
			fmt.Fprintf(&b, "- ... (%d more)\n", n)
		}
	}
	return b.String()
}

// matrix is the table of docs/RELEASE-GATES.md.
func matrix() string {
	cases := []struct {
		label string
		paths []string
	}{
		{"仅修改 Go (`internal/ping/runtime.go`)", []string{"internal/ping/runtime.go"}},
		{"仅修改文档 (`docs/RELEASE-GATES.md`, `AGENTS.md`)", []string{"docs/RELEASE-GATES.md", "AGENTS.md"}},
		{"修改共享 Golden (`fixtures/b3-players/static-golden.json`)", []string{"fixtures/b3-players/static-golden.json"}},
		{"未来前端目录与包配置 (`web/src/App.tsx`, `package.json`)", []string{"web/src/App.tsx", "package.json"}},
		{"新增未知顶层产品目录 (`frontend/src/main.tsx`)", []string{"frontend/src/main.tsx"}},
		{"仅修改 CI Workflow (`.github/workflows/ci.yml`)", []string{".github/workflows/ci.yml"}},
		{"仅修改完整验收入口 (`.github/workflows/full-qualification.yml`)", []string{".github/workflows/full-qualification.yml"}},
		{"仅修改 Phase 0 SQLite (`tools/phase0/sqlite/wal_test.go`)", []string{"tools/phase0/sqlite/wal_test.go"}},
		{"手动完整验收 (`workflow_dispatch` / `workflow_call force_all=true`)", nil},
	}
	var b strings.Builder
	b.WriteString("| 场景 | Go/Race/Vuln/Static | Prom/SNMP | Contracts/Golden | P0 Contracts | P0 SQLite |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, c := range cases {
		s := classify(c.paths, "matrix")
		if c.paths == nil {
			s = everything("matrix", nil)
		}
		cell := func(f string) string {
			if s.flags[f] {
				return "RUN"
			}
			return "skip"
		}
		both := "skip"
		switch p, n := s.flags["prometheus"], s.flags["snmp"]; {
		case p && n:
			both = "RUN (all)"
		case p:
			both = "RUN (prometheus)"
		case n:
			both = "RUN (snmp)"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", c.label, cell("go"), both, cell("contracts"), cell("phase0_contracts"), cell("phase0_sqlite"))
	}
	return b.String()
}

func runScope(args []string) int {
	fs := flag.NewFlagSet("scope", flag.ContinueOnError)
	output := fs.String("github-output", "", "append the output variables to this file")
	summary := fs.String("summary", "", "append the summary to this file")
	table := fs.Bool("matrix", false, "print which jobs run for which change")
	files := fs.Bool("files", false, "classify the paths given instead of the change of the event")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*files && fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	if *table {
		fmt.Print(matrix())
		return 0
	}
	var s scope
	if *files {
		s = classify(fs.Args(), "cli(--files)")
	} else {
		s = resolve(os.Getenv, "")
	}
	for _, w := range []struct{ path, text string }{{*output, s.outputs()}, {*summary, s.summary()}} {
		if w.path == "" {
			continue
		}
		if err := appendTo(w.path, w.text); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	fmt.Print(s.summary())
	return 0
}
