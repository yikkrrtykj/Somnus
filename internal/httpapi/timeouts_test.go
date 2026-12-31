package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/dhcp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/unifi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// slowSite takes a while for every report; asked tells when one began.
type slowSite struct {
	oneFault
	takes time.Duration
	asked chan struct{}
}

func (s *slowSite) wait(ctx context.Context) error {
	select {
	case s.asked <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(s.takes):
		return nil
	}
}

func (s *slowSite) Day(ctx context.Context, ws, day string) (incident.Saved, incident.Body, error) {
	if err := s.wait(ctx); err != nil {
		return incident.Saved{}, incident.Body{}, err
	}
	return s.oneFault.Day(ctx, ws, day)
}

func (s *slowSite) Package(ctx context.Context, ws string, from, to time.Time) ([]byte, error) {
	if err := s.wait(ctx); err != nil {
		return nil, err
	}
	return s.oneFault.Package(ctx, ws, from, to)
}

func (s *slowSite) Saved(ctx context.Context, ws string) ([]incident.Saved, error) {
	if err := s.wait(ctx); err != nil {
		return nil, err
	}
	return s.oneFault.Saved(ctx, ws)
}

// serveSlow serves site with the limits of the program in small: every
// request ends after 100 ms, and the server sends nothing after 300 ms.
func serveSlow(t *testing.T, site *slowSite) (*httpapi.Server, *client) {
	t.Helper()
	var deps httpapi.Deps
	e := setupWith(t, func(d *httpapi.Deps) {
		d.Incidents = site
		deps = *d
	})
	oper := e.login("oper")
	deps.RequestTimeout = 100 * time.Millisecond
	api := httpapi.New(deps)
	srv := httptest.NewUnstartedServer(api.Handler())
	srv.Config.WriteTimeout = 300 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	slow := *e
	slow.server = srv
	oper.env = &slow
	return api, oper
}

// A report and an evidence package may take longer than the other requests,
// and their answer still arrives.
func TestReportsMayTakeLonger(t *testing.T) {
	_, oper := serveSlow(t, &slowSite{takes: 500 * time.Millisecond, asked: make(chan struct{}, 1)})
	const ws = "/api/v2/workspaces/demo"
	now := time.Now().UTC()
	oper.do("GET", ws+"/day-reports/2026-12-26", nil, 200)
	req, _ := http.NewRequest("GET", oper.env.server.URL+ws+"/timeline/package?start="+now.Add(-time.Hour).Format(time.RFC3339)+"&end="+now.Format(time.RFC3339), nil)
	req.AddCookie(oper.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if raw, err := io.ReadAll(resp.Body); err != nil || resp.StatusCode != 200 || string(raw) != "PK" {
		t.Errorf("%d %q %v", resp.StatusCode, raw, err)
	}
	oper.do("GET", ws+"/reports", nil, http.StatusServiceUnavailable)
}

// A stopping server does not wait for a report.
func TestStopEndsAReport(t *testing.T) {
	site := &slowSite{takes: time.Minute, asked: make(chan struct{}, 1)}
	api, oper := serveSlow(t, site)
	go func() {
		<-site.asked
		api.Stop()
	}()
	began := time.Now()
	oper.do("GET", "/api/v2/workspaces/demo/day-reports/2026-12-26", nil, http.StatusServiceUnavailable)
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("ended after %s", took)
	}
}

// What logs in to another device waits for as long as that may take, and the
// login itself has that long too.
func TestDeviceReadsOutlastTheDevice(t *testing.T) {
	const total = 90 * time.Second
	left := make(chan time.Duration, 1)
	var routes []httpapi.Route
	e := setupWith(t, func(d *httpapi.Deps) {
		d.DHCP = &dhcp.Service{Total: total}
		d.TestUniFi = func(ctx context.Context, _ string, _ wsconfig.UniFi, _ string) (httpapi.UniFiTest, error) {
			end, _ := ctx.Deadline()
			left <- time.Until(end)
			return httpapi.UniFiTest{}, nil
		}
		routes = httpapi.New(*d).Routes()
	})
	n := 0
	for _, r := range routes {
		if strings.Contains(r.Path, "/diagnostics/dhcp") {
			if n++; r.Timeout <= total {
				t.Errorf("%s %s ends after %s", r.Method, r.Path, r.Timeout)
			}
		}
	}
	if n != 5 {
		t.Errorf("%d routes read the DHCP server", n)
	}
	oper := e.login("oper")
	oper.do("POST", "/api/v2/workspaces/demo/unifi/test", map[string]string{"url": "https://192.0.2.9", "username": "ro", "password": "x"}, 200, "X-CSRF-Token", oper.csrf)
	if d := <-left; d < unifi.ReadTimeout {
		t.Errorf("a login has %s", d)
	}
}
