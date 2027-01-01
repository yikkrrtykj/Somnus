package routetrace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

// Codes of the errors a caller can tell from another.
const (
	ErrBusy          = "route_busy"
	ErrTooSoon       = "route_too_soon"
	ErrTargetUnknown = "route_target_unknown"
	ErrRunUnknown    = "route_run_unknown"
	ErrProbe         = "route_probe_unavailable"
)

// Error is one of them. Seconds is how long to wait (ErrTooSoon).
type Error struct {
	Code    string
	Seconds int
	Cause   error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return e.Code + ": " + e.Cause.Error()
	}
	return e.Code
}
func (e *Error) Unwrap() error { return e.Cause }

// codeOf is the code of an error that has one.
func codeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

const (
	// Longest is how long a trace may take; somnus-probe needs eight seconds
	// at most.
	Longest = 15 * time.Second
	// pause between two traces to the same address, from start to start: what
	// is on the way there should not get more than a few packets.
	pause     = 10 * time.Second
	maxAnswer = 64 << 10
)

// Service traces the targets of the Workspaces, one at a time.
type Service struct {
	// Targets and Lines are those configured now.
	Targets func(ws string) []Target
	Lines   func(ctx context.Context, ws string) ([]Line, error)
	Book    *Book
	Now     func() time.Time

	url    string
	client *http.Client

	mu      sync.Mutex
	running bool
	auto    chan struct{}        // closed when the trace nobody asked for is over
	begun   map[string]time.Time // by address
}

// New returns a service that asks somnus-probe at address (host:port).
func New(address string, book *Book) *Service {
	return &Service{Book: book, Now: time.Now, url: "http://" + address + "/v1/trace", begun: map[string]time.Time{},
		// A connection of its own: no proxy of the environment stands between.
		client: &http.Client{Timeout: Longest, Transport: &http.Transport{MaxIdleConns: 1, IdleConnTimeout: time.Minute}}}
}

// RunView is a run beside the normal way nearest to it (Diff nil: there is
// none), which is the one with the id Against.
type RunView struct {
	Run
	Against string `json:"against,omitempty"`
	Diff    *Diff  `json:"diff"`
}

// View is what is known of a target.
type View struct {
	// Normals are the normal ways, newest first. Auto: found by the server
	// itself. Stale: the address or the line has changed since.
	Normals []Run     `json:"normals"`
	Auto    bool      `json:"auto"`
	Stale   bool      `json:"stale"`
	Runs    []RunView `json:"runs"`
}

// View returns what is kept of a configured target.
func (s *Service) View(ctx context.Context, ws string, t Target) View {
	r := s.Book.Get(ws, t.Key)
	lines, err := s.Lines(ctx, ws)
	v := View{Normals: append([]Run{}, r.Normals...), Auto: !r.manual(), Stale: err == nil && r.stale(t.Address, lines), Runs: make([]RunView, 0, len(r.Runs))}
	for _, x := range r.Runs {
		rv := RunView{Run: x}
		if i := nearest(r.Normals, x); i >= 0 {
			d := Compare(r.Normals[i], x)
			rv.Against, rv.Diff = r.Normals[i].ID, &d
		}
		v.Runs = append(v.Runs, rv)
	}
	return v
}

// nearest is the normal way a run keeps to the longest, -1 without any.
func nearest(normals []Run, run Run) int {
	best, far := -1, 0
	for i, n := range normals {
		first := Compare(n, run).First
		if first == 0 {
			first = maxHops + 1
		}
		if first > far {
			best, far = i, first
		}
	}
	return best
}

// Busy reports whether a trace somebody asked for is on its way.
func (s *Service) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running && s.auto == nil
}

// begin takes the one place there is. One that nobody asked for (auto) does
// not keep anybody waiting for the address; over is when it is done.
func (s *Service) begin(address string, auto bool) (over <-chan struct{}, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return s.auto, &Error{Code: ErrBusy}
	}
	now := s.Now()
	for a, at := range s.begun {
		if d := now.Sub(at); d < 0 || d >= pause {
			delete(s.begun, a)
		}
	}
	if at, ok := s.begun[address]; ok {
		return nil, &Error{Code: ErrTooSoon, Seconds: int((pause - now.Sub(at) + time.Second - 1) / time.Second)}
	}
	s.running = true
	if auto {
		s.auto = make(chan struct{})
	} else {
		s.begun[address] = now
	}
	return nil, nil
}

func (s *Service) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.auto != nil {
		close(s.auto)
	}
	s.running, s.auto = false, nil
}

// Find returns a configured target.
func (s *Service) Find(ws, key string) (Target, bool) {
	targets := s.Targets(ws)
	i := slices.IndexFunc(targets, func(t Target) bool { return t.Key == key })
	if i < 0 {
		return Target{}, false
	}
	return targets[i], true
}

// Trace finds the way to a configured target and keeps it.
func (s *Service) Trace(ctx context.Context, ws, key string) (Run, error) {
	run, _, err := s.trace(ctx, ws, key, false)
	if err != nil {
		return Run{}, err
	}
	return run, s.Book.Add(ws, key, run)
}

func (s *Service) trace(ctx context.Context, ws, key string, auto bool) (Run, []Line, error) {
	t, ok := s.Find(ws, key)
	if !ok {
		return Run{}, nil, &Error{Code: ErrTargetUnknown}
	}
	lines, err := s.Lines(ctx, ws)
	if err != nil {
		return Run{}, nil, err
	}
	over, err := s.begin(t.Address, auto)
	if over != nil && !auto {
		// Only the server's own is in the way, and that is soon over.
		select {
		case <-over:
			_, err = s.begin(t.Address, auto)
		case <-ctx.Done():
			return Run{}, nil, ctx.Err()
		}
	}
	if err != nil {
		return Run{}, nil, err
	}
	defer s.end()
	run := Run{ID: newID(), At: s.Now().UTC().Truncate(time.Second), Name: t.Name, Address: t.Address}
	if run.Hops, err = s.ask(ctx, t.Address); err != nil {
		return Run{}, nil, err
	}
	run.LineState, run.Line = lineOf(lines, t.Address, run.Hops)
	return run, lines, nil
}

// ask has somnus-probe trace an address.
func (s *Service) ask(ctx context.Context, address string) ([]Hop, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+"?target="+url.QueryEscape(address), nil)
	if err != nil {
		return nil, err
	}
	res, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{Code: ErrProbe, Cause: err}
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		return nil, &Error{Code: ErrBusy}
	}
	if res.StatusCode != http.StatusOK {
		why, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		return nil, &Error{Code: ErrProbe, Cause: fmt.Errorf("%s: %s", res.Status, bytes.TrimSpace(why))}
	}
	hops, err := parse(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, &Error{Code: ErrProbe, Cause: err}
	}
	return hops, nil
}

// SetNormal marks a run of a configured target as its normal way, "" leaves
// that to the server again.
func (s *Service) SetNormal(ws, key, id string) error {
	if _, ok := s.Find(ws, key); !ok {
		return &Error{Code: ErrTargetUnknown}
	}
	err := s.Book.SetNormal(ws, key, id)
	if errors.Is(err, errNoRun) {
		return &Error{Code: ErrRunUnknown}
	}
	return err
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
