package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/porterrors"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/porthistory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
)

const portMAC = "a4:bb:6d:10:22:0b"

// onePort is a site with one computer on one port.
type onePort struct {
	in, out *float64
	actor   string
}

func (o *onePort) state() httpapi.PortState {
	return httpapi.PortState{Port: porthistory.Port{DeviceID: "d1", Device: "OB-01", PortID: "p1", Port: "Gi1/0/8", Description: "导播间 PC-3"}, Status: "up"}
}

func (o *onePort) stays() []porthistory.Stay {
	return []porthistory.Stay{{Port: o.state().Port, MAC: portMAC, IP: "172.16.30.8", From: "2026-12-24T08:00:00Z", To: "2026-12-24T09:00:00Z", Current: true}}
}
func (o *onePort) Find(context.Context, string, string) (porthistory.Lookup, error) {
	return porthistory.Lookup{Kind: porthistory.KindIP, MAC: portMAC, Stays: o.stays(), Ports: []porthistory.Port{}}, nil
}
func (o *onePort) PortDetail(context.Context, string, string, time.Time, time.Time) (httpapi.PortDetail, error) {
	total := 1.0
	return httpapi.PortDetail{Port: o.state(), Stays: o.stays(), Events: []syslog.PortEvent{}, Errors: []httpapi.PortErrors{{PortID: "p1", Port: "Gi1/0/8", Member: true, Total: &total,
		Reads: []porterrors.Read{{At: time.Unix(0, 0).UTC(), In: 1, Kinds: map[string]uint64{"fcs": 0}}}}}}, nil
}
func (o *onePort) DevicePorts(context.Context, string, string, time.Time, time.Time) (httpapi.DevicePorts, error) {
	return httpapi.DevicePorts{Ports: []httpapi.DevicePort{{PortState: o.state(), Kind: "physical", Here: o.stays()}}, Events: []syslog.PortEvent{}, Optics: []httpapi.Optic{}, Addresses: []string{"10.0.0.24"}}, nil
}
func (o *onePort) PortLoads(context.Context, string) (httpapi.PortLoads, error) {
	return httpapi.PortLoads{Uplinks: map[string]httpapi.PortState{"d1": o.state()}}, nil
}
func (o *onePort) PortLimits(context.Context, string) ([]httpapi.PortLimit, error) {
	return []httpapi.PortLimit{{PortState: o.state(), OutMbps: o.out, UpdatedAt: "2026-12-24T08:00:00Z"}}, nil
}
func (o *onePort) SetPortLimit(_ context.Context, _, actor, _ string, in, out *float64) error {
	o.in, o.out, o.actor = in, out, actor
	return nil
}
func (o *onePort) SiteRecords(context.Context, string, time.Time, time.Time) ([]httpapi.SiteRecord, error) {
	return []httpapi.SiteRecord{{At: "2026-12-24T08:00:00Z", Kind: "config_changed", Subject: "OB-01", Text: "console by lee on vty0 (10.0.0.5)"},
		{At: "2026-12-24T08:01:00Z", Kind: "ap_channel", Subject: "AP-1", From: "44", To: "153", Text: "5"}}, nil
}
func (o *onePort) APs(context.Context, string) (httpapi.APList, error) {
	return httpapi.APList{Controller: httpapi.WirelessController{State: "ok"}, APs: []httpapi.AP{{Name: "AP-1", Radios: []httpapi.APRadio{{Band: "5", Channel: 44}}}}, Trend: []httpapi.APTrendPoint{}}, nil
}

// Anybody may look a port up; the MACs, and who configured a switch, are
// for who runs the event. Changing something needs a login with that right.
func TestPortRoutes(t *testing.T) {
	site := &onePort{}
	e := setupWith(t, func(d *httpapi.Deps) {
		d.Ports = site
		d.Notify = &notify.Service{Store: d.Store}
	})
	const ws = "/api/v2/workspaces/demo"
	now := time.Now().UTC()
	period := "?start=" + now.Add(-time.Hour).Format(time.RFC3339) + "&end=" + now.Format(time.RFC3339)
	visitor, viewer, oper := &client{env: e}, e.login("viewer"), e.login("oper")
	for _, path := range []string{ws + "/port-lookup?q=172.16.30.8", ws + "/ports/p1/history" + period, ws + "/switches/d1/ports" + period, ws + "/port-loads",
		ws + "/port-limits", ws + "/access-points", ws + "/alert-history" + period, ws + "/alert-mutes"} {
		for who, c := range map[string]*client{"visitor": visitor, "viewer": viewer, "operator": oper} {
			raw, _ := json.Marshal(c.do("GET", path, nil, 200))
			if strings.Contains(string(raw), portMAC) && who != "operator" || strings.Contains(string(raw), "vty0") && who != "operator" {
				t.Errorf("%s reads identity values at %s: %s", who, path, raw)
			}
			if strings.Contains(path, "port-lookup") && (!strings.Contains(string(raw), "172.16.30.8") || !strings.Contains(string(raw), "导播间 PC-3")) {
				t.Errorf("%s misses the port: %s", who, raw)
			}
			// The band of an AP's channel change is no secret.
			if strings.Contains(path, "alert-history") && !strings.Contains(string(raw), `"text":"5"`) {
				t.Errorf("%s misses the band: %s", who, raw)
			}
			if who == "operator" && strings.Contains(path, "/ports") && !strings.Contains(string(raw), portMAC) {
				t.Errorf("the operator misses the MAC at %s: %s", path, raw)
			}
		}
	}
	for _, path := range []string{ws + "/port-lookup", ws + "/port-lookup?q=" + strings.Repeat("a", 129), ws + "/ports/p1/history",
		ws + "/ports/p1/history?start=" + now.Add(-8*24*time.Hour).Format(time.RFC3339) + "&end=" + now.Format(time.RFC3339)} {
		oper.do("GET", path, nil, 400)
	}
	limit := map[string]any{"in_mbps": nil, "out_mbps": 150}
	mute := map[string]any{"scope": "all", "minutes": 30, "reason": "布场"}
	for _, c := range []struct {
		method, path string
		body         any
	}{{"PUT", ws + "/ports/p1/limit", limit}, {"POST", ws + "/alert-mutes", mute}, {"DELETE", ws + "/alert-mutes/mute-0001", nil}, {"PUT", ws + "/alerts/event-01/ack", map[string]any{"acked": true}}} {
		viewer.do(c.method, c.path, c.body, http.StatusForbidden, "X-CSRF-Token", viewer.csrf)
	}
	oper.do("PUT", ws+"/ports/p1/limit", limit, 200, "X-CSRF-Token", oper.csrf)
	if site.out == nil || *site.out != 150 || site.in != nil || site.actor == "" {
		t.Fatalf("%+v", site)
	}
	raw, _ := json.Marshal(oper.do("POST", ws+"/alert-mutes", mute, 200, "X-CSRF-Token", oper.csrf))
	if !strings.Contains(string(raw), "布场") {
		t.Fatalf("%s", raw)
	}
	raw, _ = json.Marshal(visitor.do("GET", ws+"/alert-mutes", nil, 200))
	if !strings.Contains(string(raw), `"all"`) {
		t.Fatalf("%s", raw)
	}
}
