package topology

import (
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

// RC.4 I: stack members and firewall HA units are read from evidence
// (inventory components, the configured HA units by management address);
// nothing is inferred from names or roles.
func TestRolesOfStackAndHA(t *testing.T) {
	meta := map[string]nodeMeta{
		"core":  {ManagementAddresses: []string{"192.0.2.1"}, Components: []DeviceComponent{{Class: "stack_member", Slot: "1"}, {Class: "stack_member", Slot: "2"}, {Class: "module", Slot: "1/1"}}},
		"fw-a":  {ManagementAddresses: []string{"192.0.2.3"}},
		"fw-b":  {ManagementAddresses: []string{"192.0.2.4"}},
		"vip":   {ManagementAddresses: []string{"192.0.2.2"}},
		"other": {ManagementAddresses: []string{"192.0.2.9"}, Components: []DeviceComponent{{Class: "module", Slot: "1"}}},
	}
	snap := &infra.Snapshot{}
	snap.HA.VIP = "192.0.2.2"
	snap.HA.Units = []infra.HAUnit{{Name: "fw-a", Address: "192.0.2.3"}, {Name: "fw-b", Address: "192.0.2.4"}}
	got := rolesOf(meta, snap)
	if got["core"].stack != 2 || got["core"].haUnit != "" {
		t.Fatalf("core: %+v", got["core"])
	}
	if got["fw-a"].haUnit != "fw-a" || got["fw-b"].haUnit != "fw-b" || got["fw-a"].haVIP {
		t.Fatalf("units: %+v %+v", got["fw-a"], got["fw-b"])
	}
	if !got["vip"].haVIP || got["vip"].haUnit != "" {
		t.Fatalf("vip: %+v", got["vip"])
	}
	if _, ok := got["other"]; ok {
		t.Fatalf("a device with modules only and no HA address has no role: %+v", got["other"])
	}
	// Without an infra snapshot only the stack is known.
	if r := rolesOf(meta, nil); r["fw-a"].haUnit != "" || r["core"].stack != 2 {
		t.Fatalf("no snapshot: %+v", r)
	}
}
