package fastping

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

var seat, sw = netip.MustParseAddr("10.10.1.11"), netip.MustParseAddr("10.0.0.1")

// program stands in for somnus-probe.
type program struct {
	mu     sync.Mutex
	list   string
	answer func() (*http.Response, error)
	asked  int
}

func (s *program) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	b, _ := io.ReadAll(r.Body)
	lines := strings.SplitAfter(string(b), "\n")
	slices.Sort(lines)
	s.list = r.Method + " " + r.URL.Path + "\n" + strings.Join(lines, "")
	return s.answer()
}

func (s *program) now(answer func() (*http.Response, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = answer
}

// heard is the last list, and how many came.
func (s *program) heard() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list, s.asked
}

func says(status int, body string) func() (*http.Response, error) {
	return func() (*http.Response, error) {
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(body))}, nil
	}
}

func shared(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../fixtures/probe/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func run(t *testing.T, f func(p *Pinger, s *program)) {
	synctest.Test(t, func(t *testing.T) {
		s := &program{answer: says(200, "")}
		p := New("127.0.0.1:1", nil)
		p.client.Transport = s
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { p.Run(ctx); close(ended) }()
		f(p, s)
		stop()
		<-ended
	})
}

func metrics(p *Pinger) string {
	var b strings.Builder
	p.write(&b)
	return b.String()
}

// The very bytes the program is tested with (probe/src/api.rs).
func TestSharedExamples(t *testing.T) {
	run(t, func(p *Pinger, s *program) {
		s.now(says(200, shared(t, "pings-response.txt")))
		silent := netip.MustParseAddr("10.0.0.9")
		p.Want("ws", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond, sw: 500 * time.Millisecond, silent: 500 * time.Millisecond})
		time.Sleep(1500 * time.Millisecond)
		want := "POST /v1/pings\n" + shared(t, "pings-request.txt")
		if got, _ := s.heard(); got != want {
			t.Fatalf("asked %q, want %q", got, want)
		}
		if l, ok := p.Loss(sw.String()); !ok || l != (Loss{Fraction: 0.05, Row: 2, Most: 3}) {
			t.Fatalf("switch: %v %v", l, ok)
		}
		if l, ok := p.Loss(seat.String()); !ok || l != (Loss{Clean: true}) {
			t.Fatalf("seat: %v %v", l, ok)
		}
		if _, ok := p.Loss(silent.String()); ok {
			t.Fatal("a loss from no results")
		}
		m := metrics(p)
		for _, want := range []string{
			`somnus_ping_seconds_total{target_ip="10.0.0.1",probes="in"} 61.5`, `somnus_ping_lost_seconds_total{target_ip="10.0.0.1",probes="in"} 1.5`,
			`somnus_ping_seconds_total{target_ip="10.10.1.11",probes="in"} 3600.2`, `somnus_ping_lost_seconds_total{target_ip="10.10.1.11",probes="in"} 0`} {
			if !strings.Contains(m, want+"\n") {
				t.Errorf("lacks %s:\n%s", want, m)
			}
		}
		if strings.Contains(m, silent.String()) {
			t.Errorf("counters of an address never covered:\n%s", m)
		}
	})
}

// An address wanted by several goes out once, at the denser rate; missing
// from one round it goes on, and its owner gone, it stops.
func TestOwners(t *testing.T) {
	run(t, func(p *Pinger, s *program) {
		expect := func(want ...string) {
			t.Helper()
			time.Sleep(1100 * time.Millisecond)
			list, _ := s.heard()
			if got := strings.TrimPrefix(list, "POST /v1/pings\n"); got != strings.Join(want, "") {
				t.Fatalf("list %q, want %q", got, want)
			}
		}
		b := map[netip.Addr]time.Duration{seat: 200 * time.Millisecond, sw: 500 * time.Millisecond}
		p.Want("a", map[netip.Addr]time.Duration{seat: 500 * time.Millisecond, netip.MustParseAddr("::1"): time.Second, netip.MustParseAddr("10.0.0.7"): 0})
		p.Want("b", b)
		expect("10.0.0.1 500\n", "10.10.1.11 200\n")
		delete(b, sw)
		p.Want("b", b)
		expect("10.0.0.1 500\n", "10.10.1.11 200\n")
		time.Sleep(31 * time.Second)
		p.Want("a", map[netip.Addr]time.Duration{seat: 500 * time.Millisecond})
		p.Want("b", b)
		expect("10.10.1.11 200\n")
		p.Want("b", nil)
		expect("10.10.1.11 500\n")
		p.Want("a", map[netip.Addr]time.Duration{seat: time.Millisecond})
		expect("10.10.1.11 100\n")
		p.Want("a", nil)
		expect()
	})
}

// The program stops, answers nonsense, comes back: no figure is made up, and
// the counters are gone and not zero meanwhile.
func TestNoAnswer(t *testing.T) {
	good := "10.10.1.11 20 1 0.05 0 1\n" // a program before 2.3.3
	for name, answer := range map[string]func() (*http.Response, error){
		"stopped":        func() (*http.Response, error) { return nil, errors.New("connection refused") },
		"refuses":        says(400, "bad line"),
		"another":        says(200, "<html>"),
		"half a line":    says(200, good+"10.0.0.1 20"),
		"not a number":   says(200, "10.10.1.11 x 1 0.05 0 0\n"),
		"NaN":            says(200, "10.10.1.11 20 1 NaN 0 0\n"),
		"more than all":  says(200, "10.10.1.11 20 1 1.5 0 0\n"),
		"less than none": says(200, "10.10.1.11 20 1 0.05 0 0 -1\n"),
	} {
		t.Run(name, func(t *testing.T) {
			run(t, func(p *Pinger, s *program) {
				s.now(says(200, good))
				p.Want("ws", map[netip.Addr]time.Duration{seat: 200 * time.Millisecond})
				time.Sleep(1500 * time.Millisecond)
				if l, ok := p.Loss(seat.String()); !ok || l != (Loss{Fraction: 0.05, Row: 1}) {
					t.Fatalf("an older program: %v %v", l, ok)
				}
				s.now(answer)
				time.Sleep(time.Second)
				if _, ok := p.Loss(seat.String()); !ok {
					t.Fatal("one missed round ended the figure")
				}
				time.Sleep(4 * time.Second)
				if l, ok := p.Loss(seat.String()); ok {
					t.Fatalf("a figure without an answer: %v", l)
				}
				if m := metrics(p); strings.Contains(m, "10.10.1.11") {
					t.Fatalf("counters without an answer:\n%s", m)
				}
				_, before := s.heard()
				s.now(says(200, good[:len(good)-1]+" 4 field of a newer program\n"))
				time.Sleep(1100 * time.Millisecond)
				_, after := s.heard()
				if l, ok := p.Loss(seat.String()); !ok || l != (Loss{Fraction: 0.05, Row: 1, Most: 4}) || after == before {
					t.Fatalf("back: %v %v", l, ok)
				}
			})
		})
	}
}

func TestNil(t *testing.T) {
	var none *Pinger
	none.Want("ws", nil)
	if _, ok := none.Loss("10.0.0.1"); ok {
		t.Fatal("a figure from nothing")
	}
}

// TestRealProbeDensePings drives the program itself: SOMNUS_PROBE is where it
// listens, on a machine whose loopback answers pings.
func TestRealProbeDensePings(t *testing.T) {
	at := os.Getenv("SOMNUS_PROBE")
	if at == "" {
		t.Skip("SOMNUS_PROBE is not set")
	}
	p := New(at, nil)
	go p.Run(t.Context())
	here, gone := netip.MustParseAddr("127.0.0.31"), netip.MustParseAddr("192.0.2.99")
	want := map[netip.Addr]time.Duration{here: 100 * time.Millisecond, gone: 100 * time.Millisecond}
	p.Want("ws", want)
	deadline := time.Now().Add(20 * time.Second)
	for {
		h, ok1 := p.Loss(here.String())
		g, ok2 := p.Loss(gone.String())
		if ok1 && ok2 && h.Fraction == 0 && g.Fraction == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%v %v, %v %v\n%s", h, ok1, g, ok2, metrics(p))
		}
		time.Sleep(200 * time.Millisecond)
	}
	if m := metrics(p); !strings.Contains(m, `somnus_ping_seconds_total{target_ip="127.0.0.31",probes="in"}`) {
		t.Fatal(m)
	}
}
