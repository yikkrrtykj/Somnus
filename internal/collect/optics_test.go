package collect

import (
	"net/netip"
	"testing"
	"time"

	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

func TestInterfaceKey(t *testing.T) {
	cases := map[string]string{
		"Te1/1/1 Receive Power Sensor":      "te1/1/1",
		"TenGigabitEthernet1/1/1":           "te1/1/1",
		"GigabitEthernet 1/0/49 Rx Power":   "gi1/0/49",
		"HundredGigE1/0/1":                  "",
		"TwentyFiveGigabitEthernet1/0/2 Rx": "twe1/0/2",
		"Vlan10":                            "",
	}
	for in, want := range cases {
		if got := interfaceKey(in); got != want {
			t.Errorf("interfaceKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func opticsReport(status string) snmp.Report {
	return snmp.Report{
		Sections: map[string]snmp.Section{snmp.CapOptics: {Status: status}, snmp.CapIfMIB: {Status: snmp.SectionComplete}},
		Interfaces: []snmp.IfRow{
			{IfIndex: 1, Name: "Te1/1/1", OperStatus: 1},
			{IfIndex: 2, Name: "Te1/1/2", OperStatus: 2},
		},
		Optics: []snmp.OpticReading{
			{EntPhysicalIndex: 10, Name: "Te1/1/1 Receive Power Sensor", DBm: -3.2, OK: true},
			{EntPhysicalIndex: 11, Name: "Te1/1/2 Receive Power Sensor", DBm: -40, OK: true},
			{EntPhysicalIndex: 12, Name: "entPhysicalIndex 12", DBm: -18, OK: true},
		},
		Finished: time.Unix(100, 0),
	}
}

func TestRecordOpticsMatchesPortsAndForgets(t *testing.T) {
	e := &Engine{optics: map[string]OpticsStatus{}}
	e.recordOptics("ev", "10.0.0.1", opticsReport(snmp.SectionComplete))
	got := e.Optics("ev")
	if len(got) != 1 || len(got[0].Ports) != 3 {
		t.Fatalf("read: %+v", got)
	}
	p := got[0].Ports
	if p[0].Port != PortUp || p[1].Port != PortDown || p[2].Port != PortUnknown || p[0].DBm != -3.2 {
		t.Fatalf("ports: %+v", p)
	}
	// A timeout keeps the last read.
	e.recordOptics("ev", "10.0.0.1", opticsReport(snmp.SectionTimeout))
	if s := e.Optics("ev")[0]; s.Failed || len(s.Ports) != 3 {
		t.Fatalf("timeout dropped the read: %+v", s)
	}
	// A first read that fails is shown as failed.
	e.recordOptics("ev", "10.0.0.2", opticsReport(snmp.SectionError))
	if s := e.Optics("ev")[1]; !s.Failed || len(s.Ports) != 0 {
		t.Fatalf("failed first read: %+v", s)
	}
	// Unsupported forgets; a run without the section changes nothing.
	e.recordOptics("ev", "10.0.0.2", opticsReport(snmp.SectionUnsupported))
	e.recordOptics("ev", "10.0.0.1", snmp.Report{})
	if got := e.Optics("ev"); len(got) != 1 || got[0].Address != "10.0.0.1" {
		t.Fatalf("after unsupported: %+v", got)
	}
	// Without a usable ifmib section, port states stay unknown.
	r := opticsReport(snmp.SectionComplete)
	r.Sections[snmp.CapIfMIB] = snmp.Section{Status: snmp.SectionTimeout}
	e.recordOptics("ev", "10.0.0.3", r)
	for _, p := range e.Optics("ev")[1].Ports {
		if p.Port != PortUnknown {
			t.Fatalf("port state without ifmib: %+v", p)
		}
	}
	e.Optics("ev")[0].Ports[0].DBm = 0
	if e.Optics("ev")[0].Ports[0].DBm != -3.2 {
		t.Fatal("caller changed the stored read")
	}
}

func TestOpticsListsPlannedTargetsNeverRead(t *testing.T) {
	read := netip.MustParseAddr("10.0.0.1")
	never := netip.MustParseAddr("10.0.0.2")
	plain := netip.MustParseAddr("10.0.0.3")
	optics := map[string]bool{snmp.CapOptics: true}
	e := &Engine{optics: map[string]OpticsStatus{}, active: map[string]Workspace{"ev": {ID: "ev", Targets: []Target{
		{Address: read, Capabilities: optics, InventoryPeriod: time.Minute},
		{Address: never, Capabilities: optics, InventoryPeriod: 2 * time.Minute},
		{Address: plain, Capabilities: map[string]bool{snmp.CapIfMIB: true}},
	}}}}
	e.recordOptics("ev", "10.0.0.1", opticsReport(snmp.SectionComplete))
	got := e.Optics("ev")
	if len(got) != 2 || got[0].Address != "10.0.0.1" || got[0].Failed || got[0].Period != time.Minute {
		t.Fatalf("read target: %+v", got)
	}
	if got[1].Reason != OpticsWaiting {
		t.Fatalf("no run has ended yet: %+v", got[1])
	}
	if got[1].Address != "10.0.0.2" || !got[1].Failed || got[1].Period != 2*time.Minute || got[1].Fresh(time.Now()) {
		t.Fatalf("never-read target: %+v", got[1])
	}
	// Why not: the device does not answer, or its sensors take too long; a
	// run that was only shed says nothing.
	targets := e.active["ev"].Targets
	e.deviceUnread("ev", targets[1], snmp.ErrTimeout)
	e.deviceUnread("ev", targets[1], snmp.ErrCanceled)
	if s := e.Optics("ev")[1]; !s.Failed || s.Reason != snmp.ErrTimeout {
		t.Fatalf("no answer: %+v", s)
	}
	e.recordOptics("ev", "10.0.0.2", opticsReport(snmp.SectionTimeout))
	if s := e.Optics("ev")[1]; !s.Failed || s.Reason != OpticsSlow {
		t.Fatalf("slow sensors: %+v", s)
	}
	// The last read stays, and says why there is no newer one.
	e.deviceUnread("ev", targets[0], snmp.ErrTimeout)
	if s := e.Optics("ev")[0]; s.Failed || len(s.Ports) != 3 || s.Reason != snmp.ErrTimeout {
		t.Fatalf("kept read: %+v", s)
	}
	// One sensor without a value does not lose the others.
	e.recordOptics("ev", "10.0.0.2", opticsReport(snmp.SectionParseError))
	if s := e.Optics("ev")[1]; s.Failed || s.Reason != "" || len(s.Ports) != 3 {
		t.Fatalf("partly read: %+v", s)
	}
	// Taken out of the plan while it was read, or without optics.
	e.deviceUnread("ev", Target{Address: netip.MustParseAddr("10.0.0.9"), Capabilities: optics}, snmp.ErrTimeout)
	e.deviceUnread("ev", targets[2], snmp.ErrTimeout)
	if got := e.Optics("ev"); len(got) != 2 {
		t.Fatalf("listed: %+v", got)
	}
}
