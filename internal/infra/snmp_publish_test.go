package infra_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

func sync(dir infra.SNMPTargetDir, cfgs []infra.Config, auth infra.SNMPAuth) error {
	return dir.Sync(cfgs, infra.PublishedSNMP(cfgs, auth), "")
}

func TestSNMPTargetDirPublishAndCleanup(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "snmp-targets")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.OpenSNMPTargetDir(filepath.Join(base, "librenms+grafana", "t")); err == nil {
		t.Fatal("accepted V1 overlap path")
	}

	dir, err := infra.OpenSNMPTargetDir(sub)
	if err != nil {
		t.Fatal(err)
	}
	cfgs := []infra.Config{
		{
			WorkspaceID: "ws-standalone",
			Firewall: &infra.Firewall{
				Name:   "fw-ha",
				VIP:    "192.0.2.2",
				HAMode: "active_standby",
				Units: []infra.UnitFile{
					{Name: "fw-a", Address: "192.0.2.11"},
					{Name: "fw-b", Address: "192.0.2.12"},
				},
			},
			ISP: infra.ISPConfig{
				Lines: []infra.ISPLineFile{{Name: "isp-1", MetricTarget: "192.0.2.2", MetricIfIndex: 1}},
			},
			VLANs: []infra.VLAN{{
				ID:        "vlan:10",
				Interface: "Vlan10",
				VLANFile:  infra.VLANFile{Name: "prod-vlan", Purpose: "production", Target: "192.0.2.20", VLAN: 10},
			}},
			Resources: []infra.Resource{{
				ID:           "res:core",
				ResourceFile: infra.ResourceFile{Name: "core-1", Address: "192.0.2.1", Vendor: "cisco"},
			}},
		},
	}
	if err := sync(dir, cfgs, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(sub)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(infra.StandaloneSNMPJobs) {
		t.Fatalf("expected %d snmp target files, got %d (%v)", len(infra.StandaloneSNMPJobs), len(entries), entries)
	}

	haRaw, err := os.ReadFile(dir.FilePath("infra-fw-ha-snmp", "ws-standalone"))
	if err != nil || !strings.Contains(string(haRaw), "192.0.2.11") || !strings.Contains(string(haRaw), "192.0.2.12") {
		t.Fatalf("unexpected HA targets: err=%v body=%s", err, haRaw)
	}
	resRaw, err := os.ReadFile(dir.FilePath("infra-switch-resources", "ws-standalone"))
	if err != nil || !strings.Contains(string(resRaw), "192.0.2.1") {
		t.Fatalf("unexpected resource targets: err=%v body=%s", err, resRaw)
	}

	// The port counters of every switch, not only of the one with the VLAN.
	portRaw, err := os.ReadFile(dir.FilePath("infra-switch-ifmib", "ws-standalone"))
	if err != nil || !strings.Contains(string(portRaw), `"192.0.2.1"`) || !strings.Contains(string(portRaw), `"192.0.2.20"`) {
		t.Fatalf("unexpected port counter targets: err=%v body=%s", err, portRaw)
	}

	// Clearing active Workspaces removes all managed files.
	if err := sync(dir, nil, nil); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(sub)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected orphan files removed, got %v", entries)
	}
}

// TestSNMPTargetDirScrapesSharedDeviceOnce: a switch that two Workspaces
// configure is written into one file_sd file only (the first Workspace in
// ID order), so Prometheus polls it once; when that Workspace goes away,
// the other one publishes it.
func TestSNMPTargetDirScrapesSharedDeviceOnce(t *testing.T) {
	sub := filepath.Join(t.TempDir(), "snmp")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := infra.OpenSNMPTargetDir(sub)
	if err != nil {
		t.Fatal(err)
	}
	cfg := func(ws, name string) infra.Config {
		return infra.Config{WorkspaceID: ws, Resources: []infra.Resource{
			{ID: "res:core", ResourceFile: infra.ResourceFile{Name: name, Address: "192.0.2.1", Vendor: "cisco"}},
			{ID: "res:own", ResourceFile: infra.ResourceFile{Name: name + "-own", Address: "192.0.2." + map[string]string{"ws-a": "2", "ws-b": "3"}[ws], Vendor: "cisco"}},
		}}
	}
	count := func() map[string]int {
		t.Helper()
		n := map[string]int{}
		for _, ws := range []string{"ws-a", "ws-b"} {
			raw, err := os.ReadFile(dir.FilePath("infra-switch-resources", ws))
			if err != nil {
				t.Fatal(err)
			}
			for _, addr := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"} {
				n[addr+"@"+ws] += strings.Count(string(raw), `"`+addr+`"`)
			}
		}
		return n
	}
	if err := sync(dir, []infra.Config{cfg("ws-b", "core-b"), cfg("ws-a", "core-a")}, nil); err != nil {
		t.Fatal(err)
	}
	if got := count(); got["192.0.2.1@ws-a"] != 1 || got["192.0.2.1@ws-b"] != 0 || got["192.0.2.2@ws-a"] != 1 || got["192.0.2.3@ws-b"] != 1 {
		t.Fatalf("shared device must be published once, by ws-a: %v", got)
	}
	if err := sync(dir, []infra.Config{cfg("ws-b", "core-b")}, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dir.FilePath("infra-switch-resources", "ws-b"))
	if err != nil || !strings.Contains(string(raw), `"192.0.2.1"`) {
		t.Fatalf("ws-b must take over the shared device: err=%v body=%s", err, raw)
	}
}

// A community typed on the page reaches the exporter as a named auth: the
// target carries the name, and one without a name keeps the job's default.
func TestSNMPTargetDirNamesTheAuth(t *testing.T) {
	sub := filepath.Join(t.TempDir(), "snmp")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := infra.OpenSNMPTargetDir(sub)
	if err != nil {
		t.Fatal(err)
	}
	cfg := infra.Config{WorkspaceID: "ws-a",
		Firewall:  &infra.Firewall{Name: "fw", VIP: "192.0.2.2"},
		Resources: []infra.Resource{{ID: "res:core", ResourceFile: infra.ResourceFile{Name: "core", Address: "192.0.2.1", Vendor: "cisco"}}}}
	auth := func(ws, address string, firewall bool) string {
		if ws == "ws-a" && firewall && address == "192.0.2.2" {
			return "ws-a/fw"
		}
		return ""
	}
	if err := sync(dir, []infra.Config{cfg}, auth); err != nil {
		t.Fatal(err)
	}
	fw, err := os.ReadFile(dir.FilePath("firewall-snmp", "ws-a"))
	if err != nil || !strings.Contains(string(fw), `"__meta_snmp_auth": "ws-a/fw"`) && !strings.Contains(string(fw), `"__meta_snmp_auth":"ws-a/fw"`) {
		t.Fatalf("firewall target without its auth: %v %s", err, fw)
	}
	res, err := os.ReadFile(dir.FilePath("infra-switch-resources", "ws-a"))
	if err != nil || strings.Contains(string(res), "__meta_snmp_auth") {
		t.Fatalf("default auth expected: %v %s", err, res)
	}
}

// A switch goes by its own name in every job, whatever VLANs are on it: the
// order and the names of the VLANs change with the page.
func TestSNMPTargetsAreNamedAfterTheSwitch(t *testing.T) {
	sub := filepath.Join(t.TempDir(), "snmp")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := infra.OpenSNMPTargetDir(sub)
	if err != nil {
		t.Fatal(err)
	}
	vlan := func(id int, name, target string) infra.VLAN {
		return infra.VLAN{VLANFile: infra.VLANFile{Name: name, Target: target, VLAN: id}}
	}
	files := func(vlans ...infra.VLAN) string {
		t.Helper()
		cfg := infra.Config{WorkspaceID: "ws", VLANs: vlans, Resources: []infra.Resource{
			{ID: "res:core", ResourceFile: infra.ResourceFile{Name: "core-1", Address: "192.0.2.1", Vendor: "cisco"}}}}
		if err := sync(dir, []infra.Config{cfg}, nil); err != nil {
			t.Fatal(err)
		}
		var all strings.Builder
		for _, job := range []string{infra.PortJob, infra.UptimeJob} {
			raw, err := os.ReadFile(dir.FilePath(job, "ws"))
			if err != nil {
				t.Fatal(err)
			}
			all.Write(raw)
		}
		return all.String()
	}
	a := files(vlan(100, "players", "192.0.2.1"), vlan(10, "office", "192.0.2.1"), vlan(20, "media", "192.0.2.9"))
	if b := files(vlan(5, "guests", "192.0.2.1"), vlan(10, "staff", "192.0.2.1"), vlan(20, "press", "192.0.2.9")); a != b {
		t.Fatalf("the VLANs name the switch:\n%s\n%s", a, b)
	}
	if strings.Count(a, `"core-1"`) != 2 || strings.Contains(a, "media") {
		t.Fatalf("names: %s", a)
	}
}

// The jobs as Prometheus has them: what the comparison of the two programs
// asks for has to be what Prometheus asks for.
func TestSNMPJobsAreThoseOfPrometheus(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "v2", "standalone", "prometheus.yml.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(infra.SNMPJobs) != len(infra.StandaloneSNMPJobs) {
		t.Fatalf("%d jobs published, %d described", len(infra.StandaloneSNMPJobs), len(infra.SNMPJobs))
	}
	for _, job := range infra.StandaloneSNMPJobs {
		_, rest, ok := strings.Cut(string(raw), `job_name: "`+job+`"`)
		if !ok {
			t.Fatalf("%s is not in prometheus.yml", job)
		}
		part, _, _ := strings.Cut(rest, "- job_name:")
		want := infra.SNMPJobs[job]
		for _, s := range []string{
			fmt.Sprintf("scrape_interval: %ds", int(want.Every.Seconds())), "module: [" + want.Module + "]", "target_label: " + want.Label,
			// Which program reads: the label decides, the exporter without it.
			"replacement: \"@SNMP_LISTEN@\"\n      - source_labels: [" + infra.SNMPReaderLabel + "]\n        regex: somnus\n        target_label: __address__\n        replacement: \"@SOMNUS_SNMP_LISTEN@\"",
		} {
			if !strings.Contains(part, s) {
				t.Errorf("%s: %q missing", job, s)
			}
		}
	}
}

func TestSNMPTargetsNameTheReader(t *testing.T) {
	sub := filepath.Join(t.TempDir(), "snmp")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := infra.OpenSNMPTargetDir(sub)
	if err != nil {
		t.Fatal(err)
	}
	cfgs := []infra.Config{{WorkspaceID: "ws", Resources: []infra.Resource{
		{ID: "res:core", ResourceFile: infra.ResourceFile{Name: "core-1", Address: "192.0.2.1", Vendor: "cisco"}}}}}
	for reader, want := range map[string]int{"": 0, "somnus": 1} {
		if err := dir.Sync(cfgs, infra.PublishedSNMP(cfgs, nil), reader); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(dir.FilePath(infra.PortJob, "ws"))
		if err != nil || strings.Count(string(raw), `"`+infra.SNMPReaderLabel+`": "somnus"`) != want {
			t.Fatalf("reader %q: %v %s", reader, err, raw)
		}
	}
}
