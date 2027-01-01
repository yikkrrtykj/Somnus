package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The workflows agree with the scope and the gates: a job nobody waits for,
// or one without its condition, would pass unseen.

var (
	jobLine      = regexp.MustCompile(`^  ([a-zA-Z0-9_-]+):\s*$`)
	flagUsed     = regexp.MustCompile(`needs\.scope\.outputs\.([a-z0-9_]+)`)
	flagRequired = regexp.MustCompile(`needs\.scope\.outputs\.([a-z0-9_]+)\s*==\s*'true'`)
	outputLine   = regexp.MustCompile(`(?m)^      ([a-z0-9_]+):`)
	needsLine    = regexp.MustCompile(`(?m)^\s+needs:\s*\[([^\]]+)\]`)
	specLine     = regexp.MustCompile(`SPEC_JSON:\s*'([^']+)'`)
	concurrency  = regexp.MustCompile(`(?m)^concurrency:\n((?:  .+\n)+)`)
	groupLine    = regexp.MustCompile(`(?m)^\s+group:\s*(.+)$`)
	cancelLine   = regexp.MustCompile(`(?m)^\s+cancel-in-progress:\s*(.+)$`)
)

type workflow struct {
	text, group, cancel string
	jobs                map[string]string
}

func first(t *testing.T, re *regexp.Regexp, text, what string) string {
	t.Helper()
	m := re.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no %s", what)
	}
	return strings.TrimSpace(m[1])
}

func readWorkflow(t *testing.T, name string) workflow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	w := workflow{text: strings.ReplaceAll(string(raw), "\r\n", "\n"), jobs: map[string]string{}}
	m := concurrency.FindStringSubmatch(w.text)
	if m == nil {
		t.Fatal("no concurrency in " + name)
	}
	w.group = first(t, groupLine, m[1], "group in "+name)
	w.cancel = first(t, cancelLine, m[1], "cancel-in-progress in "+name)
	_, jobs, ok := strings.Cut(w.text, "\njobs:\n")
	if !ok {
		t.Fatal("no jobs in " + name)
	}
	current := ""
	for _, line := range strings.Split(jobs, "\n") {
		if m := jobLine.FindStringSubmatch(line); m != nil {
			current = m[1]
			w.jobs[current] = ""
		} else if current != "" {
			w.jobs[current] += line + "\n"
		}
	}
	return w
}

func contains(t *testing.T, text, want, where string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("%s: no %q", where, want)
	}
}

func TestScopedWorkflows(t *testing.T) {
	prefixes := map[string]string{}
	for name, gate := range map[string]string{"ci.yml": "ci-gate", "phase0.yml": "phase0-gate"} {
		t.Run(name, func(t *testing.T) {
			w := readWorkflow(t, name)
			if strings.Contains(w.group, "github.workflow") || strings.Contains(w.group, "workflow_call") {
				t.Errorf("group %s", w.group)
			}
			contains(t, w.group, "github.run_id", "group")
			prefix, _, _ := strings.Cut(w.group, "${{")
			if other := prefixes[prefix]; prefix == "" || other != "" {
				t.Errorf("group %q shared with %q", prefix, other)
			}
			prefixes[prefix] = name
			if w.cancel != "${{ github.event_name == 'pull_request' }}" {
				t.Errorf("cancel-in-progress %s", w.cancel)
			}

			scopeJob, gateJob := w.jobs["scope"], w.jobs[gate]
			if scopeJob == "" || gateJob == "" {
				t.Fatal("no scope or gate")
			}
			contains(t, scopeJob, "PUSH_AFTER_SHA: ${{ github.event.after || github.sha }}", "scope")
			contains(t, scopeJob, "go run ./tools/ci scope", "scope")
			var outputs []string
			for _, m := range outputLine.FindAllStringSubmatch(scopeJob, -1) {
				outputs = append(outputs, m[1])
			}
			for _, m := range flagUsed.FindAllStringSubmatch(w.text, -1) {
				if !slices.Contains(allFlags, m[1]) || !slices.Contains(outputs, m[1]) {
					t.Errorf("flag %s is not written by the scope", m[1])
				}
			}

			contains(t, gateJob, "if: always()", gate)
			contains(t, gateJob, "go run ./tools/ci gate --mode scoped", gate)
			var waits []string
			for _, j := range strings.Split(first(t, needsLine, gateJob, "needs"), ",") {
				waits = append(waits, strings.TrimSpace(j))
			}
			slices.Sort(waits)
			var spec []job
			if err := json.Unmarshal([]byte(first(t, specLine, gateJob, "SPEC_JSON")), &spec); err != nil {
				t.Fatal(err)
			}
			checked := map[string]string{}
			for _, j := range spec {
				checked[j.Job] = j.Flag
			}
			if want := slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(checked)), "scope"))); !slices.Equal(waits, want) {
				t.Errorf("waits for %v, checks %v", waits, want)
			}
			conditions := map[string]string{}
			for id, text := range w.jobs {
				if id == "scope" || id == gate {
					continue
				}
				if m := flagRequired.FindStringSubmatch(text); m == nil {
					t.Errorf("%s has no scope condition", id)
				} else {
					conditions[id] = m[1]
				}
			}
			if !maps.Equal(conditions, checked) {
				t.Errorf("jobs run on %v, checked on %v", conditions, checked)
			}
		})
	}
}

func TestFullQualificationWorkflow(t *testing.T) {
	w := readWorkflow(t, "full-qualification.yml")
	if !strings.HasPrefix(w.group, "full-qualification-") || !strings.Contains(w.group, "github.run_id") || w.cancel != "false" {
		t.Errorf("group %s, cancel-in-progress %s", w.group, w.cancel)
	}
	contains(t, w.jobs["qualification-gate"], "QUALIFICATION_REASON: ${{ inputs.reason }}", "gate")
	contains(t, w.jobs["qualification-gate"], "go run ./tools/ci gate --mode suites", "gate")
	for id, file := range map[string]string{"somnus": "ci.yml", "phase0": "phase0.yml"} {
		contains(t, w.jobs[id], "uses: ./.github/workflows/"+file, id)
		contains(t, w.jobs[id], "force_all: true", id)
	}
}

// A pull request runs three minutes, main ten, and only a run of main with the
// ten that passed is published.
func TestOnlyTheLongRunIsPublished(t *testing.T) {
	soak := readWorkflow(t, "ci.yml").jobs["soak"]
	contains(t, soak, "name: Standalone ${{ github.event_name == 'pull_request' && 'three' || 'ten' }}-minute run", "soak")
	contains(t, soak, "SOAK: ${{ github.event_name == 'pull_request' && '180s' || '600s' }}", "soak")
	contains(t, soak, `--soak "$SOAK"`, "soak")
	contains(t, soak, "SHORT: ${{ github.event_name == 'pull_request' && '--short' || '--routes' }}", "soak")
	release := readWorkflow(t, "release.yml").text
	contains(t, release, `[ "$branch" != main ] || [ "$event" != push ] || [ "$conclusion" != success ]`, "release.yml")
	contains(t, release, `select(.name == "Standalone ten-minute run") | .conclusion`, "release.yml")
	contains(t, release, `if [ "$ran" != success ]; then`, "release.yml")
}

// The Go of the runner is that of go.mod: another one fetches the right one
// into the module cache first, and the saved cache then fails to unpack, so
// that every job compiles everything again.
func TestWorkflowsUseTheToolchainOfGoMod(t *testing.T) {
	mod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	want := first(t, regexp.MustCompile(`(?m)^toolchain go(\S+)$`), string(mod), "toolchain in go.mod")
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	named := regexp.MustCompile(`go-version: '([^']+)'`)
	cache := regexp.MustCompile(`\.github/go-cache/(\S+)`)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range named.FindAllStringSubmatch(string(raw), -1) {
			if m[1] != want {
				t.Errorf("%s: Go %s, go.mod has %s", filepath.Base(f), m[1], want)
			}
		}
		// A file that is not there gives the job the cache of all the others.
		for _, m := range cache.FindAllStringSubmatch(string(raw), -1) {
			name, _, _ := strings.Cut(m[1], "${{")
			if found, _ := filepath.Glob(filepath.Join("..", "..", ".github", "go-cache", name+"*")); len(found) == 0 {
				t.Errorf("%s: no .github/go-cache/%s", filepath.Base(f), m[1])
			}
		}
	}
}
