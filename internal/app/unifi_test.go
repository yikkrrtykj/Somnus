package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// fakeUniFi is a UniFi OS console with one site and the given APs
// (name=address); lastSeen is what it says about all of them.
type fakeUniFi struct {
	aps      atomic.Value // []string
	lastSeen atomic.Int64
}

func (f *fakeUniFi) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/auth/login":
		var in struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Username != "monitor" || in.Password != "UNIFI-PASSWORD" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	case "/proxy/network/api/self/sites":
		_, _ = w.Write([]byte(`{"data":[{"name":"default","desc":"Default"}]}`))
	case "/proxy/network/api/s/default/stat/device":
		var out []string
		for i, ap := range f.aps.Load().([]string) {
			name, ip, _ := strings.Cut(ap, "=")
			out = append(out, fmt.Sprintf(`{"type":"uap","mac":"02:00:00:00:00:%02x","ip":%q,"name":%q,"adopted":true,"state":1,"last_seen":%d,"num_sta":3}`, i+1, ip, name, f.lastSeen.Load()))
		}
		_, _ = w.Write([]byte(`{"data":[` + strings.Join(out, ",") + `]}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// From an empty configuration, the wireless page alone: address, account and
// the switch. The APs are pinged and shown without an address range, follow
// the controller, and leave when it is switched off.
func TestUniFiFilledInOnThePageAlone(t *testing.T) {
	f := &fakeUniFi{}
	f.aps.Store([]string{"AP-左=10.0.20.11", "AP-右=10.0.20.12"})
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	b := newBlankInstall(t, (&pingAnswers{}).ServeHTTP)
	b.apply(func(a *wsconfig.Aggregate) {
		a.Integrations.UniFi = wsconfig.UniFi{Enabled: true, URL: srv.URL, Username: "monitor", Password: json.RawMessage(`{"$secret":{"value":"UNIFI-PASSWORD"}}`)}
	})
	published := func() string {
		var all strings.Builder
		files, _ := filepath.Glob(filepath.Join(b.dir, "targets", "ap", "*.json"))
		for _, p := range files {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			all.Write(raw)
		}
		return all.String()
	}
	pinged := func() string {
		c, _ := b.a.Ping.Config(blankWS)
		var out []string
		for _, x := range c.Targets {
			out = append(out, fmt.Sprintf("%s %s=%s auto=%t", x.Job, x.Name, x.Address, x.Auto))
		}
		return strings.Join(out, "; ")
	}
	waitUntil(t, 30*time.Second, "the APs are not pinged", func() bool {
		return strings.Contains(published(), "10.0.20.11") && strings.Contains(published(), "10.0.20.12") &&
			pinged() == "infra-ap-ping AP-左=10.0.20.11 auto=true; infra-ap-ping AP-右=10.0.20.12 auto=true"
	})
	v, _ := b.a.Infra.Get(blankWS, true)
	wl := v.Snapshot.Wireless
	if wl.State != "ready" || wl.Controller.Scrape != "up" || wl.Controller.APsReported != 2 || wl.Targets.Targets[0].Clients == nil || *wl.Targets.Targets[0].Clients != 3 || !*wl.Targets.Targets[0].Online {
		t.Fatalf("wireless %+v", wl)
	}
	if strings.Contains(string(v.Body), "UNIFI-PASSWORD") {
		t.Fatal("the password is in the snapshot")
	}
	// A new address of an AP is taken over.
	f.aps.Store([]string{"AP-左=10.0.20.31", "AP-右=10.0.20.12"})
	waitUntil(t, 40*time.Second, "a changed AP address is not taken over", func() bool {
		return strings.Contains(pinged(), "AP-左=10.0.20.31") && !strings.Contains(published(), "10.0.20.11")
	})
	b.apply(func(a *wsconfig.Aggregate) { a.Integrations.UniFi.Enabled = false })
	waitUntil(t, 30*time.Second, "the APs are pinged after it was switched off", func() bool {
		return pinged() == "" && !strings.Contains(published(), "10.0.20.")
	})
}

func TestUniFiTestLogin(t *testing.T) {
	f := &fakeUniFi{}
	f.aps.Store([]string{"AP=10.0.20.11"})
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	b := newBlankInstall(t, nil)
	ctx := context.Background()
	u := wsconfig.UniFi{URL: srv.URL, Username: "monitor"}
	if r, err := b.a.testUniFi(ctx, blankWS, u, "UNIFI-PASSWORD"); err != nil || r.Error != "" || r.APs != 1 || len(r.Sites) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if r, _ := b.a.testUniFi(ctx, blankWS, u, "wrong"); r.Error != "login_failed" {
		t.Fatalf("wrong password: %+v", r)
	}
	if r, _ := b.a.testUniFi(ctx, blankWS, u, ""); r.Error != "password_needed" {
		t.Fatalf("no password anywhere: %+v", r)
	}
	b.apply(func(a *wsconfig.Aggregate) {
		a.Integrations.UniFi = wsconfig.UniFi{URL: srv.URL, Username: "monitor", Password: json.RawMessage(`{"$secret":{"value":"UNIFI-PASSWORD"}}`)}
	})
	if r, err := b.a.testUniFi(ctx, blankWS, u, ""); err != nil || r.Error != "" {
		t.Fatalf("saved password: %+v %v", r, err)
	}
	// The saved password never goes to an address it was not saved for.
	other := u
	other.URL = "https://10.0.0.9:8443"
	if r, _ := b.a.testUniFi(ctx, blankWS, other, ""); r.Error != "password_needed" {
		t.Fatalf("saved password sent elsewhere: %+v", r)
	}
}

// V1: an AP that stops answering Ping is not down while the controller still
// hears from it (its address may just have changed).
func TestAPHeartbeatStandsAgainstPing(t *testing.T) {
	f := &fakeUniFi{}
	f.aps.Store([]string{"AP=10.0.20.11"})
	f.lastSeen.Store(time.Now().Unix())
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	b := newBlankInstall(t, nil)
	b.apply(func(a *wsconfig.Aggregate) {
		a.Integrations.UniFi = wsconfig.UniFi{Enabled: true, URL: srv.URL, Username: "monitor", Password: json.RawMessage(`{"$secret":{"value":"UNIFI-PASSWORD"}}`)}
	})
	var at time.Time
	waitUntil(t, 20*time.Second, "controller not read", func() bool {
		r, ok := b.a.UniFi.Get(blankWS)
		at = r.At
		return ok && len(r.APs) == 1
	})
	lost := time.Unix(f.lastSeen.Load(), 0).Add(-10 * time.Second)
	if !b.a.apAlive(blankWS, "10.0.20.11", lost, at) || b.a.apAlive(blankWS, "10.0.20.99", lost, at) || b.a.apAlive(blankWS, "10.0.20.11", lost, at.Add(time.Minute)) {
		t.Fatal("heartbeat")
	}
	// The last word of an AP that lost its power came before the outage.
	if b.a.apAlive(blankWS, "10.0.20.11", lost.Add(9*time.Second), at) {
		t.Fatal("an old heartbeat holds the alert back")
	}
}
