package unifi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// controller is a fake UniFi controller: os serves the paths of a UniFi OS
// console, otherwise those of a controller installed on a server.
type controller struct {
	os      bool
	logins  atomic.Int32
	expired atomic.Bool
	status  atomic.Int32 // answers logins with this status when set
	writes  atomic.Int32
	noSta   atomic.Bool
}

func (c *controller) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	login, api := "/api/login", "/api"
	if c.os {
		login, api = "/api/auth/login", "/proxy/network/api"
	}
	if r.URL.Path == login {
		c.logins.Add(1)
		if s := c.status.Load(); s != 0 {
			w.WriteHeader(int(s))
			return
		}
		var in struct{ Username, Password string }
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Username != "ro" || in.Password != "right" {
			w.WriteHeader(map[bool]int{true: 401, false: 400}[c.os])
			_, _ = w.Write([]byte(`{"meta":{"rc":"error","msg":"api.err.Invalid"}}`))
			return
		}
		c.expired.Store(false)
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "s1", Path: "/"})
		_, _ = w.Write([]byte(`{"meta":{"rc":"ok"},"data":[]}`))
		return
	}
	if r.Method != http.MethodGet && !strings.HasSuffix(r.URL.Path, "/login") {
		c.writes.Add(1)
	}
	if ck, err := r.Cookie("session"); err != nil || ck.Value != "s1" || c.expired.Load() {
		w.WriteHeader(401)
		return
	}
	switch r.URL.Path {
	case api + "/self/sites":
		_, _ = w.Write([]byte(`{"data":[{"name":"default","desc":"场馆 A"},{"name":"x1y2","desc":"Office"}]}`))
	case api + "/s/default/stat/device":
		_, _ = w.Write([]byte(`{"data":[
			{"type":"uap","mac":"02:00:00:00:00:01","ip":"10.0.20.11","name":"AP-舞台左","model":"U7PRO","adopted":true,"state":1,"last_seen":1798000000,"num_sta":12},
			{"type":"uap","mac":"02:00:00:00:00:02","ip":"10.0.20.12","name":"","adopted":true,"state":0,"last_seen":1798000000000},
			{"type":"uap","mac":"02:00:00:00:00:03","ip":"10.0.20.13","name":"neighbour","adopted":false,"state":2},
			{"type":"usw","mac":"02:00:00:00:00:04","ip":"10.0.20.14","name":"switch","adopted":true,"state":1}]}`))
	case api + "/s/default/stat/sta":
		if c.noSta.Load() {
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"mac":"02:00:00:00:02:02","ip":"10.20.0.12","hostname":"Pixel-8","ap_mac":"02:00:00:00:00:01","essid":"Players","signal":-61,"is_wired":false},
			{"mac":"02:00:00:00:02:03","ip":"10.20.0.13","hostname":"iPhone","name":"裁判手机","ap_mac":"02:00:00:00:00:02","essid":"Players"},
			{"mac":"02:00:00:00:02:04","ip":"10.10.1.4","hostname":"pc","is_wired":true}]}`))
	case api + "/s/x1y2/stat/sta":
		_, _ = w.Write([]byte(`{"data":[]}`))
	case api + "/s/x1y2/stat/device":
		_, _ = w.Write([]byte(`{"data":[{"type":"uap","mac":"02:00:00:00:00:05","ip":"10.0.20.15","name":"AP-office","adopted":true,"state":1}]}`))
	default:
		w.WriteHeader(404)
	}
}

func start(t *testing.T, c *controller) (*httptest.Server, Settings) {
	t.Helper()
	srv := httptest.NewTLSServer(c)
	t.Cleanup(srv.Close)
	return srv, Settings{URL: srv.URL, Username: "ro", Password: "right"}
}

func TestReadsBothKindsOfController(t *testing.T) {
	for _, os := range []bool{true, false} {
		c := &controller{os: os}
		_, set := start(t, c)
		cl := New(set)
		aps, sites, err := cl.Read(context.Background())
		if err != nil || len(aps) != 3 || strings.Join(sites, ",") != "Office,场馆 A" {
			t.Fatalf("os=%v: %+v %v %v", os, aps, sites, err)
		}
		a, b := aps[0], aps[1]
		if a.Name != "AP-舞台左" || a.IP != "10.0.20.11" || !a.Online || a.Clients != 12 || a.Site != "场馆 A" || a.Model != "U7PRO" || a.LastSeen.Unix() != 1798000000 {
			t.Fatalf("ap %+v", a)
		}
		if b.Name != b.MAC || b.Online || b.LastSeen.Unix() != 1798000000 {
			t.Fatalf("unnamed offline ap %+v", b)
		}
		// Who is on the WiFi and on which AP; not what is on a cable.
		st, ok := cl.Stations()
		if !ok || len(st) != 2 || st[0] != (Station{MAC: "02:00:00:00:02:02", IP: "10.20.0.12", Name: "Pixel-8", AP: "AP-舞台左", SSID: "Players", Signal: -61}) || st[1].Name != "裁判手机" {
			t.Fatalf("stations %v %+v", ok, st)
		}
		// The APs do not need that list.
		c.noSta.Store(true)
		if _, _, err := cl.Read(context.Background()); err != nil {
			t.Fatal(err)
		}
		if st, ok := cl.Stations(); !ok || len(st) != 2 {
			t.Fatal("the long list is read again within seconds")
		}
		cl.stationsAt = time.Time{}
		if aps, _, err := cl.Read(context.Background()); err != nil || len(aps) != 3 {
			t.Fatalf("without stations: %d %v", len(aps), err)
		}
		if _, ok := cl.Stations(); ok {
			t.Fatal("a refused list reads as nobody connected")
		}
		// The session is kept, and opened again once when it ended.
		if _, _, err := cl.Read(context.Background()); err != nil || c.logins.Load() != 1 {
			t.Fatalf("logins %d %v", c.logins.Load(), err)
		}
		c.expired.Store(true)
		if _, _, err := cl.Read(context.Background()); err != nil || c.logins.Load() != 2 {
			t.Fatalf("after expiry: logins %d %v", c.logins.Load(), err)
		}
		if c.writes.Load() != 0 {
			t.Fatal("something was written to the controller")
		}
	}
}

func TestSitesByTheNamePeopleSee(t *testing.T) {
	_, set := start(t, &controller{os: true})
	set.Sites = []string{"office"}
	if aps, _, err := New(set).Read(context.Background()); err != nil || len(aps) != 1 || aps[0].Name != "AP-office" {
		t.Fatalf("%+v %v", aps, err)
	}
	set.Sites = []string{"default", "nowhere"}
	if _, sites, err := New(set).Read(context.Background()); CodeOf(err) != ErrSite || len(sites) != 2 {
		t.Fatalf("unknown site: %v %v", sites, err)
	}
}

func TestErrorsSayWhatToDo(t *testing.T) {
	read := func(s Settings) string {
		_, _, err := New(s).Read(context.Background())
		if err != nil && strings.Contains(err.Error(), "wrong") {
			t.Fatalf("the error carries the password: %v", err)
		}
		return CodeOf(err)
	}
	for _, os := range []bool{true, false} {
		c := &controller{os: os}
		_, set := start(t, c)
		bad := set
		bad.Password = "wrong"
		if got := read(bad); got != ErrLogin {
			t.Fatalf("os=%v wrong password: %s", os, got)
		}
		strict := set
		strict.VerifyTLS = true
		if got := read(strict); got != ErrTLS {
			t.Fatalf("self-signed certificate: %s", got)
		}
		for status, want := range map[int32]string{429: ErrRateLimited, 499: ErrTwoFactor} {
			c.status.Store(status)
			if got := read(set); got != want {
				t.Fatalf("os=%v status %d: %s", os, status, got)
			}
		}
	}
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if got := read(Settings{URL: other.URL, Username: "ro", Password: "x"}); got != ErrNotUniFi {
		t.Fatalf("another web server: %s", got)
	}
	// The account never follows a redirect to another place.
	var asked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer target.Close()
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer redirect.Close()
	if got := read(Settings{URL: redirect.URL, Username: "ro", Password: "x"}); got != ErrRedirect || asked.Load() != 0 {
		t.Fatalf("redirect: %s, followed %d times", got, asked.Load())
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if got := read(Settings{URL: gone.URL, Username: "ro", Password: "x"}); got != ErrConnect {
		t.Fatalf("nobody there: %s", got)
	}
}

func TestValidURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://10.0.0.5:8443": true, "https://unifi.example/": true, "http://10.0.0.5:8080": true,
		"10.0.0.5:8443": false, "https://": false, "https://a:b@10.0.0.5": false, "https://10.0.0.5/manage?x=1": false, "ftp://10.0.0.5": false,
	} {
		if ValidURL(raw) != want {
			t.Errorf("ValidURL(%q) = %v", raw, !want)
		}
	}
}

// A refused login is not repeated at the polling pace: that would lock the
// account. New settings are tried at once.
func TestPollerKeepsTheLastListAndDoesNotHammerTheLogin(t *testing.T) {
	c := &controller{os: true}
	_, set := start(t, c)
	p := NewPoller()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()
	defer func() { cancel(); <-done }()
	bad := set
	bad.Password = "wrong"
	p.Apply(map[string]Settings{"ev": bad})
	wait := func(what string, ok func(Reading) bool) Reading {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if r, have := p.Get("ev"); have && ok(r) {
				return r
			}
		}
		t.Fatal(what)
		return Reading{}
	}
	wait("no error reported", func(r Reading) bool { return r.Err == ErrLogin })
	n := c.logins.Load()
	time.Sleep(2500 * time.Millisecond)
	if c.logins.Load() != n {
		t.Fatalf("login repeated %d times", c.logins.Load()-n)
	}
	p.Apply(map[string]Settings{"ev": set})
	r := wait("new settings not tried", func(r Reading) bool { return r.Err == "" && len(r.APs) == 3 })
	if r.Controller != Host(set.URL) {
		t.Fatalf("reading %+v", r)
	}
	p.Apply(nil)
	if _, ok := p.Get("ev"); ok {
		t.Fatal("still read after it was removed")
	}
}
