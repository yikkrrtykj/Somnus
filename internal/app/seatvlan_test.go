package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
)

type mibTable = map[string]snmptest.Value

func octets(b ...byte) snmptest.Value { return snmptest.Value{Type: gosnmp.OctetString, Value: b} }
func text(s string) snmptest.Value    { return octets([]byte(s)...) }
func integer(n int) snmptest.Value    { return snmptest.Value{Type: gosnmp.Integer, Value: n} }

// iosSwitch is a Catalyst as it answers without a VLAN: its identity, chassis
// and ports, and no forwarding table at all.
func iosSwitch(name, serial string, ports map[int]string) mibTable {
	t := mibTable{
		"1.3.6.1.2.1.1.1.0": text("Cisco IOS Software, C2960X Software (C2960X-UNIVERSALK9-M), Version 15.2(7)E"),
		"1.3.6.1.2.1.1.2.0": {Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.9.1.1208"},
		"1.3.6.1.2.1.1.5.0": text(name), "1.3.6.1.2.1.2.1.0": integer(len(ports) + 1),
		"1.3.6.1.2.1.47.1.4.1.0":         {Type: gosnmp.TimeTicks, Value: uint32(100)},
		"1.3.6.1.2.1.47.1.1.1.1.4.1001":  integer(0),
		"1.3.6.1.2.1.47.1.1.1.1.5.1001":  integer(3),
		"1.3.6.1.2.1.47.1.1.1.1.7.1001":  text("1"),
		"1.3.6.1.2.1.47.1.1.1.1.11.1001": text(serial),
		"1.3.6.1.2.1.47.1.1.1.1.13.1001": text("WS-C2960X-24TS-L"),
		"1.3.6.1.2.1.2.2.1.1.5001":       integer(5001),
		"1.3.6.1.2.1.2.2.1.2.5001":       text("Port-channel1"),
		"1.3.6.1.2.1.2.2.1.3.5001":       integer(161),
		"1.3.6.1.2.1.2.2.1.7.5001":       integer(1),
		"1.3.6.1.2.1.2.2.1.8.5001":       integer(1),
		"1.3.6.1.2.1.31.1.1.1.1.5001":    text("Po1"),
		"1.3.6.1.2.1.31.1.1.1.18.5001":   text("to core"),
	}
	for n, alias := range ports {
		i := 10100 + n
		col := func(oid string) string { return fmt.Sprintf("%s.%d", oid, i) }
		t[col("1.3.6.1.2.1.2.2.1.1")], t[col("1.3.6.1.2.1.2.2.1.3")] = integer(i), integer(6)
		t[col("1.3.6.1.2.1.2.2.1.2")] = text(fmt.Sprintf("GigabitEthernet0/%d", n))
		t[col("1.3.6.1.2.1.2.2.1.7")], t[col("1.3.6.1.2.1.2.2.1.8")] = integer(1), integer(1)
		t[col("1.3.6.1.2.1.31.1.1.1.1")], t[col("1.3.6.1.2.1.31.1.1.1.18")] = text(fmt.Sprintf("Gi0/%d", n)), text(alias)
	}
	return t
}

// fdbTable is the BRIDGE-MIB of one VLAN: where maps a MAC's last byte to
// its ifIndex. Bridge port numbers are the VLAN's own. An ifIndex of 0 is a
// port the bridge port table does not name.
func fdbTable(where map[byte]int, statuses bool) mibTable {
	t := mibTable{}
	bridge := map[int]int{}
	for m, ifIndex := range where {
		bridge[ifIndex] = 40 + ifIndex%1000
		idx := fmt.Sprintf("2.0.0.0.100.%d", m)
		t["1.3.6.1.2.1.17.4.3.1.2."+idx] = integer(bridge[ifIndex])
		if statuses {
			t["1.3.6.1.2.1.17.4.3.1.3."+idx] = integer(3)
		}
	}
	for ifIndex, bp := range bridge {
		if ifIndex > 0 {
			t[fmt.Sprintf("1.3.6.1.2.1.17.1.4.1.2.%d", bp)] = integer(ifIndex)
		}
	}
	return t
}

// The stage of a real event: Catalyst switches whose seats are in VLAN 100
// and whose forwarding table is empty unless it is asked for that VLAN. All
// ten seats are found; the spare switch without descriptions has no
// seat and is not asked by VLAN; the seats follow their cables to the one with
// the same descriptions. A row typed by hand while the seats were
// not found does no harm.
func TestSeatsOfAPlayerVLANAreFound(t *testing.T) {
	prom := &pingAnswers{}
	b := newBlankInstall(t, prom.ServeHTTP)
	raw, err := os.ReadFile("../../fixtures/v2/config/filled-in.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	const key = "stage-test"
	seat := func(team, n int) byte { return byte(10*team + n) }
	ip := func(m byte) string { return fmt.Sprintf("192.0.2.%d", m) }
	ports := func(team int) map[int]string {
		out := map[int]string{}
		for n := 1; n <= 5; n++ {
			out[n] = fmt.Sprintf("team %d-%d", team, n)
		}
		return out
	}
	// Every switch also sees the core and the other stage on its uplink.
	fdb := func(team int) map[byte]int {
		out := map[byte]int{1: 5001}
		for n := 1; n <= 5; n++ {
			out[seat(team, n)], out[seat(3-team, n)] = 10100+n, 5001
		}
		return out
	}
	plain := map[int]string{1: "", 2: ""}
	tables := []mibTable{iosSwitch("core", "SN-CORE", nil), iosSwitch("stage1", "SN-1", ports(1)), iosSwitch("spare1", "SN-2", ports(1)),
		iosSwitch("stage2", "SN-3", ports(2)), iosSwitch("spare2", "SN-4", plain)}
	// stage1 says which VLAN its ports are in; stage2 does not, and leaves
	// the status column out, so there the player VLANs of the page are read.
	for n := 1; n <= 5; n++ {
		tables[1][fmt.Sprintf("1.3.6.1.4.1.9.9.68.1.2.2.1.2.%d", 10100+n)] = integer(100)
	}
	for team := 1; team <= 2; team++ {
		for n := 1; n <= 5; n++ {
			a := netip.MustParseAddr(ip(seat(team, n))).As4()
			idx := fmt.Sprintf("100.%d.%d.%d.%d", a[0], a[1], a[2], a[3])
			tables[0]["1.3.6.1.2.1.4.22.1.1."+idx] = integer(100)
			tables[0]["1.3.6.1.2.1.4.22.1.2."+idx] = octets(2, 0, 0, 0, 100, seat(team, n))
			tables[0]["1.3.6.1.2.1.4.22.1.3."+idx] = snmptest.Value{Type: gosnmp.IPAddress, Value: ip(seat(team, n))}
			tables[0]["1.3.6.1.2.1.4.22.1.4."+idx] = integer(3)
		}
	}
	roles := []string{"core", "stage", "stage", "stage", "stage"}
	caps := []string{"ifmib", "lag", "entity", "stackwise", "fdb"}
	var agents []*snmptest.Agent
	var targets []any
	for i := range tables {
		a, err := snmptest.Listen(fmt.Sprintf("127.0.40.%d:0", 10+i), key, tables[i])
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		agents = append(agents, a)
		at := netip.MustParseAddrPort(a.Addr().String())
		targets = append(targets, map[string]any{"address": at.Addr().String(), "port": at.Port(), "kind": "switch", "role": roles[i], "credential": "v1-snmp", "capabilities": caps})
	}
	stage1 := fdb(1)
	stage1[99] = 0 // an entry on a port the VLAN's port table leaves out
	agents[1].SetVLAN(100, fdbTable(stage1, true))
	agents[3].SetVLAN(100, fdbTable(fdb(2), false))
	uplink := fdb(1)
	for n := 1; n <= 5; n++ {
		uplink[seat(1, n)] = 5001
	}
	agents[2].SetVLAN(100, fdbTable(uplink, true))
	link := func(sw, oper int) {
		for n := 1; n <= 5; n++ {
			tables[sw][fmt.Sprintf("1.3.6.1.2.1.2.2.1.8.%d", 10100+n)] = integer(oper)
		}
	}
	link(2, 2)
	// The uptime goes on, as on a real switch.
	started, stop := time.Now(), make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex // tables
	tick := func() {
		mu.Lock()
		defer mu.Unlock()
		for i, a := range agents {
			tables[i]["1.3.6.1.2.1.1.3.0"] = snmptest.Value{Type: gosnmp.TimeTicks, Value: uint32(500000 + time.Since(started)/(10*time.Millisecond))}
			a.SetTable(tables[i])
		}
	}
	tick()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Millisecond):
				tick()
			}
		}
	}()
	defer wg.Wait()
	defer close(stop)

	doc["collection"] = map[string]any{"allowed_cidrs": []string{"127.0.40.0/24"}, "targets": targets,
		"credentials": map[string]any{"v1-snmp": map[string]any{"version": "2c", "community_env": "MONITOR_V1_SNMP_COMMUNITY", "community": map[string]any{"$secret": map[string]any{"value": key}}}}}
	inf := doc["infra"].(map[string]any)
	// The switch has no VLAN 101, and does not answer for it.
	inf["business_vlans"] = []any{map[string]any{"vlan": 100, "name": "Players", "purpose": "player", "target": "127.0.40.10"},
		map[string]any{"vlan": 101, "name": "Players 2", "purpose": "player", "target": "127.0.40.10"},
		map[string]any{"vlan": 50, "name": "Staff", "purpose": "staff", "target": "127.0.40.10"}}
	for _, k := range []string{"gateways", "firewall", "tunnels", "resources", "isp"} {
		delete(inf, k)
	}
	doc["integrations"].(map[string]any)["unifi"].(map[string]any)["enabled"] = false
	pl := doc["monitor"].(map[string]any)["players"].(map[string]any)
	pl["layout"], pl["static"] = "match-5v5", []string{"1-2=" + ip(seat(1, 2))}
	delete(pl, "team_order")
	if bs, ok := doc["bigscreen"].(map[string]any); ok {
		bs["layout"] = "match-5v5"
		delete(bs, "team_order")
		delete(bs, "stage_groups")
	}
	raw, _ = json.Marshal(doc)
	_, rev, err := b.a.ConfigSvc.Active(context.Background(), blankWS)
	if err != nil {
		t.Fatal(err)
	}
	b.applyBody(raw, rev.Revision)

	view := func() (string, int) {
		p, ok := b.a.Players.Get(blankWS)
		if !ok {
			return "no view yet", 0
		}
		var out []string
		good := 0
		for _, tm := range p.View.Teams {
			for _, s := range tm.Seats {
				line := fmt.Sprintf("%d-%d %s", s.Team, s.Seat, s.Status)
				for _, e := range s.Entries {
					line += fmt.Sprintf(" %s/%s/%s", e.Address, e.Position, e.Source)
					if s.Status == players.StatusOnline && len(s.Entries) == 1 && e.Position == players.PositionConfirmed && e.Address == ip(seat(s.Team, s.Seat)) {
						good++
					}
				}
				out = append(out, line)
			}
		}
		return strings.Join(out, "\n"), good
	}
	for end := time.Now().Add(90 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		got, good := view()
		if good == 10 {
			t.Logf("ten seats after %s", time.Since(started).Round(time.Second))
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d of 10 seats:\n%s", good, got)
		}
	}
	if n := agents[4].VLANRequests(); n != 0 {
		t.Errorf("a switch without seats was asked %d times by VLAN", n)
	}
	// The cables of team 1 go to the spare switch, whose ports carry the same
	// descriptions, and back: the seats follow them.
	wait := func(what string, sw int) {
		t.Helper()
		at := time.Now()
		on := func() int {
			p, _ := b.a.Players.Get(blankWS)
			n := 0
			for _, s := range p.View.Teams[0].Seats {
				if s.Port != nil && s.Port.Device == targets[sw].(map[string]any)["address"] && s.Other == nil {
					n++
				}
			}
			return n
		}
		for {
			got, good := view()
			if good == 10 && on() == 5 {
				t.Logf("%s: ten seats after %s", what, time.Since(at).Round(time.Second))
				return
			}
			if time.Since(at) > 100*time.Second {
				t.Fatalf("%s: %d of 10 seats, %d on the switch in use:\n%s", what, good, on(), got)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	for _, now := range []int{2, 1} {
		mu.Lock()
		link(now, 1)
		link(3-now, 2)
		mu.Unlock()
		agents[now].SetVLAN(100, fdbTable(fdb(1), true))
		agents[3-now].SetVLAN(100, fdbTable(uplink, true))
		wait(fmt.Sprintf("cables moved to switch %d", now), now)
	}
}
