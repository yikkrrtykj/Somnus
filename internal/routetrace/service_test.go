package routetrace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const answer = "1 10.0.0.1 1 hop\n2 203.0.113.5 9 target\n"

// probe stands in for somnus-probe.
func probe(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) string {
	s := httptest.NewServer(http.HandlerFunc(answer))
	t.Cleanup(s.Close)
	return strings.TrimPrefix(s.URL, "http://")
}

func service(t *testing.T, address string, now *time.Time) *Service {
	s := New(address, NewBook(filepath.Join(t.TempDir(), "route_traces.json")))
	s.Now = func() time.Time { return *now }
	s.Targets = func(ws string) []Target {
		if ws != "ws" {
			return nil
		}
		return []Target{{Key: "a", Name: "Game", Address: "203.0.113.5"}, {Key: "b", Name: "DNS", Address: "203.0.113.6"}}
	}
	s.Lines = func(context.Context, string) ([]Line, error) { return []Line{{Name: "telecom"}}, nil }
	return s
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return fmt.Sprint(err)
}

func TestTrace(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 5, time.UTC)
	s := service(t, probe(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/trace" || r.URL.Query().Get("target") != "203.0.113.5" {
			t.Errorf("asked %s %s", r.Method, r.URL)
		}
		fmt.Fprint(w, answer)
	}), &now)
	run, err := s.Trace(t.Context(), "ws", "a")
	if err != nil || run.Name != "Game" || run.LineState != LineOnly || run.Line.Name != "telecom" || len(run.Hops) != 2 {
		t.Fatalf("%+v %v", run, err)
	}
	if _, err := s.Trace(t.Context(), "ws", "a"); code(err) != ErrTooSoon || err.(*Error).Seconds != 10 {
		t.Fatalf("again at once: %v", err)
	}
	for _, x := range [][2]string{{"ws", "203.0.113.9"}, {"other", "a"}} {
		if _, err := s.Trace(t.Context(), x[0], x[1]); code(err) != ErrTargetUnknown {
			t.Errorf("%v: %v", x, err)
		}
		if err := s.SetNormal(x[0], x[1], ""); code(err) != ErrTargetUnknown {
			t.Errorf("%v: %v", x, err)
		}
	}
	view := func() View {
		at, _ := s.Find("ws", "a")
		return s.View(t.Context(), "ws", at)
	}
	if v := view(); len(v.Normals) != 0 || !v.Auto || len(v.Runs) != 1 || v.Runs[0].Diff != nil {
		t.Fatalf("%+v", v)
	}
	if err := s.SetNormal("ws", "a", "nope"); code(err) != ErrRunUnknown {
		t.Fatal(err)
	}
	if err := s.SetNormal("ws", "a", run.ID); err != nil {
		t.Fatal(err)
	}
	// The normal one stays when twenty others have come, and a restart.
	for range maxRuns + 1 {
		now = now.Add(pause)
		if _, err := s.Trace(t.Context(), "ws", "a"); err != nil {
			t.Fatal(err)
		}
	}
	s.Book = NewBook(s.Book.path)
	v := view()
	if len(v.Normals) != 1 || v.Normals[0].ID != run.ID || v.Auto || v.Stale || v.Runs[0].Against != run.ID || len(v.Runs) != maxRuns || v.Runs[0].At != now.Truncate(time.Second) || v.Runs[0].Diff == nil || v.Runs[maxRuns-1].ID == run.ID {
		t.Fatalf("%+v", v)
	}
	if err := s.SetNormal("ws", "a", ""); err != nil || len(view().Normals) != 0 || !view().Auto {
		t.Fatal("the normal one is still there", err)
	}
	if err := s.Book.Forget("ws"); err != nil || len(view().Runs) != 0 {
		t.Fatal("a deleted event is still there", err)
	}
}

func TestOneAtATime(t *testing.T) {
	now := time.Now()
	asked, go_on := make(chan bool), make(chan bool)
	s := service(t, probe(t, func(w http.ResponseWriter, _ *http.Request) {
		asked <- true
		<-go_on
		fmt.Fprint(w, answer)
	}), &now)
	done := make(chan error)
	go func() {
		_, err := s.Trace(t.Context(), "ws", "a")
		done <- err
	}()
	<-asked
	if _, err := s.Trace(t.Context(), "ws", "b"); code(err) != ErrBusy || !s.Busy() {
		t.Error(err)
	}
	go_on <- true
	if err := <-done; err != nil || s.Busy() {
		t.Error(err)
	}
	// One that is called off leaves the place to the next.
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		_, err := s.Trace(ctx, "ws", "b")
		done <- err
	}()
	<-asked
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) || s.Busy() {
		t.Error(err)
	}
	go_on <- true
}

func TestProbeFails(t *testing.T) {
	for what, c := range map[string]struct {
		answer http.HandlerFunc
		want   string
	}{
		"older":  {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, ErrProbe},
		"busy":   {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(409) }, ErrBusy},
		"broken": {func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "1 x\n") }, ErrProbe},
		"gone":   {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, ErrProbe},
	} {
		now := time.Now()
		s := service(t, probe(t, c.answer), &now)
		if _, err := s.Trace(t.Context(), "ws", "a"); code(err) != c.want || len(s.Book.Get("ws", "a").Runs) != 0 {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestBook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := NewBook(path)
	at := time.Now()
	for i := range maxTargets + 3 {
		if err := b.Add("ws", fmt.Sprint(i), Run{ID: "r", At: at.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.all["ws"]) != maxTargets || len(b.Get("ws", "2").Runs) != 0 || len(b.Get("ws", "3").Runs) != 1 {
		t.Fatalf("%d targets", len(b.all["ws"]))
	}
	// What cannot be written is not claimed to be kept.
	b.path = filepath.Join(path, "nowhere")
	if err := b.Add("ws", "3", Run{ID: "new"}); err == nil || len(b.Get("ws", "3").Runs) != 1 {
		t.Fatal("kept without a file")
	}
	var none *Book
	if none.Forget("ws") != nil {
		t.Fatal("no book")
	}
}
