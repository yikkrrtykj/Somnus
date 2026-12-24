package infra

import (
	"errors"
	"sort"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/filesd"
)

// StandaloneSNMPJobs lists the Prometheus SNMP Exporter jobs published to
// file_sd in Standalone deployments (E-R01).
var StandaloneSNMPJobs = []string{
	WANJob,       // "firewall-snmp"
	WANUptimeJob, // "infra-fw-snmp"
	HAJob,        // "infra-fw-ha-snmp"
	PortJob,      // "infra-switch-ifmib"
	UptimeJob,    // "infra-switch-snmp"
	ResourceJob,  // "infra-switch-resources"
}

var v1SNMPOverlapDirs = []string{"/etc/prometheus/targets/custom", "/etc/prometheus/targets/topology", "/var/lib/docker/volumes"}

// SNMPTargetDir is a controlled directory where Standalone Monitor V2 writes
// per-Workspace SNMP Exporter file_sd JSON files.
type SNMPTargetDir struct{ d filesd.Dir }

// OpenSNMPTargetDir resolves symlinks and validates dir does not overlap V1 dirs.
func OpenSNMPTargetDir(dir string) (SNMPTargetDir, error) {
	if strings.Contains(dir, "librenms+grafana") {
		return SNMPTargetDir{}, errors.New("infra snmp target dir must not be inside librenms+grafana")
	}
	d, err := filesd.Open(dir, "infra snmp target dir", "infra snmp targets", v1SNMPOverlapDirs...)
	return SNMPTargetDir{d}, err
}

// FilePath returns the controlled file_sd JSON path for (job, workspace).
func (d SNMPTargetDir) FilePath(job, ws string) string { return d.d.File(filesd.JobFile(job, ws)) }

type snmpFileSDTarget struct {
	addr string
	name string
	// firewall: published for one of the firewall's jobs.
	firewall bool
}

// SNMPAuthLabel names the exporter auth of a target; without it the job's
// default auth is used. Prometheus drops the label after relabelling.
const SNMPAuthLabel = "__meta_snmp_auth"

// SNMPAuth names the exporter auth an address is read with ("" is the
// default one).
type SNMPAuth func(ws, address string, firewall bool) string

func extractSNMPJobTargets(c Config) map[string][]snmpFileSDTarget {
	out := map[string]map[string]string{}
	add := func(job, addr, name string) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		m := out[job]
		if m == nil {
			m = map[string]string{}
			out[job] = m
		}
		if m[addr] == "" {
			if name == "" {
				name = addr
			}
			m[addr] = name
		}
	}

	// The ports of a firewall are measured like those of a switch: the
	// topology shows the speed and traffic of any of them.
	firewalls := map[string]bool{}
	firewallPorts := func(addr, name string) {
		firewalls[addr] = true
		add(PortJob, addr, name)
		add(UptimeJob, addr, name)
	}
	if c.Firewall != nil {
		fwName := c.Firewall.Name
		if c.Firewall.VIP != "" {
			add(WANJob, c.Firewall.VIP, fwName)
			add(WANUptimeJob, c.Firewall.VIP, fwName)
			firewallPorts(c.Firewall.VIP, fwName)
		}
		for _, u := range c.Firewall.Units {
			name := u.Name
			if name == "" {
				name = fwName
			}
			add(WANJob, u.Address, name)
			add(WANUptimeJob, u.Address, name)
			add(HAJob, u.Address, name)
			if len(c.Firewall.Units) >= 2 {
				firewallPorts(u.Address, name)
			}
		}
	}
	for _, dt := range c.ISP.DiscoveryTargets {
		add(WANJob, dt, dt)
		add(WANUptimeJob, dt, dt)
		firewallPorts(dt, dt)
	}
	for _, l := range c.ISP.Lines {
		if l.MetricTarget != "" {
			add(WANJob, l.MetricTarget, l.Name)
			add(WANUptimeJob, l.MetricTarget, l.Name)
		}
	}
	for _, t := range c.Tunnels {
		add(WANJob, t.Target, t.Name)
		add(WANUptimeJob, t.Target, t.Name)
	}
	// Every switch, not only the ones with a business VLAN: the topology
	// shows the traffic of any port, and an uplink with errors is found on
	// whichever switch it is (one walk of 12 columns every 30 s).
	for _, r := range c.Resources {
		if r.Unit {
			continue // with the firewall above
		}
		add(PortJob, r.Address, r.Name)
		add(ResourceJob, r.Address, r.Name)
		add(UptimeJob, r.Address, r.Name)
	}
	for _, g := range c.Gateways {
		switch g.Kind {
		case "core", "distribution", "stage":
			add(UptimeJob, g.Address, g.Name)
		}
	}
	// Last: a switch goes by its own name. One that only a VLAN names is
	// called by its address; the name of a VLAN is not the switch's, and
	// changes with the list.
	for _, v := range c.VLANs {
		add(PortJob, v.Target, "")
		add(UptimeJob, v.Target, "")
	}

	res := make(map[string][]snmpFileSDTarget, len(out))
	for job, m := range out {
		items := make([]snmpFileSDTarget, 0, len(m))
		for addr, name := range m {
			items = append(items, snmpFileSDTarget{addr: addr, name: name, firewall: job == WANJob || job == WANUptimeJob || job == HAJob || firewalls[addr]})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].name != items[j].name {
				return items[i].name < items[j].name
			}
			return items[i].addr < items[j].addr
		})
		res[job] = items
	}
	return res
}

func renderSNMPFileSD(ws string, items []snmpFileSDTarget, auth SNMPAuth) ([]byte, error) {
	groups := make([]filesd.Group, 0, len(items))
	for _, it := range items {
		labels := map[string]string{"display_name": it.name, "__meta_workspace_id": ws}
		if auth != nil {
			if name := auth(ws, it.addr, it.firewall); name != "" {
				labels[SNMPAuthLabel] = name
			}
		}
		groups = append(groups, filesd.Group{Targets: []string{it.addr}, Labels: labels})
	}
	return filesd.Encode(groups)
}

// Sync atomically writes file_sd SNMP target files for all active Workspaces and
// removes stale/orphan files for deactivated Workspaces or cleared jobs.
//
// A device that several Workspaces configure for the same job is scraped
// once: only the first Workspace in ID order publishes it. Readers select
// by target_ip, so every Workspace still sees the series, and the device
// is not polled twice per interval.
func (d SNMPTargetDir) Sync(cfgs []Config, auth SNMPAuth) error {
	byWS := make(map[string]map[string][]snmpFileSDTarget, len(cfgs))
	wss := make([]string, 0, len(cfgs))
	for _, cfg := range cfgs {
		byWS[cfg.WorkspaceID] = extractSNMPJobTargets(cfg)
		wss = append(wss, cfg.WorkspaceID)
	}
	sort.Strings(wss)
	published := map[[2]string]bool{} // job, address
	for _, ws := range wss {
		for job, items := range byWS[ws] {
			kept := items[:0:0]
			for _, it := range items {
				if k := [2]string{job, it.addr}; !published[k] {
					published[k] = true
					kept = append(kept, it)
				}
			}
			byWS[ws][job] = kept
		}
	}
	return d.d.SyncJobs(StandaloneSNMPJobs, wss, func(ws, job string) ([]byte, error) {
		items := byWS[ws][job]
		if len(items) == 0 {
			return nil, nil
		}
		return renderSNMPFileSD(ws, items, auth)
	})
}
