package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/app"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// A Standalone instance on every address, used from another address of the
// venue LAN over plain HTTP: what that computer gets without signing in,
// and that every protection the loopback-only listener stood in for holds.
func TestStandaloneOnTheVenueLAN(t *testing.T) {
	ip := ""
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() {
			ip = n.IP.String()
			break
		}
	}
	if ip == "" {
		t.Skip("no LAN address on this machine")
	}

	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	testutil.Database(t, cfg.DatabasePath())
	cfg.DeployMode, cfg.ShadowMode, cfg.SyslogListen = "standalone", false, "off"
	cfg.Listen = "0.0.0.0:0"
	// A forged header from the LAN must stay ignored even when a local
	// reverse proxy is configured.
	cfg.TrustedProxyHeader = "X-Forwarded-For"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	bg := context.Background()
	a, err := app.Open(bg, cfg, logging.New(io.Discard, slog.LevelInfo), app.ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	fixture, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "v2", "demo", "workspace.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.LoadFixture(bg, fixture, time.Now()); err != nil {
		t.Fatal(err)
	}
	const password = "correct horse battery"
	if _, err := a.Auth.CreateFirstAdmin(bg, "cli", "admin", password); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(bg)
	addr, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- a.Serve(ctx, func(s string) { addr <- s }) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	_, port, _ := net.SplitHostPort(<-addr)
	base := "http://" + net.JoinHostPort(ip, port)

	type hdr map[string]string
	do := func(method, path string, body any, h hdr) (*http.Response, string) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, base+path, rd)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range h {
			if k == "Host" {
				req.Host = v
				continue
			}
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, string(raw)
	}
	want := func(name string, resp *http.Response, body string, status int) {
		t.Helper()
		if resp.StatusCode != status {
			t.Fatalf("%s: %d, want %d: %s", name, resp.StatusCode, status, body)
		}
	}

	// Without signing in: liveness words, and reading what the pages show
	// (Open). Every other route refuses, and nothing is written.
	public, open := map[string]bool{}, []string{}
	for _, r := range a.API.Routes() {
		if r.Scope == httpapi.ScopePublic {
			public[r.Method+" "+r.Path] = true
			continue
		}
		path := strings.NewReplacer("{ws}", "demo").Replace(r.Path)
		if i := strings.Index(path, "{"); i >= 0 {
			path = path[:i] + "x" + path[strings.Index(path, "}")+1:]
		}
		resp, body := do(r.Method, path, nil, nil)
		if r.Open {
			open = append(open, r.Path)
			if r.Method != http.MethodGet || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				t.Errorf("%s %s is open but answers %d %.200s", r.Method, r.Path, resp.StatusCode, body)
			}
			continue
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d %.200s", r.Method, r.Path, resp.StatusCode, body)
		}
	}
	if len(public) != 3 || !public["GET /healthz"] || !public["GET /readyz"] || !public["POST /api/v2/auth/login"] {
		t.Fatalf("public routes changed; check what the venue LAN sees: %v", public)
	}
	slices.Sort(open)
	const ws = "/api/v2/workspaces"
	if want := []string{ws, ws + "/{ws}/access-points", ws + "/{ws}/alert-history", ws + "/{ws}/alert-mutes", ws + "/{ws}/alerts", ws + "/{ws}/day-reports/{day}", ws + "/{ws}/faults/{id}/report", ws + "/{ws}/infra/wan/history", ws + "/{ws}/live", ws + "/{ws}/metrics/{template}",
		ws + "/{ws}/ping/history", ws + "/{ws}/ping/history.csv", ws + "/{ws}/port-limits", ws + "/{ws}/port-loads", ws + "/{ws}/port-lookup",
		ws + "/{ws}/ports/{port}/history", ws + "/{ws}/projections/bigscreen", ws + "/{ws}/projections/event/trend",
		ws + "/{ws}/projections/tournament/trend", ws + "/{ws}/reports", ws + "/{ws}/reports/{id}", ws + "/{ws}/reports/{id}/word", ws + "/{ws}/seat-replay", ws + "/{ws}/stream", ws + "/{ws}/switches/{device}/ports", ws + "/{ws}/timeline", ws + "/{ws}/topology/nodes/{id}",
		ws + "/{ws}/wireless-devices"}; !slices.Equal(open, want) {
		t.Fatalf("open routes changed; check what anybody on the venue LAN reads:\n%v\nwant\n%v", open, want)
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		resp, body := do("GET", path, nil, nil)
		want(path, resp, body, 200)
		if strings.Contains(body, "demo") || strings.Contains(body, "Synthetic") {
			t.Fatalf("%s names a workspace: %s", path, body)
		}
	}

	// Another site cannot sign this browser in, and a page that rebinds its
	// own domain name to the server is refused by the Host check.
	creds := map[string]string{"username": "admin", "password": password}
	resp, body := do("POST", "/api/v2/auth/login", creds, hdr{"Origin": "http://evil.example"})
	want("cross-origin login", resp, body, 403)
	resp, body = do("GET", "/healthz", nil, hdr{"Host": "evil.example:" + port})
	want("rebound host", resp, body, 400)

	// The browser signs in from the LAN; the cookie must work over http.
	resp, body = do("POST", "/api/v2/auth/login", creds, hdr{"Origin": base, "X-Forwarded-For": "10.9.9.9"})
	want("login", resp, body, 200)
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie: %+v", cookies)
	}
	var login struct {
		Data struct {
			CSRF string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &login); err != nil {
		t.Fatal(err)
	}
	cookie := httpapi.SessionCookie + "=" + cookies[0].Value
	resp, body = do("GET", "/api/v2/workspaces", nil, hdr{"Cookie": cookie})
	want("signed-in read", resp, body, 200)
	entries, err := a.Auth.AuditEntries(bg, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	client := ""
	for _, e := range entries {
		if e.Action == "session.login" {
			raw, _ := json.Marshal(e.Detail)
			client = string(raw)
		}
	}
	if !strings.Contains(client, ip) || strings.Contains(client, "10.9.9.9") {
		t.Fatalf("login counted for %s, want %s", client, ip)
	}

	// Writes need the CSRF token and this origin.
	const write = "/api/v2/me/preferences"
	zh := map[string]string{"language": "zh-CN"}
	resp, body = do("PUT", write, zh, hdr{"Cookie": cookie, "Origin": base})
	want("write without CSRF token", resp, body, 403)
	resp, body = do("PUT", write, zh, hdr{"Cookie": cookie, "X-CSRF-Token": login.Data.CSRF, "Origin": "http://" + ip + ":8000"})
	want("write from another port of the same server", resp, body, 403)
	resp, body = do("PUT", write, zh, hdr{"Cookie": cookie, "X-CSRF-Token": login.Data.CSRF, "Origin": base})
	want("write", resp, body, 200)

	// A big screen elsewhere just opens; the configuration does not.
	resp, body = do("GET", "/api/v2/workspaces/demo/projections/bigscreen", nil, nil)
	want("big screen", resp, body, 200)
	resp, body = do("GET", "/api/v2/workspaces/demo/config", nil, nil)
	want("configuration without a session", resp, body, 401)
}
