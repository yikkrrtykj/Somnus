package topology

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// ARPLookup reads cached SNMP ARP evidence for attaching servers to edge switch ports.
type ARPLookup interface {
	LookupARPEvidence(ctx context.Context, ws string, now time.Time) ([]collect.ARPEvidenceEntry, error)
}

// FDBLookup reads cached SNMP FDB evidence classified against B0 inventory.
type FDBLookup interface {
	LookupFDBEvidence(ctx context.Context, ws, mac string, pol inventory.FDBEvidencePolicy, now time.Time) ([]collect.FDBEvidenceLocation, error)
}

// SwitchPortRef identifies a present switch/backbone port mapped from (mgmtAddress, ifIndex).
type SwitchPortRef struct {
	DeviceID string
	PortID   string
	PortName string
	LAG      string
}

// loadAttachIndex loads active management addresses of isolated verified servers and
// current (mgmt_address, if_index) -> present non-AP switch ports inside one read tx.
func loadAttachIndex(ctx context.Context, tx *sql.Tx, ws string, g Graph, lags map[string]string) (map[string][]string, map[string]SwitchPortRef, error) {
	hasEdge := make(map[string]bool, len(g.Edges)*2)
	for _, e := range g.Edges {
		hasEdge[e.A.Device] = true
		hasEdge[e.B.Device] = true
	}
	serverAddrs := map[string][]string{}
	sr, err := tx.QueryContext(ctx, `SELECT device_id, address FROM management_addresses WHERE workspace_id=? AND valid_to IS NULL ORDER BY device_id, address`, ws)
	if err != nil {
		return nil, nil, err
	}
	for sr.Next() {
		var devID, addr string
		if err := sr.Scan(&devID, &addr); err != nil {
			sr.Close()
			return nil, nil, err
		}
		n, ok := g.Nodes[devID]
		if !ok || n.Kind != "server" || n.IdentityState != "verified" || n.Lifecycle == "retired" || hasEdge[devID] {
			continue
		}
		serverAddrs[devID] = append(serverAddrs[devID], addr)
	}
	if err := sr.Close(); err != nil {
		return nil, nil, err
	}

	swPorts := map[string]SwitchPortRef{}
	pr, err := tx.QueryContext(ctx, `SELECT m.address, p.device_id, p.id, p.display_name, pim.if_index
		FROM management_addresses m
		JOIN devices d ON d.workspace_id=m.workspace_id AND d.id=m.device_id
		JOIN port_index_map pim ON pim.workspace_id=m.workspace_id AND pim.device_id=m.device_id AND pim.valid_to IS NULL
		JOIN ports p ON p.workspace_id=m.workspace_id AND p.device_id=m.device_id AND p.id=pim.port_id AND p.state='present'
		WHERE m.workspace_id=? AND m.valid_to IS NULL AND d.lifecycle <> 'retired' AND d.kind <> 'ap' AND d.role <> 'ap'`, ws)
	if err != nil {
		return nil, nil, err
	}
	defer pr.Close()
	for pr.Next() {
		var addr string
		var ref SwitchPortRef
		var ifIdx int
		if err := pr.Scan(&addr, &ref.DeviceID, &ref.PortID, &ref.PortName, &ifIdx); err != nil {
			return nil, nil, err
		}
		ref.LAG = lags[ref.PortID]
		swPorts[addr+"|"+strconv.Itoa(ifIdx)] = ref
	}
	return serverAddrs, swPorts, pr.Err()
}

const attachPrefix = "attach:"

// AttachServers connects verified non-retired server nodes with no existing edges
// using confirmed ARP -> unique confirmed edge FDB evidence. Must be called outside
// any SQLite Store.Read transaction because FDBLookup acquires its own read tx.
//
// A failed ARP or FDB lookup is no evidence: the server keeps its previous
// attach edge (prev) rather than being detached and re-attached, which would
// record two structural changes for one transient error.
func AttachServers(ctx context.Context, ws string, g Graph, serverAddrs map[string][]string, swPorts map[string]SwitchPortRef, arp ARPLookup, fdb FDBLookup, now time.Time, prev []Edge) error {
	if arp == nil || fdb == nil || len(serverAddrs) == 0 {
		return nil
	}
	prevBy := map[string]Edge{}
	for _, e := range prev {
		prevBy[e.A.Device] = e
	}

	hasEdge := make(map[string]bool, len(g.Edges)*2)
	for _, e := range g.Edges {
		hasEdge[e.A.Device] = true
		hasEdge[e.B.Device] = true
	}
	eligible := func(serverID string) bool {
		n, ok := g.Nodes[serverID]
		return ok && n.Kind == "server" && n.IdentityState == "verified" && n.Lifecycle != "retired" && !hasEdge[serverID]
	}
	// The previous edge is kept only on a switch port that is still
	// present and mapped this refresh (a removed or replaced port ends it).
	present := make(map[string]SwitchPortRef, len(swPorts))
	for _, ref := range swPorts {
		present[ref.DeviceID+"|"+ref.PortID] = ref
	}
	keepPrev := func(serverID string) {
		e, ok := prevBy[serverID]
		if !ok || len(g.Edges) >= MaxEdges {
			return
		}
		ref, ok := present[e.B.Device+"|"+e.B.Port]
		if _, nodeOK := g.Nodes[e.B.Device]; !ok || !nodeOK {
			return
		}
		e.B.PortName, e.B.LAG = ref.PortName, ref.LAG
		g.Edges[e.ID] = e
		hasEdge[serverID] = true
	}

	serverIDs := make([]string, 0, len(serverAddrs))
	for id := range serverAddrs {
		serverIDs = append(serverIDs, id)
	}
	sort.Strings(serverIDs)

	arpRows, err := arp.LookupARPEvidence(ctx, ws, now)
	if err != nil {
		for _, serverID := range serverIDs {
			if eligible(serverID) {
				keepPrev(serverID)
			}
		}
		return err
	}
	ipToMACs := arpIndex(arpRows)

	var firstErr error
	for _, serverID := range serverIDs {
		if len(g.Edges) >= MaxEdges {
			break
		}
		if !eligible(serverID) {
			continue
		}
		ref, ok, lerr := locate(ctx, ws, g, serverAddrs[serverID], ipToMACs, swPorts, fdb, serverID, now)
		if lerr != nil {
			if firstErr == nil {
				firstErr = lerr
			}
			keepPrev(serverID)
			continue
		}
		if !ok {
			continue
		}
		edgeID := attachPrefix + serverID + ":" + ref.DeviceID + ":" + ref.PortID
		g.Edges[edgeID] = Edge{
			ID:       edgeID,
			A:        End{Device: serverID, Port: "mgmt:" + serverID, PortName: "mgmt"},
			B:        End{Device: ref.DeviceID, Port: ref.PortID, PortName: ref.PortName, LAG: ref.LAG},
			Sources:  []string{"arp_fdb"},
			Validity: EvidenceValid,
		}
		hasEdge[serverID] = true
	}
	return firstErr
}

// arpIndex maps each IP to the MACs confirmed (complete) ARP evidence shows.
func arpIndex(rows []collect.ARPEvidenceEntry) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, row := range rows {
		if !row.Confirmed || row.Incomplete || row.IP == "" || row.MAC == "" {
			continue
		}
		if out[row.IP] == nil {
			out[row.IP] = map[string]bool{}
		}
		out[row.IP][row.MAC] = true
	}
	return out
}

// locate finds the one switch edge port the addresses are learned on:
// the addresses resolve (confirmed ARP) to exactly one MAC, and that MAC
// has exactly one confirmed edge FDB location on a present switch port of
// the graph. Anything else (no ARP, an IP on several MACs, an uplink or
// shared port, several ports, an unmapped port) is not a location.
func locate(ctx context.Context, ws string, g Graph, addrs []string, ipToMACs map[string]map[string]bool, swPorts map[string]SwitchPortRef, fdb FDBLookup, self string, now time.Time) (SwitchPortRef, bool, error) {
	macSet := map[string]bool{}
	for _, addr := range addrs {
		macs := ipToMACs[addr]
		if len(macs) > 1 {
			return SwitchPortRef{}, false, nil
		}
		for mac := range macs {
			macSet[mac] = true
		}
	}
	if len(macSet) != 1 {
		return SwitchPortRef{}, false, nil
	}
	var mac string
	for m := range macSet {
		mac = m
	}
	locs, err := fdb.LookupFDBEvidence(ctx, ws, mac, inventory.FDBEvidencePolicy{}, now)
	if err != nil {
		return SwitchPortRef{}, false, err
	}
	matches := map[string]SwitchPortRef{}
	for _, loc := range locs {
		if loc.Evidence.Level != inventory.FDBConfirmed || loc.Evidence.PortRole != inventory.PortRoleEdge {
			continue
		}
		ref, ok := swPorts[fmt.Sprintf("%s|%d", loc.Address, loc.IfIndex)]
		if !ok || ref.DeviceID == self {
			return SwitchPortRef{}, false, nil
		}
		if _, nodeExists := g.Nodes[ref.DeviceID]; !nodeExists {
			return SwitchPortRef{}, false, nil
		}
		matches[ref.DeviceID+"|"+ref.PortID] = ref
	}
	if len(matches) != 1 {
		return SwitchPortRef{}, false, nil
	}
	for _, r := range matches {
		return r, true, nil
	}
	return SwitchPortRef{}, false, nil
}

// GatewayPort is where a configured server (infra gateway of kind server,
// not an inventory device) is learned: a switch edge port with ARP + FDB
// evidence (RC.4 I, V1 topology.js: FDB ownership places a server under
// its switch). Servers without such evidence (remote, cloud) have none.
type GatewayPort struct {
	Gateway  string `json:"gateway_id"`
	DeviceID string `json:"device_id"`
	PortID   string `json:"port_id"`
	PortName string `json:"port_name"`
}

// LocateGateways locates the configured servers of snapshot addrs
// (gateway id -> address). Must run outside a Store.Read transaction.
func LocateGateways(ctx context.Context, ws string, g Graph, addrs map[string]string, swPorts map[string]SwitchPortRef, arp ARPLookup, fdb FDBLookup, now time.Time) ([]GatewayPort, error) {
	if arp == nil || fdb == nil || len(addrs) == 0 {
		return nil, nil
	}
	rows, err := arp.LookupARPEvidence(ctx, ws, now)
	if err != nil {
		return nil, err
	}
	idx := arpIndex(rows)
	ids := make([]string, 0, len(addrs))
	for id := range addrs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []GatewayPort
	for _, id := range ids {
		if ref, ok, _ := locate(ctx, ws, g, []string{addrs[id]}, idx, swPorts, fdb, "", now); ok {
			out = append(out, GatewayPort{Gateway: id, DeviceID: ref.DeviceID, PortID: ref.PortID, PortName: ref.PortName})
		}
	}
	return out, nil
}

// LocateFirewalls finds the core switch port each firewall address is learned
// on (unit name -> address). A firewall seldom speaks LLDP or CDP, but on the
// core its MAC sits on one port: that one is its cable. The port may carry
// several MACs (the unit's and the shared one of a pair) or be an aggregate;
// a port that leads to another switch is not it.
func LocateFirewalls(ctx context.Context, ws string, g Graph, addrs map[string]string, swPorts map[string]SwitchPortRef, arp ARPLookup, fdb FDBLookup, now time.Time) ([]GatewayPort, error) {
	if arp == nil || fdb == nil || len(addrs) == 0 {
		return nil, nil
	}
	rows, err := arp.LookupARPEvidence(ctx, ws, now)
	if err != nil {
		return nil, err
	}
	macs := arpIndex(rows)
	toSwitch := map[string]bool{}
	for _, e := range g.Edges {
		for _, end := range []End{e.A, e.B} {
			toSwitch[end.Port] = true
			if end.LAG != "" {
				toSwitch[end.LAG] = true
			}
		}
	}
	names := make([]string, 0, len(addrs))
	for name := range addrs {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []GatewayPort
	for _, name := range names {
		if len(macs[addrs[name]]) != 1 {
			continue
		}
		found := map[string]SwitchPortRef{}
		for mac := range macs[addrs[name]] {
			locs, err := fdb.LookupFDBEvidence(ctx, ws, mac, inventory.FDBEvidencePolicy{}, now)
			if err != nil {
				return out, err
			}
			for _, loc := range locs {
				ref, ok := swPorts[fmt.Sprintf("%s|%d", loc.Address, loc.IfIndex)]
				if !ok || g.Nodes[ref.DeviceID].Role != "core" || toSwitch[ref.PortID] || !learnedNow(loc.Evidence) {
					continue
				}
				found[ref.PortID] = ref
			}
		}
		if len(found) == 1 {
			for _, ref := range found {
				out = append(out, GatewayPort{Gateway: name, DeviceID: ref.DeviceID, PortID: ref.PortID, PortName: ref.PortName})
			}
		}
	}
	return out, nil
}

// learnedNow: confirmed, whatever kind of port it is.
func learnedNow(e inventory.FDBEvidence) bool {
	return e.Level == inventory.FDBConfirmed ||
		e.Level == inventory.FDBSuspected && (e.PortRole == inventory.PortRoleShared || e.PortRole == inventory.PortRoleLAG) && len(e.Reasons) == 1
}
