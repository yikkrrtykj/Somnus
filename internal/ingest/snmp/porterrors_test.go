package snmp

import (
	"context"
	"fmt"
	"testing"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

func TestReadPortErrors(t *testing.T) {
	count := func(n uint) snmptest.Value { return snmptest.Value{Type: gosnmp.Counter32, Value: n} }
	table := map[string]snmptest.Value{}
	set := func(port int, in uint, kinds map[int]uint) {
		table[fmt.Sprintf("1.3.6.1.2.1.2.2.1.14.%d", port)] = count(in)
		table[fmt.Sprintf("1.3.6.1.2.1.2.2.1.20.%d", port)] = count(0)
		for k, n := range kinds {
			table[fmt.Sprintf("1.3.6.1.2.1.10.7.2.1.%d.%d", k, port)] = count(n)
		}
	}
	set(1, 1, map[int]uint{2: 0, 3: 0, 8: 0, 9: 0, 10: 0, 11: 0, 13: 0, 16: 0, 18: 0}) // a lone error of no kind
	set(2, 7, map[int]uint{3: 7})
	set(3, 2, nil) // no EtherLike-MIB
	a, err := snmptest.Listen("127.0.0.1:0", testCommunity, table)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	s := dial(t, a, DefaultLimits())
	got, err := ReadPortErrors(context.Background(), s, []int{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[1].In != 1 || got[1].Kinds["fcs"] != 0 || len(got[1].Kinds) != 9 || got[2].Kinds["fcs"] != 7 || len(got[2].Kinds) != 1 || got[3].In != 2 || len(got[3].Kinds) != 0 {
		t.Errorf("%+v", got)
	}
	if n := s.Usage().Requests; n > 8 {
		t.Errorf("%d requests for four ports", n)
	}
}
