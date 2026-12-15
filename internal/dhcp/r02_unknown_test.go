package dhcp

import (
	"context"
	"slices"
	"testing"
	"time"
)

// RC.4 R02: missing inputs stay unknown through the derived values and
// the summary; a failed ARP read keeps the leases; inactive bindings are
// never active leases; dashboard and lease reads carry one scope.

func TestR02DerivedValuesInheritUnknown(t *testing.T) {
	// Pool A complete, pool B without its leased count.
	pools := ParseCiscoPools("Pool A :\n Total addresses                : 100\n Leased addresses               : 40\n Excluded addresses             : 10\n 10.1.0.1 - 10.1.0.100\n" +
		"Pool B :\n Total addresses                : 100\n Excluded addresses             : 0\n 10.2.0.1 - 10.2.0.100\n")
	a, b := pools[0], pools[1]
	if len(a.Unknown) != 0 || a.Available != 50 || a.Utilization != 44.4 || a.Level != LevelGood {
		t.Fatalf("complete pool: %+v", a)
	}
	if !slices.Contains(b.Unknown, "available") || !slices.Contains(b.Unknown, "utilization") || b.Level != LevelUnknown || b.Available != 0 {
		t.Fatalf("pool without leased count: %+v", b)
	}
	s := summarize(pools, nil)
	for _, k := range []string{"leased", "available", "utilization"} {
		if !slices.Contains(s.Unknown, k) {
			t.Fatalf("summary must mark %s unknown: %+v", k, s)
		}
	}
	if slices.Contains(s.Unknown, "total") || s.Total != 200 {
		t.Fatalf("summary total: %+v", s)
	}
	// Negative control: the same pools with B complete sum normally.
	b2 := ParseCiscoPools("Pool B :\n Total addresses                : 100\n Leased addresses               : 0\n Excluded addresses             : 0\n 10.2.0.1 - 10.2.0.100\n")
	if s2 := summarize([]Pool{a, b2[0]}, nil); len(s2.Unknown) != 0 || s2.Available != 150 {
		t.Fatalf("control: %+v", s2)
	}
}

func TestR02ConflictCommandUnsupportedIsUnknown(t *testing.T) {
	out := ciscoOutputs(t)
	delete(out, "show ip dhcp conflict") // the fake answers "% Invalid input"
	delete(out, "show running-config | include ^ip dhcp excluded-address")
	f := &fakeCisco{password: "pw", enable: "en", outputs: out}
	fp := "x"
	s := &Service{Provider: provider(ciscoCfg(startCisco(t, f)), &fp), Step: time.Second, Total: 5 * time.Second}
	v, err := s.Dashboard(context.Background(), "ws", false)
	if err != nil || v.Dashboard == nil {
		t.Fatalf("%+v %v", v, err)
	}
	if !slices.Contains(v.Dashboard.Summary.Unknown, "conflict_count") {
		t.Fatalf("conflict count must be unknown: %+v", v.Dashboard.Summary)
	}
	for _, p := range v.Dashboard.Pools {
		if !slices.Contains(p.Unknown, "conflicts") || !slices.Contains(p.Unknown, "excluded_addresses") {
			t.Fatalf("pool %s: %v", p.Name, p.Unknown)
		}
	}
	if v.Scope == "" {
		t.Fatal("dashboard without a read scope")
	}
}

func TestR02ARPReadFailureKeepsLeases(t *testing.T) {
	f := &fakeCisco{password: "pw", enable: "en", outputs: ciscoOutputs(t), dropOn: "show ip arp"}
	fp := "x"
	s := &Service{Provider: provider(ciscoCfg(startCisco(t, f)), &fp), Step: time.Second, Total: 5 * time.Second}
	lv, err := s.Leases(context.Background(), "ws")
	if err != nil {
		t.Fatal(err)
	}
	if lv.ARPWarning != "arp_read_failed" || len(lv.Bindings) != 1 || len(lv.ARP) != 0 || lv.Scope == "" {
		t.Fatalf("leases after a failed ARP read: %+v", lv)
	}
	// The dashboard of the same configuration shares the scope.
	v, err := s.Dashboard(context.Background(), "ws", false)
	if err == nil && v.Scope != lv.Scope {
		t.Fatalf("scope %q vs %q", v.Scope, lv.Scope)
	}
	// A configuration change gives a new scope.
	fp = "y"
	s.Invalidate("ws")
	time.Sleep(10 * time.Millisecond)
	if v2 := s.view(Config{Kind: KindCiscoTelnet}, s.ws("ws"), time.Now(), true, false); v2.Scope == lv.Scope {
		t.Fatal("scope survived a configuration change")
	}
}

func TestR02InactiveBindingsAreNotActive(t *testing.T) {
	bs := ParseCiscoBindings("IP address  Client-ID  Lease expiration  Type  State  Interface\n" +
		"10.1.0.11  0100.1122.3344.55  Dec 08 2026 10:00 AM  Automatic  Active  Vlan10\n" +
		"10.1.0.12  0100.1122.3344.66  Dec 08 2026 10:00 AM  Automatic  Selecting  Vlan10\n" +
		"10.1.0.13  0100.1122.3344.77  Dec 01 2026 10:00 AM  Automatic  Expired  Vlan10\n")
	if len(bs) != 3 || bs[0].Inactive || !bs[1].Inactive || !bs[2].Inactive {
		t.Fatalf("bindings: %+v", bs)
	}
}
