package notify

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// venue is a server room behind a firewall with two Internet lines: when it
// changes over, the connections that are open lead nowhere, and nobody is
// told. While none is up, new ones hang too.
type venue struct {
	mu     sync.Mutex
	line   int
	cut    bool
	titles []string
	lose   func(title string) bool // the card arrives, its answer does not
	srv    *httptest.Server
}

type venueConn struct {
	net.Conn
	s    *venue
	line int
}

func (c *venueConn) Write(b []byte) (int, error) {
	c.s.mu.Lock()
	dead := c.line != c.s.line || c.s.cut
	c.s.mu.Unlock()
	if dead {
		return len(b), nil
	}
	return c.Conn.Write(b)
}

func newVenue(t *testing.T, http2 bool) *venue {
	s := &venue{lose: func(string) bool { return false }}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Card struct {
				Header struct {
					Title struct {
						Content string `json:"content"`
					} `json:"title"`
				} `json:"header"`
			} `json:"card"`
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		title := m.Card.Header.Title.Content
		s.mu.Lock()
		s.titles = append(s.titles, title)
		lost := s.lose(title)
		s.mu.Unlock()
		if lost {
			panic(http.ErrAbortHandler)
		}
		okBody(w)
	}))
	s.srv.EnableHTTP2 = http2
	s.srv.StartTLS()
	t.Cleanup(func() { s.srv.CloseClientConnections(); s.srv.Close() })
	return s
}

func (s *venue) sender(timeout time.Duration) *HTTPSender {
	out := NewHTTPSender(timeout)
	tr := out.Client.Transport.(*http.Transport)
	tr.Proxy = nil
	tr.TLSClientConfig = &tls.Config{RootCAs: s.srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, ServerName: "example.com"}
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		s.mu.Lock()
		line, cut := s.line, s.cut
		s.mu.Unlock()
		if cut {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		c, err := (&net.Dialer{}).DialContext(ctx, network, s.srv.Listener.Addr().String())
		if err != nil {
			return nil, err
		}
		return &venueConn{Conn: c, s: s, line: line}, nil
	}
	return out
}

func (s *venue) set(line int, cut bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.line, s.cut = line, cut
}

func (s *venue) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.titles)
}

// 2026-12-24 at the site: one of two lines went down and came back again and
// again. The outages were told, the recoveries were not: each of them was
// sent on the connection that the card before it had left open.
func TestCardsSurviveALineChangeover(t *testing.T) {
	const down, up = "🔴 外网 ISP 告警", "🟢 外网 ISP 恢复"
	for _, http2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2=%t", http2), func(t *testing.T) {
			h := newHarness(t, false)
			h.ch.Rules.Classes = DefaultClasses()
			s := newVenue(t, http2)
			h.svc.Transport, h.svc.SendTimeout = s.sender(150*time.Millisecond), 150*time.Millisecond
			isp := func(st Status) {
				h.sigs = []Signal{{Key: "infra:isp", Category: CategoryInfra, Class: ClassISP, Subject: "telcom-100M", Status: st}}
			}
			isp(StatusOK)
			at := h.ticks(t, t0, 5)
			var want []string
			for i := range 4 {
				isp(StatusProblem)
				s.set(1, i%2 == 1) // every other time nothing passes for a while
				at = h.ticks(t, at, 13)
				s.set(1, false)
				at = h.ticks(t, at, 20)
				isp(StatusOK)
				s.set(2, false)
				at = h.ticks(t, at, 30)
				want = append(want, down, up)
				at = at.Add(flapWindow) // no row of drops (TestFlappingLine)
			}
			if got := s.take(); !slices.Equal(got, want) {
				t.Fatalf("cards:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if n := h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state <> 'sent'`); n != 0 {
				t.Fatalf("%d cards not sent", n)
			}
		})
	}
}

// The answer to a card is lost. A custom bot shows a card that is sent again,
// so that ends after maxRepeats; the later cards still follow in order.
func TestCardWithoutAnAnswerIsSentAgain(t *testing.T) {
	h := newHarness(t, false)
	s := newVenue(t, false)
	h.svc.Transport = s.sender(time.Second)
	h.sigs = []Signal{sig("core", CategoryInfra, StatusProblem)}
	left := 1
	s.lose = func(string) bool { left--; return left >= 0 }
	at := h.ticks(t, t0, 70)
	if got := s.take(); len(got) != 2 || h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='sent' AND attempts=2`) != 1 {
		t.Fatalf("one answer lost: %q", got)
	}
	s.lose = func(title string) bool { return strings.Contains(title, "恢复") }
	h.sigs = []Signal{sig("core", CategoryInfra, StatusOK)}
	at = h.ticks(t, at, 120)
	if got := s.take(); len(got) != 2+1+maxRepeats || h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='uncertain'`) != 1 {
		t.Fatalf("every answer lost: %q", got)
	}
	s.lose = func(string) bool { return false }
	h.sigs = []Signal{sig("core", CategoryInfra, StatusProblem)}
	h.ticks(t, at, 70)
	if got := s.take(); len(got) != 2+1+maxRepeats+1 {
		t.Fatalf("the next outage: %q", got)
	}
}

// Feishu shows one card for one id, so the app sends until it has an answer,
// always with the same id. A test card is never sent again.
func TestAppCardKeepsItsID(t *testing.T) {
	h := newHarness(t, false)
	h.ch.Endpoint = AppEndpoint(App{ID: "cli_a1b2c3d4e5", Secret: "s", Chat: "oc_aaaaaaaaaa"})
	var ids []string
	left := 6
	h.svc.Transport = &HTTPSender{App: func(_ context.Context, _ App, id string, _ map[string]any) error {
		ids = append(ids, id)
		if left--; left >= 0 {
			return &DeliveryError{Code: "timeout", Uncertain: true}
		}
		return nil
	}}
	h.sigs = []Signal{sig("core", CategoryInfra, StatusProblem)}
	h.ticks(t, t0, 200)
	if len(ids) != 7 || len(slices.Compact(slices.Clone(ids))) != 1 || ids[0] == "" || len(ids[0]) > 50 || h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='sent'`) != 1 {
		t.Fatalf("ids %q", ids)
	}
	left = 1
	if d, err := h.svc.Test(context.Background(), "ws1", "admin", t0.Add(time.Hour)); err != nil || d.State != DeliveryUncertain {
		t.Fatalf("test card: %+v %v", d, err)
	}
}

// A card that never left the host is tried until it is ten minutes old.
func TestUnsentCardIsTriedForTenMinutes(t *testing.T) {
	h := newHarness(t, false)
	h.sigs = []Signal{sig("core", CategoryInfra, StatusProblem)}
	for range 100 {
		h.rec.fail = append(h.rec.fail, &DeliveryError{Code: "connect", Retry: true})
	}
	at := h.ticks(t, t0, 60+9*60)
	if h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='pending'`) != 1 {
		t.Fatal("given up before ten minutes")
	}
	h.ticks(t, at, 120)
	if n := len(h.rec.texts()); n > 30 || h.count(t, `SELECT count(*) FROM notification_deliveries WHERE state='failed'`) != 1 {
		t.Fatalf("%d attempts", n)
	}
}

// Connecting that hangs until the time runs out has sent nothing.
func TestHangingConnectIsNotUncertain(t *testing.T) {
	s := newVenue(t, false)
	s.set(1, true)
	ep, _ := ParseWebhook("abcdef123456")
	var de *DeliveryError
	err := s.sender(100*time.Millisecond).Post(context.Background(), ep, "", Card(Message{Kind: "test"}))
	if !errors.As(err, &de) || !de.Retry || de.Uncertain {
		t.Fatalf("%+v", err)
	}
}

// While Feishu does not answer, the alerts are evaluated on time.
func TestSlowSendDoesNotHoldTheEvaluation(t *testing.T) {
	h := newHarness(t, false)
	h.ch.Rules.Sustain, h.ch.Rules.Recover = 0, 0
	h.svc.SendTimeout = 5 * time.Second
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	h.svc.Transport = transportFunc(func(map[string]any) error { started <- struct{}{}; <-release; return nil })
	var mu sync.Mutex
	st := StatusProblem
	h.svc.Signals = func(string, time.Time) []Signal {
		mu.Lock()
		defer mu.Unlock()
		return []Signal{sig("core", CategoryInfra, st)}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.svc.Run(ctx, 5*time.Millisecond, nil) }()
	<-started
	mu.Lock()
	st = StatusOK
	mu.Unlock()
	for i := 0; h.svc.Stats().Resolved == 0; i++ {
		if i > 400 {
			t.Fatal("the recovery waits for the send")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	<-started // the recovery follows
	cancel()
	<-done
}

// The line goes down while its bandwidth alert is open: the outage card, no
// "bandwidth recovered", and nothing left open. Once it is back, traffic over
// the limit is a new alert, and one that ends normally is told.
func TestBandwidthAlertEndsWithItsLine(t *testing.T) {
	h := newHarness(t, false)
	h.ch.Rules.Classes = DefaultClasses()
	h.ch.Rules.Enabled[CategoryISPBandwidth] = true
	set := func(line, bw Status, rate string) {
		h.sigs = []Signal{{Key: "infra:isp", Category: CategoryInfra, Class: ClassISP, Subject: "telcom-100M", Status: line},
			{Key: "isp_bandwidth:l:in", Category: CategoryISPBandwidth, Class: ClassISPBandwidth, Subject: "telcom-100M", Status: bw, Line: "infra:isp",
				Detail: map[string]string{DetailDirection: "in", DetailRate: rate, DetailValue: "1", DetailThreshold: "90"}}}
	}
	heads := func() (out []string) {
		for _, c := range h.rec.texts() {
			head, _, _ := strings.Cut(c, "\n")
			out = append(out, head)
		}
		return out
	}
	set(StatusOK, StatusProblem, "112.4 Mbps")
	at := h.ticks(t, t0, 20)
	set(StatusProblem, StatusOK, "0 bps")
	at = h.ticks(t, at, 120)
	if got := heads(); !slices.Equal(got, []string{"🟠 外网 ISP 带宽超限", "🔴 外网 ISP 告警"}) || h.count(t, `SELECT count(*) FROM alert_events WHERE category='isp_bandwidth' AND resolution='withdrawn'`) != 1 {
		t.Fatalf("line down: %q", got)
	}
	set(StatusOK, StatusProblem, "131.2 Mbps")
	at = h.ticks(t, at, 40)
	set(StatusOK, StatusOK, "9.1 Mbps")
	at = h.ticks(t, at, 40)
	got := h.rec.texts()
	if len(got) != 3 || !strings.Contains(got[0], "外网 ISP 恢复") || !strings.Contains(got[1], "带宽超限") || !strings.Contains(got[1], "131.2 Mbps") ||
		!strings.Contains(got[2], "带宽恢复") || !strings.Contains(got[2], "9.1 Mbps") {
		t.Fatalf("line back: %q", got)
	}
	// Single lost pings of a full line neither end nor recover the alert.
	set(StatusOK, StatusProblem, "112.4 Mbps")
	at = h.ticks(t, at, 20)
	for range 10 {
		set(StatusProblem, StatusOK, "50.0 Mbps")
		at = h.ticks(t, at, 3)
		set(StatusOK, StatusProblem, "112.4 Mbps")
		at = h.ticks(t, at, 5)
	}
	if got := heads(); len(got) != 1 {
		t.Fatalf("lost pings: %q", got)
	}
}

// An AP comes back with another address: its outage is told as over.
func TestAPBackWithAnotherAddress(t *testing.T) {
	h := newHarness(t, false)
	h.ch.Rules.Classes = DefaultClasses()
	ap := func(address string, st Status) {
		h.sigs = []Signal{{Key: "ap_icmp:" + address, Category: CategoryAPICMP, Class: ClassAP, Subject: "巅峰之夜1", Status: st,
			Detail: map[string]string{DetailAddress: address, DetailMAC: "02:00:00:00:00:01"}}}
	}
	ap("192.168.11.2", StatusOK)
	at := h.ticks(t, t0, 5)
	ap("192.168.11.2", StatusProblem)
	at = h.ticks(t, at, 40)
	h.svc.states = nil // as after a restart
	ap("192.168.11.7", StatusUnknown)
	at = h.ticks(t, at, 5)
	ap("192.168.11.7", StatusOK)
	h.ticks(t, at, 30)
	got := h.rec.texts()
	if len(got) != 2 || !strings.Contains(got[0], "AP 掉线告警") || !strings.Contains(got[1], "AP 上线恢复") || h.count(t, `SELECT count(*) FROM alert_states`) != 0 {
		t.Fatalf("cards: %q", got)
	}
}
