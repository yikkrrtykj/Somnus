package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
)

// Somebody without identity.values.read finds the address of the target in an
// alert event, but no MAC anywhere: not in its key, subject or reason either.
func TestAlertEventsHideMACsEverywhere(t *testing.T) {
	e := setupWith(t, func(d *httpapi.Deps) { d.Notify = &notify.Service{Store: d.Store} })
	err := e.store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO alert_events (workspace_id,id,key,category,subject,detail,problem_since,opened_at)
			VALUES ('demo','evt-00001','infra:infra-core-ping|192.0.2.77','infra','192.0.2.77',
			'{"group":"core","address":"192.0.2.77","reason":"timeout to 192.0.2.77 (aa:bb:cc:dd:ee:77)"}','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(e.login("viewer").do("GET", "/api/v2/workspaces/demo/alerts", nil, 200))
	if strings.Contains(string(b), "aa:bb") {
		t.Fatalf("viewer sees the MAC: %s", b)
	}
	if !strings.Contains(string(b), "evt-00001") || !strings.Contains(string(b), `"group":"core"`) {
		t.Fatalf("redaction dropped the rest of the event: %s", b)
	}
	// The same without a login: which device and since when.
	tv := &client{env: e}
	b, _ = json.Marshal(tv.do("GET", "/api/v2/workspaces/demo/alerts", nil, 200))
	if !strings.Contains(string(b), `"key":"infra:infra-core-ping|192.0.2.77"`) || !strings.Contains(string(b), "2026-01-01T00:00:00Z") || strings.Contains(string(b), "aa:bb") {
		t.Fatalf("screen alerts: %s", b)
	}
	b, _ = json.Marshal(e.login("root").do("GET", "/api/v2/workspaces/demo/alerts", nil, 200))
	if !strings.Contains(string(b), "aa:bb:cc:dd:ee:77") {
		t.Fatalf("root should see the MAC: %s", b)
	}
}

// Sending again on restored data concerns every Workspace of the server, so
// an Operator of one of them cannot decide it.
func TestOnlyAnAdminResumesSending(t *testing.T) {
	resumed := 0
	e := setupWith(t, func(d *httpapi.Deps) {
		d.Notify = &notify.Service{Store: d.Store}
		d.ResumeSending = func(context.Context) error { resumed++; return nil }
	})
	const path = "/api/v2/workspaces/demo/notifications/resume"
	oper, root := e.login("oper"), e.login("root")
	oper.do("POST", path, nil, 403, "X-CSRF-Token", oper.csrf)
	if resumed != 0 {
		t.Fatal("an operator of one workspace let the whole server send")
	}
	root.do("POST", path, nil, 200, "X-CSRF-Token", root.csrf)
	if resumed != 1 {
		t.Fatalf("resumed %d times", resumed)
	}
}
