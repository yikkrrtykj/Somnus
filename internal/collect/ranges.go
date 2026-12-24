package collect

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// Switch discovery by address range (V1 SWITCH_DISCOVERY_RANGE): the
// operator writes the management range once and the switches in it are
// found by SNMP. Nothing about the range is built in: an event that uses
// another private network only changes these values.

// MaxDiscoveryAddresses bounds one Workspace's ranges (V1
// DEFAULT_MAX_HOSTS); it also bounds how long one sweep takes.
const MaxDiscoveryAddresses = 1024

// SwitchCapabilities are read from a found switch: what the configuration
// page gives a switch added by hand.
var SwitchCapabilities = []string{"ifmib", "lag", "entity", "stackwise", "optics", "lldp", "cdp", "fdb"}

// DiscoveryFile configures switch discovery.
type DiscoveryFile struct {
	// Ranges: single IPv4 addresses, last-octet ranges (10.20.0.10-40),
	// full ranges (10.20.0.250-10.20.1.10) or CIDRs. They authorise their
	// own addresses: allowed_cidrs need not repeat them.
	Ranges []string `json:"ranges"`
	// StageRanges are the ranges of the stage switches (the players' PCs).
	// An address in both belongs to the stage.
	StageRanges []string `json:"stage_ranges,omitempty"`
	Credential  string   `json:"credential"`
	// Role of the switches found in Ranges: access (default) or stage.
	Role string `json:"role,omitempty"`
}

// Discovery is a validated discovery section.
type Discovery struct {
	// Addresses are those of both range lists, the stage ones first.
	Addresses []netip.Addr
	// Stage marks the addresses of StageRanges.
	Stage          map[netip.Addr]bool
	Role           string
	CredentialName string
	Credential     snmp.Credentials
	// PlayerVLANs: see Target.PlayerVLANs.
	PlayerVLANs []int
}

// RoleOf is the role of a switch found at a.
func (d Discovery) RoleOf(a netip.Addr) string {
	if d.Stage[a] {
		return "stage"
	}
	return d.Role
}

// Target is the collection target of a found switch.
func (d Discovery) Target(a netip.Addr) Target {
	caps, _ := snmp.ParseCapabilities(SwitchCapabilities)
	return Target{Address: a, Port: 161, Kind: "switch", Role: d.RoleOf(a), Credential: d.Credential, CredentialName: d.CredentialName,
		Capabilities: caps, InventoryPeriod: DefaultInventoryPeriod, FDBPeriod: DefaultFDBPeriod, ARPPeriod: DefaultARPPeriod, SeatFDB: true, PlayerVLANs: d.PlayerVLANs}
}

// ParseRanges expands ranges into distinct unicast IPv4 addresses in the
// written order. A CIDR shorter than /31 leaves out its network and
// broadcast addresses.
func ParseRanges(ranges []string) ([]netip.Addr, error) {
	var out []netip.Addr
	seen := map[netip.Addr]bool{}
	for _, raw := range ranges {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		first, last, err := parseRange(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("range %q: %w", raw, err)
		}
		for a := first; ; a = a.Next() {
			if !seen[a] {
				if len(out) == MaxDiscoveryAddresses {
					return nil, fmt.Errorf("ranges hold more than %d addresses", MaxDiscoveryAddresses)
				}
				seen[a] = true
				out = append(out, a)
			}
			if a == last {
				break
			}
		}
	}
	return out, nil
}

func parseRange(s string) (first, last netip.Addr, err error) {
	bad := errors.New("not an IPv4 address, a range such as 10.20.0.10-40, or a CIDR")
	switch from, to, isRange := strings.Cut(s, "-"); {
	case isRange:
		if first, err = netip.ParseAddr(strings.TrimSpace(from)); err != nil || !first.Is4() {
			return first, last, bad
		}
		to = strings.TrimSpace(to)
		if n, convErr := strconv.ParseUint(to, 10, 8); convErr == nil {
			b := first.As4()
			b[3] = byte(n)
			last = netip.AddrFrom4(b)
		} else if last, err = netip.ParseAddr(to); err != nil || !last.Is4() {
			return first, last, bad
		}
	case strings.Contains(s, "/"):
		p, perr := netip.ParsePrefix(s)
		if perr != nil || !p.Addr().Is4() {
			return first, last, bad
		}
		if p.Bits() < 32-11 {
			return first, last, fmt.Errorf("holds more than %d addresses", MaxDiscoveryAddresses)
		}
		b := p.Masked().Addr().As4()
		size := uint32(1) << (32 - p.Bits())
		base := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
		lo, hi := base, base+size-1
		if p.Bits() < 31 {
			lo, hi = lo+1, hi-1
		}
		first, last = addr4(lo), addr4(hi)
	default:
		if first, err = netip.ParseAddr(s); err != nil || !first.Is4() {
			return first, last, bad
		}
		last = first
	}
	if last.Less(first) {
		return first, last, errors.New("ends before it starts")
	}
	if !usable(first) || !usable(last) {
		return first, last, errors.New("not unicast addresses")
	}
	return first, last, nil
}

func addr4(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// usable: unicast host space (not 0/8, multicast, reserved or broadcast).
func usable(a netip.Addr) bool { b := a.As4(); return b[0] > 0 && b[0] < 224 }

func validateDiscovery(f *DiscoveryFile, creds map[string]snmp.Credentials) (*Discovery, error) {
	if f == nil || len(f.Ranges)+len(f.StageRanges) == 0 {
		return nil, nil
	}
	onStage, err := ParseRanges(f.StageRanges)
	if err != nil {
		return nil, fmt.Errorf("discovery: stage %w", err)
	}
	stage := make(map[netip.Addr]bool, len(onStage))
	for _, a := range onStage {
		stage[a] = true
	}
	// Both lists share one bound; ParseRanges drops repeated addresses.
	addrs, err := ParseRanges(append(append([]string{}, f.StageRanges...), f.Ranges...))
	if err != nil {
		return nil, fmt.Errorf("discovery: %w", err)
	}
	if len(addrs) == 0 {
		return nil, nil
	}
	cred, ok := creds[f.Credential]
	if !ok {
		return nil, fmt.Errorf("discovery: unknown credential %q", f.Credential)
	}
	d := &Discovery{Addresses: addrs, Stage: stage, Role: f.Role, CredentialName: f.Credential, Credential: cred}
	switch d.Role {
	case "":
		d.Role = "access"
	case "access", "stage":
	default:
		return nil, errors.New("discovery: role must be access or stage")
	}
	return d, nil
}
