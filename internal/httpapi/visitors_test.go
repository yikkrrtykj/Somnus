package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
)

// Without a session only the routes marked Open answer, all of them reads.
// A route added later without the mark is refused here by itself.
func TestOnlyOpenReadsAnswerWithoutASession(t *testing.T) {
	e := setup(t)
	replace := strings.NewReplacer("{ws}", "demo", "{id}", "x", "{template}", "x", "{kind}", "x", "{name}", "x")
	open := 0
	for _, r := range e.routes {
		if r.Scope == httpapi.ScopePublic {
			continue
		}
		if r.Open && r.Method != http.MethodGet {
			t.Errorf("%s %s changes something and is open", r.Method, r.Path)
		}
		req, _ := http.NewRequest(r.Method, e.server.URL+replace.Replace(r.Path), strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		resp, err := e.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if refused := resp.StatusCode == http.StatusUnauthorized; refused == r.Open {
			t.Errorf("%s %s without a session: %d, open %v", r.Method, r.Path, resp.StatusCode, r.Open)
		}
		if r.Open {
			open++
		}
	}
	if open == 0 {
		t.Fatal("nothing can be watched without a session")
	}
}

// A visitor sees the Workspaces that run, and nothing of the others.
func TestVisitorSeesRunningWorkspacesOnly(t *testing.T) {
	e := setup(t)
	root, anybody := e.login("root"), &client{env: e}
	ids := func() string {
		raw, _ := json.Marshal(anybody.do("GET", "/api/v2/workspaces", nil, 200))
		return string(raw)
	}
	if got := ids(); !strings.Contains(got, `"demo"`) || !strings.Contains(got, `"other"`) {
		t.Fatalf("workspaces: %s", got)
	}
	root.do("POST", "/api/v2/workspaces/other/lifecycle/transitions", map[string]any{"to": "disabled", "expected_generation": 1}, 200, "X-CSRF-Token", root.csrf)
	if got := ids(); strings.Contains(got, `"other"`) {
		t.Fatalf("a stopped workspace is listed: %s", got)
	}
	anybody.do("GET", "/api/v2/workspaces/other/projections/bigscreen", nil, 404)
	anybody.do("GET", "/api/v2/workspaces/other/live", nil, 404)
}
