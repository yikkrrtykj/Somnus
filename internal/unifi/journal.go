package unifi

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// What happened to an AP, as told by the list of APs that is read anyway:
// the controller's own log also names phones and people, and moves between
// its versions.
const (
	APChannel  = "ap_channel" // moved to another channel
	APRestart  = "ap_restarted"
	APUpgraded = "ap_upgraded" // runs another firmware
)

// Happening is one of them. Band, From and To are those of a channel change
// (2.4, 5 or 6 GHz); From and To alone the versions of an upgrade.
type Happening struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	MAC  string    `json:"mac"`
	Name string    `json:"name"`
	Band string    `json:"band,omitempty"`
	From string    `json:"from,omitempty"`
	To   string    `json:"to,omitempty"`
}

const (
	journalAge     = 8 * 24 * time.Hour // the events page looks back a week
	journalMax     = 1000               // of one Workspace
	journalFileMax = 8 << 20
	// restartSlack: two readings of one start differ by the seconds between
	// the AP's report and the controller's clock.
	restartSlack = 90 * time.Second
	// upgradeWindow: a restart this close to an upgrade is part of it.
	upgradeWindow = 10 * time.Minute
)

// Journal keeps what happened, across restarts.
type Journal struct {
	path string

	mu      sync.Mutex
	all     map[string][]Happening // by Workspace, oldest first
	unsaved bool
}

// NewJournal reads path ("" keeps it in memory only).
func NewJournal(path string) *Journal {
	j := &Journal{path: path, all: map[string][]Happening{}}
	if path == "" {
		return j
	}
	f, err := os.Open(path)
	if err != nil {
		return j
	}
	defer f.Close()
	var m map[string][]Happening
	if json.NewDecoder(io.LimitReader(f, journalFileMax)).Decode(&m) == nil && m != nil {
		j.all = m
	}
	return j
}

// Since returns what happened in ws from then on, oldest first.
func (j *Journal) Since(ws string, from time.Time) []Happening {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	list := j.all[ws]
	i := len(list)
	for i > 0 && !list[i-1].At.Before(from) {
		i--
	}
	return append([]Happening(nil), list[i:]...)
}

func (j *Journal) add(ws string, list []Happening, now time.Time) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(list) == 0 && !j.unsaved {
		return nil
	}
	for _, h := range list {
		all := j.all[ws]
		i := len(all)
		for i > 0 && all[i-1].At.After(h.At) {
			i--
		}
		j.all[ws] = append(all[:i:i], append([]Happening{h}, all[i:]...)...)
	}
	all := j.all[ws]
	for len(all) > journalMax || len(all) > 0 && now.Sub(all[0].At) > journalAge {
		all = all[1:]
	}
	j.all[ws] = all
	return j.save()
}

// Forget drops a deleted Workspace.
func (j *Journal) Forget(ws string) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.all[ws]; !ok {
		return nil
	}
	delete(j.all, ws)
	return j.save()
}

func (j *Journal) save() error {
	if j.path == "" {
		return nil
	}
	j.unsaved = true
	b, err := json.Marshal(j.all)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(j.path), ".ap-events-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), j.path)
	}
	if err == nil {
		j.unsaved = false
	}
	return err
}

// apWas is what the readings before said of an AP. A value the controller
// leaves out, as it does for an AP that is away, keeps the last one.
type apWas struct {
	channels map[string]int // by band; a second radio of a band has its own
	started  time.Time
	version  string
	upgraded time.Time
}

// compare brings was up to date with a reading and returns what changed.
// An AP that is seen for the first time tells nothing.
func compare(was map[string]*apWas, aps []AP, now time.Time) []Happening {
	var out []Happening
	for _, ap := range aps {
		w := was[ap.MAC]
		if w == nil {
			w = &apWas{channels: map[string]int{}}
			was[ap.MAC] = w
		}
		tell := func(at time.Time, kind, band, from, to string) {
			out = append(out, Happening{At: at.UTC(), Kind: kind, MAC: ap.MAC, Name: ap.Name, Band: band, From: from, To: to})
		}
		if ap.Version != "" {
			if w.version != "" && w.version != ap.Version {
				tell(now, APUpgraded, "", w.version, ap.Version)
				w.upgraded = now
			}
			w.version = ap.Version
		}
		if ap.Uptime > 0 {
			said := now
			if !ap.LastSeen.IsZero() && ap.LastSeen.Before(now) {
				said = ap.LastSeen
			}
			started := said.Add(-ap.Uptime)
			if !w.started.IsZero() && started.Sub(w.started) > restartSlack {
				if now.Sub(w.upgraded) > upgradeWindow {
					tell(started, APRestart, "", "", "")
				}
				w.started = started
			} else if w.started.IsZero() {
				w.started = started
			}
		}
		of := map[string]int{}
		for _, r := range ap.Radios {
			of[r.Band]++
			key := fmt.Sprint(r.Band, "#", of[r.Band])
			if r.Channel <= 0 {
				continue
			}
			if old := w.channels[key]; old != 0 && old != r.Channel {
				tell(now, APChannel, r.Band, fmt.Sprint(old), fmt.Sprint(r.Channel))
			}
			w.channels[key] = r.Channel
		}
	}
	return out
}
