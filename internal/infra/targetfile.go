package infra

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"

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

// The target file holds addresses only (its labels end up on every series).
// Who has them is kept beside it, in a file Prometheus does not read, so that
// after a restart without the controller the APs still have their names.
func (d TargetDir) keptPath(ws string) string {
	return strings.TrimSuffix(d.name(ws), ".json") + ".aps"
}

// Keep stores the APs of set for Recover.
func (d TargetDir) Keep(ws string, set APTargetSet) error {
	body, err := json.Marshal(set.Targets)
	if err != nil {
		return err
	}
	_, err = d.d.Write(d.keptPath(ws), body)
	return err
}

// kept are the APs stored by Keep, by address.
func (d TargetDir) kept(ws string) map[string]APTarget {
	out := map[string]APTarget{}
	path := d.d.File(d.keptPath(ws))
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() || st.Size() > maxTargetFileBytes {
		return out
	}
	body, err := os.ReadFile(path)
	var list []APTarget
	if err != nil || json.Unmarshal(body, &list) != nil {
		return out
	}
	for _, t := range list {
		if normalizeMAC(t.MAC) != "" {
			// What the controller said of it then says nothing about now.
			t.Online, t.Clients = nil, nil
			out[t.IP] = t
		}
	}
	return out
}

// Recover reads the Workspace's file left by a previous run. The targets
// are held (state stale, last success = the file's modification time),
// never current: the next successful controller read replaces them.
func (d TargetDir) Recover(ws string) (APTargetSet, bool) {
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
	var groups []filesd.Group
	if err := json.Unmarshal(body, &groups); err != nil {
		return APTargetSet{}, false
	}
	set := APTargetSet{Targets: []APTarget{}, Excluded: map[string]int{}, State: "stale", SourceError: "recovered_after_restart",
		LastSuccess: stamp(st.ModTime().UTC()), PublishedAt: stamp(st.ModTime().UTC())}
	kept := d.kept(ws)
	for _, g := range groups {
		for _, t := range g.Targets {
			if ip, ok := ipv4(t); ok {
				ap, known := kept[ip]
				if !known {
					ap = APTarget{IP: ip, MAC: "recovered:" + ip}
				}
				set.Targets = append(set.Targets, ap)
			}
		}
	}
	return set, true
}
