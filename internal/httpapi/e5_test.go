package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// TestE5ExternalLinks: the UniFi controller is a read-only external link;
// a Viewer reads only its http(s) URL (never user info or credentials).
// The Grafana link is retired: an older body that still names it is
// accepted and the field is dropped.
func TestE5ExternalLinks(t *testing.T) {
	e := setup(t)
	op, viewer := e.login("oper"), e.login("viewer")
	csrf := []string{"X-CSRF-Token", op.csrf}
	base := "/api/v2/workspaces/demo/config"
	links := data(viewer.do("GET", "/api/v2/workspaces/demo/external-links", nil, 200))
	if _, ok := links["grafana"]; ok || links["unifi"] != nil {
		t.Fatalf("links before configuration: %v", links)
	}
	cur := data(op.do("GET", base, nil, 200))
	rev0 := int(cur["revision"].(map[string]any)["revision"].(float64))
	cfg := cur["config"].(map[string]any)
	integ := cfg["integrations"].(map[string]any)

	integ["grafana"] = map[string]any{"enabled": true, "url": "https://grafana.example/d/abc", "username": "admin"}
	integ["unpoller"] = map[string]any{"enabled": true, "url": "https://unifi.example:8443", "username": "ro",
		"password": map[string]any{"$secret": map[string]any{"value": "UNIFI-SECRET"}}}
	d := data(op.do("POST", base+"/drafts", map[string]any{"expected_version": 0, "body": cfg}, 201, csrf...))
	id := d["id"].(string)
	draw, _ := json.Marshal(d)
	if strings.Contains(string(draw), "grafana") {
		t.Fatalf("retired grafana link kept in the draft: %s", draw)
	}
	pf := data(op.do("POST", base+"/drafts/"+id+"/preflight", nil, 200, csrf...))
	if pf["ok"] != true {
		t.Fatalf("preflight: %v", pf)
	}
	op.do("POST", base+"/apply", map[string]any{"draft_id": id, "preflight_id": pf["id"], "expected_revision": rev0, "request_key": "e5-links-apply-1"}, 202, csrf...)
	e.exec.RunDue(context.Background())
	e.exec.RunDue(context.Background())
	links = data(viewer.do("GET", "/api/v2/workspaces/demo/external-links", nil, 200))
	lraw, _ := json.Marshal(links)
	if _, ok := links["grafana"]; ok || links["unifi"] != "https://unifi.example:8443" || strings.Contains(string(lraw), "SECRET") || strings.Contains(string(lraw), "ro@") {
		t.Fatalf("links: %s", lraw)
	}
}
