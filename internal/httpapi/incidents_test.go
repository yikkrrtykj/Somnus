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

// Anybody may read the timeline and the reports, without who wrote or logged
// in; writing and saving take the right to configure. A report is a Word file to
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
	for who, c := range map[string]*client{"visitor": visitor, "operator": oper} {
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
