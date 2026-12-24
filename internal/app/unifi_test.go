package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// fakeUniFi is a UniFi OS console with one site and the given APs
// (name=address); lastSeen is what it says about all of them.
type fakeUniFi struct {
	aps      atomic.Value // []string: name=address, with " off" one that is offline
	lastSeen atomic.Int64
	channel  atomic.Int64 // of the 2.4 GHz radio of all of them, 0: not said
	away     atomic.Bool  // it restarts: its web server answers, nothing behind it does
}

func (f *fakeUniFi) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.away.Load() {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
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
			if name == "" {
				continue
			}
			state, seen := 1, f.lastSeen.Load()
			if here, off := strings.CutSuffix(ip, " off"); off {
				ip, state, seen = here, 0, seen-72000
			}
			out = append(out, fmt.Sprintf(`{"type":"uap","mac":"02:00:00:00:00:%02x","ip":%q,"name":%q,"model":"U6LR","adopted":true,"state":%d,"last_seen":%d,"num_sta":3,"uptime":%d,"version":"6.6.55","radio_table_stats":[{"radio":"ng","channel":%d}]}`, i+1, ip, name, state, seen, max(seen-1790000000, 0), f.channel.Load()))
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
	if wl.State != "ready" || wl.Controller.Scrape != "up" || wl.Controller.APsReported != 2 || wl.Targets.Targets[0].Model != "U6LR" || wl.Targets.Targets[0].Clients == nil || *wl.Targets.Targets[0].Clients != 3 || !*wl.Targets.Targets[0].Online {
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

// The controller moves an AP to another channel: a record on the events page,
// and what the recovery card of an outage at that time gives as its reason.
func TestChannelChangeIsRecorded(t *testing.T) {
	f := &fakeUniFi{}
	f.aps.Store([]string{"舞台A-主=10.0.20.11"})
	f.lastSeen.Store(time.Now().Unix())
	f.channel.Store(6)
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	b := newBlankInstall(t, (&pingAnswers{}).ServeHTTP)
	b.apply(func(a *wsconfig.Aggregate) {
		a.Integrations.UniFi = wsconfig.UniFi{Enabled: true, URL: srv.URL, Username: "monitor", Password: json.RawMessage(`{"$secret":{"value":"UNIFI-PASSWORD"}}`)}
	})
	ap := func() (s notify.Signal) {
		for _, x := range b.a.alertSignals(blankWS, time.Now()) {
			if x.Class == notify.ClassAP {
				s = x
			}
		}
		return s
	}
	waitUntil(t, 40*time.Second, "the AP is not watched", func() bool { return ap().Detail[notify.DetailMAC] != "" })
	if got := ap().Happened; len(got) != 0 {
		t.Fatalf("before: %+v", got)
	}
	f.channel.Store(1)
	waitUntil(t, 20*time.Second, "the new channel is not noticed", func() bool { return len(ap().Happened) == 1 })
	if h := ap().Happened[0]; h.Kind != "ap_channel" || h.Text != "2.4G 6 → 1" {
		t.Fatalf("%+v", h)
	}
	now := time.Now()
	list, err := b.a.newPorts(nil).SiteRecords(context.Background(), blankWS, now.Add(-time.Hour), now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range list {
		if r.Kind == "ap_channel" {
			n++
			if r.Subject != "舞台A-主" || r.Text != "2.4" || r.From != "6" || r.To != "1" {
				t.Fatalf("%+v", r)
			}
		}
	}
	if n != 1 {
		t.Fatalf("records: %+v", list)
	}
}

// An AP that is adopted and waits for its switch is listed with the address
// it had once, which another one has now. That one is a new device at once,
// with a Ping and a heartbeat of its own. The first is one when it comes up.
func TestNewAPOnTheAddressOfOneThatIsOff(t *testing.T) {
	f := &fakeUniFi{}
	f.aps.Store([]string{"巅峰之夜2=10.0.20.11 off", "巅峰之夜1=10.0.20.11"})
	f.lastSeen.Store(time.Now().Unix())
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	b := newBlankInstall(t, (&pingAnswers{}).ServeHTTP)
	b.apply(func(a *wsconfig.Aggregate) {
		a.Integrations.UniFi = wsconfig.UniFi{Enabled: true, URL: srv.URL, Username: "monitor", Password: json.RawMessage(`{"$secret":{"value":"UNIFI-PASSWORD"}}`)}
	})
	// What is up, and what is pinged.
	seen := func() string {
		list, err := b.a.alertDevices(context.Background(), blankWS)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range list {
			out = append(out, fmt.Sprintf("%s %s offline=%t", d.Name, d.Address, d.Offline))
		}
		c, _ := b.a.Ping.Config(blankWS)
		for _, x := range c.Targets {
			out = append(out, "ping "+x.Name+" "+x.Address)
		}
		return strings.Join(out, "; ")
	}
	const one = "巅峰之夜1 10.0.20.11 offline=false; ping 巅峰之夜1 10.0.20.11"
	waitUntil(t, 30*time.Second, "the new AP is not reported", func() bool { return seen() == one })
	r, _ := b.a.UniFi.Get(blankWS)
	if !b.a.apAlive(blankWS, "10.0.20.11", time.Unix(f.lastSeen.Load(), 0).Add(-10*time.Second), r.At) {
		t.Fatal("the heartbeat of the new AP does not count")
	}
	list, err := b.a.newPorts(nil).APs(context.Background(), blankWS)
	if err != nil || len(list.APs) != 2 {
		t.Fatalf("%v %+v", err, list.APs)
	}
	for _, x := range list.APs {
		if !x.Online && x.State != "unknown" {
			t.Fatalf("the AP that is off has the Ping of the other: %+v", x)
		}
	}
	// It comes up and is listed with the old address for a moment.
	f.aps.Store([]string{"巅峰之夜2=10.0.20.11", "巅峰之夜1=10.0.20.11"})
	waitUntil(t, 30*time.Second, "not read", func() bool {
		if now := seen(); now != one {
			t.Fatalf("the AP in use is disturbed: %s", now)
		}
		v, _ := b.a.Infra.Get(blankWS, true)
		return v.Snapshot.Wireless.Targets.Excluded["ip_shared_by_macs"] == 1
	})
	f.aps.Store([]string{"巅峰之夜2=10.0.20.12", "巅峰之夜1=10.0.20.11"})
	const both = "巅峰之夜2 10.0.20.12 offline=false; 巅峰之夜1 10.0.20.11 offline=false; ping 巅峰之夜2 10.0.20.12; ping 巅峰之夜1 10.0.20.11"
	waitUntil(t, 30*time.Second, "the second AP is not reported", func() bool { return seen() == both })
}

// While the controller is away, the APs are judged by Ping alone: one that
// answers raises nothing, one that stops is down although nobody hears from
// it. The alert of the controller names its address. APs that were taken away or
// have another address since are not down once it is back.
func TestControllerAwayLeavesTheAPAlerts(t *testing.T) {
	f, prom := &fakeUniFi{}, &pingAnswers{}
	f.aps.Store([]string{"AP-左=10.0.20.11", "AP-右=10.0.20.12"})
	f.lastSeen.Store(time.Now().Unix())
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	b := newBlankInstall(t, prom.ServeHTTP)
	b.apply(func(a *wsconfig.Aggregate) {
		a.Integrations.UniFi = wsconfig.UniFi{Enabled: true, URL: srv.URL, Username: "monitor", Password: json.RawMessage(`{"$secret":{"value":"UNIFI-PASSWORD"}}`)}
	})
	host := strings.TrimPrefix(srv.URL, "https://")
	seen := func() string {
		var out []string
		for _, s := range b.a.alertSignals(blankWS, time.Now()) {
			if s.Class == notify.ClassAP || s.Class == notify.ClassAPController {
				out = append(out, strings.Replace(s.Subject, host, "controller", 1)+" "+string(s.Status))
			}
		}
		slices.Sort(out)
		return strings.Join(out, "; ")
	}
	wait := func(want string) {
		t.Helper()
		got := ""
		defer func() {
			if t.Failed() {
				t.Log(got)
			}
		}()
		waitUntil(t, 40*time.Second, want, func() bool { got = seen(); return got == want })
	}
	wait("AP-右 ok; AP-左 ok; controller ok")
	f.away.Store(true)
	wait("AP-右 ok; AP-左 ok; controller problem")
	prom.down.Store("10.0.20.11")
	wait("AP-右 ok; AP-左 problem; controller problem")
	// Back again, it lists one AP with another address and the other not at
	// all: neither is down.
	prom.down.Store("10.0.20.12")
	f.aps.Store([]string{"AP-左=10.0.20.31"})
	f.lastSeen.Store(time.Now().Unix())
	f.away.Store(false)
	wait("AP-左 ok; controller ok")
	for range 30 {
		if got := seen(); got != "AP-左 ok; controller ok" {
			t.Fatal(got)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
