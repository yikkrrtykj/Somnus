package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDocumentsOfTheRepository(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if problems := checkDocs(root); len(problems) > 0 {
		t.Error(strings.Join(problems, "\n"))
	}
}

func TestCheckDocsFindsWhatIsWrong(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(root, "docs", "v2", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range requiredDocs {
		write(name, "[here](#part) [web](https://example.invalid/x) [beside](.)\n")
	}
	table := func(n int) string {
		var b strings.Builder
		b.WriteString("## 七、全量需求\n\n")
		for i := 1; i <= n; i++ {
			b.WriteString("| " + string(rune('0'+i/10)) + string(rune('0'+i%10)) + " | x |\n")
		}
		return b.String() + "\n## 八、\n\n| 99 | not part of it |\n"
	}
	write("MASTER-ROADMAP.md", table(31))
	if problems := checkDocs(root); len(problems) > 0 {
		t.Fatal(problems)
	}
	for _, c := range []struct{ name, text, want string }{
		{"DATA-MODEL.md", "[x](GONE.md#a)", "broken link GONE.md#a in DATA-MODEL.md"},
		{"DATA-MODEL.md", "[x](../../../)", "broken link ../../../ in DATA-MODEL.md"},
		{"DATA-MODEL.md", "[x](/etc/passwd)", "broken link /etc/passwd in DATA-MODEL.md"},
		{"adr/001-go-runtime.md", "[x](DATA-MODEL.md)", "broken link DATA-MODEL.md in 001-go-runtime.md"},
		{"MASTER-ROADMAP.md", table(30), "the requirement table must list 01-31 in order"},
		{"MASTER-ROADMAP.md", "no table", "the requirement table must list 01-31 in order"},
		{"MASTER-ROADMAP.md", "ECharts / uPlot\n" + table(31), "retired wording reappeared"},
	} {
		before, err := os.ReadFile(filepath.Join(root, "docs", "v2", c.name))
		if err != nil {
			t.Fatal(err)
		}
		write(c.name, c.text)
		if got := checkDocs(root); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s %q: %q", c.name, c.text, got)
		}
		write(c.name, string(before))
	}
	if err := os.Remove(filepath.Join(root, "docs", "v2", "DATA-MODEL.md")); err != nil {
		t.Fatal(err)
	}
	if got := checkDocs(root); len(got) != 1 || got[0] != "missing DATA-MODEL.md" {
		t.Errorf("%q", got)
	}
}
