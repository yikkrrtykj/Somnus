package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/seatreplay"
)

// oneFault is a site with one fault, about which lee wrote.
type oneFault struct{ did []string }

func (o *oneFault) note() incident.Note {
	return incident.Note{Cause: "光纤断", Action: "换跳线", By: "lee", At: "2026-12-26T04:10:00Z", Rev: 1}
}
func (o *oneFault) report() (incident.Saved, incident.Body) {
	n := o.note()
	f := incident.Fault{Version: 1, Fault: incident.Group{ID: "event-01", Subject: "FOH", Category: "infra", Since: "2026-12-26T04:00:00Z", Until: "2026-12-26T04:01:00Z", Alerts: []string{"event-01"}, Seconds: 60, Outage: true},
		Alerts: []incident.Alert{{ID: "event-01", Subject: "FOH", Category: "infra", Address: "10.0.0.24", Since: "2026-12-26T04:00:00Z"}}, Note: &n}
	b, _ := incident.NewBody(f, time.UTC)
	return incident.Saved{ID: "report-01", Kind: "fault", Ref: "event-01", Rev: 1, Subject: "FOH", CreatedBy: "lee", CreatedAt: "2026-12-26T04:20:00Z"}, b
}
func (o *oneFault) Timeline(context.Context, string, time.Time, time.Time) (incident.Timeline, error) {
	return incident.Timeline{Entries: []incident.Entry{{At: "2026-12-26T04:00:00Z", AtKind: incident.AtReceived, Kind: "config_changed", Subject: "FOH", Text: "console by kim on vty0 (10.0.0.5)"}}, Gaps: []incident.Gap{}, Faults: []incident.Group{}, Missing: []string{}}, nil
}
func (o *oneFault) Package(context.Context, string, time.Time, time.Time) ([]byte, error) {
	return []byte("PK"), nil
}
func (o *oneFault) Fault(context.Context, string, string) (incident.Saved, incident.Body, []incident.Note, error) {
	s, b := o.report()
	return s, b, []incident.Note{o.note()}, nil
}
func (o *oneFault) WriteNote(_ context.Context, _, id string, by auth.Principal, w incident.Written) (incident.Note, error) {
	o.did = append(o.did, "note "+id+" "+by.Username+" "+w.Cause)
	return o.note(), nil
}
func (o *oneFault) Day(context.Context, string, string) (incident.Saved, incident.Body, error) {
	s, b := o.report()
	return s, b, nil
}
func (o *oneFault) Save(_ context.Context, _ string, by auth.Principal, kind, ref string) (incident.Saved, error) {
	o.did = append(o.did, "save "+kind+" "+ref+" "+by.Username)
	s, _ := o.report()
	return s, nil
}
func (o *oneFault) Saved(context.Context, string) ([]incident.Saved, error) {
	s, _ := o.report()
	return []incident.Saved{s}, nil
}
func (o *oneFault) Report(context.Context, string, string) (incident.Saved, incident.Body, error) {
	s, b := o.report()
	return s, b, nil
}

func (o *oneFault) SeatReplay(_ context.Context, _ string, by auth.Principal, team, seat int, at time.Time) (seatreplay.Replay, error) {
	line, _ := o.Timeline(context.Background(), "", at, at)
	ping, _ := seatreplay.PingOf("player", seatreplay.NewWindow(at, at), []seatreplay.Probe{{At: at}}, time.Second, seatreplay.Limits{})
	ping.Key = "infra-core-ping|10.0.0.1"
	return seatreplay.Replay{Team: team, Seat: seat, At: at.Format(time.RFC3339), Way: seatreplay.WayThen, Events: line.Entries, Device: &seatreplay.Device{IP: "10.0.1.23", MAC: "3c:52:82:1a:4f:23", Network: "wired"},
		Devices: []seatreplay.Device{}, Hops: []seatreplay.Hop{{ID: "core", Kind: seatreplay.HopCore, Name: by.Kind, Address: "10.0.0.1", Ping: ping}},
		Access:   &seatreplay.Port{Port: "Gi1/0/3", Periods: [3]*seatreplay.PortFigures{nil, {}, nil}},
		Findings: []seatreplay.Finding{}, Missing: []string{}}, nil
}

// Anybody may read the timeline, without who logged in, and every account the
// reports, a viewer without who wrote them; writing and saving take the right to configure. A report is a Word file to
// the same extent, and goes to no other service.
func TestIncidentRoutes(t *testing.T) {
	site := &oneFault{}
	e := setupWith(t, func(d *httpapi.Deps) { d.Incidents = site })
	const ws = "/api/v2/workspaces/demo"
	now := time.Now().UTC()
	period := func(hours int) string {
		return "?start=" + now.Add(-time.Duration(hours)*time.Hour).Format(time.RFC3339) + "&end=" + now.Format(time.RFC3339)
	}
	visitor, viewer, oper := &client{env: e}, e.login("viewer"), e.login("oper")
	for _, path := range []string{"/timeline" + period(48), "/faults/event-01/report", "/day-reports/2026-12-26", "/reports", "/reports/report-01"} {
		for who, c := range map[string]*client{"visitor": visitor, "viewer": viewer, "operator": oper} {
			if who == "visitor" && !strings.HasPrefix(path, "/timeline") {
				c.do("GET", ws+path, nil, http.StatusUnauthorized)
				continue
			}
			raw, _ := json.Marshal(c.do("GET", ws+path, nil, 200))
			for _, name := range []string{"lee", "kim"} {
				if who != "operator" && strings.Contains(string(raw), name) {
					t.Errorf("%s reads who it was at %s: %s", who, path, raw)
				}
			}
			if who == "operator" && !strings.Contains(string(raw), "lee") && !strings.Contains(string(raw), "kim") {
				t.Errorf("the operator misses who it was at %s: %s", path, raw)
			}
			if strings.Contains(path, "report-01") && !strings.Contains(string(raw), "换跳线") {
				t.Errorf("%s misses what was done: %s", who, raw)
			}
		}
	}
	visitor.do("GET", ws+"/reports/report-01/word?lang=zh-CN", nil, http.StatusUnauthorized)
	for who, c := range map[string]*client{"viewer": viewer, "operator": oper} {
		words := wordOf(t, c, ws+"/reports/report-01/word?lang=zh-CN")
		if !strings.Contains(words, "换跳线") || strings.Contains(words, "lee") != (who == "operator") {
			t.Errorf("the file of the %s: %s", who, words)
		}
	}
	oper.do("POST", ws+"/reports/report-01/send", nil, http.StatusNotFound, "X-CSRF-Token", oper.csrf)
	visitor.do("GET", ws+"/timeline/package"+period(1), nil, http.StatusUnauthorized)
	viewer.do("GET", ws+"/timeline/package"+period(1), nil, http.StatusForbidden)
	oper.do("GET", ws+"/timeline/package"+period(49), nil, http.StatusBadRequest)
	oper.do("GET", ws+"/timeline"+period(8*24), nil, http.StatusBadRequest)
	for _, c := range []struct {
		method, path string
		body         any
	}{{"PUT", "/faults/event-01/note", map[string]string{"cause": "x", "action": "", "remark": ""}}, {"POST", "/reports", map[string]string{"kind": "fault", "ref": "event-01"}}} {
		viewer.do(c.method, ws+c.path, c.body, http.StatusForbidden, "X-CSRF-Token", viewer.csrf)
		if n := len(site.did); n > 0 && !strings.HasSuffix(site.did[n-1], "oper x") && !strings.HasSuffix(site.did[n-1], "oper") {
			t.Errorf("%v", site.did)
		}
		oper.do(c.method, ws+c.path, c.body, 200, "X-CSRF-Token", oper.csrf)
	}
	if got := strings.Join(site.did, ", "); got != "note event-01 oper x, save fault event-01 oper" {
		t.Errorf("%s", got)
	}
}

// Anybody may look back at a seat, without its MAC and who logged in.
func TestSeatReplayRoute(t *testing.T) {
	e := setupWith(t, func(d *httpapi.Deps) { d.Incidents = &oneFault{} })
	const path = "/api/v2/workspaces/demo/seat-replay"
	now := time.Now().UTC()
	ask := func(at time.Time) string { return path + "?team=1&seat=2&at=" + at.Format(time.RFC3339) }
	visitor, oper := &client{env: e}, e.login("oper")
	for who, c := range map[string]*client{"visitor": visitor, "user": oper} {
		raw, _ := json.Marshal(c.do("GET", ask(now.Add(-time.Hour)), nil, 200))
		for _, secret := range []string{"3c:52:82:1a:4f:23", "kim"} {
			if strings.Contains(string(raw), secret) != (who == "user") {
				t.Errorf("%s and %s: %s", who, secret, raw)
			}
		}
		if !strings.Contains(string(raw), `"name":"`+who+`"`) || !strings.Contains(string(raw), `"seat":2`) {
			t.Errorf("%s: %s", who, raw)
		}
	}
	for _, bad := range []string{path, path + "?team=0&seat=1&at=" + now.Format(time.RFC3339), path + "?team=1&seat=x&at=" + now.Format(time.RFC3339), path + "?team=1&seat=1&at=noon", ask(now.Add(time.Hour)), ask(now.Add(-8 * 24 * time.Hour))} {
		oper.do("GET", bad, nil, http.StatusBadRequest)
	}
}

// wordOf reads the words of a Word file.
func wordOf(t *testing.T, c *client, path string) string {
	t.Helper()
	status, raw := c.raw("GET", path)
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if status != 200 || err != nil {
		t.Fatalf("%d %v %.200s", status, err, raw)
	}
	f, err := z.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
