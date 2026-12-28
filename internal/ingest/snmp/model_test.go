package snmp

import "testing"

func TestModel(t *testing.T) {
	const sb, huawei, h3c, ios = "1.3.6.1.4.1.9.6.1.94.28.5", "1.3.6.1.4.1.2011.2.23.606", "1.3.6.1.4.1.25506.1.1955", "1.3.6.1.4.1.9.1."
	chassis := func(index, in int, model string) EntityRow {
		return EntityRow{Index: index, Class: entClassChassis, ContainedIn: in, Model: model}
	}
	for _, c := range []struct {
		want, oid, descr string
		entities         []EntityRow
	}{
		{want: "WS-C2960X-24TS-L", oid: ios + "1208", entities: []EntityRow{{Index: 1, Class: entClassStack}, chassis(1001, 1, " WS-C2960X-24TS-L \x00")}},
		{want: "A / B", entities: []EntityRow{chassis(1, 0, "A"), chassis(2, 0, "B"), chassis(3, 0, "A")}},
		// A chassis without a usable model: the top-level entities.
		{want: "S5750C", entities: []EntityRow{chassis(2, 1, "N/A"), {Index: 1, Class: 1, Model: "S5750C"}, {Index: 3, Class: 6, ContainedIn: 1, Model: "PSU"}}},
		// V1 cleaned these away.
		{entities: []EntityRow{chassis(1, 0, "C93xx Stacking"), chassis(2, 0, "unknown"), chassis(3, 0, "0x00"), chassis(4, 0, "12345")}},
		{want: "SG-6000-E3965", oid: "1.3.6.1.4.1.28557.1.126", descr: "Hillstone Security Appliance SG-6000-E3965"},
		{want: "M400", oid: "1.3.6.1.4.1.3097.1.5.49", descr: "M400"},
		{oid: "1.3.6.1.4.1.3097.1.5.49", descr: "WatchGuard Firebox appliance"},
		{want: "SG350X-48MP", oid: sb, descr: "SG350X-48MP 48-Port Gigabit PoE Stackable Managed Switch"},
		{want: "CBS350-24P-4G", oid: "." + sb, descr: "CBS350-24P-4G 24-Port Gigabit PoE Managed Switch"},
		{want: "S5720", oid: huawei, descr: "S5720-28P-LI-AC\r\nHuawei Versatile Routing Platform Software\r\n VRP (R) software,Version 5.170 (S5720 V200R011C10SPC600)\r\n Copyright (C) 2007"},
		{want: "S5130S-28S-EI", oid: h3c, descr: "H3C Comware Platform Software, Software Version 7.1.070, Release 6126P20\r\nH3C S5130S-28S-EI\r\nCopyright (c) 2004-2019"},
		{want: "catalyst2950t24", oid: ios + "359", descr: "Cisco Internetwork Operating System Software"},
		{want: "ASA5510", oid: "." + ios + "669"},
		// A stack of any model names none.
		{oid: ios + "516", entities: []EntityRow{{Index: 1, Class: entClassStack, Name: "c37xx Stack"}}},
		{want: "CISCO2811", oid: ios + "99999", entities: []EntityRow{{Index: 1, Class: entClassChassis, Name: "CISCO2811"}}},
		{oid: ios + "99999", descr: "Hillstone SG-6000"},
	} {
		if got := model(Report{System: System{SysObjectID: c.oid, SysDescr: c.descr}, Entities: c.entities}); got != c.want {
			t.Errorf("%s %q %v: model %q, want %q", c.oid, c.descr, c.entities, got, c.want)
		}
	}
}
