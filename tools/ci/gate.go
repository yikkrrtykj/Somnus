package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
)

// job is one entry of SPEC_JSON: a job, or the jobs of a matrix, the gate
// waits for. flag is the group it belongs to (scoped mode only).
type job struct {
	Job   string `json:"job"`
	Label string `json:"label"`
	Flag  string `json:"flag"`
}

func (j job) name() string {
	if j.Label != "" {
		return j.Label
	}
	return j.Job
}

// need is what GitHub says of a job this one waited for.
type need struct {
	Result  string            `json:"result"`
	Outputs map[string]string `json:"outputs"`
}

func (n need) result() string { return strings.ToLower(strings.TrimSpace(n.Result)) }

func or(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

// scoped passes only when every job its change needs succeeded. A job that
// was skipped although its group should run is a failure.
func scoped(gate string, needs map[string]need, spec []job) (bool, string) {
	sc := needs["scope"]
	if r := sc.result(); r != "success" {
		return false, fmt.Sprintf("### %s\n\n- Result: **failed** (`scope` job result is `%s`)\n", gate, or(r, "missing"))
	}
	var passed, na, failed int
	var rows strings.Builder
	for _, item := range spec {
		wanted := strings.ToLower(strings.TrimSpace(sc.Outputs[item.Flag]))
		actual := needs[item.Job].result()
		var status string
		switch {
		case wanted != "true" && wanted != "false":
			status = fmt.Sprintf("failed (missing scope flag %s)", item.Flag)
			failed++
		case actual == "success":
			status = "passed"
			passed++
		case actual == "skipped" && wanted == "false":
			status = "not applicable"
			na++
		case actual == "skipped":
			status = "failed (unexpectedly skipped)"
			failed++
		case actual == "cancelled":
			status = "cancelled"
			failed++
		default:
			status = fmt.Sprintf("failed (%s)", or(actual, "missing"))
			failed++
		}
		raw, ok := sc.Outputs[item.Flag]
		if !ok {
			raw = "?"
		}
		fmt.Fprintf(&rows, "| %s | `%s=%s` | `%s` | **%s** |\n", item.name(), item.Flag, raw, or(actual, "missing"), status)
	}
	return failed == 0, fmt.Sprintf("### %s: %s\n\n- Scope reason: `%s`\n- Changed files: `%s`\n- Breakdown: `%d passed`, `%d not applicable`, `%d failed`\n\n| Check | Scope Flag | Job Result | Gate Verdict |\n| --- | --- | --- | --- |\n%s",
		gate, verdict(failed), or(strings.TrimSpace(sc.Outputs["scope_reason"]), "unknown"), or(strings.TrimSpace(sc.Outputs["changed_count"]), "unknown"), passed, na, failed, rows.String())
}

// suites passes only when every suite succeeded.
func suites(gate string, needs map[string]need, spec []job, reason string) (bool, string) {
	var passed, failed int
	var rows strings.Builder
	for _, item := range spec {
		actual := needs[item.Job].result()
		status := "passed"
		switch actual {
		case "success":
			passed++
		case "cancelled":
			status = "cancelled"
			failed++
		default:
			status = fmt.Sprintf("failed (%s)", or(actual, "missing"))
			failed++
		}
		fmt.Fprintf(&rows, "| %s | `%s` | **%s** |\n", item.name(), or(actual, "missing"), status)
	}
	if reason != "" {
		reason = fmt.Sprintf("- Reason: `%s`\n", reason)
	}
	return failed == 0, fmt.Sprintf("### %s: %s\n\n%s- Breakdown: `%d passed`, `%d failed`\n\n| Suite | Result | Verdict |\n| --- | --- | --- |\n%s",
		gate, verdict(failed), reason, passed, failed, rows.String())
}

func verdict(failed int) string {
	if failed > 0 {
		return "failed"
	}
	return "passed"
}

func runGate(args []string) int {
	fs := flag.NewFlagSet("gate", flag.ContinueOnError)
	mode := fs.String("mode", "", "scoped or suites")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if (*mode != "scoped" && *mode != "suites") || fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: ci gate --mode scoped|suites")
		return 2
	}
	name := or(strings.TrimSpace(os.Getenv("GATE_NAME")), "CI Gate")
	var needs map[string]need
	var spec []job
	if err := json.Unmarshal([]byte(os.Getenv("NEEDS_JSON")), &needs); err != nil {
		fmt.Fprintf(os.Stderr, "%s: invalid NEEDS_JSON: %v\n", name, err)
		return 1
	}
	if err := json.Unmarshal([]byte(os.Getenv("SPEC_JSON")), &spec); err != nil {
		fmt.Fprintf(os.Stderr, "%s: invalid SPEC_JSON: %v\n", name, err)
		return 1
	}
	// Nothing to wait for, or an entry nobody can look up, is a mistake in
	// the workflow and never a pass.
	if needs == nil || len(spec) == 0 {
		fmt.Fprintf(os.Stderr, "%s: NEEDS_JSON must be an object and SPEC_JSON a list of jobs\n", name)
		return 1
	}
	for _, item := range spec {
		if item.Job == "" || (*mode == "scoped" && item.Flag == "") {
			fmt.Fprintf(os.Stderr, "%s: SPEC_JSON has an entry without its job or flag\n", name)
			return 1
		}
	}
	var ok bool
	var text string
	if *mode == "scoped" {
		ok, text = scoped(name, needs, spec)
	} else {
		ok, text = suites(name, needs, spec, strings.TrimSpace(os.Getenv("QUALIFICATION_REASON")))
	}
	fmt.Print(text)
	if path := strings.TrimSpace(os.Getenv("GITHUB_STEP_SUMMARY")); path != "" {
		if err := appendTo(path, text); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if !ok {
		return 1
	}
	return 0
}
