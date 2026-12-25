package wsconfig

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/unifi"
)

// A device is configured once, on its own page: a switch in the collection
// section, a firewall, an ISP line and a server in the infra section. What
// the other sections need of it is derived here when a section is loaded
// (and in the same way when it is checked before an apply), so nobody types
// one address into three lists.
//
// Nothing derived is ever stored. An entry that is written out always wins
// over the derived one of the same device: a configuration imported from V1
// or made before this names every device in every list, and runs with the
// same targets as before. Keys do not change either (job and address), so no
// alert or history starts again.
//
// The far end of a tunnel is a "peer": pinged like a server, but never a key
// device, and not reported as down before it has answered once. A "remote"
// gateway stays apart: it is measured by the custom Ping job,
// which has targets of its own (the devices added on the Ping page).

// Names finds the name of a device by its address ("" when unknown).
type Names func(address string) string

// switchTargets are the switches of a collection section with a place in
// the network (core, stage or access).
func switchTargets(raw json.RawMessage) []collect.TargetFile {
	var wf collect.WorkspaceFile
	if len(raw) == 0 || StrictInto(raw, &wf) != nil {
		return nil // reported by the collection section's own check
	}
	var out []collect.TargetFile
	for _, t := range wf.Targets {
		a, err := netip.ParseAddr(t.Address)
		if err != nil || !a.Unmap().Is4() || t.Kind != "switch" {
			continue
		}
		switch t.Role {
		case "core", "stage", "access":
			t.Address = a.Unmap().String()
			out = append(out, t)
		}
	}
	return out
}

// DeriveCollection completes wf: a core switch is the players' gateway, and
// their addresses are read from its ARP table, so a core whose FDB is read
// always has its ARP read too. The two units of a firewall pair are read as
// well, each on its own address: what answers at the shared one is only the
// unit that is active.
func DeriveCollection(wf *collect.WorkspaceFile, infraSection, monitorSection json.RawMessage) {
	deriveUnits(wf, infraSection)
	derivePlayerVLANs(wf, infraSection)
	wf.SeatsByPort = seatsByPort(monitorSection)
	for i, t := range wf.Targets {
		if t.Kind == "switch" && t.Role == "core" && slices.Contains(t.Capabilities, "fdb") && !slices.Contains(t.Capabilities, "arp") {
			wf.Targets[i].Capabilities = append(slices.Clone(t.Capabilities), "arp")
		}
	}
}

// derivePlayerVLANs hands on the business VLANs the players are in: a switch
// that shows its forwarding table VLAN by VLAN is asked for those.
func derivePlayerVLANs(wf *collect.WorkspaceFile, infraSection json.RawMessage) {
	var in infra.WorkspaceFile
	if len(infraSection) == 0 || StrictInto(infraSection, &in) != nil {
		return
	}
	for _, v := range in.BusinessVLANs {
		if v.Purpose == "player" && v.VLAN >= 1 && v.VLAN <= 4094 && !slices.Contains(wf.PlayerVLANs, v.VLAN) {
			wf.PlayerVLANs = append(wf.PlayerVLANs, v.VLAN)
		}
	}
	slices.Sort(wf.PlayerVLANs)
}

// seatsByPort reports whether the monitor section finds every player by the
// switch port of the seat: no player address or address range is written
// down in it.
func seatsByPort(monitorSection json.RawMessage) bool {
	var in struct {
		Players *struct {
			Static   []any          `json:"static"`
			Wired    []any          `json:"wired_cidrs"`
			Wireless []any          `json:"wireless_cidrs"`
			MACs     map[string]any `json:"macs"`
		} `json:"players"`
	}
	if len(monitorSection) == 0 || json.Unmarshal(monitorSection, &in) != nil || in.Players == nil {
		return false
	}
	p := in.Players
	return len(p.Static)+len(p.Wired)+len(p.Wireless)+len(p.MACs) == 0
}

// unitCapabilities is what is read of a unit: its ports. The WAN lines stay
// with the shared address.
var unitCapabilities = []string{"ifmib"}

// FirewallCredential is the credential the firewall page writes when the
// firewall has a community of its own (web/src/pages/devices.ts).
const FirewallCredential = "v1-snmp-firewall"

func deriveUnits(wf *collect.WorkspaceFile, infraSection json.RawMessage) {
	var in infra.WorkspaceFile
	if len(infraSection) == 0 || StrictInto(infraSection, &in) != nil || in.Firewall == nil || len(in.Firewall.Units) < 2 {
		return
	}
	at := map[string]int{}
	for i, t := range wf.Targets {
		if a, err := netip.ParseAddr(t.Address); err == nil {
			at[a.Unmap().String()] = i
		}
	}
	like := collect.TargetFile{}
	if i, ok := at[strings.TrimSpace(in.Firewall.VIP)]; ok {
		like = wf.Targets[i]
	} else if _, own := wf.Credentials[FirewallCredential]; own {
		like.Credential = FirewallCredential
	} else if wf.Discovery != nil {
		like.Credential = wf.Discovery.Credential
	} else if len(wf.Targets) > 0 {
		like.Credential = wf.Targets[0].Credential
	}
	if like.Credential == "" {
		return
	}
	for _, u := range in.Firewall.Units {
		a, err := ping.ParseIPv4(strings.TrimSpace(u.Address))
		if err != nil || a.String() == strings.TrimSpace(in.Firewall.VIP) {
			continue
		}
		if i, ok := at[a.String()]; ok {
			wf.Targets[i].Unit = true
			continue
		}
		if len(wf.Targets) >= collect.MaxTargetsPerWorkspace {
			return
		}
		at[a.String()] = len(wf.Targets)
		wf.Targets = append(slices.Clip(wf.Targets), collect.TargetFile{Address: a.String(), Port: like.Port, Kind: "firewall", Role: "firewall",
			Credential: like.Credential, Capabilities: unitCapabilities, InventoryPeriod: like.InventoryPeriod, Unit: true})
		wf.AllowedCIDRs = append(slices.Clip(wf.AllowedCIDRs), a.String()+"/32")
	}
}

// ReasonDevicesOverLimit: some devices are polled but not on the
// infrastructure screens, because a Workspace shows only so many.
const ReasonDevicesOverLimit = "devices_over_limit"

// DeriveInfra adds the switches of the collection section, the servers
// written only in the monitor section and the gateways of the ISP lines to
// the gateways of wf, which take the quality thresholds
// of the monitor section when they have none of their own. The switches are
// asked for CPU and memory too. It returns how many devices are over the
// limit and were left out; the pre-flight says so.
func DeriveInfra(wf *infra.WorkspaceFile, collection, monitor json.RawMessage, names Names) (over int) {
	var mw ping.WorkspaceFile
	if len(monitor) > 0 && StrictInto(monitor, &mw) != nil {
		mw = ping.WorkspaceFile{} // reported by the monitor section's own check
	}
	if (wf.ICMP == nil || wf.ICMP.LossPct == nil && wf.ICMP.RTTMs == nil) && mw.LossPct != nil && mw.RTTMs != nil {
		if wf.ICMP == nil {
			wf.ICMP = &infra.ICMPFile{}
		}
		wf.ICMP.LossPct, wf.ICMP.RTTMs = mw.LossPct, mw.RTTMs
	}
	// ICMP gateways are keyed by kind and address; a switch is listed once
	// whatever its kind.
	switches, lines, used := map[string]bool{}, map[string]bool{}, map[string]bool{}
	given := map[string]string{} // the name a device was given, by address
	for _, g := range wf.Gateways {
		used[g.Name] = true
		switch g.Kind {
		case "remote", "peer":
		case "isp_gateway":
			lines[strings.TrimSpace(g.Address)] = true
		default:
			switches[strings.TrimSpace(g.Address)] = true
			given[strings.TrimSpace(g.Address)] = g.Name
		}
	}
	add := func(have map[string]bool, kind, name, address string) {
		if have[address] {
			return
		}
		if len(wf.Gateways) >= infra.MaxGateways {
			over++
			return
		}
		have[address] = true
		// Names identify a gateway: a second "Switch" gets its address.
		if used[name] {
			name += " (" + address + ")"
		}
		if used[name] {
			return
		}
		used[name] = true
		wf.Gateways = append(wf.Gateways, infra.GatewayFile{Name: name, Kind: kind, Address: address})
	}
	res := map[string]bool{}
	for _, r := range wf.Resources {
		res[strings.TrimSpace(r.Address)] = true
	}
	for _, t := range switchTargets(collection) {
		name := nameOf(names, t.Address)
		add(switches, infra.SwitchKind(t.Role), name, t.Address)
		if !res[t.Address] && len(wf.Resources) < infra.MaxResources {
			res[t.Address] = true
			if given[t.Address] != "" {
				name = given[t.Address]
			}
			wf.Resources = append(wf.Resources, infra.ResourceFile{Name: name, Address: t.Address, Vendor: infra.VendorAuto})
		}
	}
	for _, t := range mw.Targets {
		a, err := ping.ParseIPv4(strings.TrimSpace(t.Address))
		if err != nil || t.Job != infra.GatewayJob("server") {
			continue
		}
		name := t.Name
		if name == "" {
			name = nameOf(names, a.String())
		}
		add(switches, "server", name, a.String())
	}
	for _, l := range wf.ISP.Lines {
		if a, err := ping.ParseIPv4(strings.TrimSpace(l.Gateway)); err == nil {
			add(lines, "isp_gateway", strings.TrimSpace(l.Name), a.String())
		}
	}
	return over
}

// DerivePings adds to wf the switches of the collection section and the
// gateways, servers, firewall and ISP gateways of the infra section. Its limit
// is higher than the one DeriveInfra reports.
func DerivePings(wf *ping.WorkspaceFile, collection, infraSection json.RawMessage, names Names) {
	// One device is pinged once: a switch as core or not, a firewall unit as
	// a unit or (some sites) under the VIP job.
	type key struct{ family, address string }
	keyOf := func(job, address string) key {
		switch job {
		case infra.GatewayJob("core"), infra.GatewayJob("distribution"):
			return key{"switch", address}
		case infra.GatewayJob("firewall_vip"), infra.GatewayJob("firewall_unit"):
			return key{"firewall", address}
		}
		return key{job, address}
	}
	have := map[key]int{}
	for i, t := range wf.Targets {
		have[keyOf(t.Job, t.Address)] = i
	}
	add := func(kind, name, address string) {
		a, err := ping.ParseIPv4(strings.TrimSpace(address))
		job := infra.GatewayJob(kind)
		if err != nil || job == "" || kind == "remote" {
			return
		}
		address = a.String()
		i, ok := have[keyOf(job, address)]
		if !ok {
			if len(wf.Targets) >= ping.MaxConfiguredTargets {
				return
			}
			if name == "" {
				name = nameOf(names, address)
			}
			if !ping.ValidName(name) {
				name = address
			}
			i = len(wf.Targets)
			wf.Targets = append(wf.Targets, ping.TargetFile{Job: job, Address: address, Name: name,
				Auto: strings.HasPrefix(kind, "firewall_") || kind == "isp_gateway" || kind == "peer"})
			have[keyOf(job, address)] = i
		}
		if kind == "stage" {
			wf.Targets[i].Stage = true
		}
	}
	var inf infra.WorkspaceFile
	if len(infraSection) > 0 && StrictInto(infraSection, &inf) != nil {
		inf = infra.WorkspaceFile{} // reported by the infra section's own check
	}
	// The gateways carry names, so they come before the bare switches.
	for _, g := range inf.Gateways {
		add(g.Kind, g.Name, g.Address)
	}
	for _, t := range switchTargets(collection) {
		add(infra.SwitchKind(t.Role), "", t.Address)
	}
	if fw := inf.Firewall; fw != nil {
		name := fw.Name
		if name == "" {
			name = "firewall"
		}
		add("firewall_vip", name, fw.VIP)
		for _, u := range fw.Units {
			add("firewall_unit", u.Name, u.Address)
		}
	}
	for _, l := range inf.ISP.Lines {
		add("isp_gateway", l.Name, l.Gateway)
	}
}

func nameOf(names Names, address string) string {
	if names != nil {
		// Room is left for the address behind a repeated name.
		if n := names(address); ping.ValidName(n) && len(n)+len(address)+3 <= infra.MaxNameLength {
			return n
		}
	}
	return address
}

// DeriveWireless turns the UniFi controller into the wireless part of wf:
// its APs are read directly, and pinged when publish is set (not beside V1,
// which pings them already). Without a controller wf stays as written.
func DeriveWireless(wf *infra.WorkspaceFile, u UniFi, publish bool) {
	if !u.Enabled || !unifi.ValidURL(u.URL) {
		return
	}
	wf.Wireless = &infra.WirelessFile{Enabled: true, Direct: true, Controller: unifi.Host(u.URL), Sites: u.Sites,
		PublishTargets: publish, LabelContractVerified: publish}
}

// InfraSection is the infra section, which a UniFi controller alone needs
// too.
func (m Managed) InfraSection() json.RawMessage { return orEmpty(m.Infra, m.UniFi.Filled()) }

// MonitorSection is the monitor section, likewise.
func (m Managed) MonitorSection() json.RawMessage { return orEmpty(m.Monitor, m.UniFi.Filled()) }

func orEmpty(raw json.RawMessage, needed bool) json.RawMessage {
	if raw == nil && needed {
		return json.RawMessage(`{}`)
	}
	return raw
}
