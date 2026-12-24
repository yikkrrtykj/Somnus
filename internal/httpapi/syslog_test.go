package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
)

type syslogFake struct{ *syslog.Store }

func (f syslogFake) Status() syslog.Status {
	return syslog.Status{Receiver: syslog.ReceiverStats{Listening: "0.0.0.0:514", UnknownSources: []string{"198.51.100.9"}}}
}

// Switch logs: newest first, filtered, and a Viewer without identity rights
// sees neither the source address nor the MAC in the text, and cannot
// filter by source or search the text.
func TestSyslogMessagesFiltersAndRedacts(t *testing.T) {
	e := setupWith(t, func(d *httpapi.Deps) { d.Syslog = syslogFake{syslog.NewStore(d.Store, time.Hour, 1000)} })
	err := e.store.Write(context.Background(), func(tx *sql.Tx) error {
		for _, r := range []struct {
			src, text string
			sev       int
		}{
			{"192.0.2.31", "%SW_MATM-4-MACFLAP_NOTIF: Host 00aa.bbcc.ddee in vlan 10 is flapping between port Gi1/0/1 and port Gi1/0/2", 4},
			{"192.0.2.32", "%LINK-3-UPDOWN: Interface GigabitEthernet1/0/3, changed state to up", 3},
			{"192.0.2.31", "%SYS-6-LOGGINGHOST_STARTSTOP: Logging to host started", 6},
		} {
			if _, err := tx.Exec(`INSERT INTO syslog_messages (workspace_id, received_at, source, severity, text) VALUES ('demo','2026-12-18T12:00:00Z',?,?,?)`,
				r.src, r.sev, r.text); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	root := e.login("root")
	msgs := func(v any) []any {
		return v.(map[string]any)["data"].(map[string]any)["messages"].([]any)
	}
	all := msgs(root.do("GET", "/api/v2/workspaces/demo/syslog", nil, 200))
	if len(all) != 3 || all[0].(map[string]any)["severity"].(float64) != 6 {
		t.Fatalf("all = %v", all)
	}
	if got := msgs(root.do("GET", "/api/v2/workspaces/demo/syslog?source=192.0.2.31&severity=4", nil, 200)); len(got) != 1 ||
		!strings.Contains(got[0].(map[string]any)["text"].(string), "MACFLAP") {
		t.Fatalf("filtered = %v", got)
	}
	if got := msgs(root.do("GET", "/api/v2/workspaces/demo/syslog?q=updown&limit=5", nil, 200)); len(got) != 1 {
		t.Fatalf("text search = %v", got)
	}
	root.do("GET", "/api/v2/workspaces/demo/syslog?severity=9", nil, 400)
	root.do("GET", "/api/v2/workspaces/demo/syslog?source=sw1", nil, 400)
	root.do("GET", "/api/v2/workspaces/demo/syslog?limit=0", nil, 400)

	viewer := e.login("viewer")
	b, _ := json.Marshal(viewer.do("GET", "/api/v2/workspaces/demo/syslog", nil, 200))
	for _, leak := range []string{"00aa.bbcc.ddee", "00aabbccddee"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("viewer sees %s: %s", leak, b)
		}
	}
	if !strings.Contains(string(b), "flapping between port") || !strings.Contains(string(b), "192.0.2.31") {
		t.Fatalf("redaction dropped the message: %s", b)
	}
	viewer.do("GET", "/api/v2/workspaces/demo/syslog?source=192.0.2.31", nil, 403)
	viewer.do("GET", "/api/v2/workspaces/demo/syslog?q=0011.2233", nil, 403)
	viewer.do("GET", "/api/v2/workspaces/other/syslog", nil, 404)
}

func TestSyslogMessagesUnavailableWithoutRuntime(t *testing.T) {
	e := setup(t)
	e.login("root").do("GET", "/api/v2/workspaces/demo/syslog", nil, 503)
}
