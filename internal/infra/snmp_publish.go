package infra

import (
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/filesd"
)

// StandaloneSNMPJobs lists the Prometheus SNMP Exporter jobs published to
// file_sd in Standalone deployments (E-R01).
var StandaloneSNMPJobs = []string{
	WANJob,       // "firewall-snmp"
	WANUptimeJob, // "infra-fw-snmp"
	HAJob,        // "infra-fw-ha-snmp"
	WatchGuardJob,
	PortJob,     // "infra-switch-ifmib"
	UptimeJob,   // "infra-switch-snmp"
	ResourceJob, // "infra-switch-resources"
}

// SNMPJob is how Prometheus asks for one job (prometheus.yml.tmpl): the
// module read, how often, and the label that holds the address.
type SNMPJob struct {
	Module string
	Every  time.Duration
	Label  string
}

// SNMPJobs are the jobs of StandaloneSNMPJobs.
var SNMPJobs = map[string]SNMPJob{
	WANJob:        {"if_mib", 10 * time.Second, "instance"},
	WANUptimeJob:  {"system_uptime", 600 * time.Second, "target_ip"},
	HAJob:         {"hillstone_ha", 60 * time.Second, "target_ip"},
	WatchGuardJob: {"watchguard", 60 * time.Second, "target_ip"},
	PortJob:       {"switch_port", 30 * time.Second, "target_ip"},
	UptimeJob:     {"system_uptime", 600 * time.Second, "target_ip"},
	ResourceJob:   {"cisco_resources", 120 * time.Second, "target_ip"},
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

type snmpFileSDTarget struct {
	addr string
	name string
	// firewall: published for one of the firewall's jobs.
	firewall bool
}

// SNMPAuthLabel names the exporter auth of a target; without it the job's
// default auth is used. Prometheus drops the label after relabelling.
const SNMPAuthLabel = "__meta_snmp_auth"

// SNMPReaderLabel on a target has Prometheus ask somnus-snmp for it; without
// it the SNMP Exporter is asked. Dropped after relabelling as well, so the
// series are the same whoever reads.
const SNMPReaderLabel = "__meta_snmp_reader"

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
			// A Hillstone pair tells its load and role at the addresses of the
			// units only, a single firewall at the one it has. A WatchGuard is
			// asked at the shared address too: the master answers there.
			if len(c.Firewall.Units) == 0 {
				add(HAJob, c.Firewall.VIP, fwName)
			}
			add(WatchGuardJob, c.Firewall.VIP, fwName)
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
			add(WatchGuardJob, u.Address, name)
			if len(c.Firewall.Units) >= 2 {
				firewallPorts(u.Address, name)
			} else {
				add(UptimeJob, u.Address, name)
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
			items = append(items, snmpFileSDTarget{addr: addr, name: name, firewall: job == WANJob || job == WANUptimeJob || job == HAJob || job == WatchGuardJob || firewalls[addr]})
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

// SNMPTarget is one published target: a device read for one job.
type SNMPTarget struct {
	WorkspaceID, Job, Address, Name string
	// Auth names what it is read with; "" is the job's default.
	Auth string
}

// NameAddr names a device.
type NameAddr struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// PublishedSNMP lists what is published for the Workspaces, by Workspace and
// job in a fixed order.
//
// A device that several Workspaces configure for the same job is scraped
// once: only the first Workspace in ID order publishes it. Readers select
// by target_ip, so every Workspace still sees the series, and the device
// is not polled twice per interval.
func PublishedSNMP(cfgs []Config, auth SNMPAuth) []SNMPTarget {
	cfgs = append([]Config(nil), cfgs...)
	sort.Slice(cfgs, func(i, j int) bool { return cfgs[i].WorkspaceID < cfgs[j].WorkspaceID })
	published := map[[2]string]bool{} // job, address
	var out []SNMPTarget
	for _, c := range cfgs {
		byJob := extractSNMPJobTargets(c)
		for _, job := range StandaloneSNMPJobs {
			for _, it := range byJob[job] {
				if k := [2]string{job, it.addr}; !published[k] {
					published[k] = true
					t := SNMPTarget{WorkspaceID: c.WorkspaceID, Job: job, Address: it.addr, Name: it.name}
					if auth != nil {
						t.Auth = auth(c.WorkspaceID, it.addr, it.firewall)
					}
					out = append(out, t)
				}
			}
		}
	}
	return out
}

func renderSNMPFileSD(items []SNMPTarget, reader string) ([]byte, error) {
	groups := make([]filesd.Group, 0, len(items))
	for _, it := range items {
		labels := map[string]string{"display_name": it.Name, "__meta_workspace_id": it.WorkspaceID}
		if it.Auth != "" {
			labels[SNMPAuthLabel] = it.Auth
		}
		if reader != "" {
			labels[SNMPReaderLabel] = reader
		}
		groups = append(groups, filesd.Group{Targets: []string{it.Address}, Labels: labels})
	}
	return filesd.Encode(groups)
}

// Sync atomically writes file_sd SNMP target files for all active Workspaces and
// removes stale/orphan files for deactivated Workspaces or cleared jobs.
// reader is the value of SNMPReaderLabel ("": the SNMP Exporter reads).
func (d SNMPTargetDir) Sync(cfgs []Config, targets []SNMPTarget, reader string) error {
	wss := make([]string, 0, len(cfgs))
	for _, cfg := range cfgs {
		wss = append(wss, cfg.WorkspaceID)
	}
	sort.Strings(wss)
	byFile := map[[2]string][]SNMPTarget{}
	for _, t := range targets {
		k := [2]string{t.WorkspaceID, t.Job}
		byFile[k] = append(byFile[k], t)
	}
	return d.d.SyncJobs(StandaloneSNMPJobs, wss, func(ws, job string) ([]byte, error) {
		items := byFile[[2]string{ws, job}]
		if len(items) == 0 {
			return nil, nil
		}
		return renderSNMPFileSD(items, reader)
	})
}
