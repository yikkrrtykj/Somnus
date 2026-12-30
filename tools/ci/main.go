// Command ci holds the checks of the GitHub workflows that are not tests of
// the product: which jobs a change needs, whether all of them passed, whether
// every action is pinned, and whether the documents point at things that
// exist.
//
//	go run ./tools/ci scope --github-output "$GITHUB_OUTPUT" --summary "$GITHUB_STEP_SUMMARY"
//	go run ./tools/ci scope --files internal/ping/runtime.go
//	go run ./tools/ci scope --matrix
//	go run ./tools/ci gate --mode scoped|suites
//	go run ./tools/ci pins .github/workflows/v2.yml ...
//	go run ./tools/ci docs
package main

import (
	"fmt"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "scope":
			return runScope(args[1:])
		case "gate":
			return runGate(args[1:])
		case "pins":
			return runPins(args[1:])
		case "docs":
			return runDocs(args[1:])
		}
	}
	fmt.Fprintln(os.Stderr, "usage: ci scope|gate|pins|docs ...")
	return 2
}

func appendTo(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
