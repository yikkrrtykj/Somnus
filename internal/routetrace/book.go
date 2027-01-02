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
	// maxRuns are kept of a target, and its normal ways beside them.
	maxRuns    = 20
	maxNormals = 4
	// maxTargets of one Workspace keep their runs, the ones traced last.
	maxTargets  = 100
	bookFileMax = 64 << 20
)

// Record is what is kept of a target.
type Record struct {
	// Normals are its normal ways, newest first: one marked by hand, or those
	// the server found itself (Auto). Fastest is the latency of the fastest
	// it ever found, in milliseconds.
	Normals []Run   `json:"normals,omitempty"`
	Auto    bool    `json:"auto,omitempty"`
	Fastest float64 `json:"fastest,omitempty"`
	// Runs are the latest, newest first.
	Runs []Run `json:"runs"`
}

// manual: the normal way was marked by hand.
func (r Record) manual() bool { return len(r.Normals) > 0 && !r.Auto }

func (r Record) last() time.Time {
	var at time.Time
	for _, of := range [][]Run{r.Runs, r.Normals} {
		if len(of) > 0 && of[0].At.After(at) {
			at = of[0].At
		}
	}
	return at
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
	r.Runs, r.Normals = slices.Clone(r.Runs), slices.Clone(r.Normals)
	return r
}

// errUnchanged has change leave everything as it is, which is no failure.
var errUnchanged = errors.New("unchanged")

// change applies f to the record of a target and writes the file. When that
// fails nothing was changed.
func (b *Book) change(ws, key string, f func(*Record) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.all[ws][key]
	r.Runs, r.Normals = slices.Clone(r.Runs), slices.Clone(r.Normals)
	if err := f(&r); err == errUnchanged {
		return nil
	} else if err != nil {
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

// SetNormal marks one of the runs kept as the only normal one. With "" the
// mark is taken back, and the server finds the normal ways itself again.
func (b *Book) SetNormal(ws, key, id string) error {
	return b.change(ws, key, func(r *Record) error {
		of := slices.Concat(r.Runs, r.Normals)
		i := slices.IndexFunc(of, func(x Run) bool { return x.ID == id })
		switch {
		case id != "" && i < 0:
			return errNoRun
		case id != "":
			r.Normals = []Run{of[i]}
		case r.manual():
			r.Normals = nil
		default:
			return errUnchanged
		}
		r.Auto, r.Fastest = false, 0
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
