package main

import (
	"debug/buildinfo"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// A stripped program is smaller, still says what it was built from, and runs;
// the other architecture is only taken apart.
func TestStrip(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Print(\"runs\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		bin := filepath.Join(dir, arch)
		cmd := exec.Command("go", "build", "-o", bin, filepath.Join(dir, "main.go"))
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		before, _ := os.Stat(bin)
		if err := strip(bin); err != nil {
			t.Fatal(err)
		}
		after, _ := os.Stat(bin)
		if after.Size() > before.Size()*8/10 || after.Mode() != before.Mode() {
			t.Errorf("%s: %d bytes of %d, mode %s", arch, after.Size(), before.Size(), after.Mode())
		}
		if _, err := buildinfo.ReadFile(bin); err != nil {
			t.Errorf("%s: %v", arch, err)
		}
		if out, err := exec.Command(bin).Output(); arch == runtime.GOARCH && (err != nil || string(out) != "runs") {
			t.Errorf("%s: %q %v", arch, out, err)
		}
	}
	if _, err := stripped([]byte("#!/bin/sh\n")); err == nil {
		t.Error("a script was taken for a program")
	}
}
