package v1import

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

func convertedInfra(t *testing.T, c Conversion) infra.WorkspaceFile {
	t.Helper()
	var inf infra.WorkspaceFile
	if err := json.Unmarshal(c.Infra, &inf); err != nil {
		t.Fatal(err)
	}
	inf.ID = "x"
	if inf.Firewall != nil {
		inf.Firewall.HAMode = "active_standby" // Admin input (C-R04 matrix)
	}
	return inf
}

func capacityOf(inf infra.WorkspaceFile, isp string) (down, up float64, ok bool) {
	for _, c := range inf.ISP.Capacity {
		if c.ISP == isp && c.DownMbps != nil && c.UpMbps != nil {
			return *c.DownMbps, *c.UpMbps, true
		}
	}
	return 0, 0, false
}

// V1 accepts bandwidth as one figure or "down/up"; both import, and a
// value V1 itself rejects asks for input instead of disappearing.
func TestImportISPBandwidthDownUp(t *testing.T) {
	plan, err := BuildPlan(withEvent(t, func(s string) string {
		s = strings.Replace(s, "max_bandwidth_mbps: 1000", "max_bandwidth_mbps: 1000/200", 1)
		return strings.Replace(s, "bandwidth_mbps: 500\n", "bandwidth_mbps: 500/100\n", 1)
	}))
	if err != nil {
		t.Fatal(err)
	}
	inf := convertedInfra(t, plan.Conversion)
	if d, u, ok := capacityOf(inf, "Telecom"); !ok || d != 500 || u != 100 {
		t.Fatalf("link capacity %v/%v %v: %+v", d, u, ok, inf.ISP.Capacity)
	}
	if d, u, ok := capacityOf(inf, "*"); !ok || d != 1000 || u != 200 {
		t.Fatalf("default capacity %v/%v %v: %+v", d, u, ok, inf.ISP.Capacity)
	}
	if _, err := infra.Validate(inf); err != nil {
		t.Fatal(err)
	}

	plan, err = BuildPlan(withEvent(t, func(s string) string {
		s = strings.Replace(s, "max_bandwidth_mbps: 1000", "max_bandwidth_mbps: 1000/0", 1)
		return strings.Replace(s, "bandwidth_mbps: 500\n", "bandwidth_mbps: fast\n", 1)
	}))
	if err != nil {
		t.Fatal(err)
	}
	inf = convertedInfra(t, plan.Conversion)
	if len(inf.ISP.Capacity) != 0 {
		t.Fatalf("invalid bandwidth converted: %+v", inf.ISP.Capacity)
	}
	rows := fieldsBySource(plan.Conversion)
	for _, src := range []string{"isp.links[0].bandwidth_mbps", "isp.max_bandwidth_mbps"} {
		if r := rows[src]; len(r) != 1 || r[0].Status != FieldNeedsInput {
			t.Fatalf("%s rows %+v", src, r)
		}
	}
}

// Two ISP lines that ping the same address share one ICMP gateway, so the
// imported infra section still passes validation.
func TestImportISPLinesSharingPingTarget(t *testing.T) {
	plan, err := BuildPlan(withEvent(t, func(s string) string {
		return strings.Replace(s, "ping: 203.0.113.5", "ping: 203.0.113.1", 1)
	}))
	if err != nil {
		t.Fatal(err)
	}
	inf := convertedInfra(t, plan.Conversion)
	if _, err := infra.Validate(inf); err != nil {
		t.Fatalf("shared ping target fails validation: %v", err)
	}
	n := 0
	for _, g := range inf.Gateways {
		if g.Kind == "isp_gateway" && g.Address == "203.0.113.1" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d isp gateways for the shared target: %+v", n, inf.Gateways)
	}
	if r := fieldsBySource(plan.Conversion)["isp.links[1].ping"]; len(r) != 1 || !strings.Contains(r[0].Note, "Telecom") {
		t.Fatalf("shared target row %+v", r)
	}
	if len(inf.ISP.Lines) != 2 || inf.ISP.Lines[1].Gateway != "203.0.113.1" {
		t.Fatalf("lines %+v", inf.ISP.Lines)
	}
}

// A repeated tunnel or business VLAN mapping is reported as a conflict and
// converted once, instead of an infra section that fails validation.
func TestImportRepeatedTrafficMappings(t *testing.T) {
	plan, err := BuildPlan(withEvent(t, func(s string) string {
		s = strings.Replace(s, "      egress_isp: Telecom\n", "      egress_isp: Telecom\n    - name: Remote OB 2\n      instance: 192.0.2.1\n      if_name: Tunnel1\n", 1)
		return strings.Replace(s, "      vlan: 20\n", "      vlan: 20\n    - name: Production 2\n      target_ip: 192.0.2.1\n      vlan: 20\n", 1)
	}))
	if err != nil {
		t.Fatal(err)
	}
	inf := convertedInfra(t, plan.Conversion)
	if len(inf.Tunnels) != 1 || len(inf.BusinessVLANs) != 1 {
		t.Fatalf("tunnels %+v vlans %+v", inf.Tunnels, inf.BusinessVLANs)
	}
	if _, err := infra.Validate(inf); err != nil {
		t.Fatal(err)
	}
	rows := fieldsBySource(plan.Conversion)
	for _, src := range []string{"traffic.tunnels[1]", "traffic.business_vlans[1]"} {
		if r := rows[src]; len(r) != 1 || r[0].Status != FieldConflict || !r[0].Critical {
			t.Fatalf("%s rows %+v", src, r)
		}
	}
}

// A V1 row without a name is only pinged: it becomes a device of the Ping
// page, where it can be changed and deleted, and no gateway without a line.
func TestImportUnnamedPingRow(t *testing.T) {
	in := withEvent(t, func(s string) string { return strings.Replace(s, "name: Unicom", `name: ""`, 1) })
	plan, err := BuildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plan.Conversion.Infra), "203.0.113.5") || strings.Contains(string(plan.Conversion.Monitor), "203.0.113.5") {
		t.Fatalf("pinged with no page of its own: %s %s", plan.Conversion.Infra, plan.Conversion.Monitor)
	}
	var got []CustomTarget
	for _, x := range plan.Conversion.CustomTargets {
		if x.Address == "203.0.113.5" {
			got = append(got, x)
		}
	}
	if len(got) != 1 || !uuid4.MatchString(got[0].ID) || got[0].Kind != "ipv4" || got[0].Group != "Other" {
		t.Fatalf("custom %+v", plan.Conversion.CustomTargets)
	}
	if r := fieldsBySource(plan.Conversion)["isp.links[1].ping"]; len(r) != 1 || r[0].Target != "custom_ping_targets" {
		t.Fatalf("rows %+v", r)
	}
	again, err := BuildPlan(in)
	if err != nil || again.Conversion.CustomTargets[len(again.Conversion.CustomTargets)-1].ID != got[0].ID {
		t.Fatalf("another id on a second look: %+v %v", again.Conversion.CustomTargets, err)
	}
}
