// Package filesd writes the controlled Prometheus file_sd directories
// (custom, infra and player Ping, SNMP and AP targets). Every directory is
// resolved once (symbolic links followed) and must not be, contain or lie
// inside a reserved directory; a path that exists but is not a regular file
// is never written through or removed.
package filesd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Publication states of one file.
const (
	Done         = "published"
	Revoked      = "revoked"
	RevokeFailed = "revoke_failed"
	NotWritten   = "not_written"            // failed before the rename: the previous file is intact
	Unconfirmed  = "durability_unconfirmed" // renamed or removed; the directory sync failed
)

// Group is one Prometheus file_sd target group.
type Group struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}

// Encode renders groups as the indented file_sd document, ending in a
// newline.
func Encode(groups []Group) ([]byte, error) {
	b, err := json.MarshalIndent(groups, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Dir is a resolved, controlled target directory.
type Dir struct {
	path string
	what string // error prefix, e.g. "player targets"
}

// Open resolves dir and refuses it unless it is an absolute directory that
// does not overlap any of forbidden. label names the directory in errors
// ("player target dir"), what prefixes file errors ("player targets").
func Open(dir, label, what string, forbidden ...string) (Dir, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return Dir{}, errors.New(label + " must be an absolute path")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Dir{}, fmt.Errorf("%s: %w", label, err)
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return Dir{}, errors.New(label + " is not a directory")
	}
	for _, f := range forbidden {
		if r, err := filepath.EvalSymlinks(f); err == nil {
			f = r
		}
		if Within(real, f) || Within(f, real) {
			return Dir{}, errors.New(label + " must not overlap a reserved target directory")
		}
	}
	return Dir{path: real, what: what}, nil
}

// Within reports whether p is base or inside it.
func Within(p, base string) bool {
	rel, err := filepath.Rel(base, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// HashName is prefix + the first 8 bytes of sha256(key) in hex + ".json":
// the file name of one Workspace, which no configuration can choose.
func HashName(prefix, key string) string {
	h := sha256.Sum256([]byte(key))
	return prefix + hex.EncodeToString(h[:8]) + ".json"
}

// IsHashName reports whether name has the shape HashName gives prefix.
func IsHashName(name, prefix string) bool {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	hexPart, ok := strings.CutSuffix(rest, ".json")
	if !ok || len(hexPart) != 16 {
		return false
	}
	return strings.Trim(hexPart, "0123456789abcdef") == ""
}

// Digest is the hex sha256 of a published body.
func Digest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// Path is the resolved directory ("" for the zero Dir).
func (d Dir) Path() string { return d.path }

// File is the path of name in d.
func (d Dir) File(name string) string { return filepath.Join(d.path, name) }

// Write atomically replaces name with body (temporary file in the same
// directory, fsync, rename, directory fsync) and returns its state.
func (d Dir) Write(name string, body []byte) (string, error) {
	path := d.File(name)
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return NotWritten, fmt.Errorf("%s: existing path %s is not a regular file", d.what, name)
	}
	f, err := os.CreateTemp(d.path, ".somnus-filesd-*.tmp")
	if err != nil {
		return NotWritten, fmt.Errorf("%s: create: %w", d.what, err)
	}
	tmp := f.Name()
	if err := writeClose(f, body); err != nil {
		_ = os.Remove(tmp)
		return NotWritten, fmt.Errorf("%s: write: %w", d.what, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return NotWritten, fmt.Errorf("%s: rename: %w", d.what, err)
	}
	if err := d.sync(); err != nil {
		return Unconfirmed, err
	}
	return Done, nil
}

func writeClose(f *os.File, body []byte) error {
	_, err := f.Write(body)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Remove deletes name and syncs the directory. A missing file is Revoked.
func (d Dir) Remove(name string) (string, error) {
	removed, err := d.remove(name)
	if err != nil {
		return RevokeFailed, err
	}
	if removed {
		if err := d.sync(); err != nil {
			return Unconfirmed, err
		}
	}
	return Revoked, nil
}

func (d Dir) remove(name string) (bool, error) {
	path := d.File(name)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: stat: %w", d.what, err)
	}
	if !st.Mode().IsRegular() {
		return false, fmt.Errorf("%s: existing path %s is not a regular file", d.what, name)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("%s: remove: %w", d.what, err)
	}
	return true, nil
}

// RemoveOrphans removes every managed file (managed(name)) not in keep,
// syncing the directory once. Errors are keyed by file name, "dir" (the
// directory could not be read) or "dir_sync".
func (d Dir) RemoveOrphans(managed func(string) bool, keep map[string]bool) map[string]error {
	errs := map[string]error{}
	entries, err := os.ReadDir(d.path)
	if err != nil {
		errs["dir"] = err
		return errs
	}
	removedAny := false
	for _, e := range entries {
		name := e.Name()
		if !managed(name) || keep[name] {
			continue
		}
		removed, err := d.remove(name)
		if err != nil {
			errs[name] = err
		}
		removedAny = removedAny || removed
	}
	if removedAny {
		if err := d.sync(); err != nil {
			errs["dir_sync"] = err
		}
	}
	return errs
}

func (d Dir) sync() error {
	dh, err := os.Open(d.path)
	if err != nil {
		return err
	}
	defer dh.Close()
	return dh.Sync()
}

// Joined returns the errors of RemoveOrphans as one error.
func Joined(errs map[string]error) error {
	var out []error
	for _, k := range slices.Sorted(maps.Keys(errs)) {
		out = append(out, errs[k])
	}
	return errors.Join(out...)
}

// JobFile is the file of one Prometheus job and Workspace: somnus-<job>-<hash>.json.
func JobFile(job, ws string) string { return HashName("somnus-"+job+"-", ws) }

// SyncJobs writes JobFile(job, ws) for every Workspace and job whose render
// returns a body, removes it where render returns none, then removes every
// other managed file of jobs (Workspaces or jobs no longer active).
func (d Dir) SyncJobs(jobs, workspaces []string, render func(ws, job string) ([]byte, error)) error {
	keep := map[string]bool{}
	var errs []error
	for _, ws := range workspaces {
		for _, job := range jobs {
			name := JobFile(job, ws)
			body, err := render(ws, job)
			switch {
			case err != nil:
				errs = append(errs, err)
				keep[name] = true // a render failure leaves the previous file in place
			case body == nil:
				if _, err := d.Remove(name); err != nil {
					errs = append(errs, err)
				}
			default:
				keep[name] = true
				if _, err := d.Write(name, body); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	managed := func(name string) bool {
		return slices.ContainsFunc(jobs, func(job string) bool { return IsHashName(name, "somnus-"+job+"-") })
	}
	return errors.Join(append(errs, Joined(d.RemoveOrphans(managed, keep)))...)
}
