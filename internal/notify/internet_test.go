package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

func TestInternetWatchFindsTheOutage(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC)
	at := t0
	w := &InternetWatch{}
	rounds := func(ok bool, n int) {
		for range n {
			w.observe(ok, at)
			at = at.Add(internetEvery)
		}
	}
	// Never reached anything (filtered): not an outage.
	rounds(false, 100)
	if down, _ := w.hold(); down {
		t.Fatal("a host that never had an answer holds its cards")
	}
	rounds(true, 3)
	// Two lost rounds are a hiccup.
	rounds(false, internetFails-1)
	if down, _ := w.hold(); down {
		t.Fatal("down after a hiccup")
	}
	rounds(true, 1)
	lost := at
	rounds(false, internetFails)
	if down, _ := w.hold(); !down {
		t.Fatal("outage not found")
	}
	rounds(false, 48)
	// A short answer in between does not end it.
	rounds(true, 2)
	rounds(false, 4)
	back := at
	rounds(true, 4)
	if down, o := w.hold(); !down || len(o) != 0 {
		t.Fatal("ended before the line settled")
	}
	rounds(true, 1)
	down, o := w.hold()
	if down || len(o) != 1 || !o[0].From.Equal(lost) || !o[0].To.Equal(back) {
		t.Fatalf("down=%v outage %+v, want %s to %s", down, o, lost, back)
	}
	w.reported(back)
	if _, o := w.hold(); len(o) != 0 {
		t.Fatal("reported twice")
	}
}

// The line is cut for 20 minutes. sw-old was down (and told) before, and
// comes back meanwhile; sw-1 goes down and stays; sw-2 goes down and comes
// back. One card, no flood, and later recoveries are sent as usual.
func TestOneCardAfterAnInternetOutage(t *testing.T) {
	ctx := context.Background()
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-a")
	now := testutil.Clock(1000)
	down := map[string]bool{}
	var online = true
	var cards []Message
	tr := transportFunc(func(c map[string]any) error {
		if !online {
			return &DeliveryError{Code: "dns", Retry: true}
		}
		h := c["card"].(map[string]any)
		cards = append(cards, Message{Subject: h["header"].(map[string]any)["title"].(map[string]any)["content"].(string),
			EventName: h["elements"].([]any)[0].(map[string]any)["content"].(string)})
		return nil
	})
	w := &InternetWatch{}
	ep, err := ParseWebhook("abcdef123456")
	if err != nil {
		t.Fatal(err)
	}
	rules := Rules{Sustain: DefaultSustain, Recover: DefaultRecover, Withdraw: DefaultWithdraw, Classes: DefaultClasses(), Enabled: map[string]bool{CategoryInfra: true}}
	s := &Service{Store: st, Transport: tr, Internet: w,
		Scopes: func(context.Context) ([]Scope, error) { return []Scope{{ID: "ws-a", Active: true}}, nil },
		Channel: func(context.Context, string) (Channel, error) {
			return Channel{Enabled: true, Endpoint: ep, Rules: rules, Timezone: "UTC"}, nil
		},
		Signals: func(string, time.Time) []Signal {
			var out []Signal
			for _, n := range []string{"sw-old", "sw-1", "sw-2"} {
				sig := Signal{Key: n, Category: CategoryInfra, Class: ClassDevice, Subject: n, Status: StatusOK, Detail: map[string]string{DetailAddress: "10.20.0.1"}}
				if down[n] {
					sig.Status = StatusProblem
				}
				out = append(out, sig)
			}
			return out
		}}
	run := func(d time.Duration) []Message {
		t.Helper()
		from := len(cards)
		for end := now.Add(d); now.Before(end); now = now.Add(internetEvery) {
			w.observe(online, now)
			if err := s.Tick(ctx, now); err != nil {
				t.Fatal(err)
			}
		}
		return cards[from:]
	}
	run(time.Minute)
	down["sw-old"] = true
	if got := run(time.Minute); len(got) != 1 {
		t.Fatalf("before the outage: %+v", got)
	}
	online = false
	run(5 * time.Second)
	down["sw-1"], down["sw-2"], down["sw-old"] = true, true, false
	run(10 * time.Minute)
	down["sw-2"] = false
	if got := run(10 * time.Minute); len(got) != 0 {
		t.Fatalf("sent while offline: %+v", got)
	}
	online = true
	got := run(5 * time.Minute)
	if len(got) != 1 || !strings.Contains(got[0].Subject, "外网已恢复") {
		t.Fatalf("after the outage: %+v", got)
	}
	body := got[0].EventName
	for _, want := range []string{"断网时长：20 分", "还没恢复：sw-1 (10.20.0.1)", "断网期间已恢复：sw-old", "另有 1 条"} {
		if !strings.Contains(body, want) {
			t.Errorf("card lacks %q:\n%s", want, body)
		}
	}
	// Nothing stays queued, and the next events are ordinary cards.
	var pending int
	if err := st.Reader().QueryRow(`SELECT count(*) FROM notification_deliveries WHERE state='pending'`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("%d deliveries pending, %v", pending, err)
	}
	down["sw-1"] = false
	if got := run(time.Minute); len(got) != 1 || !strings.Contains(got[0].EventName, "sw-1") {
		t.Fatalf("recovery after the outage: %+v", got)
	}
}

// One Workspace whose settings cannot be read after an outage must not stop
// the cards of the others, and gets its own report once they can.
func TestOutageReportOfOneWorkspaceDoesNotBlockTheOthers(t *testing.T) {
	ctx := context.Background()
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-a")
	testutil.Workspace(t, st, "ws-b")
	now := testutil.Clock(1000)
	online, broken := true, false
	down := map[string]bool{}
	cards := map[string]int{}
	tr := transportFunc(func(c map[string]any) error {
		if !online {
			return &DeliveryError{Code: "dns", Retry: true}
		}
		body := fmt.Sprint(c)
		for _, n := range []string{"sw-ws-a", "sw-ws-b"} {
			if strings.Contains(body, n) {
				cards[n]++
			}
		}
		return nil
	})
	w := &InternetWatch{}
	ep, err := ParseWebhook("abcdef123456")
	if err != nil {
		t.Fatal(err)
	}
	rules := Rules{Sustain: DefaultSustain, Recover: DefaultRecover, Withdraw: DefaultWithdraw, Classes: DefaultClasses(), Enabled: map[string]bool{CategoryInfra: true}}
	s := &Service{Store: st, Transport: tr, Internet: w,
		Scopes: func(context.Context) ([]Scope, error) {
			return []Scope{{ID: "ws-a", Active: true}, {ID: "ws-b", Active: true}}, nil
		},
		Channel: func(_ context.Context, ws string) (Channel, error) {
			if broken && ws == "ws-a" {
				return Channel{}, errors.New("settings unreadable")
			}
			return Channel{Enabled: true, Endpoint: ep, Rules: rules, Timezone: "UTC"}, nil
		},
		Signals: func(ws string, _ time.Time) []Signal {
			sig := Signal{Key: "sw", Category: CategoryInfra, Class: ClassDevice, Subject: "sw-" + ws, Status: StatusOK}
			if down[ws] {
				sig.Status = StatusProblem
			}
			return []Signal{sig}
		}}
	run := func(d time.Duration) {
		for end := now.Add(d); now.Before(end); now = now.Add(internetEvery) {
			w.observe(online, now)
			_ = s.Tick(ctx, now)
		}
	}
	run(time.Minute)
	online = false
	run(time.Minute)
	down["ws-a"], down["ws-b"] = true, true
	run(5 * time.Minute)
	online, broken = true, true
	run(time.Minute)
	if cards["sw-ws-b"] != 1 || cards["sw-ws-a"] != 0 {
		t.Fatalf("while ws-a is unreadable: %v", cards)
	}
	// A later outage and ordinary cards of ws-b go on as well.
	down["ws-b"] = false
	run(time.Minute)
	online = false
	run(time.Minute)
	down["ws-b"] = true
	run(time.Minute)
	online = true
	run(time.Minute)
	if cards["sw-ws-b"] != 3 || cards["sw-ws-a"] != 0 {
		t.Fatalf("ws-b after its second outage: %v", cards)
	}
	broken = false
	run(time.Minute)
	if cards["sw-ws-a"] == 0 || cards["sw-ws-b"] != 3 {
		t.Fatalf("after ws-a is readable again: %v", cards)
	}
	if _, left := w.hold(); len(left) != 0 {
		t.Fatalf("outages left: %v", left)
	}
}

func TestInternetWatchProbesEveryCardHost(t *testing.T) {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if os.Getenv(k) != "" {
			t.Skip("a proxy is configured here")
		}
	}
	w := NewInternetWatch([]string{"192.0.2.1:443"})
	for _, want := range []string{"192.0.2.1:443", "open.feishu.cn:443", "open.larksuite.com:443"} {
		if !slices.Contains(w.Targets, want) {
			t.Errorf("%s is not probed: %v", want, w.Targets)
		}
	}
}

type transportFunc func(map[string]any) error

func (f transportFunc) Post(_ context.Context, _ Endpoint, _ string, c map[string]any) error {
	return f(c)
}

// Connections are made only while some Workspace sends.
func TestInternetWatchIsIdleUntilSomebodySends(t *testing.T) {
	w := NewInternetWatch([]string{"192.0.2.1:53"})
	if w == nil {
		t.Skip("cards go through a proxy here")
	}
	if w.wanted() {
		t.Fatal("probes before anybody sends")
	}
	w.use(true)
	at := time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	w.observe(true, at)
	for i := range internetFails {
		w.observe(false, at.Add(time.Duration(i+1)*internetEvery))
	}
	if down, _ := w.hold(); !down || !w.wanted() {
		t.Fatal("not watching while somebody sends")
	}
	w.use(false)
	if down, _ := w.hold(); down || w.wanted() {
		t.Fatal("still holding cards after sending was switched off")
	}
	(*InternetWatch)(nil).use(true)
}
