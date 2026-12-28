package v2deploy

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Upgrades leave the release in use, the one before it and three backups;
// what somebody else put there stays.
func TestUpgradeCleansUp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum not available")
	}
	s := stage{t: t, root: t.TempDir()}
	releases, packages, backups := filepath.Join(s.root, "opt/monitor-v2/releases"), filepath.Join(s.root, "opt/somnus-packages"), filepath.Join(s.root, "var/lib/monitor-v2/backups")
	names := func(dir string) []string {
		t.Helper()
		list, err := os.ReadDir(dir)
		must(t, err)
		var out []string
		for _, e := range list {
			out = append(out, e.Name())
		}
		return out
	}
	first := makePackage(t, "2.0.0-rc.clean0")
	s.ok(first, "install.sh", "--mode", "shadow")
	s.monitor("backup-create")
	own := names(backups)
	must(t, os.MkdirAll(filepath.Join(packages, "my notes"), 0o755))
	var made []string
	for i := 1; i <= 5; i++ {
		version := fmt.Sprintf("2.0.0-rc.clean%d", i)
		pkg := filepath.Join(packages, strings.Repeat(fmt.Sprint(i), 12), "somnus-"+version)
		must(t, os.MkdirAll(filepath.Dir(pkg), 0o755))
		must(t, os.Rename(clonePackage(t, first, version), pkg))
		s.ok(pkg, "upgrade.sh")
		for _, b := range names(backups) {
			if !slices.Contains(own, b) && !slices.Contains(made, b) {
				made = append(made, b)
			}
		}
	}
	if got := names(releases); !slices.Equal(got, []string{"2.0.0-rc.clean4", "2.0.0-rc.clean5"}) {
		t.Errorf("releases %v", got)
	}
	if got := names(packages); !slices.Equal(got, []string{"555555555555", "my notes"}) {
		t.Errorf("packages %v", got)
	}
	want := append(slices.Clone(own), made[len(made)-3:]...)
	slices.Sort(want)
	if got := names(backups); len(made) != 5 || !slices.Equal(got, want) {
		t.Errorf("backups %v, want %v (made %v)", got, want, made)
	}
	// The version before is still there to go back to.
	s.ok(filepath.Join(packages, "555555555555", "somnus-2.0.0-rc.clean5"), "rollback.sh", "--level", "program")
	if s.link("current") != "releases/2.0.0-rc.clean4" {
		t.Errorf("rolled back to %s", s.link("current"))
	}
}
