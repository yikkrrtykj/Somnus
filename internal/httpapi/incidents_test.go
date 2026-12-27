package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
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
	b, _ := incident.NewBody(f, func(lang string) incident.Text { return f.Text(lang, time.UTC) })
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
func (o *oneFault) Send(_ context.Context, _, _, id string) (notify.Delivery, error) {
	o.did = append(o.did, "send "+id)
	return notify.Delivery{ID: "delivery-1", State: notify.DeliverySent}, nil
}

// Anybody may read the timeline and the reports, without who wrote or logged
// in; writing, saving and sending take the right to configure, and nothing is
// sent by looking.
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
	visitor.do("GET", ws+"/timeline/package"+period(1), nil, http.StatusUnauthorized)
	viewer.do("GET", ws+"/timeline/package"+period(1), nil, http.StatusForbidden)
	oper.do("GET", ws+"/timeline/package"+period(49), nil, http.StatusBadRequest)
	oper.do("GET", ws+"/timeline"+period(8*24), nil, http.StatusBadRequest)
	for _, c := range []struct {
		method, path string
		body         any
	}{{"PUT", "/faults/event-01/note", map[string]string{"cause": "x", "action": "", "remark": ""}}, {"POST", "/reports", map[string]string{"kind": "fault", "ref": "event-01"}}, {"POST", "/reports/report-01/send", nil}} {
		viewer.do(c.method, ws+c.path, c.body, http.StatusForbidden, "X-CSRF-Token", viewer.csrf)
		if n := len(site.did); n > 0 && !strings.HasSuffix(site.did[n-1], "oper x") && !strings.HasSuffix(site.did[n-1], "oper") {
			t.Errorf("%v", site.did)
		}
		oper.do(c.method, ws+c.path, c.body, 200, "X-CSRF-Token", oper.csrf)
	}
	if got := strings.Join(site.did, ", "); got != "note event-01 oper x, save fault event-01 oper, send report-01" {
		t.Errorf("%s", got)
	}
}
