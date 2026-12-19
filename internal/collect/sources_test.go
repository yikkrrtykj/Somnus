package collect

import (
	"net/netip"
	"testing"
)

func TestSourceWorkspaceMapsPlannedDevicesOnly(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.10")
	b := netip.MustParseAddr("192.0.2.11")
	shared := netip.MustParseAddr("192.0.2.12")
	e := NewEngine(Deps{})
	e.sources = sourceIndex(map[string]Workspace{
		"ws-a": {ID: "ws-a", Targets: []Target{{Address: a}, {Address: shared}}},
		"ws-b": {ID: "ws-b", Targets: []Target{{Address: b}, {Address: shared}}},
	})
	if ws, ok := e.SourceWorkspace(a); !ok || ws != "ws-a" {
		t.Fatalf("a = %q %v", ws, ok)
	}
	if ws, ok := e.SourceWorkspace(netip.AddrFrom16(b.As16())); !ok || ws != "ws-b" {
		t.Fatalf("mapped b = %q %v", ws, ok)
	}
	if _, ok := e.SourceWorkspace(shared); ok {
		t.Fatal("an address planned in two workspaces must not be attributed")
	}
	if _, ok := e.SourceWorkspace(netip.MustParseAddr("198.51.100.1")); ok {
		t.Fatal("unplanned source accepted")
	}
}
