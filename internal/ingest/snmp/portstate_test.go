package snmp

import (
	"context"
	"testing"

	"github.com/gosnmp/gosnmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

func TestPortOperStatesByName(t *testing.T) {
	a := agent(t, map[string]snmptest.Value{
		"1.3.6.1.2.1.2.2.1.2.1":    {Type: gosnmp.OctetString, Value: "GigabitEthernet1/0/1"},
		"1.3.6.1.2.1.2.2.1.2.2":    {Type: gosnmp.OctetString, Value: "GigabitEthernet1/0/2"},
		"1.3.6.1.2.1.2.2.1.2.3":    {Type: gosnmp.OctetString, Value: "Vlan10"},
		"1.3.6.1.2.1.2.2.1.8.1":    {Type: gosnmp.Integer, Value: 1},
		"1.3.6.1.2.1.2.2.1.8.2":    {Type: gosnmp.Integer, Value: 2},
		"1.3.6.1.2.1.2.2.1.8.3":    {Type: gosnmp.Integer, Value: 1},
		"1.3.6.1.2.1.31.1.1.1.1.1": {Type: gosnmp.OctetString, Value: "Gi1/0/1"},
		"1.3.6.1.2.1.31.1.1.1.1.2": {Type: gosnmp.OctetString, Value: "Gi1/0/2"},
	})
	got, err := PortOperStates(context.Background(), dial(t, a, fastLimits()))
	if err != nil {
		t.Fatal(err)
	}
	if got["Gi1/0/1"] != 1 || got["Gi1/0/2"] != 2 || got["Vlan10"] != 1 || len(got) != 3 {
		t.Fatalf("states = %v", got)
	}
}

func TestPortOperStatesRefusesAPartialRead(t *testing.T) {
	a := agent(t, map[string]snmptest.Value{"1.3.6.1.2.1.1.5.0": {Type: gosnmp.OctetString, Value: "sw"}})
	if _, err := PortOperStates(context.Background(), dial(t, a, fastLimits())); err == nil {
		t.Fatal("an agent without IF-MIB must not read as all ports known")
	}
}
