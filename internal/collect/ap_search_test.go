package collect

import "testing"

func TestVLANOfAnInterface(t *testing.T) {
	for name, want := range map[string]string{"Vl101": "101", "Vlan60": "60", "vlan 7": "7", "Vlanif30": "30", "ethernet0/2.101": "101", "Gi1/0/5": "", "Vl101x": "", "Po1": ""} {
		got := ""
		if m := vlanInterface.FindStringSubmatch(name); m != nil {
			got = m[1] + m[2]
		}
		if got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
