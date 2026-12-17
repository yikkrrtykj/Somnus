package ping

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/filesd"
)

// StandaloneInfraJobs lists the six infrastructure ICMP Blackbox jobs written
// to Prometheus file_sd in Standalone deployments (E-R01). AP ICMP targets
// (infra-ap-ping), player targets (player-ping), and custom targets
// (custom-ping) are explicitly excluded so AP auto-publication stays OFF and
// player/custom domains remain cleanly separated.
var StandaloneInfraJobs = []string{
	"infra-core-ping",
	"infra-dist-ping",
	"infra-fw-ping",
	"infra-fw-unit-ping",
	"infra-isp-ping",
	"infra-srv-ping",
}

var standaloneInfraJobSet = func() map[string]bool {
	m := make(map[string]bool, len(StandaloneInfraJobs))
	for _, j := range StandaloneInfraJobs {
		m[j] = true
	}
	return m
}()

var v1InfraOverlapDirs = []string{"/etc/prometheus/targets/custom", "/etc/prometheus/targets/topology", "/var/lib/docker/volumes"}

// InfraTargetDir is a controlled directory where Standalone Monitor V2 writes
// per-Workspace infrastructure ICMP file_sd JSON files for Blackbox scraping.
type InfraTargetDir struct{ d filesd.Dir }

// OpenInfraTargetDir resolves symlinks and ensures dir is safe and non-overlapping
// with V1 target directories.
func OpenInfraTargetDir(dir string) (InfraTargetDir, error) {
	if strings.Contains(dir, "librenms+grafana") {
		return InfraTargetDir{}, errors.New("infra ping target dir must not be inside librenms+grafana")
	}
	d, err := filesd.Open(dir, "infra ping target dir", "infra targets", v1InfraOverlapDirs...)
	return InfraTargetDir{d}, err
}

// FilePath returns the controlled file_sd JSON path for (job, workspace).
func (d InfraTargetDir) FilePath(job, ws string) string { return d.d.File(filesd.JobFile(job, ws)) }

type infraFileSDGroup struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}

// RenderInfraFileSD renders deterministic Prometheus file_sd JSON for targets
// in one Standalone infra job. Non-infra jobs (including infra-ap-ping,
// player-ping, and custom-ping) are filtered out.
func RenderInfraFileSD(ws, job string, targets []TargetFile) ([]byte, error) {
	if !standaloneInfraJobSet[job] {
		return nil, fmt.Errorf("job %q is not an allowed standalone infra ping job", job)
	}
	type item struct {
		addr string
		name string
	}
	seen := map[string]bool{}
	var items []item
	for _, t := range targets {
		if t.Job != job || t.Address == "" {
			continue
		}
		if seen[t.Address] {
			continue
		}
		seen[t.Address] = true
		name := t.Name
		if name == "" {
			name = t.Address
		}
		items = append(items, item{addr: t.Address, name: name})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].name != items[j].name {
			return items[i].name < items[j].name
		}
		return items[i].addr < items[j].addr
	})
	groups := make([]infraFileSDGroup, 0, len(items))
	for _, it := range items {
		groups = append(groups, infraFileSDGroup{
			Targets: []string{it.addr},
			Labels: map[string]string{
				"display_name":        it.name,
				"__meta_workspace_id": ws,
			},
		})
	}
	b, err := json.MarshalIndent(groups, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Sync atomically writes file_sd target files for all active Workspaces'
// Standalone infra ICMP jobs, refuses infra-ap-ping, and removes stale/orphan
// managed files for Workspaces or jobs that are no longer active.
func (d InfraTargetDir) Sync(cfgs []Config) error {
	byWS := make(map[string]Config, len(cfgs))
	wss := make([]string, 0, len(cfgs))
	for _, cfg := range cfgs {
		byWS[cfg.WorkspaceID] = cfg
		wss = append(wss, cfg.WorkspaceID)
	}
	return d.d.SyncJobs(StandaloneInfraJobs, wss, func(ws, job string) ([]byte, error) {
		var filtered []TargetFile
		for _, t := range byWS[ws].Targets {
			if t.Job == job {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) == 0 {
			return nil, nil
		}
		return RenderInfraFileSD(ws, job, filtered)
	})
}
