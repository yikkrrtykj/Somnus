package infra

import (
	"os"
	"testing"
)

// Retiring a Workspace's AP target file that is already empty does not
// rewrite it: a Workspace that may not publish (label contract unverified,
// inactive, conflicting) used to replace the file on every refresh.
func TestRetireAPTargetsDoesNotRewriteAnEmptyFile(t *testing.T) {
	dir, err := OpenTargetDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dir.Publish("ws", APTargetSet{Targets: []APTarget{{IP: "10.20.0.5"}}}); err != nil {
		t.Fatal(err)
	}
	r := NewRuntime(Options{TargetDir: &dir})
	stat := func() os.FileInfo {
		t.Helper()
		fi, err := os.Stat(dir.Path("ws"))
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	r.retireTargetsLocked("ws", "retired")
	if got := readFileSDTargets(t, dir.Path("ws")); len(got) != 0 {
		t.Fatalf("retired file still lists %v", got)
	}
	first := stat()
	for i := 0; i < 5; i++ {
		r.retireTargetsLocked("ws", "retired")
	}
	if !os.SameFile(stat(), first) {
		t.Fatal("an already retired file was rewritten")
	}
}
