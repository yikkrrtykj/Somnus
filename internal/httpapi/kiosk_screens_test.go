package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// A login-free screen link: issued for named screens, listed without its
// token, limited to what those screens draw, read only, and gone at once
// when revoked.
func TestKioskScreenLinks(t *testing.T) {
	e := setup(t)
	op, viewer := e.login("oper"), e.login("viewer")
	const base = "/api/v2/workspaces/demo/"
	issue := func(body map[string]any) map[string]any {
		return data(op.do("POST", base+"kiosk-credentials", body, 201, "X-CSRF-Token", op.csrf))
	}
	open := func(token any) *client {
		c := &client{env: e}
		c.do("POST", "/api/v2/auth/kiosk", map[string]any{"token": token}, 200)
		return c
	}
	for _, bad := range []map[string]any{
		{"ttl_seconds": 3600, "screens": []string{"admin"}},
		{"ttl_seconds": 3600, "name": strings.Repeat("x", 65)},
		{"ttl_seconds": 3600, "name": "a\nb"},
		{"ttl_seconds": 25 * 3600},
	} {
		op.do("POST", base+"kiosk-credentials", bad, 400, "X-CSRF-Token", op.csrf)
	}

	wall := issue(map[string]any{"ttl_seconds": 3600, "name": " 机房 ", "screens": []string{"ping", "infra", "ping"}})
	seats := issue(map[string]any{"ttl_seconds": 3600})
	viewer.do("GET", base+"kiosk-credentials", nil, 403)
	e.login("stranger").do("GET", base+"kiosk-credentials", nil, 404)
	listed := list(op.do("GET", base+"kiosk-credentials", nil, 200))
	raw, _ := json.Marshal(listed)
	if len(listed) != 2 || strings.Contains(string(raw), wall["token"].(string)) {
		t.Fatalf("list: %s", raw)
	}
	first := listed[1].(map[string]any)
	if first["name"] != "机房" || first["last_seen_at"] != nil || !strings.Contains(string(raw), `"screens":["infra","ping"]`) || !strings.Contains(string(raw), `"screens":["tournament"]`) {
		t.Fatalf("list: %s", raw)
	}

	tv, tour := open(wall["token"]), open(seats["token"])
	if s := data(tv.do("GET", "/api/v2/auth/session", nil, 200))["screens"].([]any); len(s) != 2 || s[0] != "infra" {
		t.Fatalf("session screens: %v", s)
	}
	if listed = list(op.do("GET", base+"kiosk-credentials", nil, 200)); listed[1].(map[string]any)["last_seen_at"] == nil {
		t.Fatal("an opened link shows when it was last used")
	}
	// Each reads what its screens draw (503: allowed, no source here).
	tv.do("GET", base+"projections/bigscreen", nil, 200)
	tv.do("GET", base+"alerts", nil, 503)
	tv.do("GET", base+"projections/tournament", nil, 403)
	tour.do("GET", base+"alerts", nil, 403)
	tour.do("GET", base+"ping/history?target=x&start=2026-01-01T00:00:00Z&end=2026-01-01T00:05:00Z", nil, 403)
	// Nothing else, and no write.
	csrf := data(tv.do("POST", "/api/v2/auth/kiosk", map[string]any{"token": wall["token"]}, 200))["csrf_token"].(string)
	for _, path := range []string{"ping", "infra", "snapshot", "devices", "topology", "players", "syslog", "kiosk-credentials", "notifications/deliveries", "ping/history.csv", "config"} {
		tv.do("GET", base+path, nil, 403)
	}
	tv.do("POST", base+"ping/custom", map[string]any{}, 403, "X-CSRF-Token", csrf)
	tv.do("POST", base+"kiosk-credentials", map[string]any{"ttl_seconds": 60}, 403, "X-CSRF-Token", csrf)

	op.do("DELETE", base+"kiosk-credentials/"+wall["id"].(string), nil, 204, "X-CSRF-Token", op.csrf)
	tv.do("GET", base+"projections/bigscreen", nil, 401)
	(&client{env: e}).do("POST", "/api/v2/auth/kiosk", map[string]any{"token": wall["token"]}, 401)
	if listed = list(op.do("GET", base+"kiosk-credentials", nil, 200)); len(listed) != 1 {
		t.Fatalf("a revoked link stays listed: %v", listed)
	}
}
