package main

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SNMP agents of V2.0-B1 as snmpsim reads them (.snmprec). The sysObjectIDs
// end in .65535 or .65534 (no real model), MAC addresses are of the IANA
// documentation block 00-00-5E-00-53-xx (RFC 7042) and addresses of
// TEST-NET-1. They exercise the parsers and bounds of the collector; they are
// not evidence of what a real device supports.

const (
	system    = "1.3.6.1.2.1.1"
	ifTable   = "1.3.6.1.2.1.2.2.1"
	ifXTable  = "1.3.6.1.2.1.31.1.1.1"
	entity    = "1.3.6.1.2.1.47.1.1.1.1"
	lldpMIB   = "1.0.8802.1.1.2.1"
	cdpMIB    = "1.3.6.1.4.1.9.9.23"
	stackwise = "1.3.6.1.4.1.9.9.500"
	bridge    = "1.3.6.1.2.1.17"
	hillMIB   = "1.3.6.1.4.1.28557.2.2.1"
)

type row struct{ oid, tag, value string }

type rows []row

func (r *rows) add(oid, tag, value string) { *r = append(*r, row{oid, tag, value}) }

func (r *rows) str(oid, v string)       { r.add(oid, "4", v) }
func (r *rows) hex(oid, v string)       { r.add(oid, "4x", v) }
func (r *rows) oid(oid, v string)       { r.add(oid, "6", v) }
func (r *rows) int(oid string, v int)   { r.add(oid, "2", strconv.Itoa(v)) }
func (r *rows) gauge(oid string, v int) { r.add(oid, "66", strconv.Itoa(v)) }
func (r *rows) ticks(oid string, v int) { r.add(oid, "67", strconv.Itoa(v)) }

func at(base string, index ...int) string {
	var b strings.Builder
	b.WriteString(base)
	for _, i := range index {
		fmt.Fprintf(&b, ".%d", i)
	}
	return b.String()
}

func oidParts(oid string) []int {
	var out []int
	for _, p := range strings.Split(oid, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

// render sorts the rows as an agent walks them.
func (r rows) render() []byte {
	sorted := slices.Clone(r)
	slices.SortStableFunc(sorted, func(a, b row) int { return slices.Compare(oidParts(a.oid), oidParts(b.oid)) })
	var out bytes.Buffer
	for i, x := range sorted {
		if i > 0 && sorted[i-1].oid == x.oid {
			panic("duplicate OID " + x.oid)
		}
		fmt.Fprintf(&out, "%s|%s|%s\n", x.oid, x.tag, x.value)
	}
	return out.Bytes()
}

func mac(last int) string    { return fmt.Sprintf("00005e0053%02x", last) }
func macOID(last int) string { return fmt.Sprintf("0.0.94.0.83.%d", last) }

func (r *rows) device(oid, name string, uptime, interfaces int) {
	r.str(system+".1.0", "synthetic "+name)
	r.oid(system+".2.0", oid)
	r.ticks(system+".3.0", uptime)
	r.str(system+".5.0", name)
	r.int("1.3.6.1.2.1.2.1.0", interfaces)
}

type iface struct {
	index       int
	descr, name string
	kind, oper  int
	alias       string
}

func (r *rows) interfaces(ifs []iface) {
	for _, f := range ifs {
		r.str(at(ifTable+".2", f.index), f.descr)
		r.int(at(ifTable+".3", f.index), f.kind)
		r.int(at(ifTable+".7", f.index), 1)
		r.int(at(ifTable+".8", f.index), f.oper)
		r.str(at(ifXTable+".1", f.index), f.name)
		r.str(at(ifXTable+".18", f.index), f.alias)
		r.add(at(ifXTable+".6", f.index), "70", strconv.Itoa(1000*f.index))
	}
}

type neighbour struct {
	local              int
	port               string
	mac                int
	theirPort, sysName string
}

func (r *rows) lldp(localMAC int, neighbours []neighbour) {
	r.int(lldpMIB+".3.1.0", 4)
	r.hex(lldpMIB+".3.2.0", mac(localMAC))
	for _, n := range neighbours {
		r.int(at(lldpMIB+".3.7.1.2", n.local), 5)
		r.str(at(lldpMIB+".3.7.1.3", n.local), n.port)
		r.str(at(lldpMIB+".3.7.1.4", n.local), n.port)
		r.int(at(lldpMIB+".4.1.1.4.0", n.local, 1), 4)
		r.hex(at(lldpMIB+".4.1.1.5.0", n.local, 1), mac(n.mac))
		r.int(at(lldpMIB+".4.1.1.6.0", n.local, 1), 5)
		r.str(at(lldpMIB+".4.1.1.7.0", n.local, 1), n.theirPort)
		r.str(at(lldpMIB+".4.1.1.8.0", n.local, 1), n.theirPort)
		r.str(at(lldpMIB+".4.1.1.9.0", n.local, 1), n.sysName)
	}
}

type learned struct{ fdb, mac, port, status int }

// fdb: ports maps the bridge port to its ifIndex.
func (r *rows) fdb(ports map[int]int, entries []learned) {
	r.int(bridge+".1.2.0", len(ports))
	for port, ifIndex := range ports {
		r.int(at(bridge+".1.4.1.2", port), ifIndex)
	}
	for _, e := range entries {
		r.int(at(bridge+".7.1.2.2.1.2", e.fdb)+"."+macOID(e.mac), e.port)
		r.int(at(bridge+".7.1.2.2.1.3", e.fdb)+"."+macOID(e.mac), e.status)
	}
}

func ciscoStack() []byte {
	var r rows
	ifs := []iface{
		{10101, "GigabitEthernet1/0/1", "Gi1/0/1", 6, 1, "uplink core"},
		{10102, "GigabitEthernet1/0/2", "Gi1/0/2", 6, 1, "po1 member"},
		{10103, "GigabitEthernet1/0/3", "Gi1/0/3", 6, 2, ""},
		{20101, "GigabitEthernet2/0/1", "Gi2/0/1", 6, 1, "po1 member"},
		{20102, "GigabitEthernet2/0/2", "Gi2/0/2", 6, 1, "Team 7-3"},
		{5001, "Port-channel1", "Po1", 53, 1, "po1"},
		{40, "Vlan40", "Vl40", 53, 1, ""},
	}
	r.device("1.3.6.1.4.1.9.1.65535", "synthetic-stack-1", 8640000, len(ifs))
	r.interfaces(ifs)
	// LAG: LACP for Gi1/0/2, PAgP for Gi2/0/1, ifStack for both.
	r.int("1.2.840.10006.300.43.1.2.1.1.13.10102", 5001)
	r.int("1.2.840.10006.300.43.1.2.1.1.13.10101", 0)
	r.int("1.3.6.1.4.1.9.9.98.1.1.1.1.8.20101", 5001)
	r.int("1.3.6.1.2.1.31.1.2.1.3.5001.10102", 1)
	r.int("1.3.6.1.2.1.31.1.2.1.3.5001.20101", 1)
	// ENTITY: stack(1) containing two chassis. Ports (class 10): Gi1/0/1-2 on
	// the network module, Gi1/0/3 on switch 1, Gi2/0/1-2 on switch 2.
	r.ticks("1.3.6.1.2.1.47.1.4.1.0", 100)
	for _, e := range []struct {
		index, class, in, pos int
		name, serial, model   string
	}{
		{1, 11, 0, -1, "Stack", "", ""},
		{1000, 3, 1, 1, "Switch 1", "SYN0000A001", "SYN-STACK-48"},
		{2000, 3, 1, 2, "Switch 2", "SYN0000A002", "SYN-STACK-48"},
		{1001, 9, 1000, 1, "Switch 1 - Network Module", "SYN0000M001", "SYN-NM-4G"},
		{1101, 10, 1001, 1, "GigabitEthernet1/0/1", "", ""},
		{1102, 10, 1001, 2, "GigabitEthernet1/0/2", "", ""},
		{1103, 10, 1000, 3, "GigabitEthernet1/0/3", "", ""},
		{2101, 10, 2000, 1, "GigabitEthernet2/0/1", "", ""},
		{2102, 10, 2000, 2, "GigabitEthernet2/0/2", "", ""},
	} {
		r.str(at(entity+".2", e.index), e.name)
		r.int(at(entity+".4", e.index), e.in)
		r.int(at(entity+".5", e.index), e.class)
		r.int(at(entity+".6", e.index), e.pos)
		r.str(at(entity+".7", e.index), e.name)
		r.str(at(entity+".11", e.index), e.serial)
		r.str(at(entity+".13", e.index), e.model)
	}
	// entAliasMappingIdentifier: port entity to ifIndex (B1-R05). The logical
	// interfaces (Po1, Vl40) have no port entity.
	for _, p := range [][2]int{{1101, 10101}, {1102, 10102}, {1103, 10103}, {2101, 20101}, {2102, 20102}} {
		r.oid(at("1.3.6.1.2.1.47.1.3.2.1.2", p[0], 0), at(ifTable+".1", p[1]))
	}
	// StackWise: indexed by entPhysicalIndex; 1 master, 4 standby.
	r.int(stackwise+".1.1.3.0", 1)
	for _, m := range []struct{ index, number, role, state int }{{1000, 1, 1, 4}, {2000, 2, 4, 4}} {
		r.gauge(at(stackwise+".1.2.1.1.1", m.index), m.number)
		r.int(at(stackwise+".1.2.1.1.3", m.index), m.role)
		r.int(at(stackwise+".1.2.1.1.6", m.index), m.state)
	}
	r.lldp(1, []neighbour{{10101, "GigabitEthernet1/0/1", 2, "Gi1/0/24", "synthetic-core-1.example.test"}})
	// CDP on Gi1/0/1 names the same device as LLDP; on Gi2/0/2 a device
	// without LLDP (remote identity unverified).
	r.int(cdpMIB+".1.3.1.0", 1)
	for _, n := range []struct {
		local              int
		device, port, addr string
	}{
		{10101, "synthetic-core-1.example.test", "GigabitEthernet1/0/24", "c0000202"},
		{20102, "synthetic-ap-switch(SYN0000X009)", "GigabitEthernet0/1", "c0000209"},
	} {
		r.hex(at(cdpMIB+".1.2.1.1.4", n.local, 1), n.addr)
		r.str(at(cdpMIB+".1.2.1.1.6", n.local, 1), n.device)
		r.str(at(cdpMIB+".1.2.1.1.7", n.local, 1), n.port)
	}
	r.fdb(map[int]int{1: 10101, 2: 10102, 3: 20102}, []learned{{40, 16, 3, 3}, {40, 17, 1, 3}, {40, 18, 1, 3}, {40, 19, 9, 3}, {40, 20, 2, 4}})
	return r.render()
}

// accessSwitch: a single chassis whose LLDP numbers its ports as the bridge
// does (local port 24 is not ifIndex 10124: resolved by name).
func accessSwitch() []byte {
	var r rows
	var ifs []iface
	ports := map[int]int{}
	for i := 1; i <= 24; i++ {
		oper := 1
		if i%3 == 0 {
			oper = 2
		}
		ifs = append(ifs, iface{10100 + i, fmt.Sprintf("GigabitEthernet1/0/%d", i), fmt.Sprintf("Gi1/0/%d", i), 6, oper, ""})
		ports[i] = 10100 + i
	}
	r.device("1.3.6.1.4.1.9.1.65534", "synthetic-access-1", 4320000, len(ifs))
	r.interfaces(ifs)
	r.ticks("1.3.6.1.2.1.47.1.4.1.0", 100)
	r.str(entity+".2.1", "Chassis")
	r.int(entity+".4.1", 0)
	r.int(entity+".5.1", 3)
	r.int(entity+".6.1", -1)
	r.str(entity+".7.1", "1")
	r.str(entity+".11.1", "SYN0000B001")
	r.str(entity+".13.1", "SYN-ACCESS-24")
	r.lldp(2, []neighbour{{24, "GigabitEthernet1/0/24", 1, "Gi1/0/1", "synthetic-stack-1"}})
	var macs []learned
	for i := 1; i <= 20; i++ {
		macs = append(macs, learned{40, 30 + i, i, 3})
	}
	r.fdb(ports, macs)
	return r.render()
}

func hillstone() []byte {
	var r rows
	ifs := []iface{
		{1, "ethernet0/0", "ethernet0/0", 6, 1, "ISP-A"},
		{2, "ethernet0/1", "ethernet0/1", 6, 1, "ISP-B"},
		{3, "ethernet0/2", "ethernet0/2", 6, 2, ""},
		{10, "aggregate1", "aggregate1", 161, 1, "inside"},
	}
	r.device("1.3.6.1.4.1.28557.1.65535", "synthetic-fw-1", 360000, len(ifs))
	r.interfaces(ifs)
	// sysSerialNumber, sysCPU (percent), sysTotalMemory and sysCurMemory (KB).
	r.str(hillMIB+".1.0", "SYN0000F001")
	r.int(hillMIB+".3.0", 3)
	r.gauge(hillMIB+".4.0", 16000000)
	r.gauge(hillMIB+".5.0", 4000000)
	r.int(hillMIB+".8.0", 4) // sysHAStatus master (V1 hillstone_ha)
	return r.render()
}
