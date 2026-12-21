package players

import (
	"encoding/json"
	"sort"
	"strconv"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/filesd"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

var v1PlayerOverlapDirs = []string{"/etc/prometheus/targets/custom", "/etc/prometheus/targets/topology"}

// TargetDir is a controlled per-Workspace Prometheus file_sd directory for player-ping targets only.
type TargetDir struct{ d filesd.Dir }

const playerFilePrefix = "v2-player-ping-"

// OpenTargetDir resolves symlinks and validates that dir is safe and does not overlap V1 target directories.
func OpenTargetDir(dir string) (TargetDir, error) {
	d, err := filesd.Open(dir, "player target dir", "player targets", v1PlayerOverlapDirs...)
	return TargetDir{d}, err
}

func (d TargetDir) name(ws string) string { return filesd.HashName(playerFilePrefix, ws) }

// Path returns the Workspace's controlled file_sd file path.
func (d TargetDir) Path(ws string) string { return d.d.File(d.name(ws)) }

// PublicationStatus reports the last controlled player target file publication result.
type PublicationStatus struct {
	State               string `json:"state"`
	FilePublished       bool   `json:"file_published"`
	DurabilityConfirmed bool   `json:"durability_confirmed"`
	TargetsCount        int    `json:"targets_count"`
	LastError           string `json:"last_error,omitempty"`
	LastAttemptAt       string `json:"last_attempt_at,omitempty"`
	LastSuccessAt       string `json:"last_success_at,omitempty"`
	FileDigest          string `json:"file_digest,omitempty"`
}

// FileSD renders validated player-ping targets only (never AP targets) as deterministic file_sd JSON.
func FileSD(ws string, ts []ping.Target) ([]byte, error) {
	var filtered []ping.Target
	for _, t := range ts {
		if !isPlayerTarget(t) {
			continue
		}
		filtered = append(filtered, t)
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Team != filtered[j].Team {
			return filtered[i].Team < filtered[j].Team
		}
		if filtered[i].Seat != filtered[j].Seat {
			return filtered[i].Seat < filtered[j].Seat
		}
		if filtered[i].Network != filtered[j].Network {
			return filtered[i].Network < filtered[j].Network
		}
		return filtered[i].Address < filtered[j].Address
	})
	type group struct {
		Targets []string          `json:"targets"`
		Labels  map[string]string `json:"labels"`
	}
	out := make([]group, 0, len(filtered))
	for _, t := range filtered {
		out = append(out, group{
			Targets: []string{t.Address},
			Labels: map[string]string{
				"job":                 infra.PlayerPingJob,
				"team":                strconv.Itoa(t.Team),
				"seat":                strconv.Itoa(t.Seat),
				"network":             t.Network,
				"__meta_workspace_id": ws,
			},
		})
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Publish atomically replaces ws's player target file (or removes it when empty).
func (d TargetDir) Publish(ws string, ts []ping.Target) (string, string, error) {
	var count int
	for _, t := range ts {
		if isPlayerTarget(t) {
			count++
		}
	}
	if count == 0 {
		st, err := d.Remove(ws)
		return st, "", err
	}
	body, err := FileSD(ws, ts)
	if err != nil {
		return ping.PublishNotWritten, "", err
	}
	st, err := d.d.Write(d.name(ws), body)
	if st == ping.PublishNotWritten {
		return st, "", err
	}
	return st, filesd.Digest(body), err
}

// Remove deletes ws's controlled player target file and fsyncs the directory.
func (d TargetDir) Remove(ws string) (string, error) { return d.d.Remove(d.name(ws)) }

// RevokeOrphans removes any managed player target file whose workspace is no longer in keepWS.
func (d TargetDir) RevokeOrphans(keepWS []string) map[string]error {
	keep := make(map[string]bool, len(keepWS))
	for _, ws := range keepWS {
		keep[d.name(ws)] = true
	}
	return d.d.RemoveOrphans(func(n string) bool { return filesd.IsHashName(n, playerFilePrefix) }, keep)
}

// isPlayerTarget reports whether t is a player Ping target with an address.
func isPlayerTarget(t ping.Target) bool {
	return t.Job == infra.PlayerPingJob && t.Category == ping.CategoryPlayer && t.Address != ""
}
