package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Every action of somebody else is pinned to the full commit of a released
// tag that fits its "# vN" comment. A workflow of this repository may be used
// by its path.
var (
	usesAction   = regexp.MustCompile(`uses:\s*([\w.-]+/[\w.-]+)(?:/[\w./-]+)?@([0-9a-f]{40})\s*#\s*(v[\w.]+)\s*$`)
	usesWorkflow = regexp.MustCompile(`uses:\s*\./(\.github/workflows/[\w.-]+\.ya?ml)\s*$`)
)

// tagCommits reads the tags of a repository on GitHub; an annotated tag
// counts as the commit it names.
func tagCommits(repo string) (map[string]string, error) {
	out, err := git("", 60*time.Second, "ls-remote", "--tags", "https://github.com/"+repo+".git")
	if err != nil {
		return nil, err
	}
	return parseTags(out), nil
}

func parseTags(out string) map[string]string {
	commits := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		sha, ref, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		name := strings.TrimPrefix(ref, "refs/tags/")
		if tag, peeled := strings.CutSuffix(name, "^{}"); peeled {
			commits[tag] = sha
		} else if _, seen := commits[name]; !seen {
			commits[name] = sha
		}
	}
	return commits
}

// pins checks the text of one workflow. exists says whether a workflow of
// this repository is there.
func pins(name, text string, tags func(repo string) (map[string]string, error), exists func(path string) bool) (ok, problems []string, err error) {
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if !strings.Contains(line, "uses:") || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		where := fmt.Sprintf("%s:%d", name, i+1)
		if m := usesWorkflow.FindStringSubmatch(line); m != nil {
			if exists(m[1]) {
				ok = append(ok, fmt.Sprintf("%s: local reusable workflow %s", where, m[1]))
			} else {
				problems = append(problems, fmt.Sprintf("%s: missing or invalid local workflow %s", where, m[1]))
			}
			continue
		}
		m := usesAction.FindStringSubmatch(line)
		if m == nil {
			problems = append(problems, where+": action not pinned to a full SHA with a '# vN' comment")
			continue
		}
		repo, sha, version := m[1], m[2], m[3]
		commits, err := tags(repo)
		if err != nil {
			return nil, nil, err
		}
		var matching []string
		for tag, commit := range commits {
			if commit == sha && (tag == version || strings.HasPrefix(tag, version+".")) {
				matching = append(matching, tag)
			}
		}
		if len(matching) == 0 {
			problems = append(problems, fmt.Sprintf("%s: %s@%s is not the commit of any %s.x tag", where, repo, sha, version))
			continue
		}
		ok = append(ok, fmt.Sprintf("%s: %s@%s = %s", where, repo, sha[:12], slices.Max(matching)))
	}
	return ok, problems, nil
}

func runPins(files []string) int {
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "usage: ci pins <workflow.yml>...")
		return 2
	}
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cache := map[string]map[string]string{}
	tags := func(repo string) (map[string]string, error) {
		if c, ok := cache[repo]; ok {
			return c, nil
		}
		c, err := tagCommits(repo)
		if err == nil {
			cache[repo] = c
		}
		return c, err
	}
	exists := func(path string) bool {
		target := filepath.Join(root, filepath.FromSlash(path))
		info, err := os.Lstat(target)
		return err == nil && info.Mode().IsRegular() && filepath.Dir(target) == filepath.Join(root, ".github", "workflows")
	}
	var checked int
	var problems []string
	for _, f := range files {
		text, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		ok, bad, err := pins(filepath.Base(f), string(text), tags, exists)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		for _, line := range ok {
			fmt.Println(line)
		}
		checked += len(ok)
		problems = append(problems, bad...)
	}
	if len(problems) > 0 {
		fmt.Fprintln(os.Stderr, strings.Join(problems, "\n"))
		return 1
	}
	fmt.Printf("%d action references verified\n", checked)
	return 0
}
