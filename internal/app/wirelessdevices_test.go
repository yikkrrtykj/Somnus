package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/unifi"
)

type arpRows []collect.ARPEvidenceEntry

func (a arpRows) LookupARPEvidence(context.Context, string, time.Time) ([]collect.ARPEvidenceEntry, error) {
	return a, nil
}

// The controller adds the name and the AP of a device, by MAC, and devices
// the gateway has not listed yet; an old address of a phone is not called
// connected, and nothing outside the ranges is shown.
func TestWirelessDevicesJoinTheController(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/login":
		case "/proxy/network/api/self/sites":
			_, _ = w.Write([]byte(`{"data":[{"name":"default"}]}`))
		case "/proxy/network/api/s/default/stat/device":
			_, _ = w.Write([]byte(`{"data":[{"type":"uap","mac":"02:00:00:00:00:01","ip":"10.0.20.11","name":"AP-左","state":1}]}`))
		case "/proxy/network/api/s/default/stat/sta":
			_, _ = w.Write([]byte(`{"data":[
				{"mac":"02:00:00:00:02:02","ip":"10.20.0.12","hostname":"Pixel-8","ap_mac":"02:00:00:00:00:01","essid":"Players","signal":-61},
				{"mac":"02:00:00:00:02:09","ip":"10.20.0.19","hostname":"new"},
				{"mac":"02:00:00:00:09:09","ip":"10.99.0.9","hostname":"office"}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-p")
	now := time.Now()
	row := func(ip, mac string) collect.ARPEvidenceEntry {
		return collect.ARPEvidenceEntry{Address: "192.0.2.2", IP: ip, MAC: mac, ObservedAt: now, Confirmed: true}
	}
	a := &App{Players: &players.Runtime{Store: st, ARP: arpRows{row("10.20.0.12", "02:00:00:00:02:02"), row("10.20.0.22", "02:00:00:00:02:02"), row("10.20.0.30", "02:00:00:00:02:30"),
		// Its address went to "new", which the gateway has not noticed yet.
		row("10.20.0.19", "02:00:00:00:02:18")}}, UniFi: unifi.NewPoller()}
	if v := a.wirelessDevices("ws-p"); v.Configured || v.Controller.State != "none" {
		t.Fatalf("without a range: %+v", v)
	}
	cfg, err := players.Parse(json.RawMessage(`{"enabled": true, "layout": "match-5v5", "wireless_cidrs": ["10.20.0.0/24"]}`))
	if err != nil {
		t.Fatal(err)
	}
	a.Players.Ping = noPing{}
	a.Players.Apply(map[string]players.Config{"ws-p": cfg})
	a.Players.Refresh(context.Background())
	if v := a.wirelessDevices("ws-p"); !v.Configured || v.Controller.State != "none" || len(v.Devices) != 4 || v.Devices[0].Connected != nil {
		t.Fatalf("without a controller: %+v", v)
	}
	a.UniFi.Apply(map[string]unifi.Settings{"ws-p": {URL: srv.URL, Username: "u", Password: "p"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.UniFi.Run(ctx)
	waitUntil(t, 10*time.Second, "the controller is not read", func() bool { return a.wirelessDevices("ws-p").Controller.State == "ok" })
	v := a.wirelessDevices("ws-p")
	if len(v.Devices) != 4 {
		t.Fatalf("devices %+v", v.Devices)
	}
	d := v.Devices
	if d[0].Address != "10.20.0.12" || !*d[0].Connected || d[0].Name != "Pixel-8" || d[0].AP != "AP-左" || d[0].SSID != "Players" || *d[0].Signal != -61 || d[0].Team != 0 {
		t.Fatalf("joined %+v", d[0])
	}
	if d[1].Address != "10.20.0.19" || d[1].MAC != "02:00:00:00:02:09" || !*d[1].Connected || d[1].Name != "new" || d[1].State != "unknown" {
		t.Fatalf("only the controller knows it: %+v", d[1])
	}
	if d[2].Address != "10.20.0.22" || *d[2].Connected || d[2].Name != "" || *d[3].Connected {
		t.Fatalf("old address or gone: %+v %+v", d[2], d[3])
	}
}

type noPing struct{}

func (noPing) Get(string) (*ping.View, bool) { return nil, false }
