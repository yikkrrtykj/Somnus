package wsconfig_test

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

func derived(t *testing.T, collection, infraRaw, monitor string, names wsconfig.Names) (gateways, pings string) {
	t.Helper()
	var iw infra.WorkspaceFile
	if err := wsconfig.StrictInto(json.RawMessage(infraRaw), &iw); err != nil {
		t.Fatal(err)
	}
	wsconfig.DeriveInfra(&iw, json.RawMessage(collection), json.RawMessage(monitor), names)
	iw.ID = "w"
	if _, err := infra.Validate(iw); err != nil {
		t.Fatalf("derived infra section: %v", err)
	}
	var mw ping.WorkspaceFile
	if err := wsconfig.StrictInto(json.RawMessage(monitor), &mw); err != nil {
		t.Fatal(err)
	}
	wsconfig.DerivePings(&mw, json.RawMessage(collection), json.RawMessage(infraRaw), names)
	if _, err := ping.Validate("w", mw); err != nil {
		t.Fatalf("derived monitor section: %v", err)
	}
	var g, p []string
	for _, x := range iw.Gateways {
		g = append(g, fmt.Sprintf("%s:%s@%s", x.Kind, x.Name, x.Address))
	}
	for _, x := range mw.Targets {
		s := fmt.Sprintf("%s:%s@%s", x.Job, x.Name, x.Address)
		if x.Stage {
			s += "*"
		}
		p = append(p, s)
	}
	return strings.Join(g, " "), strings.Join(p, " ")
}

const deriveSwitches = `{"allowed_cidrs":["10.0.0.0/24"],"credentials":{"snmp":{"version":"2c","community_env":"X"}},"targets":[
	{"address":"10.0.0.1","kind":"switch","role":"core","credential":"snmp","capabilities":["ifmib","fdb"]},
	{"address":"10.0.0.31","kind":"switch","role":"stage","credential":"snmp","capabilities":["ifmib"]},
	{"address":"10.0.0.11","kind":"switch","role":"access","credential":"snmp","capabilities":["ifmib"]},
	{"address":"10.0.0.254","kind":"firewall","role":"firewall","credential":"snmp","capabilities":["ifmib"]}]}`

// A switch, a firewall, an ISP line and a server filled in once are on the
// infrastructure screens and pinged.
func TestDevicesAreFilledInOnce(t *testing.T) {
	names := func(a string) string {
		return map[string]string{"10.0.0.1": "Core", "10.0.0.31": "Switch", "10.0.0.11": "Switch"}[a]
	}
	inf := `{"isp":{"auto_discovery":false,"discovery_targets":[],"wan_keywords":[],"lines":[{"name":"ISP-A","gateway":"203.0.113.1"}]},
		"firewall":{"name":"","vip":"10.0.0.254","ha_mode":"active_standby","units":[{"name":"FW-1","address":"10.0.0.252"},{"name":"FW-2","address":"10.0.0.253"}]},
		"gateways":[{"name":"Game","kind":"server","address":"10.0.0.80"},{"name":"Relay","kind":"remote","address":"198.51.100.9"}],"resources":[]}`
	g, p := derived(t, deriveSwitches, inf, `{"targets":[],"custom":{}}`, names)
	// Two devices may call themselves "Switch".
	if want := "server:Game@10.0.0.80 remote:Relay@198.51.100.9 core:Core@10.0.0.1 stage:Switch@10.0.0.31 distribution:Switch (10.0.0.11)@10.0.0.11 isp_gateway:ISP-A@203.0.113.1"; g != want {
		t.Errorf("gateways\n got %s\nwant %s", g, want)
	}
	// The remote one belongs to the custom Ping job.
	if want := "infra-srv-ping:Game@10.0.0.80 infra-core-ping:Core@10.0.0.1 infra-dist-ping:Switch@10.0.0.31* infra-dist-ping:Switch@10.0.0.11 " +
		infra.GatewayJob("firewall_vip") + ":firewall@10.0.0.254 " + infra.GatewayJob("firewall_unit") + ":FW-1@10.0.0.252 " +
		infra.GatewayJob("firewall_unit") + ":FW-2@10.0.0.253 " + infra.GatewayJob("isp_gateway") + ":ISP-A@203.0.113.1"; p != want {
		t.Errorf("pings\n got %s\nwant %s", p, want)
	}
	// Not collected yet: the address stands in for the name.
	if g, _ = derived(t, deriveSwitches, `{"gateways":[],"resources":[]}`, `{"targets":[],"custom":{}}`, nil); !strings.Contains(g, "core:10.0.0.1@10.0.0.1") {
		t.Errorf("without names: %s", g)
	}
}

// Firewalls that have nothing to do with the first one, as the page writes
// them (web/e2e/config-devices.spec.ts): each is on the screens, pinged and
// searched for WAN lines.
func TestOtherFirewalls(t *testing.T) {
	inf := `{"firewall":{"name":"FW","vip":"10.0.0.2","ha_mode":"none","units":[]},
		"isp":{"auto_discovery":true,"discovery_targets":["10.0.0.2","10.0.0.25"]},
		"gateways":[{"name":"OB","kind":"firewall_vip","address":"10.0.0.25"}],"resources":[]}`
	col := `{"allowed_cidrs":["10.0.0.2/32","10.0.0.25/32"],"credentials":{"v1-snmp":{"version":"2c","community_env":"X"}},"targets":[
		{"address":"10.0.0.2","kind":"firewall","role":"firewall","credential":"v1-snmp","capabilities":["ifmib","wan"]},
		{"address":"10.0.0.25","kind":"firewall","role":"firewall","credential":"v1-snmp","capabilities":["ifmib","wan"]}]}`
	g, p := derived(t, col, inf, `{"targets":[],"custom":{}}`, nil)
	if want := "firewall_vip:OB@10.0.0.25"; g != want {
		t.Errorf("gateways %s, want %s", g, want)
	}
	if job := infra.GatewayJob("firewall_vip"); p != job+":OB@10.0.0.25 "+job+":FW@10.0.0.2" {
		t.Errorf("pings %s", p)
	}
}

// A configuration that names every device in every list (an import from V1,
// or one made before) keeps its entries, names and keys; nothing is pinged
// twice.
func TestWrittenEntriesWin(t *testing.T) {
	inf := `{"isp":{"auto_discovery":false,"discovery_targets":[],"wan_keywords":[],"lines":[{"name":"ISP-A","gateway":"203.0.113.1"}]},
		"firewall":{"name":"FW","vip":"10.0.0.254","ha_mode":"none","units":[{"name":"FW-1","address":"10.0.0.252"}]},
		"gateways":[{"name":"My core","kind":"core","address":"10.0.0.1"},{"name":"Arena 1","kind":"stage","address":"10.0.0.31"},
			{"name":"SW-11","kind":"distribution","address":"10.0.0.11"},{"name":"Line A","kind":"isp_gateway","address":"203.0.113.1"},{"name":"Game","kind":"server","address":"10.0.0.80"}],"resources":[]}`
	vip := infra.GatewayJob("firewall_vip")
	mon := `{"targets":[{"job":"infra-core-ping","address":"10.0.0.1","name":"My core"},{"job":"infra-dist-ping","address":"10.0.0.31","name":"Arena 1"},
		{"job":"infra-core-ping","address":"10.0.0.11","name":"SW-11"},{"job":"infra-srv-ping","address":"10.0.0.80","name":"Game"},
		{"job":"` + vip + `","address":"10.0.0.254","name":"FW"},{"job":"` + vip + `","address":"10.0.0.252","name":"FW-1"},
		{"job":"` + infra.GatewayJob("isp_gateway") + `","address":"203.0.113.1","name":"ISP-A"}],"custom":{}}`
	g, p := derived(t, deriveSwitches, inf, mon, func(string) string { return "other" })
	if want := "core:My core@10.0.0.1 stage:Arena 1@10.0.0.31 distribution:SW-11@10.0.0.11 isp_gateway:Line A@203.0.113.1 server:Game@10.0.0.80"; g != want {
		t.Errorf("gateways\n got %s\nwant %s", g, want)
	}
	if want := "infra-core-ping:My core@10.0.0.1 infra-dist-ping:Arena 1@10.0.0.31* infra-core-ping:SW-11@10.0.0.11 infra-srv-ping:Game@10.0.0.80 " +
		vip + ":FW@10.0.0.254 " + vip + ":FW-1@10.0.0.252 " + infra.GatewayJob("isp_gateway") + ":ISP-A@203.0.113.1"; p != want {
		t.Errorf("pings\n got %s\nwant %s", p, want)
	}
	// A server written only in the Ping list is a server like any other.
	g, _ = derived(t, `{"credentials":{},"targets":[],"allowed_cidrs":[]}`, `{"gateways":[],"resources":[]}`, `{"targets":[{"job":"infra-srv-ping","address":"10.0.0.99"}],"custom":{}}`, nil)
	if g != "server:10.0.0.99@10.0.0.99" {
		t.Errorf("a server of the Ping list: %q", g)
	}
}

// The far end of a tunnel is pinged like a server, is no server in the list
// of switches and servers, and is not down before it has answered once.
func TestTunnelPeerIsPinged(t *testing.T) {
	inf := `{"gateways":[{"name":"OB-1","kind":"peer","address":"198.51.100.77"},{"name":"Game","kind":"server","address":"198.51.100.10"}],"resources":[]}`
	var iw infra.WorkspaceFile
	if err := wsconfig.StrictInto(json.RawMessage(inf), &iw); err != nil {
		t.Fatal(err)
	}
	iw.ID = "ws"
	c, err := infra.Validate(iw)
	if err != nil {
		t.Fatal(err)
	}
	if c.Gateways[0].Key || !c.Gateways[1].Key {
		t.Errorf("key devices: %+v", c.Gateways)
	}
	var pw ping.WorkspaceFile
	wsconfig.DerivePings(&pw, nil, json.RawMessage(inf), nil)
	want := []ping.TargetFile{{Job: "infra-srv-ping", Address: "198.51.100.77", Name: "OB-1", Auto: true}, {Job: "infra-srv-ping", Address: "198.51.100.10", Name: "Game"}}
	if !reflect.DeepEqual(pw.Targets, want) {
		t.Errorf("pings %+v", pw.Targets)
	}
}

// The players' addresses are read from the core's ARP table.
func TestCoreReadsARP(t *testing.T) {
	var wf collect.WorkspaceFile
	if err := wsconfig.StrictInto(json.RawMessage(deriveSwitches), &wf); err != nil {
		t.Fatal(err)
	}
	wsconfig.DeriveCollection(&wf, nil, nil)
	if !reflect.DeepEqual(wf.Targets[0].Capabilities, []string{"ifmib", "fdb", "arp"}) || len(wf.Targets[1].Capabilities) != 1 {
		t.Fatalf("%+v", wf.Targets)
	}
	wsconfig.DeriveCollection(&wf, nil, nil)
	if len(wf.Targets[0].Capabilities) != 3 {
		t.Fatalf("added twice: %v", wf.Targets[0].Capabilities)
	}
}

// The thresholds are set once; an infra section with its own keeps them.
func TestThresholdsAreSetOnce(t *testing.T) {
	mon := json.RawMessage(`{"targets":[],"custom":{},"loss_pct":3,"rtt_ms":20}`)
	var wf infra.WorkspaceFile
	wsconfig.DeriveInfra(&wf, nil, mon, nil)
	if wf.ICMP == nil || *wf.ICMP.LossPct != 3 || *wf.ICMP.RTTMs != 20 {
		t.Fatalf("%+v", wf.ICMP)
	}
	loss, rtt := 5.0, 50.0
	wf.ICMP = &infra.ICMPFile{LossPct: &loss, RTTMs: &rtt}
	wsconfig.DeriveInfra(&wf, nil, mon, nil)
	if *wf.ICMP.LossPct != 5 || *wf.ICMP.RTTMs != 50 {
		t.Fatalf("own thresholds replaced: %+v", wf.ICMP)
	}
	wf.ICMP = nil
	wsconfig.DeriveInfra(&wf, nil, json.RawMessage(`{"targets":[],"custom":{}}`), nil)
	if wf.ICMP != nil {
		t.Fatalf("thresholds assumed: %+v", wf.ICMP)
	}
}

// Only what the firewall and the lines add by themselves may stay silent
// without being called down.
func TestDerivedPingMarks(t *testing.T) {
	inf := `{"isp":{"auto_discovery":false,"discovery_targets":[],"wan_keywords":[],"lines":[{"name":"ISP-A","gateway":"203.0.113.1"},{"name":"ISP-B","gateway":"203.0.113.9"}]},
		"firewall":{"name":"FW","vip":"10.0.0.254","ha_mode":"none","units":[]},
		"gateways":[{"name":"Game","kind":"server","address":"10.0.0.80"}],"resources":[]}`
	mw := ping.WorkspaceFile{Targets: []ping.TargetFile{
		{Job: "infra-srv-ping", Address: "10.0.0.80", Name: "Game"},
		{Job: infra.GatewayJob("isp_gateway"), Address: "203.0.113.1", Name: "ISP-A"},
	}}
	wsconfig.DerivePings(&mw, json.RawMessage(deriveSwitches), json.RawMessage(inf), nil)
	c, err := ping.Validate("w", mw)
	if err != nil {
		t.Fatal(err)
	}
	var auto []string
	for _, x := range c.Targets {
		if x.Auto {
			auto = append(auto, x.Address)
		}
	}
	if got := strings.Join(auto, " "); got != "10.0.0.254 203.0.113.9" {
		t.Errorf("auto %q", got)
	}
}

// Devices over the limit of the screens are named by the pre-flight, never
// dropped in silence; they are still polled, so the configuration stands.
func TestDevicesOverTheLimitAreNamed(t *testing.T) {
	over := func(n int) any {
		t.Helper()
		var targets []string
		for i := range n {
			targets = append(targets, fmt.Sprintf(`{"address":"10.0.%d.%d","kind":"switch","role":"access","credential":"c","capabilities":["ifmib"]}`, i/250, i%250+1))
		}
		cand := wsconfig.Default()
		cand.Collection = json.RawMessage(`{"allowed_cidrs":["10.0.0.0/16"],"credentials":{"c":{"version":"2c","community_env":"X"}},"targets":[` + strings.Join(targets, ",") + `]}`)
		cand.Infra = json.RawMessage(`{"gateways":[],"resources":[]}`)
		var got any
		for _, c := range wsconfig.Preflight("w", wsconfig.Default(), 0, 0, cand, wsconfig.Evidence{Env: collect.Env{Getenv: func(string) string { return "x" }}}, time.Now()).Checks {
			if c.Reason == wsconfig.ReasonDevicesOverLimit && c.Status == wsconfig.CheckWarn {
				got = c.Params["over"]
			}
		}
		return got
	}
	if got := over(infra.MaxGateways); got != nil {
		t.Fatalf("at the limit: %v", got)
	}
	if got := over(infra.MaxGateways + 3); got != 3 {
		t.Fatalf("over the limit: %v", got)
	}
}

// Every switch is asked for CPU and memory without being typed into a list
// of its own; a firewall and a written entry stay as they are.
func TestSwitchesAreMeasured(t *testing.T) {
	iw := infra.WorkspaceFile{Resources: []infra.ResourceFile{{Name: "My core", Address: "10.0.0.1", Vendor: "cisco"}},
		Gateways: []infra.GatewayFile{{Name: "Hall A", Kind: "distribution", Address: "10.0.0.11"}}}
	wsconfig.DeriveInfra(&iw, json.RawMessage(deriveSwitches), nil, nil)
	want := []infra.ResourceFile{{Name: "My core", Address: "10.0.0.1", Vendor: "cisco"},
		{Name: "10.0.0.31", Address: "10.0.0.31", Vendor: infra.VendorAuto}, {Name: "Hall A", Address: "10.0.0.11", Vendor: infra.VendorAuto}}
	if !reflect.DeepEqual(iw.Resources, want) {
		t.Fatalf("resources %+v", iw.Resources)
	}
}

// The two units of a pair are read on their own addresses, like the shared
// one but for the WAN lines, which stay there.
func TestUnitsOfAPairAreRead(t *testing.T) {
	const pair = `{"firewall":{"name":"FW","vip":"192.0.2.254","ha_mode":"active_standby","units":[{"name":"FW-1","address":"192.0.2.252"},{"name":"FW-2","address":"192.0.2.253"}]}}`
	run := func(collection, inf string) collect.WorkspaceFile {
		t.Helper()
		var wf collect.WorkspaceFile
		if err := wsconfig.StrictInto(json.RawMessage(collection), &wf); err != nil {
			t.Fatal(err)
		}
		wsconfig.DeriveCollection(&wf, json.RawMessage(inf), nil)
		return wf
	}
	units := func(wf collect.WorkspaceFile) string {
		var out []string
		for _, x := range wf.Targets {
			if x.Unit {
				out = append(out, fmt.Sprintf("%s:%d %s %v", x.Address, x.Port, x.Credential, x.Capabilities))
			}
		}
		return strings.Join(out, "; ")
	}
	vip := `{"credentials":{"a":{"version":"2c"},"b":{"version":"2c"}},"allowed_cidrs":["192.0.2.254/32"],"targets":[{"address":"192.0.2.1","kind":"switch","role":"core","credential":"a","capabilities":["ifmib"]},{"address":"192.0.2.254","port":1161,"kind":"firewall","role":"firewall","credential":"b","capabilities":["ifmib","wan"]}]}`
	wf := run(vip, pair)
	if got := units(wf); got != "192.0.2.252:1161 b [ifmib]; 192.0.2.253:1161 b [ifmib]" {
		t.Errorf("with the shared address: %s", got)
	}
	if got := strings.Join(wf.AllowedCIDRs, " "); got != "192.0.2.254/32 192.0.2.252/32 192.0.2.253/32" {
		t.Errorf("allowed: %s", got)
	}
	// Listed by hand: nothing is read twice, and what was chosen stays.
	byHand := strings.Replace(vip, `"targets":[`, `"targets":[{"address":"192.0.2.252","kind":"firewall","role":"firewall","credential":"a","capabilities":["ifmib","entity"]},`, 1)
	if got := units(run(byHand, pair)); got != "192.0.2.252:0 a [ifmib entity]; 192.0.2.253:1161 b [ifmib]" {
		t.Errorf("one by hand: %s", got)
	}
	// Without a shared address the community of the firewall page is used.
	noVIP := strings.Replace(pair, `"vip":"192.0.2.254",`, "", 1)
	if got := units(run(`{"credentials":{"a":{"version":"2c"},"v1-snmp-firewall":{"version":"2c"}},"allowed_cidrs":[],"targets":[]}`, noVIP)); got != "192.0.2.252:0 v1-snmp-firewall [ifmib]; 192.0.2.253:0 v1-snmp-firewall [ifmib]" {
		t.Errorf("no shared address: %s", got)
	}
	for name, inf := range map[string]string{
		"no section": "", "no firewall": `{"gateways":[]}`,
		"one firewall": `{"firewall":{"name":"FW","vip":"192.0.2.254","ha_mode":"none","units":[{"name":"FW-1","address":"192.0.2.252"}]}}`,
	} {
		if got := run(vip, inf); units(got) != "" || len(got.Targets) != 2 {
			t.Errorf("%s: %+v", name, got.Targets)
		}
	}
}

// The player VLANs of the infrastructure page reach every switch, found or
// typed in: a Cisco switch shows its seats only when it is asked for them.
func TestPlayerVLANsReachTheSwitches(t *testing.T) {
	wf := collect.WorkspaceFile{ID: "w", AllowedCIDRs: []string{"192.0.2.0/24"}, Credentials: map[string]collect.CredentialRef{"c": {Version: "2c", CommunityEnv: "X"}},
		Targets:   []collect.TargetFile{{Address: "192.0.2.11", Kind: "switch", Role: "stage", Credential: "c", Capabilities: []string{"ifmib", "fdb"}}, {Address: "192.0.2.254", Kind: "firewall", Role: "firewall", Credential: "c", Capabilities: []string{"ifmib"}}},
		Discovery: &collect.DiscoveryFile{StageRanges: []string{"192.0.2.31-34"}, Credential: "c"}}
	wsconfig.DeriveCollection(&wf, json.RawMessage(`{"business_vlans":[{"name":"b","purpose":"player","target":"192.0.2.1","vlan":101},
		{"name":"a","purpose":"player","target":"192.0.2.1","vlan":100},{"name":"s","purpose":"staff","target":"192.0.2.1","vlan":50}]}`), json.RawMessage(`{"players":{"layout":"5v5"}}`))
	w, err := collect.ValidateWorkspace(wf, collect.Env{Getenv: func(string) string { return "public-test" }})
	if err != nil {
		t.Fatal(err)
	}
	want := []int{100, 101}
	if !slices.Equal(w.Targets[0].PlayerVLANs, want) || w.Targets[1].PlayerVLANs != nil {
		t.Errorf("typed switch %v, firewall %v", w.Targets[0].PlayerVLANs, w.Targets[1].PlayerVLANs)
	}
	if !w.Targets[0].SeatsByPort {
		t.Error("players without an address are found by their port")
	}
	for _, players := range []string{`{"static":["1-1=192.0.2.60"]}`, `{"wired_cidrs":["192.0.2.0/24"]}`, `{"wireless_cidrs":["192.0.2.0/24"]}`, `{"macs":{"192.0.2.60":"00:00:5e:00:53:01"}}`} {
		if wsconfig.DeriveCollection(&wf, nil, json.RawMessage(`{"players":`+players+`}`)); wf.SeatsByPort {
			t.Errorf("%s: an address is written down", players)
		}
	}
	if got := w.Discovery.Target(netip.MustParseAddr("192.0.2.31")); !slices.Equal(got.PlayerVLANs, want) || !got.SeatFDB {
		t.Errorf("found switch: %+v", got.PlayerVLANs)
	}
}
