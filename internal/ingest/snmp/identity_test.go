package snmp

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

func TestReadIdentity(t *testing.T) {
	agent, err := snmptest.Listen("127.0.0.1:0", "public", map[string]snmptest.Value{
		"1.3.6.1.2.1.1.1.0": {Type: gosnmp.OctetString, Value: []byte("Catalyst Switch")},
		"1.3.6.1.2.1.1.2.0": {Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.9.1.1208"},
		"1.3.6.1.2.1.1.5.0": {Type: gosnmp.OctetString, Value: []byte("SW-1")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = agent.Close() }()
	port, _ := netip.ParseAddrPort(agent.Addr().String())
	lim := DefaultLimits()
	lim.RequestTimeout = 200 * time.Millisecond
	cred := Credentials{Version: "2c", Community: "public"}
	// sysServices is missing: read as 0, the rest still counts.
	id, err := readIdentity(t, port, cred, lim)
	if err != nil || id != (SystemIdentity{SysDescr: "Catalyst Switch", SysObjectID: "1.3.6.1.4.1.9.1.1208", SysName: "SW-1"}) {
		t.Fatalf("%+v %v", id, err)
	}
	agent.SetMode(snmptest.Silent)
	if _, err := readIdentity(t, port, cred, lim); Category(err) != ErrTimeout {
		t.Fatalf("silent agent: %v", err)
	}
}

func readIdentity(t *testing.T, port netip.AddrPort, cred Credentials, lim Limits) (SystemIdentity, error) {
	t.Helper()
	d, err := DialOwn(context.Background(), port, cred, lim)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	return d.Identity(context.Background())
}
