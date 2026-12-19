package collect

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// PortStates reads a planned device's port status with its own credential
// and refuses a device outside the applied plan.
func TestPortStatesReadsOnlyPlannedDevices(t *testing.T) {
	r := setup(t, time.Second)
	r.access.SetTable(loadFixture(t, "synthetic-cisco-access.snmprec"))
	ap := netip.MustParseAddrPort(r.access.Addr().String())
	caps, err := snmp.ParseCapabilities([]string{snmp.CapIfMIB})
	if err != nil {
		t.Fatal(err)
	}
	tg := Target{
		Address: ap.Addr(), Port: ap.Port(), Kind: "switch", Role: "stage",
		Credential: snmp.Credentials{Version: "2c", Community: community}, CredentialName: "c",
		Capabilities: caps, InventoryPeriod: time.Hour, FDBPeriod: time.Hour, ARPPeriod: time.Hour,
	}
	ctx := context.Background()
	if err := r.engine.Apply(ctx, Plan{Workspaces: []Workspace{{ID: "ws-a", Targets: []Target{tg}}}}); err != nil {
		t.Fatal(err)
	}
	states, err := r.engine.PortStates(ctx, "ws-a", ap.Addr())
	if err != nil || len(states) == 0 {
		t.Fatalf("states = %v err = %v", states, err)
	}
	if _, err := r.engine.PortStates(ctx, "ws-b", ap.Addr()); err == nil {
		t.Fatal("a device of another workspace was read")
	}
	if _, err := r.engine.PortStates(ctx, "ws-a", netip.MustParseAddr("192.0.2.250")); err == nil {
		t.Fatal("a device outside the plan was read")
	}
}
