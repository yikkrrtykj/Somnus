package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The contracts other documents and reviews refer to.
var requiredDocs = []string{
	"MASTER-ROADMAP.md", "V1-COMPATIBILITY-MATRIX.md", "V1-LEGACY-ACCEPTANCE.md",
	"DATA-MODEL.md", "COLLECTION-CONTRACT.md", "PERFORMANCE-CONTRACT.md",
	"SECURITY-CONTRACT.md", "FIXTURE-CONTRACT.md", "MIGRATION-ROLLBACK.md",
	"RELEASE-GATES.md", "UI-DESIGN-SYSTEM.md", "FRONTEND-CONTRACT.md",
	"adr/001-go-runtime.md", "adr/002-react-typescript.md", "adr/003-sqlite-wal.md",
	"adr/004-modular-monolith.md",
}

var (
	docLink        = regexp.MustCompile(`\]\(([^ )]+)\)`)
	requirementRow = regexp.MustCompile(`(?m)^\| (\d\d) \|`)
)

// repoRoot is the directory with go.mod, from here upwards.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", errors.New("run this inside the repository")
		}
		dir = up
	}
}

// checkDocs: every contract is there, every link of docs/v2 leads to a file
// of the repository, and the roadmap lists the requirements 01 to 31 in order
// without wording that was given up.
func checkDocs(root string) []string {
	var problems []string
	docs := filepath.Join(root, "docs", "v2")
	for _, name := range requiredDocs {
		if info, err := os.Stat(filepath.Join(docs, filepath.FromSlash(name))); err != nil || !info.Mode().IsRegular() {
			problems = append(problems, "missing "+name)
		}
	}
	err := filepath.WalkDir(docs, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range docLink.FindAllStringSubmatch(string(text), -1) {
			route, _, _ := strings.Cut(m[1], "#")
			if route == "" || strings.HasPrefix(route, "http://") || strings.HasPrefix(route, "https://") {
				continue
			}
			target := filepath.Join(filepath.Dir(path), filepath.FromSlash(route))
			_, err := os.Stat(target)
			if err != nil || strings.HasPrefix(route, "/") || (target != root && !strings.HasPrefix(target, root+string(filepath.Separator))) {
				problems = append(problems, fmt.Sprintf("broken link %s in %s", m[1], d.Name()))
			}
		}
		return nil
	})
	if err != nil {
		return append(problems, err.Error())
	}
	text, err := os.ReadFile(filepath.Join(docs, "MASTER-ROADMAP.md"))
	if err != nil {
		return append(problems, err.Error())
	}
	road := string(text)
	_, rest, _ := strings.Cut(road, "## 七、全量需求")
	section, _, _ := strings.Cut(rest, "## 八、")
	var got, want []string
	for _, m := range requirementRow.FindAllStringSubmatch(section, -1) {
		got = append(got, m[1])
	}
	for i := 1; i <= 31; i++ {
		want = append(want, fmt.Sprintf("%02d", i))
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		problems = append(problems, "the requirement table must list 01-31 in order")
	}
	if strings.Contains(road, "ECharts / uPlot") || strings.Contains(road, "保留 AP 证据模型") {
		problems = append(problems, "retired wording reappeared")
	}
	return problems
}

func runDocs(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "usage: ci docs")
		return 2
	}
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if problems := checkDocs(root); len(problems) > 0 {
		fmt.Fprintln(os.Stderr, "contract check failed: "+strings.Join(problems, "\ncontract check failed: "))
		return 1
	}
	fmt.Println("Contract references and requirements passed")
	return 0
}
