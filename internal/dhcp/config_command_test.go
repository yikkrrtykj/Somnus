package dhcp

import (
	"context"
	"testing"
	"time"
)

// One "show running-config" per dashboard read: the exclusions and the SVI
// addresses come from the same merged command, so IOS builds the
// configuration once. The fake drops the session if either old separate
// command is still sent.
func TestDashboardReadsRunningConfigOnce(t *testing.T) {
	out := ciscoOutputs(t)
	out[CiscoConfigCommand] += "\ninterface Vlan10\n ip address 198.18.0.1 255.255.255.0\ninterface Vlan20\n ip address 198.18.1.1 255.255.255.0\n"
	for _, old := range []string{"show running-config | include ^ip dhcp excluded-address", "show running-config | include ^interface |^ ip address"} {
		f := &fakeCisco{password: "pw", enable: "en", outputs: out, dropOn: old}
		fp := "x"
		s := &Service{Provider: provider(ciscoCfg(startCisco(t, f)), &fp), Step: time.Second, Total: 5 * time.Second}
		v, err := s.Dashboard(context.Background(), "ws", false)
		if err != nil || v.Dashboard == nil {
			t.Fatalf("%s: %+v %v", old, v, err)
		}
		if len(v.Dashboard.Warnings) != 0 {
			t.Fatalf("warnings: %v", v.Dashboard.Warnings)
		}
		vlans, excluded := 0, 0
		for _, p := range v.Dashboard.Pools {
			if p.VLAN != 0 {
				vlans++
			}
			excluded += len(p.ExcludedAddresses)
		}
		if vlans == 0 || excluded == 0 {
			t.Fatalf("merged output must give both VLANs (%d) and exclusions (%d): %+v", vlans, excluded, v.Dashboard.Pools)
		}
	}
}
