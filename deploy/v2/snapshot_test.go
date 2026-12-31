package v2deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The service account reads the configuration snapshot of a release during a
// rollback, also one that an earlier release left readable by root only.
func TestServiceAccountReadsConfigSnapshots(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root; the blank-machine acceptance covers it in CI")
	}
	lib, err := filepath.Abs("lib.sh")
	must(t, err)
	root, err := os.MkdirTemp("/tmp", "monitor-v2-snapshot-")
	must(t, err)
	defer os.RemoveAll(root)
	must(t, os.Chmod(root, 0o755))
	script := `set -euo pipefail
source "$1"
ROOT="$2" SERVICE_USER=daemon MANAGE_USER=1 DRY_RUN=0
etc="$(p "$ETC_DIR")"
install -d "$etc/snmp" "$(p "$DATA_DIR")"
echo '{}' >"$etc/config.json"; echo x >"$etc/snmp/modules.yml"
chown -R root:daemon "$etc"; chmod 0640 "$etc/config.json" "$etc/snmp/modules.yml"
snap="$(state_dir)/etc-1.0"
check() {
  as_service cat "$snap/config.json" "$snap/snmp/modules.yml" >/dev/null
  if as_service touch "$snap/added" 2>/dev/null; then echo "the service account can write $snap"; exit 1; fi
}
snapshot_etc 1.0
check
chown -R root:root "$(state_dir)"; chown root:daemon "$snap/config.json" "$snap/snmp/modules.yml"
chmod 0700 "$(state_dir)" "$snap" "$snap/snmp"
if as_service cat "$snap/config.json" 2>/dev/null; then echo "not the old state"; exit 1; fi
share_etc_snapshot 1.0
check
`
	if out, err := exec.Command("bash", "-c", script, "bash", lib, root).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
