package ping

import (
	"errors"
	"os"
	"sort"
	"strconv"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/filesd"
)

// V1 owns these target directories; the V2 custom target directory never
// is, contains or lies inside one of them, so no configuration can
// overwrite a V1 file (custom_targets.json, the topology files).
var v1TargetDirs = []string{"/etc/prometheus/targets/custom", "/etc/prometheus/targets/topology"}

// TargetDir is a resolved, controlled custom Ping target directory.
type TargetDir struct{ d filesd.Dir }

const customFilePrefix = "v2-custom-ping-"

// OpenTargetDir resolves and checks dir.
func OpenTargetDir(dir string) (TargetDir, error) {
	d, err := filesd.Open(dir, "custom ping target dir", "custom targets", v1TargetDirs...)
	return TargetDir{d}, err
}

// Path is the Workspace's own file (name derived from the Workspace ID).
func (d TargetDir) Path(ws string) string { return d.d.File(filesd.HashName(customFilePrefix, ws)) }

// PublishTarget is one target of the file (V1 custom_targets.json shape).
type PublishTarget struct {
	ID, Name, Group, IP string
	Revision            int64
	Generation          int64 // 0 for IPv4 targets
	Check               Check
	// Host is the domain name an HTTP check asks for ("": the address).
	Host string
}

// FileSD renders the targets as Prometheus file_sd (V1 labels), sorted.
// __meta_workspace_id is relabelled into workspace_id by the Standalone
// Prometheus (archive scope evidence); V1-visible labels are unchanged.
func FileSD(ws string, ts []PublishTarget) ([]byte, error) {
	sort.Slice(ts, func(i, j int) bool { return ts[i].ID < ts[j].ID })
	out := make([]filesd.Group, 0, len(ts))
	for _, t := range ts {
		labels := map[string]string{
			"custom_id": t.ID, "display_name": t.Name, "custom_group": t.Group,
			"__meta_workspace_id":                      ws,
			"__meta_custom_ping_revision":              strconv.FormatInt(t.Revision, 10),
			"__meta_custom_ping_resolution_generation": strconv.FormatInt(t.Generation, 10),
		}
		// The custom-check job takes the targets with a module, custom-ping
		// the others (deploy/v2/standalone/prometheus.yml.tmpl).
		if t.Check.Service() {
			labels["__meta_check_module"], labels["__meta_check_target"] = t.Check.target(t.IP)
			if t.Host != "" && t.Check.Probe != ProbeTCP {
				labels["__meta_check_host"] = t.Host
			}
		}
		out = append(out, filesd.Group{Targets: []string{t.IP}, Labels: labels})
	}
	return filesd.Encode(out)
}

// Publish outcomes.
const (
	PublishDone         = filesd.Done
	PublishRevoked      = filesd.Revoked
	PublishRevokeFailed = filesd.RevokeFailed
	PublishNotWritten   = filesd.NotWritten  // the previous file is intact
	PublishUnconfirmed  = filesd.Unconfirmed // renamed or removed; directory sync failed
	PublishDisabled     = "disabled"
	PublishFenced       = "fenced" // a newer configuration superseded this one
)

// Prometheus consumption verdicts for published custom target files.
const (
	PromConsumedConfirmed = "confirmed"
	PromConsumedPending   = "pending"
	PromConsumedUnknown   = "unknown"
	PromConsumedDisabled  = "disabled"
)

// PublicationStatus separates resolution acceptance, file publication,
// durability confirmation, Prometheus consumption, and retry state.
type PublicationStatus struct {
	State                string `json:"state"`
	ResolutionAccepted   bool   `json:"resolution_accepted"`
	FilePublished        bool   `json:"file_published"`
	DurabilityConfirmed  bool   `json:"durability_confirmed"`
	PrometheusConsumed   string `json:"prometheus_consumed"`
	NewGenerationSampled bool   `json:"new_generation_sampled"`
	RetryPending         bool   `json:"retry_pending"`
	LastError            string `json:"last_error,omitempty"`
	LastAttemptAt        string `json:"last_attempt_at,omitempty"`
	LastSuccessAt        string `json:"last_success_at,omitempty"`
	FileDigest           string `json:"file_digest,omitempty"`
}

func bodyDigest(body []byte) string { return filesd.Digest(body) }

// Exists reports whether the Workspace's controlled custom target file
// currently exists on disk.
func (d TargetDir) Exists(ws string) (bool, error) {
	_, err := os.Lstat(d.Path(ws))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Remove deletes the Workspace's controlled custom target file and syncs the
// parent directory. Missing files return PublishRevoked with nil error.
func (d TargetDir) Remove(ws string) (string, error) {
	return d.d.Remove(filesd.HashName(customFilePrefix, ws))
}

// RevokeOrphans removes any managed v2-custom-ping-*.json file whose workspace
// is not in keepWS (e.g. removed before a restart), syncing the directory once.
func (d TargetDir) RevokeOrphans(keepWS []string) map[string]error {
	keep := make(map[string]bool, len(keepWS))
	for _, ws := range keepWS {
		keep[filesd.HashName(customFilePrefix, ws)] = true
	}
	return d.d.RemoveOrphans(func(n string) bool { return filesd.IsHashName(n, customFilePrefix) }, keep)
}

// Publish atomically replaces the Workspace's file (temporary file in the
// same directory, fsync, rename, directory fsync).
func (d TargetDir) Publish(ws string, ts []PublishTarget) (string, error) {
	body, err := FileSD(ws, ts)
	if err != nil {
		return PublishNotWritten, err
	}
	return d.d.Write(filesd.HashName(customFilePrefix, ws), body)
}
