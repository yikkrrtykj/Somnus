package httpapi_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/discover"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
)

type fakeDiscovery struct{}

func (fakeDiscovery) Status(ws string) (discover.Status, bool) {
	at := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	return discover.Status{Addresses: 31, LastSweep: at,
		Found: []discover.Found{{Address: netip.MustParseAddr("192.0.2.11"), Name: "SW-11", Role: "stage", FirstSeen: at.Add(-time.Hour), LastSeen: at},
			{Address: netip.MustParseAddr("192.0.2.12"), Role: "access", FirstSeen: at.Add(-time.Hour), LastSeen: at.Add(-time.Hour)}},
		Unconfirmed: []discover.Unconfirmed{{Address: netip.MustParseAddr("192.0.2.13"), Name: "L3", Verdict: discover.Unknown}}}, ws == "demo"
}

func TestCollectionDiscoveryRoute(t *testing.T) {
	const path = "/api/v2/workspaces/demo/collection/discovery"
	if d := data(setup(t).login("oper").do("GET", path, nil, 200)); d["enabled"] != false || len(d["switches"].([]any)) != 0 {
		t.Fatalf("disabled: %v", d)
	}
	e := setup(t).serve(httpapi.Deps{Discovery: fakeDiscovery{}})
	e.login("viewer").do("GET", path, nil, 403)
	d := data(e.login("oper").do("GET", path, nil, 200))
	sw := d["switches"].([]any)
	if d["enabled"] != true || d["addresses"] != float64(31) || len(sw) != 2 || len(d["unconfirmed"].([]any)) != 1 ||
		sw[0].(map[string]any)["role"] != "stage" ||
		sw[0].(map[string]any)["answering"] != true || sw[1].(map[string]any)["answering"] != false {
		t.Fatalf("%v", d)
	}
}
