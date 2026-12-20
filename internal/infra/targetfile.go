package infra

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/filesd"
)

// AP target files (B2-R05). Every Workspace publishes to its own file in
// one controlled directory (the application's infra_ap_target_dir): the
// file name is derived from the Workspace ID, so no configuration can
// name another Workspace's or the V1 generator's file. The directory is
// resolved once (symbolic links followed) and must not be, contain or
// lie inside the V1 topology target directory, so no alias reaches a
// file V1 owns. A path that exists but is not a regular file (a link, a
// directory) is never written through.

// TargetDir is a resolved, controlled AP target directory.
type TargetDir struct{ d filesd.Dir }

// maxTargetFileBytes bounds a target file read back at start.
const maxTargetFileBytes = 4 << 20

// OpenTargetDir resolves and checks dir.
func OpenTargetDir(dir string) (TargetDir, error) {
	d, err := filesd.Open(dir, "ap target dir", "ap targets", V1APTargetDir)
	return TargetDir{d}, err
}

func (d TargetDir) name(ws string) string { return filesd.HashName("ap-targets-", ws) }

// Path is the Workspace's own target file.
func (d TargetDir) Path(ws string) string { return d.d.File(d.name(ws)) }

// Exists reports whether the Workspace's target file exists in d.
func (d TargetDir) Exists(ws string) bool {
	if d.d.Path() == "" || ws == "" {
		return false
	}
	fi, err := os.Lstat(d.Path(ws))
	return err == nil && fi.Mode().IsRegular()
}

// Publish results.
const (
	PublishDone        = filesd.Done
	PublishNotWritten  = filesd.NotWritten  // failed before the rename: the previous file is intact
	PublishUnconfirmed = filesd.Unconfirmed // renamed, the directory sync failed: visible, may not survive a crash
)

// Publish atomically replaces the Workspace's file with set (temporary
// file in the same directory, fsync, rename, directory fsync).
func (d TargetDir) Publish(ws string, set APTargetSet) (string, error) {
	body, err := FileSD(set)
	if err != nil {
		return PublishNotWritten, err
	}
	return d.d.Write(d.name(ws), body)
}

// Holds reports whether the Workspace's file already contains exactly what
// Publish would write for set, so an unchanged retirement is not rewritten
// (and Prometheus not notified) on every refresh.
func (d TargetDir) Holds(ws string, set APTargetSet) bool {
	if !d.Exists(ws) {
		return false
	}
	want, err := FileSD(set)
	if err != nil {
		return false
	}
	f, err := os.Open(d.Path(ws))
	if err != nil {
		return false
	}
	defer f.Close()
	got, err := io.ReadAll(io.LimitReader(f, int64(len(want))+1))
	return err == nil && bytes.Equal(got, want)
}

// Recover reads the Workspace's file left by a previous run. The targets
// are held (state stale, last success = the file's modification time),
// never current: the next successful controller read replaces them; once
// older than APTargetMaxStale they are expired.
func (d TargetDir) Recover(ws string, now time.Time) (APTargetSet, bool) {
	path := d.Path(ws)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxTargetFileBytes {
		return APTargetSet{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return APTargetSet{}, false
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxTargetFileBytes))
	if err != nil {
		return APTargetSet{}, false
	}
	var groups []struct {
		Targets []string `json:"targets"`
	}
	if err := json.Unmarshal(body, &groups); err != nil {
		return APTargetSet{}, false
	}
	set := APTargetSet{Targets: []APTarget{}, Excluded: map[string]int{}, State: "stale", SourceError: "recovered_after_restart",
		LastSuccess: stamp(st.ModTime().UTC()), PublishedAt: stamp(st.ModTime().UTC())}
	for _, g := range groups {
		for _, t := range g.Targets {
			if ip, ok := ipv4(t); ok {
				set.Targets = append(set.Targets, APTarget{IP: ip, MAC: "recovered:" + ip})
			}
		}
	}
	if now.Sub(st.ModTime()) > APTargetMaxStale {
		set.State = "expired"
	}
	return set, true
}
