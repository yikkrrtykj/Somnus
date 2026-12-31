package main

import (
	"strings"
	"testing"
)

var twoJobs = []job{{"a", "Job A", "flag_a"}, {"b", "Job B", "flag_b"}}

func scopeSays(a, b string) need {
	return need{Result: "success", Outputs: map[string]string{"flag_a": a, "flag_b": b, "scope_reason": "pr", "changed_count": "1"}}
}

func TestPassedAndNotApplicable(t *testing.T) {
	ok, text := scoped("Test Gate", map[string]need{"scope": scopeSays("true", "false"), "a": {Result: "success"}, "b": {Result: "skipped"}}, twoJobs)
	if !ok || !strings.Contains(text, "**passed**") || !strings.Contains(text, "**not applicable**") {
		t.Error(text)
	}
}

func TestAJobThatShouldHaveRunAndWasSkippedFails(t *testing.T) {
	ok, text := scoped("Test Gate", map[string]need{"scope": scopeSays("true", "false"), "a": {Result: "skipped"}, "b": {Result: "skipped"}}, twoJobs)
	if ok || !strings.Contains(text, "unexpectedly skipped") {
		t.Error(text)
	}
}

func TestOnlySuccessPasses(t *testing.T) {
	for _, bad := range []string{"failure", "cancelled", "", "neutral"} {
		// Whether its group had to run or not.
		for _, flag := range []string{"true", "false"} {
			if ok, text := scoped("Test Gate", map[string]need{"scope": scopeSays(flag, "false"), "a": {Result: bad}, "b": {Result: "skipped"}}, twoJobs); ok {
				t.Errorf("%q passes: %s", bad, text)
			}
		}
	}
	if ok, _ := scoped("Test Gate", map[string]need{"scope": scopeSays("true", "false"), "b": {Result: "skipped"}}, twoJobs); ok {
		t.Error("a job nobody waited for passes")
	}
}

func TestScopeFailedOrWithoutAFlagFails(t *testing.T) {
	if ok, _ := scoped("Test Gate", map[string]need{"scope": {Result: "failure"}}, twoJobs); ok {
		t.Error("passes without the scope")
	}
	needs := map[string]need{"scope": {Result: "success", Outputs: map[string]string{"flag_a": "true"}}, "a": {Result: "success"}, "b": {Result: "skipped"}}
	if ok, _ := scoped("Test Gate", needs, twoJobs); ok {
		t.Error("passes without a flag")
	}
}

func TestSuites(t *testing.T) {
	spec := []job{{Job: "one", Label: "One"}, {Job: "two", Label: "Two"}}
	ok, text := suites("Full Gate", map[string]need{"one": {Result: "success"}, "two": {Result: "success"}}, spec, "milestone V2.0-C exit")
	if !ok || !strings.Contains(text, "- Reason: `milestone V2.0-C exit`") {
		t.Error(text)
	}
	if ok, _ := suites("Full Gate", map[string]need{"one": {Result: "success"}, "two": {Result: "skipped"}}, spec, ""); ok {
		t.Error("a skipped suite passes")
	}
}

func TestGateCommand(t *testing.T) {
	const spec = `[{"job":"a","label":"A","flag":"x"}]`
	for _, c := range []struct {
		name, needs, spec string
		want              int
	}{
		{"passed", `{"scope":{"result":"success","outputs":{"x":"true"}},"a":{"result":"success","outputs":{}}}`, spec, 0},
		{"failed", `{"scope":{"result":"success","outputs":{"x":"true"}},"a":{"result":"failure","outputs":{}}}`, spec, 1},
		{"no input", "", "", 1},
		{"no JSON", "{", spec, 1},
		{"a list", "[]", spec, 1},
		{"null", "null", spec, 1},
		{"no jobs", `{"scope":{"result":"success","outputs":{}}}`, "[]", 1},
		{"a job without its flag", `{"scope":{"result":"success","outputs":{}}}`, `[{"job":"a"}]`, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("GITHUB_STEP_SUMMARY", "")
			t.Setenv("NEEDS_JSON", c.needs)
			t.Setenv("SPEC_JSON", c.spec)
			if got := run([]string{"gate", "--mode", "scoped"}); got != c.want {
				t.Errorf("exit %d, want %d", got, c.want)
			}
		})
	}
}
