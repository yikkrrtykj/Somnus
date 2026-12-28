package notify

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// The "seen OK" keys (GateSeen) survive a restart: a device that went down
// while the service was restarting or being upgraded still alerts. Only a
// short interruption counts. After a longer one (the venue was powered off
// over night, the next event is being set up) the devices are not expected
// to be up, and the memory starts empty as in V1.
const (
	seenRestartWindow = 15 * time.Minute
	seenSaveInterval  = 5 * time.Minute
	seenFileMax       = 8 << 20
)

type seenFile struct {
	SavedAt string   `json:"saved_at"`
	Keys    []string `json:"keys"`
}

// loadSeen returns the keys saved shortly before now.
func loadSeen(path string, now time.Time) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	if path == "" {
		return out
	}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	var m map[string]seenFile
	if json.NewDecoder(io.LimitReader(f, seenFileMax)).Decode(&m) != nil {
		return out
	}
	for ws, x := range m {
		at, err := timefmt.Parse(x.SavedAt)
		if age := now.Sub(at); err != nil || age < 0 || age > seenRestartWindow {
			continue
		}
		keys := make(map[string]bool, len(x.Keys))
		for _, k := range x.Keys {
			keys[k] = true
		}
		out[ws] = keys
	}
	return out
}

// ShiftSeen takes the times of the file back by d where they lie after now
// (the clock was set back).
func ShiftSeen(path string, now time.Time, d time.Duration) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var m map[string]seenFile
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}
	if err != nil {
		return err
	}
	for ws, x := range m {
		if at, err := timefmt.Parse(x.SavedAt); err == nil && at.After(now) {
			x.SavedAt = timefmt.Format(at.Add(-d))
			m[ws] = x
		}
	}
	return writeSeen(path, m)
}

// saveSeen replaces the file.
func saveSeen(path string, seen map[string][]string, now time.Time) error {
	m := make(map[string]seenFile, len(seen))
	for ws, keys := range seen {
		sort.Strings(keys)
		m[ws] = seenFile{SavedAt: timefmt.Format(now), Keys: keys}
	}
	return writeSeen(path, m)
}

func writeSeen(path string, m map[string]seenFile) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".alert_seen-*")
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
	return os.Rename(tmp.Name(), path)
}
