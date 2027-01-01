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
	begun   map[string]time.Time // by address
}

// New returns a service that asks somnus-probe at address (host:port).
func New(address string, book *Book) *Service {
	return &Service{Book: book, Now: time.Now, url: "http://" + address + "/v1/trace", begun: map[string]time.Time{},
		// A connection of its own: no proxy of the environment stands between.
		client: &http.Client{Timeout: Longest, Transport: &http.Transport{MaxIdleConns: 1, IdleConnTimeout: time.Minute}}}
}

// RunView is a run beside the normal one (Diff nil: there is none).
type RunView struct {
	Run
	Diff *Diff `json:"diff"`
}

// View is what is known of a target.
type View struct {
	Normal *Run      `json:"normal"`
	Runs   []RunView `json:"runs"`
}

// View returns what is kept of a target.
func (s *Service) View(ws, key string) View {
	r := s.Book.Get(ws, key)
	v := View{Normal: r.Normal, Runs: make([]RunView, 0, len(r.Runs))}
	for _, x := range r.Runs {
		rv := RunView{Run: x}
		if r.Normal != nil {
			d := Compare(*r.Normal, x)
			rv.Diff = &d
		}
		v.Runs = append(v.Runs, rv)
	}
	return v
}

// Busy reports whether a trace is on its way.
func (s *Service) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// begin takes the one place there is.
func (s *Service) begin(address string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return &Error{Code: ErrBusy}
	}
	now := s.Now()
	for a, at := range s.begun {
		if d := now.Sub(at); d < 0 || d >= pause {
			delete(s.begun, a)
		}
	}
	if at, ok := s.begun[address]; ok {
		return &Error{Code: ErrTooSoon, Seconds: int((pause - now.Sub(at) + time.Second - 1) / time.Second)}
	}
	s.running, s.begun[address] = true, now
	return nil
}

func (s *Service) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
}

// Trace finds the way to a configured target and keeps it.
func (s *Service) Trace(ctx context.Context, ws, key string) (Run, error) {
	targets := s.Targets(ws)
	i := slices.IndexFunc(targets, func(t Target) bool { return t.Key == key })
	if i < 0 {
		return Run{}, &Error{Code: ErrTargetUnknown}
	}
	t := targets[i]
	lines, err := s.Lines(ctx, ws)
	if err != nil {
		return Run{}, err
	}
	if err := s.begin(t.Address); err != nil {
		return Run{}, err
	}
	defer s.end()
	run := Run{ID: newID(), At: s.Now().UTC().Truncate(time.Second), Name: t.Name, Address: t.Address}
	if run.Hops, err = s.ask(ctx, t.Address); err != nil {
		return Run{}, err
	}
	run.LineState, run.Line = lineOf(lines, t.Address, run.Hops)
	return run, s.Book.Add(ws, key, run)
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

// SetNormal marks a run of a configured target as the normal one, "" none.
func (s *Service) SetNormal(ws, key, id string) error {
	if !slices.ContainsFunc(s.Targets(ws), func(t Target) bool { return t.Key == key }) {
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
