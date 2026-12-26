package collect

import (
	"slices"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

func TestNearestNeighbour(t *testing.T) {
	cdp := func(port, name string) snmp.Neighbor {
		return snmp.Neighbor{Source: "cdp", LocalPort: port, RemoteName: name}
	}
	lldp := func(port, name string) snmp.Neighbor {
		return snmp.Neighbor{Source: "lldp", LocalPort: port, RemoteName: name}
	}
	for _, c := range []struct {
		name       string
		list, want []snmp.Neighbor
	}{
		{"both, one neighbour", []snmp.Neighbor{lldp("1", "foh.test.local"), cdp("1", "FOH")}, []snmp.Neighbor{cdp("1", "FOH"), lldp("1", "foh.test.local")}},
		{"both, LLDP without a name", []snmp.Neighbor{lldp("1", ""), cdp("1", "FOH")}, []snmp.Neighbor{cdp("1", "FOH"), lldp("1", "")}},
		{"CDP passed on by the switch LLDP names", []snmp.Neighbor{cdp("1", "far"), lldp("1", "near")}, []snmp.Neighbor{lldp("1", "near"), cdp("1", "far")}},
		{"one each", []snmp.Neighbor{lldp("1", "ap"), cdp("2", "FOH")}, []snmp.Neighbor{cdp("2", "FOH"), lldp("1", "ap")}},
	} {
		if got := nearest(c.list); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
