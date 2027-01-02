package routetrace

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// network is a target whose pings and way a test sets, watched in steps of
// ten seconds.
type network struct {
	t         *testing.T
	s         *Service
	w         watch
	now       time.Time
	up        bool
	rtt, loss float64
	way       string
	lines     []Line
	traces    int
}

const (
	usualWay  = "1 10.0.0.1 1 hop\n2 198.51.100.1 3 hop\n3 192.0.2.1 9 hop\n4 203.0.113.5 30 target\n"
	siblings  = "1 10.0.0.1 1 hop\n2 198.51.100.1 3 hop\n3 192.0.2.2 9 hop\n4 203.0.113.5 31 target\n"
	longWay   = "1 10.0.0.1 1 hop\n2 198.51.100.1 3 hop\n3 192.0.2.7 50 hop\n4 192.0.2.8 70 hop\n5 203.0.113.5 90 target\n"
	backupWay = "1 10.0.0.1 1 hop\n2 198.51.101.1 3 hop\n3 192.0.2.9 9 hop\n4 203.0.113.5 30 target\n"
	nextWay   = "1 10.0.0.1 1 hop\n2 198.51.102.1 3 hop\n3 192.0.2.9 50 hop\n4 203.0.113.5 90 target\n"
)

func newNetwork(t *testing.T) *network {
	n := &network{t: t, now: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), up: true, rtt: 30, way: usualWay,
		lines: []Line{{Name: "Telecom", Gateway: "198.51.100.1"}, {Name: "Unicom", Gateway: "198.51.101.1"}}}
	n.s = service(t, probe(t, func(w http.ResponseWriter, _ *http.Request) {
		n.traces++
		fmt.Fprint(w, n.way)
	}), &n.now)
	n.s.Lines = func(context.Context, string) ([]Line, error) { return n.lines, nil }
	n.w = watch{s: n.s, tracks: map[[2]string]*track{}}
	return n
}

// goOn lets some time pass and returns what is kept after it.
func (n *network) goOn(d time.Duration) Record {
	n.t.Helper()
	for range int(d / readEvery) {
		n.now = n.now.Add(readEvery)
		rtt, loss := n.rtt, n.loss
		if _, err := n.w.step(n.t.Context(), map[string][]Reading{"ws": {{Key: "a", Address: "203.0.113.5", Up: n.up, RTTms: &rtt, Loss: &loss}}}); err != nil {
			n.t.Fatal(err)
		}
	}
	return n.s.Book.Get("ws", "a")
}

func TestAutoNormal(t *testing.T) {
	n := newNetwork(t)
	if r := n.goOn(steadyFor - time.Minute); len(r.Normals) != 0 || n.traces != 0 {
		t.Fatal("kept before it was steady")
	}
	first := n.goOn(2 * time.Minute)
	if len(first.Normals) != 1 || !first.Auto || len(first.Runs) != 0 || n.traces != 1 {
		t.Fatalf("%+v after %d traces", first, n.traces)
	}
	// Left alone for two hours; then the same way takes the place of itself.
	if n.goOn(again - 5*time.Minute); n.traces != 1 {
		t.Fatalf("%d traces", n.traces)
	}
	if r := n.goOn(10 * time.Minute); n.traces != 2 || len(r.Normals) != 1 || r.Normals[0].ID == first.Normals[0].ID {
		t.Fatalf("%+v after %d traces", r, n.traces)
	}
	// Another good way of the carrier is kept beside it, and a run over either
	// is not different. One over a third is compared with the nearest.
	n.way, n.rtt = siblings, 31
	if r := n.goOn(again + 5*time.Minute); len(r.Normals) != 2 {
		t.Fatalf("%+v", r)
	}
	target, _ := n.s.Find("ws", "a")
	for way, want := range map[string]int{usualWay: 0, siblings: 0, longWay: 3} {
		n.way = way
		n.now = n.now.Add(time.Minute)
		if _, err := n.s.Trace(t.Context(), "ws", "a"); err != nil {
			t.Fatal(err)
		}
		if v := n.s.View(t.Context(), "ws", target); v.Runs[0].Diff.First != want || !v.Auto || v.Stale {
			t.Errorf("%q: %+v", way, v.Runs[0])
		}
	}
	// A longer way is not normal, however steady it is.
	n.way, n.rtt = longWay, 90
	traces := n.traces
	if r := n.goOn(6 * time.Hour); len(r.Normals) != 2 || r.Fastest != 30 {
		t.Fatalf("%+v", r)
	}
	if got := n.traces - traces; got == 0 || got > int(6*time.Hour/retry)+1 {
		t.Errorf("%d traces in six hours", got)
	}
	// Nor is that over the line that stands in.
	n.way, n.rtt = backupWay, 30
	if r := n.goOn(6 * time.Hour); len(r.Normals) != 2 {
		t.Fatalf("%+v", r)
	}
	// The next venue: the line is gone, and what was normal with it.
	n.lines = []Line{{Name: "Telecom", Gateway: "198.51.102.1"}}
	if !n.s.View(t.Context(), "ws", target).Stale {
		t.Error("the way of the last venue is not told from today's")
	}
	n.way, n.rtt = nextWay, 90
	if r := n.goOn(time.Hour); len(r.Normals) != 1 || r.Normals[0].Line.Gateway != "198.51.102.1" || r.Fastest != 90 {
		t.Fatalf("%+v", r)
	}
	// It was slow all the time: the better one shows that.
	n.way, n.rtt = "1 10.0.0.1 1 hop\n2 198.51.102.1 3 hop\n3 192.0.2.5 20 hop\n4 203.0.113.5 30 target\n", 30
	if r := n.goOn(again + steadyFor); len(r.Normals) != 1 || r.Fastest != 30 {
		t.Fatalf("%+v", r)
	}
}

// What was marked by hand stays, and is not looked at; taken back, the server
// finds one again.
func TestAutoLeavesMarked(t *testing.T) {
	n := newNetwork(t)
	n.way = longWay
	run, err := n.s.Trace(t.Context(), "ws", "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := n.s.SetNormal("ws", "a", run.ID); err != nil {
		t.Fatal(err)
	}
	n.way = usualWay
	if r := n.goOn(5 * time.Hour); len(r.Normals) != 1 || r.Normals[0].ID != run.ID || n.traces != 1 {
		t.Fatalf("%+v after %d traces", r, n.traces)
	}
	if err := n.s.SetNormal("ws", "a", ""); err != nil {
		t.Fatal(err)
	}
	r := n.goOn(time.Minute)
	if len(r.Normals) != 1 || !r.Auto {
		t.Fatalf("%+v", r)
	}
	// One that was found can be marked, and taking back what was not marked
	// loses nothing.
	if err := n.s.SetNormal("ws", "a", ""); err != nil || len(n.s.Book.Get("ws", "a").Normals) != 1 {
		t.Fatal(err)
	}
	if err := n.s.SetNormal("ws", "a", r.Normals[0].ID); err != nil || !n.s.Book.Get("ws", "a").manual() {
		t.Fatal(err)
	}
}

// Nothing is kept of a network that is not fine.
func TestAutoOnlyWhenSteady(t *testing.T) {
	for what, c := range map[string]struct {
		set   func(*network, int)
		trace bool
	}{
		"down now and then":  {func(n *network, i int) { n.up = i%5 > 0 }, false},
		"losing pings":       {func(n *network, _ int) { n.loss = 0.05 }, false},
		"up and down":        {func(n *network, i int) { n.rtt = 30 + float64(i%4)*10 }, false},
		"not reached":        {func(n *network, _ int) { n.way = "1 10.0.0.1 1 hop\n2 - - -\n" }, true},
		"slower by the time": {func(n *network, _ int) { n.way = longWay }, true},
		"lossy by the time":  {func(n *network, _ int) { n.way = "1 203.0.113.5 30 target\n1 203.0.113.5 30 target\n1 - - -\n" }, true},
	} {
		n := newNetwork(t)
		for i := range 60 {
			c.set(n, i)
			if r := n.goOn(time.Minute); len(r.Normals) != 0 {
				t.Fatalf("%s: kept %+v", what, r)
			}
		}
		if (n.traces > 0) != c.trace || n.traces > 2 {
			t.Errorf("%s: %d traces", what, n.traces)
		}
	}
	// One ping lost in a while is nothing.
	n := newNetwork(t)
	for i := range 15 {
		n.loss = 0
		if i%5 == 0 {
			n.loss = 0.02
		}
		n.goOn(time.Minute)
	}
	if len(n.s.Book.Get("ws", "a").Normals) != 1 {
		t.Error("nothing kept")
	}
}

// Many targets take turns, one a minute.
func TestAutoTakesTurns(t *testing.T) {
	n := newNetwork(t)
	n.s.Targets = func(string) (out []Target) {
		for i := range 20 {
			out = append(out, Target{Key: fmt.Sprint(i), Address: "203.0.113.5"})
		}
		return out
	}
	rtt, loss := 30.0, 0.0
	step := func(d time.Duration) {
		for range int(d / readEvery) {
			n.now = n.now.Add(readEvery)
			var all []Reading
			for i := range 20 {
				all = append(all, Reading{Key: fmt.Sprint(i), Address: "203.0.113.5", Up: true, RTTms: &rtt, Loss: &loss})
			}
			if _, err := n.w.step(t.Context(), map[string][]Reading{"ws": all}); err != nil {
				t.Fatal(err)
			}
		}
	}
	step(steadyFor + 5*time.Minute)
	if n.traces < 5 || n.traces > 6 {
		t.Errorf("%d traces in five minutes", n.traces)
	}
	step(16 * time.Minute)
	if n.traces != 20 || len(n.s.Book.all["ws"]) != 20 {
		t.Errorf("%d traces for twenty targets", n.traces)
	}
}

// Somebody who asks does not get to hear that the server is at it itself.
func TestAskedWhileAuto(t *testing.T) {
	now := time.Now()
	asked, goOn := make(chan bool), make(chan bool)
	s := service(t, probe(t, func(w http.ResponseWriter, _ *http.Request) {
		asked <- true
		<-goOn
		fmt.Fprint(w, answer)
	}), &now)
	auto := make(chan error)
	go func() {
		_, err := s.learn(t.Context(), "ws", "a", 9)
		auto <- err
	}()
	<-asked
	if s.Busy() {
		t.Error("busy with its own")
	}
	done := make(chan error)
	go func() {
		_, err := s.Trace(t.Context(), "ws", "a")
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	goOn <- true
	if err := <-auto; err != nil {
		t.Error(err)
	}
	<-asked
	goOn <- true
	if err := <-done; err != nil {
		t.Error(err)
	}
	if r := s.Book.Get("ws", "a"); len(r.Runs) != 1 || len(r.Normals) != 1 {
		t.Errorf("%+v", r)
	}
}
