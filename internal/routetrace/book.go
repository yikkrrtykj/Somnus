package routetrace

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	// maxRuns are kept of a target, and the normal one beside them.
	maxRuns = 20
	// maxTargets of one Workspace keep their runs, the ones traced last.
	maxTargets  = 100
	bookFileMax = 64 << 20
)

// Record is what is kept of a target.
type Record struct {
	Normal *Run `json:"normal,omitempty"`
	// Runs are the latest, newest first.
	Runs []Run `json:"runs"`
}

func (r Record) last() time.Time {
	if len(r.Runs) > 0 {
		return r.Runs[0].At
	}
	if r.Normal != nil {
		return r.Normal.At
	}
	return time.Time{}
}

// Book keeps the runs across restarts, in a file beside the database: going
// back to the release before needs no older database then.
type Book struct {
	path string

	mu  sync.Mutex
	all map[string]map[string]Record // by Workspace and target key
}

// NewBook reads path ("" keeps it in memory only). One that cannot be read
// starts empty.
func NewBook(path string) *Book {
	b := &Book{path: path, all: map[string]map[string]Record{}}
	if path == "" {
		return b
	}
	f, err := os.Open(path)
	if err != nil {
		return b
	}
	defer f.Close()
	var m map[string]map[string]Record
	if json.NewDecoder(io.LimitReader(f, bookFileMax)).Decode(&m) == nil && m != nil {
		b.all = m
	}
	return b
}

// Get returns what is kept of a target. The runs are not to be changed.
func (b *Book) Get(ws, key string) Record {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.all[ws][key]
	r.Runs = slices.Clone(r.Runs)
	return r
}

// change applies f to the record of a target and writes the file. When that
// fails nothing was changed.
func (b *Book) change(ws, key string, f func(*Record) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.all[ws][key]
	r.Runs = slices.Clone(r.Runs)
	if err := f(&r); err != nil {
		return err
	}
	of := maps.Clone(b.all[ws])
	if of == nil {
		of = map[string]Record{}
	}
	of[key] = r
	for len(of) > maxTargets {
		oldest := ""
		for k, x := range of {
			if k != key && (oldest == "" || x.last().Before(of[oldest].last())) {
				oldest = k
			}
		}
		delete(of, oldest)
	}
	all := maps.Clone(b.all)
	all[ws] = of
	return b.save(all)
}

// Add keeps a run as the newest.
func (b *Book) Add(ws, key string, run Run) error {
	return b.change(ws, key, func(r *Record) error {
		r.Runs = append([]Run{run}, r.Runs[:min(len(r.Runs), maxRuns-1)]...)
		return nil
	})
}

var errNoRun = errors.New("no such run")

// SetNormal marks one of the runs kept as the normal one, "" none.
func (b *Book) SetNormal(ws, key, id string) error {
	return b.change(ws, key, func(r *Record) error {
		if id == "" {
			r.Normal = nil
			return nil
		}
		i := slices.IndexFunc(r.Runs, func(x Run) bool { return x.ID == id })
		if i < 0 {
			return errNoRun
		}
		run := r.Runs[i]
		r.Normal = &run
		return nil
	})
}

// Forget drops a deleted Workspace.
func (b *Book) Forget(ws string) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.all[ws]; !ok {
		return nil
	}
	all := maps.Clone(b.all)
	delete(all, ws)
	return b.save(all)
}

// save writes all and keeps it. Callers hold mu.
func (b *Book) save(all map[string]map[string]Record) error {
	if b.path != "" {
		raw, err := json.Marshal(all)
		if err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(b.path), ".route-traces-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		_, err = tmp.Write(raw)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), b.path)
		}
		if err != nil {
			return err
		}
	}
	b.all = all
	return nil
}
