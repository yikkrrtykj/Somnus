package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// member is one unit of a firewall pair as it answers at the shared address.
type member struct {
	name, serial, boot string
	first, second      int // ifIndex of the two WAN interfaces
}

// pairCounters adds the interface counters of the member that is active now
// to a Prometheus whose pings are all answered.
type pairCounters struct {
	pingAnswers
	active atomic.Pointer[member]
}

func (p *pairCounters) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.FormValue("query")
	m := p.active.Load()
	if m == nil || strings.Contains(q, "probe_success") || strings.Contains(q, "sysHAStatus") {
		p.pingAnswers.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if !strings.Contains(q, "ifHCInOctets") || !strings.Contains(q, "ifIndex") {
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
		return
	}
	now := time.Now().Truncate(10 * time.Second)
	var out []string
	for n, idx := range []int{m.first, m.second} {
		for _, metric := range []string{"ifHCInOctets", "ifHCOutOctets"} {
			var vals []string
			for i := 90; i >= 0; i-- {
				at := now.Add(-time.Duration(i) * 10 * time.Second)
				vals = append(vals, fmt.Sprintf(`[%d,"%d"]`, at.Unix(), at.Unix()*int64(1000*(n+1))))
			}
			out = append(out, fmt.Sprintf(`{"metric":{"__name__":%q,"job":%q,"instance":"192.0.2.254","ifIndex":"%d"},"values":[%s]}`, metric, infra.WANJob, idx, strings.Join(vals, ",")))
		}
	}
	_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[%s]}}`, strings.Join(out, ","))
}

// The address of a firewall pair is virtual: after a failover the other
// member answers there, with its own serial, hostname and uptime. Its ping,
// both WAN lines and its place in the topology belong to the configured
// address whatever is read there, and nobody is asked about it.
func TestFirewallPairStaysOneThroughAFailover(t *testing.T) {
	ctx := context.Background()
	prom := &pairCounters{}
	b := newBlankInstall(t, prom.ServeHTTP)
	raw, err := os.ReadFile("../../fixtures/v2/config/filled-in.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for i, l := range doc["infra"].(map[string]any)["isp"].(map[string]any)["lines"].([]any) {
		l.(map[string]any)["interface"] = fmt.Sprintf("ethernet0/%d", i+1)
	}
	doc["integrations"].(map[string]any)["unifi"].(map[string]any)["enabled"] = false
	raw, _ = json.Marshal(doc)
	_, rev, err := b.a.ConfigSvc.Active(ctx, blankWS)
	if err != nil {
		t.Fatal(err)
	}
	b.applyBody(raw, rev.Revision)

	const vip = "192.0.2.254"
	// The reads are minutes apart, as in the field: a rate needs a minute of
	// samples of one member.
	at := time.Now().Add(-30 * time.Minute)
	var ports []string
	read := func(m member) {
		t.Helper()
		prom.active.Store(&m)
		at = at.Add(4 * time.Minute)
		o := identity.Observation{ObservedAt: at, Source: "snmp", ManagementAddress: vip, Hostname: m.name, Vendor: "hillstone", Serial: m.serial,
			BootEpoch: m.boot, Kind: "firewall", Role: "firewall", CompleteInterfaces: true,
			Interfaces: []identity.Interface{{IfIndex: m.first, Name: "ethernet0/1", Type: 6}, {IfIndex: m.second, Name: "ethernet0/2", Type: 6}}}
		res, err := b.a.Inventory.Ingest(ctx, blankWS, o)
		if err != nil || res.ReviewID != "" {
			t.Fatalf("%s: %+v %v", m.name, res, err)
		}
		byIndex := map[int]string{}
		for _, idx := range []int{m.first, m.second} {
			var id string
			if err := b.a.Store.Reader().QueryRow(`SELECT port_id FROM port_index_map WHERE workspace_id=? AND device_id=? AND if_index=? AND valid_to IS NULL`,
				blankWS, res.Decision.DeviceID, idx).Scan(&id); err != nil {
				t.Fatalf("%s: interface %d: %v", m.name, idx, err)
			}
			byIndex[idx] = id
		}
		if ports == nil {
			ports = []string{byIndex[m.first], byIndex[m.second]}
		}
		if byIndex[m.first] != ports[0] || byIndex[m.second] != ports[1] {
			t.Fatalf("%s: the interfaces became others: %v, were %v", m.name, byIndex, ports)
		}
		if !b.a.Infra.SubmitWAN(blankWS, infra.WANReport{Target: vip, At: time.Now(), Complete: true, Confirmed: true, DeviceID: res.Decision.DeviceID, Ports: byIndex,
			Interfaces: []snmp.IfRow{{IfIndex: m.first, Name: "ethernet0/1", Type: 6}, {IfIndex: m.second, Name: "ethernet0/2", Type: 6}},
			Evidence: snmp.WANEvidence{Addresses: []snmp.IPAddrRow{{Address: "198.51.100.130", IfIndex: m.first, Mask: "255.255.255.0"}, {Address: "203.0.113.130", IfIndex: m.second, Mask: "255.255.255.252"}},
				AddressSection: snmp.Section{Status: snmp.SectionComplete}, CIDRSection: snmp.Section{Status: snmp.SectionNotRequested}, LegacySection: snmp.Section{Status: snmp.SectionNotRequested}}}) {
			t.Fatal("report not taken")
		}
	}
	first := ""
	check := func(when string) {
		t.Helper()
		last := ""
		defer func() {
			if t.Failed() {
				t.Log(last)
			}
		}()
		waitUntil(t, 20*time.Second, when, func() bool {
			last = ""
			if v, _ := b.a.Ping.Get(blankWS); v != nil {
				for _, x := range v.Targets {
					if x.Address == vip {
						last += x.Job + " " + x.State + "; "
					}
				}
			}
			if v, ok := b.a.Infra.Get(blankWS, true); ok && v.Snapshot != nil {
				for _, l := range v.Snapshot.WAN.Lines {
					last += fmt.Sprintf("%s %s %s %s; ", l.Name, l.State, l.Binding, l.Quality)
				}
			}
			return last == "infra-fw-ping up; telecom-1 current bound ok; unicom-1 current bound ok; "
		})
		devices, _, err := b.a.Inventory.DevicesPage(ctx, blankWS, inventory.Page{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, d := range devices {
			if d.Kind == "firewall" {
				found = append(found, d.ID+" "+d.IdentityState)
			}
		}
		if first == "" && len(found) == 1 {
			first = found[0]
		}
		if len(found) != 1 || found[0] != first || !strings.HasSuffix(first, " verified") {
			t.Fatalf("%s: firewalls %v, was %s", when, found, first)
		}
		if reviews, _, err := b.a.Inventory.ReviewsPage(ctx, blankWS, "pending", inventory.Page{Limit: 100}); err != nil || len(reviews) != 0 {
			t.Fatalf("%s: asked %+v %v", when, reviews, err)
		}
		if err := b.a.Topology.RefreshOne(ctx, blankWS); err != nil {
			t.Fatal(err)
		}
		p, ok := b.a.Topology.Get(blankWS)
		if !ok {
			t.Fatal("no topology")
		}
		body, _ := json.Marshal(p)
		if n := strings.Count(string(body), `"kind":"firewall"`); n != 1 {
			t.Fatalf("%s: %d firewalls in the topology", when, n)
		}
		id, _, _ := strings.Cut(first, " ")
		if detail, ok := p.Inspect(id, true); !ok || !strings.Contains(string(detail), "ethernet0/1") || !strings.Contains(string(detail), "ethernet0/2") {
			t.Fatalf("%s: the firewall does not open in the topology: %v %s", when, ok, detail)
		}
	}
	read(member{"fw-a", "", "a1", 34, 32})
	check("no serial was read")
	read(member{"fw-a", "SN-A", "a1", 34, 32})
	check("a serial is read")
	read(member{"fw-b", "SN-B", "b1", 34, 32})
	check("the other member took over, same numbering")
	read(member{"fw-a", "SN-A", "a1", 34, 32})
	check("and back")
	read(member{"fw-b", "SN-B", "b2", 21, 22})
	check("the other member took over, other numbering")
	// Nothing is read for a moment while the members change over.
	b.a.Infra.SubmitWAN(blankWS, infra.WANReport{Target: vip, At: time.Now(), Error: "timeout"})
	check("the firewall was not read once")
	read(member{"fw-a", "", "a2", 34, 32})
	check("back again, without a serial")
}

// The units are read on their own addresses beside the shared one, where the
// active unit answers with the same name. Each stays the device it is.
func TestFirewallUnitsAreDevicesOfTheirOwn(t *testing.T) {
	ctx := context.Background()
	prom := &pairCounters{}
	b := newBlankInstall(t, prom.ServeHTTP)
	raw, err := os.ReadFile("../../fixtures/v2/config/filled-in.json")
	if err != nil {
		t.Fatal(err)
	}
	_, rev, err := b.a.ConfigSvc.Active(ctx, blankWS)
	if err != nil {
		t.Fatal(err)
	}
	b.applyBody(raw, rev.Revision)
	at := time.Now().Add(-30 * time.Minute)
	read := func(address, serial, boot string) string {
		t.Helper()
		at = at.Add(time.Minute)
		o := identity.Observation{ObservedAt: at, Source: "snmp", ManagementAddress: address, Hostname: "SG-6000", SysObjectID: "1.3.6.1.4.1.28557.1.1", Vendor: "hillstone", Serial: serial,
			BootEpoch: boot, Kind: "firewall", Role: "firewall", CompleteInterfaces: true,
			Interfaces: []identity.Interface{{IfIndex: 32, Name: "ethernet0/1", Type: 6}, {IfIndex: 34, Name: "ethernet0/2", Type: 6}}}
		res, err := b.a.Inventory.Ingest(ctx, blankWS, o)
		if err != nil || res.ReviewID != "" {
			t.Fatalf("%s: %+v %v", address, res, err)
		}
		return res.Decision.DeviceID
	}
	const vip, one, two = "192.0.2.254", "192.0.2.252", "192.0.2.253"
	ids := map[string]string{}
	for round, active := range []string{"SN-A", "SN-A", "SN-B", "SN-B", "SN-A"} {
		boot := map[string]string{"SN-A": "a1", "SN-B": "b1"}
		// The shared address is read without a serial; even with one, it
		// takes nothing from the units.
		for _, x := range [][3]string{{vip, "", boot[active]}, {one, "SN-A", "a1"}, {two, "SN-B", "b1"}, {vip, active, boot[active]}} {
			id := read(x[0], x[1], x[2])
			if ids[x[0]] == "" {
				ids[x[0]] = id
			}
			if ids[x[0]] != id {
				t.Fatalf("round %d: %s became another device", round, x[0])
			}
		}
	}
	if len(ids) != 3 || ids[vip] == ids[one] || ids[one] == ids[two] || ids[vip] == ids[two] {
		t.Fatalf("devices: %v", ids)
	}
	if reviews, _, err := b.a.Inventory.ReviewsPage(ctx, blankWS, "pending", inventory.Page{Limit: 100}); err != nil || len(reviews) != 0 {
		t.Fatalf("asked %+v %v", reviews, err)
	}
	waitUntil(t, 20*time.Second, "each unit has its own ping", func() bool {
		n := 0
		if v, _ := b.a.Ping.Get(blankWS); v != nil {
			for _, x := range v.Targets {
				if (x.Address == one || x.Address == two || x.Address == vip) && x.DeviceID == ids[x.Address] && x.State == "up" {
					n++
				}
			}
		}
		return n == 3
	})
	waitUntil(t, 60*time.Second, "each unit says which one it is", func() bool {
		v, ok := b.a.Infra.Get(blankWS, true)
		return ok && v.Snapshot != nil && len(v.Snapshot.HA.Units) == 2 && v.Snapshot.HA.Units[0].Role == "master" && v.Snapshot.HA.Units[1].Role == "backup"
	})
	if err := b.a.Topology.RefreshOne(ctx, blankWS); err != nil {
		t.Fatal(err)
	}
	p, ok := b.a.Topology.Get(blankWS)
	if !ok {
		t.Fatal("no topology")
	}
	for addr, want := range map[string][3]string{one: {"FW-1", "SN-A", "master"}, two: {"FW-2", "SN-B", "backup"}} {
		body, ok := p.Inspect(ids[addr], true)
		var d struct {
			Node struct {
				Name   string `json:"name"`
				HAUnit string `json:"ha_unit"`
			} `json:"node"`
			Addresses []string          `json:"management_addresses"`
			Serial    string            `json:"serial"`
			Ports     []json.RawMessage `json:"ports"`
			Ping      []struct {
				Address string `json:"address"`
			} `json:"ping"`
			Infra struct {
				HARole string `json:"ha_role"`
			} `json:"infra"`
		}
		if !ok || json.Unmarshal(body, &d) != nil || d.Node.Name != want[0] || d.Node.HAUnit != want[0] || d.Serial != want[1] || len(d.Ports) != 2 ||
			len(d.Addresses) != 1 || d.Addresses[0] != addr || len(d.Ping) != 1 || d.Ping[0].Address != addr || d.Infra.HARole != want[2] {
			t.Errorf("%s: %v %s", addr, ok, body)
		}
	}
	// The table of the page: the ports of the unit, none of the others.
	for _, addr := range []string{one, two} {
		n := 0
		for _, l := range p.PortLoads() {
			if l.DeviceID == ids[addr] {
				n++
				if l.Address != addr {
					t.Errorf("%s: port read at %s", addr, l.Address)
				}
			}
		}
		if n != 2 {
			t.Errorf("%s: %d ports", addr, n)
		}
	}
	// The pair arrives as one.
	devices, err := b.a.alertDevices(ctx, blankWS)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		if d.ID == ids[one] || d.ID == ids[two] || d.Address == one || d.Address == two {
			t.Errorf("a unit is told as a new device: %+v", d)
		}
	}
}
