package notify

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/somnus/internal/testutil"
)

type missedSite struct {
	*Service
	t       *testing.T
	now     time.Time
	down    map[string]bool
	refused string // the code Feishu refuses with
	token   string
	secret  string
	cards   []string // title and text of what arrived
	tried   int
}

func newMissedSite(t *testing.T) *missedSite {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-a")
	x := &missedSite{t: t, now: testutil.Clock(1000), down: map[string]bool{}, token: "abcdef123456"}
	var mu sync.Mutex // cards are sent side by side
	tr := transportFunc(func(c map[string]any) error {
		mu.Lock()
		defer mu.Unlock()
		x.tried++
		if x.refused != "" {
			return &DeliveryError{Code: x.refused}
		}
		h := c["card"].(map[string]any)
		x.cards = append(x.cards, fmt.Sprint(h["header"].(map[string]any)["title"].(map[string]any)["content"], "\n", h["elements"].([]any)[0].(map[string]any)["content"]))
		return nil
	})
	rules := Rules{Sustain: DefaultSustain, Recover: DefaultRecover, Withdraw: DefaultWithdraw, Classes: DefaultClasses(), Enabled: map[string]bool{CategoryInfra: true}}
	x.Service = &Service{Store: st, Transport: tr,
		Scopes: func(context.Context) ([]Scope, error) { return []Scope{{ID: "ws-a", Active: true}}, nil },
		Channel: func(context.Context, string) (Channel, error) {
			ep, err := ParseWebhook(x.token)
			return Channel{Enabled: true, Endpoint: ep, SignSecret: x.secret, Rules: rules, Timezone: "UTC"}, err
		},
		Signals: func(string, time.Time) (out []Signal) {
			for _, n := range []string{"sw-1", "sw-2", "sw-3"} {
				sig := Signal{Key: n, Category: CategoryInfra, Class: ClassDevice, Subject: n, Status: StatusOK, Detail: map[string]string{DetailAddress: "10.20.0." + n[3:]}}
				if x.down[n] {
					sig.Status = StatusProblem
				}
				out = append(out, sig)
			}
			return out
		}}
	x.run(time.Minute)
	return x
}

// run returns the cards that arrived meanwhile.
func (x *missedSite) run(d time.Duration) []string {
	x.t.Helper()
	from := len(x.cards)
	for end := x.now.Add(d); x.now.Before(end); x.now = x.now.Add(2 * time.Second) {
		if err := x.Tick(context.Background(), x.now); err != nil {
			x.t.Fatal(err)
		}
	}
	return x.cards[from:]
}

func (x *missedSite) delivering(want, code string) {
	x.t.Helper()
	if s, c := x.Delivering("ws-a"); s != want || c != code {
		x.t.Fatalf("delivering %s %q, want %s %q", s, c, want, code)
	}
}

// Feishu refuses the cards of two switches; one comes back meanwhile. Once a
// card arrives again, one more tells the switch that is still down.
func TestOneCardForWhatFeishuRefused(t *testing.T) {
	x := newMissedSite(t)
	x.delivering(DeliveringUntried, "")
	x.refused = "feishu_19001"
	x.down["sw-1"], x.down["sw-2"] = true, true
	x.run(time.Minute)
	x.delivering(DeliveringFailed, "feishu_19001")
	x.down["sw-2"] = false
	x.run(time.Minute)
	// Nothing is tried again while it would only be refused again.
	x.refused, x.tried = "feishu_19001", 0
	if x.run(10 * time.Minute); x.tried != 0 {
		t.Fatalf("%d cards tried again", x.tried)
	}
	x.refused = ""
	if got := x.run(time.Minute); len(got) != 0 {
		t.Fatalf("sent without knowing that Feishu takes cards again: %q", got)
	}
	if _, err := x.Test(context.Background(), "ws-a", "u", x.now); err != nil {
		t.Fatal(err)
	}
	x.delivering(DeliveringOK, "")
	from := len(x.cards)
	x.run(time.Minute)
	got := x.cards[from:]
	if len(got) != 1 || !strings.Contains(got[0], "1 条告警未恢复") || !strings.Contains(got[0], "设备离线告警：sw-1 (10.20.0.1)") || strings.Contains(got[0], "sw-2") {
		t.Fatalf("after the test card: %q", got)
	}
	if got := x.run(10 * time.Minute); len(got) != 0 {
		t.Fatalf("told again: %q", got)
	}
	x.down["sw-1"] = false
	if got := x.run(time.Minute); len(got) != 1 || !strings.Contains(got[0], "sw-1") {
		t.Fatalf("recovery: %q", got)
	}
	var waiting int
	if err := x.Store.Reader().QueryRow(`SELECT count(*) FROM notification_deliveries WHERE state IN ('pending', 'sending')`).Scan(&waiting); err != nil || waiting != 0 {
		t.Fatalf("%d deliveries wait, %v", waiting, err)
	}
}

// New settings are tried at once, once; a signature counts as one.
func TestMissedAlertsGoOutWithNewSettings(t *testing.T) {
	for name, change := range map[string]func(x *missedSite){
		"webhook":   func(x *missedSite) { x.token = "fedcba654321" },
		"signature": func(x *missedSite) { x.secret = "a-new-secret" },
	} {
		t.Run(name, func(t *testing.T) {
			x := newMissedSite(t)
			x.refused = "feishu_19021"
			x.down["sw-1"] = true
			x.run(time.Minute)
			change(x)
			x.tried = 0
			if x.run(time.Minute); x.tried != 1 {
				t.Fatalf("still refused: tried %d times, want once", x.tried)
			}
			x.delivering(DeliveringFailed, "feishu_19021")
			x.refused, x.token = "", "aaaabbbbcccc"
			if got := x.run(time.Minute); len(got) != 1 || !strings.Contains(got[0], "sw-1") {
				t.Fatalf("right settings: %q", got)
			}
			x.delivering(DeliveringOK, "")
		})
	}
}

// Another alert that gets through brings the missed one along; one that is
// muted, or that somebody looks after, is not told.
func TestMissedAlertsMutedAndTaken(t *testing.T) {
	x := newMissedSite(t)
	ctx := context.Background()
	x.refused = "feishu_19001"
	x.down["sw-1"], x.down["sw-2"] = true, true
	x.run(time.Minute)
	if _, err := x.AddMute(ctx, "ws-a", "u", MuteRequest{Scope: MuteDevice, Value: "10.20.0.1", Minutes: 5}, x.now); err != nil {
		t.Fatal(err)
	}
	events, err := x.Events(ctx, "ws-a", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Subject == "sw-2" {
			if err := x.Ack(ctx, "ws-a", "u", e.ID, true, x.now); err != nil {
				t.Fatal(err)
			}
		}
	}
	x.refused = ""
	x.down["sw-3"] = true
	if got := x.run(2 * time.Minute); len(got) != 1 || !strings.Contains(got[0], "sw-3") {
		t.Fatalf("under the mute: %q", got)
	}
	if got := x.run(5 * time.Minute); len(got) != 1 || !strings.Contains(got[0], "sw-1") || strings.Contains(got[0], "sw-2") {
		t.Fatalf("after the mute: %q", got)
	}
}

// A restart forgets neither that Feishu refuses nor what was missed.
func TestMissedAlertsSurviveARestart(t *testing.T) {
	x := newMissedSite(t)
	x.refused = "feishu_19001"
	x.down["sw-1"] = true
	x.run(time.Minute)
	old := x.Service
	x.Service = &Service{Store: old.Store, Transport: old.Transport, Scopes: old.Scopes, Channel: old.Channel, Signals: old.Signals}
	x.tried = 0
	x.run(time.Minute)
	x.delivering(DeliveringFailed, "feishu_19001")
	if x.tried != 0 {
		t.Fatalf("tried %d times after the restart", x.tried)
	}
	x.refused, x.token = "", "fedcba654321"
	if got := x.run(time.Minute); len(got) != 1 || !strings.Contains(got[0], "sw-1") {
		t.Fatalf("after the restart: %q", got)
	}
}

// The card stays within what the store and Feishu take.
func TestMissedCardIsBounded(t *testing.T) {
	m := &Missed{}
	for i := range 300 {
		m.add(fmt.Sprintf("title %d", i%20), strings.Repeat("长", 40))
	}
	names, listed := 0, 0
	for _, g := range m.Groups {
		names += len(g.Names)
		listed += g.Count
	}
	if m.Count != 300 || len(m.Groups) != missedGroups || names != missedNames {
		t.Fatalf("count %d, %d groups, %d names", m.Count, len(m.Groups), names)
	}
	_, lines := missedCard(Message{Missed: m}, cardText["zh-CN"])
	if text := strings.Join(lines, "\n"); len(text) > 12<<10 || !strings.Contains(text, fmt.Sprintf("另有 %d 条", 300-listed)) {
		t.Fatalf("%d bytes:\n%s", len(text), text)
	}
}
