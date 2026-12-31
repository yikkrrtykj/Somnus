package main

import (
	"errors"
	"strings"
	"testing"
)

func TestPins(t *testing.T) {
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	tags := func(repo string) (map[string]string, error) {
		if repo != "some/action" {
			return nil, errors.New("asked for " + repo)
		}
		// v4 is an annotated tag: the commit it names counts, not itself.
		return parseTags(c + "\trefs/tags/v4\n" + a + "\trefs/tags/v4^{}\n" + a + "\trefs/tags/v4.2.1\n" + b + "\trefs/tags/v40.0.0\n"), nil
	}
	exists := func(path string) bool { return path == ".github/workflows/ci.yml" }
	for _, x := range []struct {
		line string
		good bool
	}{
		{"- uses: some/action@" + a + " # v4", true},
		{"- uses: some/action/sub/dir@" + a + " # v4.2.1", true},
		{"uses: ./.github/workflows/ci.yml", true},
		{"- uses: some/action@" + a, false},
		{"- uses: some/action@v4", false},
		{"- uses: some/action@" + a[:39] + " # v4", false},
		{"- uses: some/action@" + a + " # v3", false},
		{"- uses: some/action@" + b + " # v4", false},
		{"- uses: some/action@" + c + " # v4", false},
		{"uses: ./.github/workflows/gone.yml", false},
		{"uses: ./somewhere/else", false},
	} {
		ok, problems, err := pins("w.yml", "name: x\n  "+x.line+"\n", tags, exists)
		if err != nil {
			t.Fatal(err)
		}
		if (len(ok) == 1 && len(problems) == 0) != x.good || len(ok)+len(problems) != 1 {
			t.Errorf("%s: %v %v", x.line, ok, problems)
		}
	}
	ok, problems, err := pins("w.yml", "# uses: other/action@v1\nrun: true\n", tags, exists)
	if err != nil || len(ok)+len(problems) != 0 {
		t.Error(ok, problems, err)
	}
	if _, _, err := pins("w.yml", "uses: other/action@"+a+" # v1\n", tags, exists); err == nil {
		t.Error("passes without the tags")
	}
}
