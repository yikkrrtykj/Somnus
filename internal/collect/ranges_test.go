package collect

import (
	"net/netip"
	"os"
	"strings"
	"testing"
)

func TestParseRanges(t *testing.T) {
	for _, c := range []struct {
		in          []string
		n           int
		first, last string
	}{
		{[]string{"192.168.10.10-40"}, 31, "192.168.10.10", "192.168.10.40"},
		{[]string{"10.20.0.10-40", "172.16.5.0/29"}, 37, "10.20.0.10", "172.16.5.6"},
		{[]string{"10.0.0.250-10.0.1.5"}, 12, "10.0.0.250", "10.0.1.5"},
		{[]string{" 10.0.0.1 ", "", "10.0.0.1-2"}, 2, "10.0.0.1", "10.0.0.2"},
		{[]string{"10.0.0.4/31"}, 2, "10.0.0.4", "10.0.0.5"},
		{[]string{"10.0.0.7/32"}, 1, "10.0.0.7", "10.0.0.7"},
		{[]string{"10.4.0.0/22"}, 1022, "10.4.0.1", "10.4.3.254"},
	} {
		got, err := ParseRanges(c.in)
		if err != nil || len(got) != c.n || got[0].String() != c.first || got[len(got)-1].String() != c.last {
			t.Errorf("%q: %d addresses, %v", c.in, len(got), err)
		}
	}
	for _, bad := range []string{"10.0.0.40-10", "10.0.0.1-300", "switch", "10.0.0.0/16", "10.0.0.0-10.255.0.0", "::1", "224.0.0.1", "0.0.0.0/30", "10.0.0-5"} {
		if got, err := ParseRanges([]string{bad}); err == nil {
			t.Errorf("%q accepted: %d addresses", bad, len(got))
		}
	}
}

func TestDiscoverySection(t *testing.T) {
	env := Env{Getenv: func(string) string { return "c0mmunity" }, ReadFile: os.ReadFile, Stat: os.Stat}
	base := func() WorkspaceFile {
		return WorkspaceFile{ID: "w", Credentials: map[string]CredentialRef{"snmp": {Version: "2c", CommunityEnv: "X"}},
			Discovery: &DiscoveryFile{Ranges: []string{"10.20.0.10-40"}, Credential: "snmp"}}
	}
	// The range authorises itself, for a device listed by hand in it too.
	f := base()
	f.Targets = []TargetFile{{Address: "10.20.0.11", Kind: "switch", Role: "core", Credential: "snmp", Capabilities: []string{"ifmib"}}}
	w, err := ValidateWorkspace(f, env)
	if err != nil || w.Discovery == nil || len(w.Discovery.Addresses) != 31 || w.Discovery.Role != "access" {
		t.Fatalf("%+v %v", w.Discovery, err)
	}
	f.Targets[0].Address = "10.21.0.11"
	if _, err := ValidateWorkspace(f, env); err == nil {
		t.Fatal("a target outside every network was accepted")
	}
	// A found switch is polled like one the page adds by hand.
	f = base()
	f.Targets = []TargetFile{{Address: "10.20.0.12", Kind: "switch", Role: "access", Credential: "snmp", Capabilities: SwitchCapabilities}}
	if w, err = ValidateWorkspace(f, env); err != nil {
		t.Fatal(err)
	}
	a, b := w.Targets[0], w.Discovery.Target(w.Targets[0].Address)
	if len(a.Capabilities) != len(b.Capabilities) || a.SeatFDB != b.SeatFDB || a.Port != b.Port || a.Kind != b.Kind || a.Role != b.Role ||
		a.InventoryPeriod != b.InventoryPeriod || a.FDBPeriod != b.FDBPeriod || a.ARPPeriod != b.ARPPeriod || a.Credential != b.Credential {
		t.Fatalf("found switch %+v differs from a listed one %+v", b, a)
	}
	// Stage switches have ranges of their own; an address in both lists is a
	// stage switch, and each address is swept once.
	f = base()
	f.Discovery.StageRanges = []string{"10.20.0.31-50"}
	if w, err = ValidateWorkspace(f, env); err != nil || len(w.Discovery.Addresses) != 41 {
		t.Fatalf("%+v %v", w.Discovery, err)
	}
	for a, role := range map[string]string{"10.20.0.30": "access", "10.20.0.31": "stage", "10.20.0.40": "stage", "10.20.0.50": "stage"} {
		if got := w.Discovery.Target(netip.MustParseAddr(a)).Role; got != role {
			t.Errorf("%s: role %q, want %q", a, got, role)
		}
	}
	f.Discovery.Ranges = nil
	if w, err = ValidateWorkspace(f, env); err != nil || len(w.Discovery.Addresses) != 20 {
		t.Fatalf("stage ranges alone: %+v %v", w.Discovery, err)
	}
	for name, change := range map[string]func(*WorkspaceFile){
		"stage range": func(f *WorkspaceFile) { f.Discovery.StageRanges = []string{"10.20.0"} },
		"both lists past the bound": func(f *WorkspaceFile) {
			f.Discovery.Ranges, f.Discovery.StageRanges = []string{"10.20.0.0/22"}, []string{"10.30.0.1-10"}
		},
		"credential": func(f *WorkspaceFile) { f.Discovery.Credential = "other" },
		"role":       func(f *WorkspaceFile) { f.Discovery.Role = "core" },
		"range":      func(f *WorkspaceFile) { f.Discovery.Ranges = []string{"10.20.0"} },
	} {
		f := base()
		change(&f)
		if _, err := ValidateWorkspace(f, env); err == nil || strings.Contains(err.Error(), "c0mmunity") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
