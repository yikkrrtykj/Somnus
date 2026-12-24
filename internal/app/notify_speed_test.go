package app

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// pinged is a target of the simulated Prometheus: a probe every interval, a
// lost one known after its one second timeout.
type pinged struct {
	name, group string
	every       time.Duration
	phase       time.Duration
	down        [][2]time.Duration // when it does not answer
}

func (p pinged) lost(at time.Duration) bool {
	for _, d := range p.down {
		if at >= d[0] && at < d[1] {
			return true
		}
	}
	return false
}

// result is what the Ping view says at now.
func (p pinged) result(start time.Time, now time.Duration) (ping.Result, bool) {
	newest := time.Duration(-1)
	for at := p.phase; at <= now; at += p.every {
		if !p.lost(at) || at+time.Second <= now {
			newest = at
		}
	}
	if newest < 0 {
		return ping.Result{}, false
	}
	r := ping.Result{Target: ping.Target{Key: p.name, Name: p.name, Group: p.group, Address: p.name, Scope: "ok"}, State: "up", IntervalSeconds: p.every.Seconds()}
	for at := newest; at >= 0 && p.lost(at); at -= p.every {
		r.ConsecutiveFailures++
		r.State = "down"
	}
	sample, until := timefmt.Format(start.Add(newest)), timefmt.Format(start.Add(newest+10*time.Second))
	r.SampleAt, r.ValidUntil = &sample, &until
	return r, true
}

type cardAt struct {
	title string
	at    time.Duration
}

// venue runs targets for d through the Ping view (computed once a second),
// the alert rules of f and the Feishu cards.
func venue(t *testing.T, st func() *notify.Service, f wsconfig.Notification, targets []pinged, offset, d time.Duration) []cardAt {
	t.Helper()
	agg := wsconfig.Default()
	agg.Notifications.Feishu = f
	rules, err := channelOf(agg, "ws1", nil)
	if err != nil {
		t.Fatal(err)
	}
	ep, _ := notify.ParseWebhook("abcdef123456")
	rules.Enabled, rules.Endpoint = true, ep
	start := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var now time.Duration
	var view *ping.View
	var cards []cardAt
	s := st()
	s.BurstHold = notify.BurstHold
	s.Transport = cardFunc(func(c map[string]any) {
		title := c["card"].(map[string]any)["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
		cards = append(cards, cardAt{title[strings.Index(title, " ")+1:], now})
	})
	s.Scopes = func(context.Context) ([]notify.Scope, error) { return []notify.Scope{{ID: "ws1", Active: true}}, nil }
	s.Channel = func(context.Context, string) (notify.Channel, error) { return rules, nil }
	s.Signals = func(string, time.Time) []notify.Signal { return pingSignals(view, start.Add(now)) }
	for now = 0; now < d; now += 100 * time.Millisecond {
		if now%time.Second == offset {
			var rs []ping.Result
			for _, p := range targets {
				if r, ok := p.result(start, now); ok {
					rs = append(rs, r)
				}
			}
			view = &ping.View{ValidUntil: timefmt.Format(start.Add(now + 10*time.Second)), Targets: rs}
		}
		if now%time.Second == 700*time.Millisecond && view != nil {
			if err := s.Tick(context.Background(), start.Add(now)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return cards
}

type cardFunc func(map[string]any)

func (f cardFunc) Post(_ context.Context, _ notify.Endpoint, _ string, card map[string]any) error {
	f(card)
	return nil
}

func freshService(t *testing.T) func() *notify.Service {
	return func() *notify.Service {
		store := testutil.Store(t)
		testutil.Workspace(t, store, "ws1")
		_ = store.Write(context.Background(), func(*sql.Tx) error { return nil })
		return &notify.Service{Store: store}
	}
}

const sec = time.Second

// From pulling the plug to the card, over every phase of the clocks.
func TestTimeFromOutageToCard(t *testing.T) {
	for _, c := range []struct {
		name, group, down, up string
		every                 time.Duration
		f                     wsconfig.Notification
		worst, worstUp        time.Duration
	}{
		{name: "LAN device", group: ping.GroupStage, every: 2 * sec, down: "设备离线告警", up: "设备上线恢复", worst: 9 * sec, worstUp: 4 * sec},
		{name: "AP", group: ping.GroupAP, every: 2 * sec, down: "AP 掉线告警", up: "AP 上线恢复", worst: 35 * sec, worstUp: 14 * sec},
		{name: "AP, page 4 s", group: ping.GroupAP, every: 2 * sec, down: "AP 掉线告警", up: "AP 上线恢复", worst: 35 * sec, worstUp: 14 * sec,
			f: wsconfig.Notification{SustainSeconds: wsconfig.MinSustainSeconds}},
		{name: "ISP line", group: ping.GroupISP, every: sec, down: "外网 ISP 告警", up: "外网 ISP 恢复", worst: 15 * sec, worstUp: 14 * sec},
		{name: "saved 20 s", group: ping.GroupStage, every: 2 * sec, down: "设备离线告警", up: "设备上线恢复", worst: 26 * sec, worstUp: 4 * sec,
			f: wsconfig.Notification{SustainSeconds: 20}},
	} {
		var lo, hi, sum, loUp, hiUp, sumUp time.Duration
		n := 0
		for cut := 30 * sec; cut < 32*sec; cut += 400 * time.Millisecond {
			for _, offset := range []time.Duration{0, 500 * time.Millisecond} {
				back := cut + 60*sec
				got := venue(t, freshService(t), c.f, []pinged{{name: "x", group: c.group, every: c.every, down: [][2]time.Duration{{cut, back}}}}, offset, 125*sec)
				if len(got) != 2 || got[0].title != c.down || got[1].title != c.up {
					t.Fatalf("%s: %v", c.name, got)
				}
				a, b := got[0].at-cut, got[1].at-back
				if n == 0 {
					lo, loUp = a, b
				}
				lo, hi, sum, loUp, hiUp, sumUp, n = min(lo, a), max(hi, a), sum+a, min(loUp, b), max(hiUp, b), sumUp+b, n+1
			}
		}
		t.Logf("%-10s down %.1f to %.1f s, %.1f on average; back %.1f to %.1f s, %.1f on average", c.name,
			lo.Seconds(), hi.Seconds(), sum.Seconds()/float64(n), loUp.Seconds(), hiUp.Seconds(), sumUp.Seconds()/float64(n))
		if hi > c.worst || hiUp > c.worstUp {
			t.Errorf("%s: slower than %s and %s", c.name, c.worst, c.worstUp)
		}
		if c.group == ping.GroupAP && lo < notify.APSustain {
			t.Errorf("%s: an AP told after %s", c.name, lo)
		}
		if c.f.SustainSeconds > 0 && lo < time.Duration(c.f.SustainSeconds)*sec {
			t.Errorf("%s: a card after %s", c.name, lo)
		}
	}
}

// One or two lost pings are no outage: a busy switch, a firewall pair that
// changes over, a cable that is plugged in again.
func TestShortLossIsNoOutage(t *testing.T) {
	for _, f := range []wsconfig.Notification{{}, {SustainSeconds: wsconfig.MinSustainSeconds}} {
		lost := 2
		if f.SustainSeconds > 0 {
			lost = 1
		}
		for phase := time.Duration(0); phase < 2*sec; phase += 300 * time.Millisecond {
			var down [][2]time.Duration
			for at := 20 * sec; at < 100*sec; at += 10 * sec { // again and again
				down = append(down, [2]time.Duration{at, at + time.Duration(lost)*2*sec})
			}
			got := venue(t, freshService(t), f, []pinged{
				{name: "vip", group: ping.GroupFirewallVIP, every: 2 * sec, phase: phase, down: down},
				{name: "ap", group: ping.GroupAP, every: 2 * sec, phase: phase, down: down},
			}, 0, 110*sec)
			if len(got) != 0 {
				t.Fatalf("%d lost at a time, sustain %d: %v", lost, f.SustainSeconds, got)
			}
		}
	}
}

// A room loses power: one summary card of its switches and, as APs wait half
// a minute, one of its APs. (Those known to hang on a switch that is down
// are only counted on its card.)
func TestRoomOutageIsOneCardOfEachKind(t *testing.T) {
	var room []pinged
	for i := range 12 {
		group := ping.GroupStage
		if i%2 == 1 {
			group = ping.GroupAP
		}
		room = append(room, pinged{name: fmt.Sprint("d", i), group: group, every: 2 * sec, phase: time.Duration(i) * 160 * time.Millisecond, down: [][2]time.Duration{{30 * sec, 90 * sec}}})
	}
	got := venue(t, freshService(t), wsconfig.Notification{}, room, 0, 120*sec)
	if len(got) < 2 || got[0].title != "6 个目标同时离线" || got[0].at > 45*sec || got[1].title != "6 个目标同时离线" || got[1].at > 70*sec {
		t.Fatalf("cards: %v", got)
	}
	t.Logf("%v", got)
	if len(got) > 4 {
		t.Fatalf("cards: %v", got)
	}
}
