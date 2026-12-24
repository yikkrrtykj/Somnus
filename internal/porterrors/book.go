// Package porterrors remembers the error counters of the ports that counted
// errors lately, so that a page can say what kind of errors they were.
package porterrors

import (
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

// Read is what the counters of a port stood at. Kinds are the ones the
// switch answers for (internal/ingest/snmp ReadPortErrors).
type Read struct {
	At    time.Time         `json:"at"`
	In    uint64            `json:"in"`
	Out   uint64            `json:"out"`
	Kinds map[string]uint64 `json:"kinds,omitempty"`
}

func (r Read) same(x Read) bool {
	return r.In == x.In && r.Out == x.Out && maps.Equal(r.Kinds, x.Kinds)
}

const (
	// PerDevice bounds the ports of one switch that are read, those with
	// the newest errors first.
	PerDevice = 8
	// A port is read once a minute while its errors are fresh; later, only
	// now and then, for the counters to compare the next errors with.
	freshFor   = 15 * time.Minute
	freshEvery = time.Minute
	laterEvery = 10 * time.Minute
	// watchFor: a port without errors for a day is not read any more.
	watchFor = 24 * time.Hour

	keepReads = 8 * 24 * time.Hour // the pages look back a week
	maxReads  = 500                // of one port
	saveEvery = 5 * time.Minute
	fileMax   = 32 << 20
)

type port struct {
	Device string    `json:"device"`
	Last   time.Time `json:"last"` // the newest errors
	Reads  []Read    `json:"reads,omitempty"`
	tried  time.Time
}

// Book keeps the reads, across restarts.
type Book struct {
	path string

	mu    sync.Mutex
	all   map[string]map[string]*port // by Workspace and port
	saved time.Time
	dirty bool
}

// New reads path ("" keeps it in memory only).
func New(path string) *Book {
	b := &Book{path: path, all: map[string]map[string]*port{}}
	if path == "" {
		return b
	}
	f, err := os.Open(path)
	if err != nil {
		return b
	}
	defer f.Close()
	var m map[string]map[string]*port
	if json.NewDecoder(io.LimitReader(f, fileMax)).Decode(&m) != nil {
		return b
	}
	for ws, ports := range m {
		b.all[ws] = map[string]*port{}
		for id, p := range ports {
			if p != nil {
				b.all[ws][id] = p
			}
		}
	}
	return b
}

// Seen notes that a port counts errors now.
func (b *Book) Seen(ws, device, id string, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.all[ws] == nil {
		b.all[ws] = map[string]*port{}
	}
	p := b.all[ws][id]
	if p == nil {
		p = &port{}
		b.all[ws][id] = p
	}
	p.Device, p.Last, b.dirty = device, now, true
}

// Due are the ports to read now, by device, and counts them as read.
func (b *Book) Due(ws string, now time.Time) map[string][]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	by := map[string][]string{}
	for id, p := range b.all[ws] {
		if now.Sub(p.Last) <= watchFor {
			by[p.Device] = append(by[p.Device], id)
		}
	}
	out := map[string][]string{}
	for dev, ids := range by {
		sort.Slice(ids, func(i, j int) bool {
			x, y := b.all[ws][ids[i]].Last, b.all[ws][ids[j]].Last
			return x.After(y) || x.Equal(y) && ids[i] < ids[j]
		})
		for _, id := range ids[:min(len(ids), PerDevice)] {
			p := b.all[ws][id]
			every := laterEvery
			if now.Sub(p.Last) <= freshFor {
				every = freshEvery
			}
			if now.Sub(p.tried) >= every {
				p.tried = now
				out[dev] = append(out[dev], id)
			}
		}
	}
	return out
}

// Add files a read. Of reads that say the same, the first and the last stay.
func (b *Book) Add(ws, id string, r Read) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.all[ws][id]
	if p == nil {
		return
	}
	n := len(p.Reads)
	if n > 1 && r.same(p.Reads[n-1]) && r.same(p.Reads[n-2]) {
		p.Reads[n-1].At = r.At
	} else {
		p.Reads = append(p.Reads, r)
	}
	for len(p.Reads) > maxReads || r.At.Sub(p.Reads[0].At) > keepReads {
		p.Reads = p.Reads[1:]
	}
	b.dirty = true
}

// Between returns the reads of a period, with the one before and the one
// after it, oldest first.
func (b *Book) Between(ws, id string, from, to time.Time) []Read {
	out := []Read{}
	if b == nil {
		return out
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.all[ws][id]
	if p == nil {
		return out
	}
	i := sort.Search(len(p.Reads), func(i int) bool { return p.Reads[i].At.After(from) })
	j := sort.Search(len(p.Reads), func(i int) bool { return p.Reads[i].At.After(to) })
	return append(out, slices.Clone(p.Reads[max(i-1, 0):min(j+1, len(p.Reads))])...)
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
	delete(b.all, ws)
	b.dirty = true
	return b.save(time.Now())
}

// Save writes the file, now and then unless all is set.
func (b *Book) Save(now time.Time, all bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.dirty || !all && now.Sub(b.saved) < saveEvery {
		return nil
	}
	for _, ports := range b.all {
		maps.DeleteFunc(ports, func(_ string, p *port) bool { return now.Sub(p.Last) > keepReads })
	}
	return b.save(now)
}

func (b *Book) save(now time.Time) error {
	b.saved = now
	if b.path == "" {
		b.dirty = false
		return nil
	}
	raw, err := json.Marshal(b.all)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(b.path), ".port-errors-*")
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
	b.dirty = err != nil
	return err
}
