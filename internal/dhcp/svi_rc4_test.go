package dhcp

import (
	"os"
	"reflect"
	"testing"
)

// RC.4 Phase C: a pool's VLAN only from SVI evidence (synthetic running
// configuration lines; the pool output is V1's sanitized C3850 capture).
const sviSample = `interface Vlan1
 no ip address
interface Vlan10
 ip address 198.18.0.1 255.255.255.0
 ip address 198.18.5.1 255.255.255.0 secondary
interface Vlan20
 ip address 198.18.1.1 255.255.255.0
interface GigabitEthernet1/0/48
 ip address 198.18.2.1 255.255.255.0
interface Vlan30
 ip address 198.18.1.129 255.255.255.128
`

func TestParseCiscoSVIs(t *testing.T) {
	got := ParseCiscoSVIs(sviSample)
	var names []string
	for _, s := range got {
		names = append(names, s.Interface+" "+s.Prefix.String())
	}
	want := []string{"Vlan10 198.18.0.1/24", "Vlan10 198.18.5.1/24", "Vlan20 198.18.1.1/24", "Vlan30 198.18.1.129/25"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("svis %v, want %v", names, want)
	}
}

func TestAttachPoolVLANsFromCapture(t *testing.T) {
	raw, err := os.ReadFile("../../librenms+grafana/tests/fixtures/c3850_dhcp_pool_sanitized.txt")
	if err != nil {
		t.Fatal(err)
	}
	pools := ParseCiscoPools(string(raw))
	AttachPoolVLANs(pools, ParseCiscoSVIs(sviSample))
	by := map[string]Pool{}
	for _, p := range pools {
		by[p.Name] = p
	}
	if p := by["PLAYER-A"]; p.VLAN != 10 || p.Interface != "Vlan10" || p.Subnet != "198.18.0.0/24" {
		t.Fatalf("PLAYER-A %+v", p)
	}
	// OFFICE-A (198.18.1.1-254) lies in Vlan20's /24 but also partly in
	// Vlan30's /25: only a single SVI containing the whole range counts,
	// and two VLANs claiming it leave it unknown.
	if p := by["OFFICE-A"]; p.VLAN != 20 {
		t.Fatalf("OFFICE-A %+v", p)
	}
	// EMPTY-A (198.18.2.x) matches only a routed port: never a VLAN.
	if p := by["EMPTY-A"]; p.VLAN != 0 || p.Interface != "" {
		t.Fatalf("EMPTY-A attributed to %q", p.Interface)
	}
	// Negative control: with the routed port's interface line filtered out
	// (an include of ^interface Vlan only) its address would follow Vlan20.
	filtered := "interface Vlan20\n ip address 198.18.1.1 255.255.255.0\n ip address 198.18.2.1 255.255.255.0\n"
	p2 := ParseCiscoPools(string(raw))
	AttachPoolVLANs(p2, ParseCiscoSVIs(filtered))
	for _, p := range p2 {
		if p.Name == "EMPTY-A" && p.VLAN != 20 {
			t.Fatal("control: the misattribution the full include prevents must be visible here")
		}
	}
}

func TestAmbiguousVLANStaysUnknown(t *testing.T) {
	pools := []Pool{{Name: "P", Range: "10.0.0.10 - 10.0.0.20"}}
	AttachPoolVLANs(pools, ParseCiscoSVIs("interface Vlan5\n ip address 10.0.0.1 255.255.255.0\ninterface Vlan6\n ip address 10.0.0.2 255.255.0.0\n"))
	if pools[0].VLAN != 0 {
		t.Fatalf("two SVIs containing the range: VLAN %d", pools[0].VLAN)
	}
}

// A count the device did not print is unknown, never 0.
func TestPoolMissingCountsAreUnknown(t *testing.T) {
	pools := ParseCiscoPools("Pool X :\n Total addresses                : 254\n 1 subnet is currently in the pool :\n 10.1.0.11  10.1.0.1 - 10.1.0.254  0 / 0 / 254\n")
	if len(pools) != 1 || !reflect.DeepEqual(pools[0].Unknown, []string{"leased", "excluded", "available", "utilization"}) || pools[0].Level != LevelUnknown {
		t.Fatalf("unknown %+v", pools)
	}
	MarkPoolsUnknown(pools, "conflicts", "conflicts")
	if !reflect.DeepEqual(pools[0].Unknown, []string{"leased", "excluded", "available", "utilization", "conflicts"}) {
		t.Fatalf("mark %v", pools[0].Unknown)
	}
}
