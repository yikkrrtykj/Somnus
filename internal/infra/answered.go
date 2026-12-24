package infra

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Answered remembers which of the targets nobody asked to ping have ever
// answered. The firewall and the ISP gateways are pinged because the
// configuration names them, and some never answer a ping by design: until
// the first answer such a target is "never answered", not down. After it,
// an outage is an outage, also across a restart and an apply, so the
// answers are kept in a file.
type Answered struct {
	path string

	mu   sync.Mutex
	auto map[string]map[string]bool // Workspace -> target key
	seen map[string]map[string]bool
	// unsaved: the file is behind (retried with the next Mark).
	unsaved bool
}

const (
	answeredFileMax = 4 << 20
	// maxAnswered bounds the remembered targets of one Workspace; past it
	// only the present targets are kept.
	maxAnswered = 4096
)

func answeredKey(job, address string) string { return job + "|" + address }

// NewAnswered reads path ("" keeps the answers in memory only).
func NewAnswered(path string) *Answered {
	a := &Answered{path: path, auto: map[string]map[string]bool{}, seen: map[string]map[string]bool{}}
	if path == "" {
		return a
	}
	f, err := os.Open(path)
	if err != nil {
		return a
	}
	defer f.Close()
	var m map[string][]string
	if json.NewDecoder(io.LimitReader(f, answeredFileMax)).Decode(&m) != nil {
		return a
	}
	for ws, keys := range m {
		a.seen[ws] = map[string]bool{}
		for _, k := range keys {
			a.seen[ws][k] = true
		}
	}
	return a
}

// SetAuto replaces the targets that are pinged without being asked for:
// Workspace -> targets.
func (a *Answered) SetAuto(targets map[string][]GatewayTarget) {
	if a == nil {
		return
	}
	auto := make(map[string]map[string]bool, len(targets))
	for ws, ts := range targets {
		auto[ws] = make(map[string]bool, len(ts))
		for _, t := range ts {
			auto[ws][answeredKey(t.Job, t.Address)] = true
		}
	}
	a.mu.Lock()
	a.auto = auto
	a.mu.Unlock()
}

// Silent reports whether the target has never answered and is one nobody
// asked for.
func (a *Answered) Silent(ws, job, address string) bool {
	if a == nil {
		return false
	}
	k := answeredKey(job, address)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.auto[ws][k] && !a.seen[ws][k]
}

// Seen reports whether the target has ever answered.
func (a *Answered) Seen(ws, job, address string) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.seen[ws][answeredKey(job, address)]
}

// Mark records the targets that answered now, also those written in the
// configuration: one that is dropped there is pinged on by itself. The file
// is written only when one is new.
func (a *Answered) Mark(ws string, targets []GatewayTarget) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range targets {
		k := answeredKey(t.Job, t.Address)
		if a.seen[ws][k] {
			continue
		}
		if len(a.seen[ws]) >= maxAnswered {
			for old := range a.seen[ws] {
				if !a.auto[ws][old] {
					delete(a.seen[ws], old)
				}
			}
		}
		if a.seen[ws] == nil {
			a.seen[ws] = map[string]bool{}
		}
		a.seen[ws][k] = true
		a.unsaved = true
	}
	if !a.unsaved || a.path == "" {
		return nil
	}
	if err := a.save(); err != nil {
		return err
	}
	a.unsaved = false
	return nil
}

// Forget drops what is remembered of a deleted Workspace.
func (a *Answered) Forget(ws string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen[ws] == nil {
		return
	}
	delete(a.seen, ws)
	a.unsaved = a.path != "" && a.save() != nil
}

func (a *Answered) save() error {
	m := make(map[string][]string, len(a.seen))
	for ws, keys := range a.seen {
		for k := range keys {
			m[ws] = append(m[ws], k)
		}
		sort.Strings(m[ws])
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(a.path), ".ping_answered-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), a.path)
}
