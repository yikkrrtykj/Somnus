package infra

import (
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// siteFirewall is what a firewall on site reported (addresses replaced): 29
// interfaces from ifIndex 29 on, two of them described as WAN, one default
// route in the old table only, and a /30 on the other line.
func siteFirewall() ([]snmp.IfRow, snmp.WANEvidence) {
	ifs := []snmp.IfRow{{IfIndex: 29, Name: "vswitchif1"}, {IfIndex: 30, Name: "MGT0"}, {IfIndex: 31, Name: "HA0"},
		{IfIndex: 32, Name: "ethernet0/0", Alias: "telcom-100M", OperStatus: 1}, {IfIndex: 33, Name: "ethernet0/1"},
		{IfIndex: 34, Name: "ethernet0/2", Alias: "unicom-100M", OperStatus: 1}, {IfIndex: 56, Name: "xethernet0/24", OperStatus: 1}}
	return ifs, snmp.WANEvidence{Addresses: []snmp.IPAddrRow{{Address: "203.0.113.60", IfIndex: 34, Mask: "255.255.255.0"},
		{Address: "198.51.100.234", IfIndex: 32, Mask: "255.255.255.252"}, {Address: "10.0.1.1", IfIndex: 30, Mask: "255.255.255.0"},
		{Address: "10.0.9.253", IfIndex: 56, Mask: "255.255.255.0"}},
		Routes: []snmp.DefaultRoute{{NextHop: "203.0.113.1", IfIndex: 34, Table: "rfc1213"}}}
}

func siteConfig(t *testing.T, lines ...ISPLineFile) Config {
	t.Helper()
	c, err := Validate(WorkspaceFile{ID: "w", Firewall: &FirewallFile{Name: "fw", VIP: "10.0.9.253", HAMode: "active_standby",
		Units: []UnitFile{{"fw-main", "10.0.9.251"}, {"fw-backup", "10.0.9.252"}}},
		ISP: ISPFile{AutoDiscovery: true, DiscoveryTargets: []string{"10.0.9.253"}, Lines: lines}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func siteLines(t *testing.T, cfg Config, read bool) map[string]Line {
	t.Helper()
	now := time.Now()
	var inv Inventory
	if read {
		ifs, ev := siteFirewall()
		inv, _ = ApplyDiscovery(inv, Discovery{Target: "10.0.9.253", At: now, Complete: true, Confirmed: true, DeviceID: "fw",
			Ports: map[int]string{32: "p32", 34: "p34"}, Interfaces: wanInterfaces(ifs, ev),
			Lines: DiscoverWAN(ifs, ev, cfg.ISP.WANKeywords, cfg.ISP.Manual(), "10.0.9.253")})
	}
	inv = Reconcile(cfg, inv, now)
	out := map[string]Line{}
	for _, l := range inv.Lines {
		out[l.Name] = l
	}
	return out
}

// Only the names are typed: interface, address and gateway come from the
// firewall.
func TestSiteLinesAreReadFromTheFirewall(t *testing.T) {
	for name, cfg := range map[string]Config{
		"by the description":  siteConfig(t, ISPLineFile{Name: "telcom-100M"}, ISPLineFile{Name: "unicom-100M"}),
		"by the interface":    siteConfig(t, ISPLineFile{Name: "电信", Interface: "ethernet0/0"}, ISPLineFile{Name: "联通", Interface: "ethernet0/2"}),
		"by the address only": siteConfig(t, ISPLineFile{Name: "电信", WANIP: "198.51.100.234"}, ISPLineFile{Name: "联通", WANIP: "203.0.113.60"}),
	} {
		got := siteLines(t, cfg, true)
		if len(got) != 2 {
			t.Errorf("%s: %+v", name, got)
		}
		for i, want := range []Line{{WANIP: "198.51.100.234", Gateway: "198.51.100.233", MetricIfIndex: 32, PortID: "p32"}, {WANIP: "203.0.113.60", Gateway: "203.0.113.1", MetricIfIndex: 34, PortID: "p34"}} {
			l := got[cfg.ISP.Lines[i].Name]
			if l.State != LineCurrent || l.WANIP != want.WANIP || l.Gateway != want.Gateway || l.MetricIfIndex != want.MetricIfIndex || l.PortID != want.PortID || !l.Counted() {
				t.Errorf("%s: %+v", name, l)
			}
		}
	}
}

// An unbound line says whether the firewall was read.
func TestUnboundLineSaysWhy(t *testing.T) {
	cfg := siteConfig(t, ISPLineFile{Name: "telecom-1"})
	if l := siteLines(t, cfg, false)["telecom-1"]; l.State != LineUnbound || l.StateReason != ReasonFirewallUnread {
		t.Errorf("not read: %+v", l)
	}
	if l := siteLines(t, cfg, true)["telecom-1"]; l.State != LineUnbound || l.StateReason != ReasonNoInterface {
		t.Errorf("no such interface: %+v", l)
	}
}

// The interfaces to choose from.
func TestWANInterfaces(t *testing.T) {
	ifs, ev := siteFirewall()
	got := wanInterfaces(ifs, ev)
	if len(got) != 7 || got[3] != (WANInterface{Name: "ethernet0/0", Alias: "telcom-100M", Address: "198.51.100.234", Up: true}) || got[4] != (WANInterface{Name: "ethernet0/1"}) {
		t.Errorf("%+v", got)
	}
}

// A chosen interface without any address is a line as well.
func TestChosenInterfaceWithoutAddress(t *testing.T) {
	cfg := siteConfig(t, ISPLineFile{Name: "PPPoE", Interface: "ethernet0/1"})
	if l := siteLines(t, cfg, true)["PPPoE"]; l.State != LineCurrent || l.MetricIfIndex != 33 || l.Gateway != "" {
		t.Errorf("%+v", l)
	}
}
