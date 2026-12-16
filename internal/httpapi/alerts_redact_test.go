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
	b, _ = json.Marshal(e.login("root").do("GET", "/api/v2/workspaces/demo/alerts", nil, 200))
	if !strings.Contains(string(b), "192.0.2.77") {
		t.Fatalf("root should see the address: %s", b)
	}
}
