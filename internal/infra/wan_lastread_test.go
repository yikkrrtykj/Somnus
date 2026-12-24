package infra

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// A line saved between two reads of the firewall is found in the last one at
// once, whatever its address is (PPPoE, behind the carrier's NAT, none), and
// again after the next read. One that is not on the firewall is not.
func TestSavedLineIsFoundInTheLastRead(t *testing.T) {
	base := func() ([]snmp.IfRow, snmp.WANEvidence) {
		ifs, ev := siteFirewall()
		return append(ifs, snmp.IfRow{IfIndex: 36, Name: "ethernet0/4", Alias: "telcom-1000M", OperStatus: 1}), ev
	}
	private := func(ip, mask string, ifIndex int) snmp.IPAddrRow {
		return snmp.IPAddrRow{Address: ip, IfIndex: ifIndex, Mask: mask}
	}
	for _, c := range []struct {
		name  string
		edit  func(*[]snmp.IfRow, *snmp.WANEvidence)
		line  string
		state string
		ip    string
		gw    string
	}{
		{"private address", func(_ *[]snmp.IfRow, e *snmp.WANEvidence) {
			e.Addresses = append(e.Addresses, private("192.168.1.23", "255.255.255.0", 36))
		}, "ethernet0/4", LineCurrent, "192.168.1.23", "192.168.1.1"},
		{"private address with a default route", func(_ *[]snmp.IfRow, e *snmp.WANEvidence) {
			e.Addresses = append(e.Addresses, private("10.64.3.7", "255.255.255.255", 36))
			e.Routes = append(e.Routes, snmp.DefaultRoute{NextHop: "10.64.0.1", IfIndex: 36, Table: "rfc1213"})
		}, "ethernet0/4", LineCurrent, "10.64.3.7", "10.64.0.1"},
		{"PPPoE", func(_ *[]snmp.IfRow, e *snmp.WANEvidence) {
			e.Addresses = append(e.Addresses, private("10.64.3.7", "255.255.255.255", 36))
		}, "ethernet0/4", LineCurrent, "10.64.3.7", ""},
		{"address on a dialer", func(i *[]snmp.IfRow, e *snmp.WANEvidence) {
			*i = append(*i, snmp.IfRow{IfIndex: 90, Name: "pppoe4", OperStatus: 1})
			e.Addresses = append(e.Addresses, private("10.64.3.7", "255.255.255.255", 90))
		}, "ethernet0/4", LineCurrent, "", ""},
		{"no address", func(*[]snmp.IfRow, *snmp.WANEvidence) {}, "ethernet0/4", LineCurrent, "", ""},
		{"not on the firewall", func(*[]snmp.IfRow, *snmp.WANEvidence) {}, "ethernet0/40", LineUnbound, "", ""},
	} {
		ifs, ev := base()
		c.edit(&ifs, &ev)
		before := siteConfig(t, ISPLineFile{Name: "telcom-100M"}, ISPLineFile{Name: "unicom-100M"})
		after := siteConfig(t, ISPLineFile{Name: "telcom-100M"}, ISPLineFile{Name: "unicom-100M"}, ISPLineFile{Name: "PPPoE", Interface: c.line})
		before.WorkspaceID, after.WorkspaceID = "ws", "ws"
		now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
		st := &memStore{inv: map[string]Inventory{}}
		rt := NewRuntime(Options{Reader: &fakeReader{}, Store: st, Now: func() time.Time { return now }, Attributor: &autoAttributor{}})
		read := func() {
			if !rt.SubmitWAN("ws", WANReport{Target: "10.0.9.253", At: now, Complete: true, Confirmed: true, DeviceID: "fw",
				Ports: map[int]string{32: "p32", 34: "p34", 36: "p36", 90: "p90"}, Interfaces: ifs, Evidence: ev}) {
				t.Fatal("report refused")
			}
		}
		check := func(when string, want int) {
			t.Helper()
			if err := rt.Refresh(context.Background(), "ws"); err != nil {
				t.Fatal(err)
			}
			v, _ := rt.Get("ws", true)
			if len(v.Snapshot.WAN.Lines) != want {
				t.Errorf("%s, %s: %d lines", c.name, when, len(v.Snapshot.WAN.Lines))
			}
			for _, l := range v.Snapshot.WAN.Lines {
				if l.Name == "PPPoE" && (l.State != c.state || l.WANIP != c.ip || l.Gateway != c.gw || c.state == LineCurrent && l.PortID != "p36") {
					t.Errorf("%s, %s: %+v", c.name, when, l.Line)
				}
			}
		}
		rt.Apply(Plan{Workspaces: []Config{before}})
		read()
		if err := rt.Refresh(context.Background(), "ws"); err != nil {
			t.Fatal(err)
		}
		now = now.Add(5 * time.Second)
		rt.Apply(Plan{Workspaces: []Config{after}})
		st.fail = errors.New("disk full")
		_ = rt.Refresh(context.Background(), "ws")
		st.fail = nil
		check("saved", 3)
		now = now.Add(5 * time.Minute)
		read()
		check("read again", 3)
		// Taken out again: a line that is only there because it was written
		// down goes at once.
		now = now.Add(5 * time.Second)
		rt.Apply(Plan{Workspaces: []Config{before}})
		_ = rt.Refresh(context.Background(), "ws")
		v, _ := rt.Get("ws", true)
		for _, l := range v.Snapshot.WAN.Lines {
			if l.Name == "PPPoE" {
				t.Errorf("%s: still there: %+v", c.name, l.Line)
			}
		}
	}
}

// Without a gateway that tells, a line is down when its interface is.
func TestLineWithoutGatewayGoesByItsInterface(t *testing.T) {
	for _, c := range []struct{ gw, gwState, port, want string }{
		{"", "", "down", Down}, {"", "", "up", "none"}, {"", "", "", "none"},
		{"192.0.2.1", Unknown, "down", Down}, {"192.0.2.1", Unknown, "up", Unknown},
		{"192.0.2.1", "up", "down", "up"}, {"192.0.2.1", Down, "up", Down},
	} {
		s := &Snapshot{WAN: WANResult{Lines: []WANLine{{Line: Line{ID: "a", Gateway: c.gw}, Port: c.port}}}}
		if c.gw != "" {
			s.Gateways = []GatewayResult{{GatewayTarget: GatewayTarget{Kind: "isp_gateway", Address: c.gw}, State: c.gwState}}
		}
		if annotateLineProbes(s); s.WAN.Lines[0].Probe != c.want {
			t.Errorf("%+v: %s", c, s.WAN.Lines[0].Probe)
		}
	}
}
