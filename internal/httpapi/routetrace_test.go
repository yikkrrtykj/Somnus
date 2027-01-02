package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/somnus/internal/httpapi"
	"github.com/yikkrrtykj/somnus/internal/routetrace"
)

// The route to a target: who may load the network may trace, and only to a
// target of the Workspace itself.
func TestRouteTrace(t *testing.T) {
	way := "1 10.0.0.1 1 hop\n2 198.51.100.1 3 hop\n3 203.0.113.5 18 target\n"
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, way) }))
	defer probe.Close()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	svc := routetrace.New(strings.TrimPrefix(probe.URL, "http://"), routetrace.NewBook(""))
	svc.Now = func() time.Time { return now }
	svc.Targets = func(ws string) []routetrace.Target {
		if ws != "demo" {
			return []routetrace.Target{}
		}
		return []routetrace.Target{{Key: "infra-srv-ping|203.0.113.5", Name: "Game", Group: "server", Address: "203.0.113.5"}}
	}
	svc.Lines = func(context.Context, string) ([]routetrace.Line, error) {
		return []routetrace.Line{{Name: "Telecom", Gateway: "198.51.100.1", Address: "198.51.100.2"}}, nil
	}
	e := setupWith(t, func(d *httpapi.Deps) { d.Routes = svc })
	root, op, viewer := e.login("root"), e.login("oper"), e.login("viewer")
	csrf := func(c *client) []string { return []string{"X-CSRF-Token", c.csrf} }
	const base = "/api/workspaces/demo/diagnostics/route"
	ask := map[string]any{"target": "infra-srv-ping|203.0.113.5"}
	reason := func(body map[string]any) any { return body["error"].(map[string]any)["reason"] }

	(&client{env: e}).do("GET", base, nil, 401)
	viewer.do("GET", base, nil, 403)
	viewer.do("POST", base, ask, 403, csrf(viewer)...)
	op.do("POST", base, ask, 403) // no CSRF token
	if r := reason(op.do("POST", base, map[string]any{"target": "203.0.113.99"}, 404, csrf(op)...)); r != routetrace.ErrTargetUnknown {
		t.Fatal(r)
	}
	if r := reason(root.do("POST", "/api/workspaces/other/diagnostics/route", ask, 404, csrf(root)...)); r != routetrace.ErrTargetUnknown {
		t.Fatal(r)
	}
	run := data(op.do("POST", base, ask, 200, csrf(op)...))
	if run["line_state"] != "seen" || run["line"].(map[string]any)["name"] != "Telecom" || len(run["hops"].([]any)) != 3 {
		t.Fatalf("%v", run)
	}
	if r := reason(op.do("POST", base, ask, 429, csrf(op)...)); r != routetrace.ErrTooSoon {
		t.Fatal(r)
	}
	if st := data(op.do("GET", base, nil, 200)); len(st["targets"].([]any)) != 1 || st["target"] != nil || st["busy"] != false || st["lines"] != 1.0 {
		t.Fatalf("%v", st)
	}
	if r := reason(op.do("PUT", base+"/normal", map[string]any{"target": ask["target"], "run": "nope"}, 404, csrf(op)...)); r != routetrace.ErrRunUnknown {
		t.Fatal(r)
	}
	op.do("PUT", base+"/normal", map[string]any{"target": ask["target"], "run": run["id"]}, 200, csrf(op)...)
	now = now.Add(time.Minute)
	way = "1 10.0.0.1 1 hop\n2 198.51.100.1 3 hop\n3 198.51.100.77 30 hop\n4 203.0.113.5 46 target\n"
	op.do("POST", base, ask, 200, csrf(op)...)
	target := data(op.do("GET", base+"?target=infra-srv-ping%7C203.0.113.5", nil, 200))["target"].(map[string]any)
	runs := target["runs"].([]any)
	diff := runs[0].(map[string]any)["diff"].(map[string]any)
	if target["normals"].([]any)[0].(map[string]any)["id"] != run["id"] || target["auto"] != false || target["stale"] != false || runs[0].(map[string]any)["against"] != run["id"] || len(runs) != 2 || diff["first"] != 3.0 || diff["slower"] != true {
		t.Fatalf("%v", target)
	}
	// Taken back, the server finds the normal way itself.
	if v := data(op.do("PUT", base+"/normal", map[string]any{"target": ask["target"], "run": ""}, 200, csrf(op)...)); len(v["normals"].([]any)) != 0 || v["auto"] != true {
		t.Fatalf("%v", v)
	}
	probe.Close()
	now = now.Add(time.Minute)
	if r := reason(op.do("POST", base, ask, 503, csrf(op)...)); r != routetrace.ErrProbe {
		t.Fatal(r)
	}
	seen := map[string]bool{}
	for _, a := range list(root.do("GET", "/api/system/audit?limit=200", nil, 200)) {
		m := a.(map[string]any)
		seen[m["action"].(string)+" "+m["result"].(string)] = true
	}
	for _, want := range []string{"diagnostics.route.trace success", "diagnostics.route.trace failure", "diagnostics.route.normal success"} {
		if !seen[want] {
			t.Errorf("audit lacks %s", want)
		}
	}
}

func TestRouteTraceWithoutProbe(t *testing.T) {
	e := setup(t)
	e.login("oper").do("GET", "/api/workspaces/demo/diagnostics/route", nil, 503)
}
