package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
)

// The list of WiFi devices: with addresses, MACs and names for who runs the
// event; without them for a read-only account (phones carry their owner's
// name).
func TestWirelessDevicesRoute(t *testing.T) {
	rtt, on := 4.5, true
	d := httpapi.WirelessDevice{WirelessDevice: players.WirelessDevice{Address: "10.20.0.12", MAC: "02:00:00:00:02:02", State: "up", RTTms: &rtt}, Connected: &on}
	d.SetStation("Zhang's iPhone", "AP-left", "Players", "5", -60)
	e := setupWith(t, func(deps *httpapi.Deps) {
		deps.Wireless = func(string) httpapi.WirelessView {
			return httpapi.WirelessView{Configured: true, Controller: httpapi.WirelessController{State: "ok"}, Devices: []httpapi.WirelessDevice{d}}
		}
	})
	const path = "/api/v2/workspaces/demo/wireless-devices"
	raw, _ := json.Marshal(e.login("oper").do("GET", path, nil, 200))
	for _, want := range []string{"10.20.0.12", "02:00:00:00:02:02", "iPhone", `"team":0`, `"signal_dbm":-60`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("operator misses %q: %s", want, raw)
		}
	}
	raw, _ = json.Marshal(e.login("viewer").do("GET", path, nil, 200))
	if !strings.Contains(string(raw), "10.20.0.12") || strings.Contains(string(raw), "02:00:00") || strings.Contains(string(raw), "iPhone") || !strings.Contains(string(raw), "AP-left") {
		t.Fatalf("viewer: %s", raw)
	}
	raw, _ = json.Marshal((&client{env: e}).do("GET", path, nil, 200))
	if strings.Contains(string(raw), "02:00:00") || strings.Contains(string(raw), "iPhone") {
		t.Fatalf("visitor: %s", raw)
	}
}
