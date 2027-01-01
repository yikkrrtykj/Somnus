package routetrace

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/yikkrrtykj/somnus/internal/fastping"
)

// TestRealTrace runs in a network of real routers (tools/trace_isolated.sh):
// the way is found behind a firewall that hides the address of the server, a
// route that changes is told from that router on, and the pings that go out
// all the time neither wait for a trace nor get more.
func TestRealTrace(t *testing.T) {
	probe, reroute := os.Getenv("SOMNUS_PROBE"), os.Getenv("SOMNUS_REROUTE")
	if probe == "" {
		t.Skip("needs tools/trace_isolated.sh")
	}
	target := netip.MustParseAddr("203.0.113.2")
	s := New(probe, NewBook(""))
	s.Targets = func(string) []Target {
		return []Target{{Key: "game", Name: "Game", Address: target.String()}, {Key: "gone", Name: "Gone", Address: "203.0.113.77"}}
	}
	s.Lines = func(context.Context, string) ([]Line, error) {
		return []Line{{Name: "Telecom", Gateway: "198.51.100.1"}, {Name: "Unicom", Gateway: "198.51.200.1"}}, nil
	}

	pings := fastping.New(probe, nil)
	pings.Want("test", map[netip.Addr]time.Duration{target: 200 * time.Millisecond})
	go pings.Run(t.Context())
	sent := func() int {
		res, err := http.Get("http://" + probe + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		m := regexp.MustCompile(`somnus_probe_pings_sent_total (\d+)`).FindSubmatch(b)
		n, _ := strconv.Atoi(string(m[1]))
		return n
	}
	time.Sleep(2 * time.Second)

	before, began := sent(), time.Now()
	run, err := s.Trace(t.Context(), "ws", "game")
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(began)
	got := sent() - before
	if want := int(took / (200 * time.Millisecond)); got < want-2 || got > want+2 {
		t.Errorf("%d pings in the %s of a trace, want %d", got, took, want)
	}
	if took > 8*time.Second {
		t.Errorf("took %s", took)
	}
	want := []string{"10.0.0.1", "10.0.1.1", "198.51.100.1", "198.51.101.2", "198.51.103.2", "203.0.113.2"}
	if len(run.Hops) != len(want) || run.end() == nil || run.LineState != LineSeen || run.Line.Name != "Telecom" {
		t.Fatalf("%+v", run)
	}
	for i, h := range run.Hops {
		if len(h.Addresses) != 1 || h.Addresses[0] != want[i] || h.Sent != 5 || h.Answered != 5 || h.RTTms == nil || *h.RTTms > 50 {
			t.Errorf("hop %+v, want %s", h, want[i])
		}
	}
	if err := s.SetNormal("ws", "game", run.ID); err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("sh", "-c", reroute).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	time.Sleep(max(0, pause-time.Since(began)))
	if _, err := s.Trace(t.Context(), "ws", "game"); err != nil {
		t.Fatal(err)
	}
	if d := s.View(t.Context(), "ws", Target{Key: "game", Address: target.String()}).Runs[0].Diff; d.First != 4 || len(d.Different) != 1 || d.Unseen != 0 || d.Slower || d.OtherLine {
		t.Errorf("another way from hop 4 on: %+v", d)
	}
	// Two routers send the packets for this one to each other. They are left
	// alone after the third time round.
	gone, err := s.Trace(t.Context(), "ws", "gone")
	if err != nil || gone.end() != nil || len(gone.Hops) != 9 {
		t.Errorf("%+v %v", gone, err)
	}
	if l, ok := pings.Loss(target.String()); !ok || l.Fraction != 0 {
		t.Errorf("loss of the pings: %+v %v", l, ok)
	}
	t.Logf("TRACE VERIFIED: %d hops in %s, %d pings meanwhile", len(run.Hops), took.Round(time.Millisecond), got)
}
