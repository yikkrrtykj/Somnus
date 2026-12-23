package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/v1import"
)

// A Viewer without identity.values.read must not find the target address
// anywhere in an alert event: not in its key, subject or reason either.
func TestViewerAlertEventsHideAddressEverywhere(t *testing.T) {
	e := setupWith(t, func(d *httpapi.Deps) { d.Notify = &notify.Service{Store: d.Store} })
	err := e.store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO alert_events (workspace_id,id,key,category,subject,detail,problem_since,opened_at)
			VALUES ('demo','evt-00001','infra:infra-core-ping|192.0.2.77','infra','192.0.2.77',
			'{"group":"core","address":"192.0.2.77","reason":"timeout to 192.0.2.77"}','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(e.login("viewer").do("GET", "/api/v2/workspaces/demo/alerts", nil, 200))
	if strings.Contains(string(b), "192.0.2.77") {
		t.Fatalf("viewer sees the target address: %s", b)
	}
	if !strings.Contains(string(b), "evt-00001") || !strings.Contains(string(b), `"group":"core"`) {
		t.Fatalf("redaction dropped the rest of the event: %s", b)
	}
	// The infrastructure screen without a login: which device and since when.
	op := e.login("oper")
	cred := data(op.do("POST", "/api/v2/workspaces/demo/kiosk-credentials", map[string]any{"ttl_seconds": 60, "screens": []string{"infra"}}, 201, "X-CSRF-Token", op.csrf))
	tv := &client{env: e}
	tv.do("POST", "/api/v2/auth/kiosk", map[string]any{"token": cred["token"]}, 200)
	b, _ = json.Marshal(tv.do("GET", "/api/v2/workspaces/demo/alerts", nil, 200))
	if !strings.Contains(string(b), `"key":"infra:infra-core-ping|addr-`) || !strings.Contains(string(b), "2026-01-01T00:00:00Z") || strings.Contains(string(b), "timeout") || strings.Contains(string(b), "192.0.2.77") {
		t.Fatalf("screen alerts: %s", b)
	}
	b, _ = json.Marshal(e.login("root").do("GET", "/api/v2/workspaces/demo/alerts", nil, 200))
	if !strings.Contains(string(b), "192.0.2.77") {
		t.Fatalf("root should see the address: %s", b)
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

// Imported V1 incidents carry free text (scope, root cause, event
// messages): a Viewer without identity.values.read gets the addresses in
// it tokenised.
func TestViewerV1IncidentsHideAddresses(t *testing.T) {
	e := setup(t)
	store := `[{"id": 7, "title": "核心 10.9.8.7 掉线", "severity": "critical", "status": "closed",
		"scope": "core 10.9.8.7", "rootCause": "uplink", "startedAt": 1764000000,
		"events": [{"time": 1764000000, "type": "note", "message": "ping 10.9.8.7 timeout"}]}]`
	if _, err := v1import.ImportIncidents(context.Background(), e.store, "demo", "cli", []byte(store), testutil.Clock(0)); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(e.login("viewer").do("GET", "/api/v2/workspaces/demo/v1-incidents", nil, 200))
	if strings.Contains(string(b), "10.9.8.7") || !strings.Contains(string(b), "uplink") {
		t.Fatalf("viewer incidents: %s", b)
	}
	b, _ = json.Marshal(e.login("root").do("GET", "/api/v2/workspaces/demo/v1-incidents", nil, 200))
	if !strings.Contains(string(b), "10.9.8.7") {
		t.Fatalf("root should see the address: %s", b)
	}
}
