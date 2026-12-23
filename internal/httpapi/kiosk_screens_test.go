package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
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
	if first["code"] != wall["code"] || listed[0].(map[string]any)["code"] == first["code"] {
		t.Fatalf("the code stays readable: %s", raw)
	}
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

// The short address: the same rights as the credential, open again after a
// restart, useless once revoked, and never given to somebody else later.
func TestScreenCodes(t *testing.T) {
	e := setup(t)
	op := e.login("oper")
	const base = "/api/v2/workspaces/demo/"
	cred := data(op.do("POST", base+"kiosk-credentials", map[string]any{"ttl_seconds": 3600, "screens": []string{"infra"}}, 201, "X-CSRF-Token", op.csrf))
	code := cred["code"].(string)
	if len(code) != 6 {
		t.Fatalf("code %q", code)
	}
	open := func(status int) *client {
		c := &client{env: e}
		c.do("POST", "/api/v2/auth/kiosk", map[string]any{"code": code}, status)
		return c
	}
	tv, again := open(200), open(200)
	p := data(tv.do("GET", "/api/v2/auth/session", nil, 200))
	if p["screen_code"] != code || p["screens"].([]any)[0] != "infra" {
		t.Fatalf("session %v", p)
	}
	tv.do("GET", base+"projections/bigscreen", nil, 200)
	tv.do("GET", base+"projections/tournament", nil, 403)
	// The code is not a session, and a wrong one says only that.
	(&client{env: e, bearer: code}).do("GET", base+"projections/bigscreen", nil, 401)
	for _, bad := range []string{"000000", "12345", "1234567", "12345a", "' OR 1"} {
		(&client{env: e}).do("POST", "/api/v2/auth/kiosk", map[string]any{"code": bad}, 401)
	}
	op.do("DELETE", base+"kiosk-credentials/"+cred["id"].(string), nil, 204, "X-CSRF-Token", op.csrf)
	tv.do("GET", base+"projections/bigscreen", nil, 401)
	again.do("GET", base+"projections/bigscreen", nil, 401)
	open(401)
	// Guessing is stopped, for right codes too, and open screens go on.
	other := data(op.do("POST", base+"kiosk-credentials", map[string]any{"ttl_seconds": 3600}, 201, "X-CSRF-Token", op.csrf))
	screen := &client{env: e}
	screen.do("POST", "/api/v2/auth/kiosk", map[string]any{"code": other["code"]}, 200)
	guess, stopped := &client{env: e}, false
	for i := 0; i < 12 && !stopped; i++ {
		wrong := "999999"
		if other["code"] == wrong {
			wrong = "999998"
		}
		want := 401
		if i >= 9 { // the revoked code above was the first wrong one
			want, stopped = 429, true
		}
		guess.do("POST", "/api/v2/auth/kiosk", map[string]any{"code": wrong}, want)
	}
	guess.do("POST", "/api/v2/auth/kiosk", map[string]any{"code": other["code"]}, 429)
	screen.do("GET", base+"projections/bigscreen", nil, 200)
}

// A crew opens the address at the same moment, all behind one proxy.
func TestScreenCodeOpenedByManyAtOnce(t *testing.T) {
	e := setup(t)
	op := e.login("oper")
	code := data(op.do("POST", "/api/v2/workspaces/demo/kiosk-credentials", map[string]any{"ttl_seconds": 3600}, 201, "X-CSRF-Token", op.csrf))["code"].(string)
	var wg sync.WaitGroup
	var refused atomic.Int32
	for range 60 {
		wg.Go(func() {
			if _, err := e.auth.ExchangeScreenCode(context.Background(), code, "192.0.2.9"); err != nil {
				refused.Add(1)
			}
		})
	}
	wg.Wait()
	if refused.Load() != 0 {
		t.Fatalf("%d of 60 refused", refused.Load())
	}
}
