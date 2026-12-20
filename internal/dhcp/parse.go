// Package dhcp is the V1 DHCP pool monitor migrated to Go (V2.0-D F01):
// read-only pool, lease, conflict and statistics views of a Workspace's
// DHCP server. Two sources are supported: the V1 Cisco IOS/IOS-XE core
// switch read over Telnet (show ip dhcp ...), and a Kea DHCPv4 server
// through its Control Agent (config-get, stat-lease4-get, lease4-get-all).
//
// Every read is bounded (connection, per-step and total deadlines, output
// size, page count, address expansion) and serialised per Workspace; a
// cached result is reused for at least MinInterval so several browsers
// cannot open more than one device session per interval (V1 contract).
package dhcp

import (
	"math"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Pool levels (V1 cisco_dhcp.py: bad >= 90 %, warn >= 80 %).
const (
	LevelGood = "good"
	LevelWarn = "warn"
	LevelBad  = "bad"
	// LevelUnknown: the utilization could not be computed (R02).
	LevelUnknown = "unknown"
)

// MaxBindings bounds a lease or ARP table (V1: 65536).
const MaxBindings = 65536

// maxExclusionSpan refuses pathological excluded-address ranges (V1).
const maxExclusionSpan = 65535

// Pool is one address pool.
type Pool struct {
	Name              string   `json:"name"`
	Subnet            string   `json:"subnet,omitempty"`
	Range             string   `json:"range"`
	Total             int      `json:"total"`
	Leased            int      `json:"leased"`
	Excluded          int      `json:"excluded"`
	Declined          int      `json:"declined,omitempty"`
	Available         int      `json:"available"`
	Utilization       float64  `json:"utilization"`
	Level             string   `json:"level"`
	ExcludedAddresses []string `json:"excluded_addresses"`
	Conflicts         []string `json:"conflicts"`
	// VLAN, Interface and InterfaceAddress: the switch virtual interface
	// whose configured subnet contains the whole pool range (show
	// running-config). Set only on that evidence and only when exactly one
	// SVI matches; never guessed from the pool name.
	VLAN             int    `json:"vlan,omitempty"`
	Interface        string `json:"interface,omitempty"`
	InterfaceAddress string `json:"interface_address,omitempty"`
	// Unknown names the values the device did not give (total, leased,
	// excluded, excluded_addresses, conflicts): shown as unknown, never
	// as 0.
	Unknown []string `json:"unknown,omitempty"`
}

// Statistics are the server counters V1 shows.
type Statistics struct {
	AutomaticBindings int `json:"automatic_bindings"`
	ManualBindings    int `json:"manual_bindings"`
	ExpiredBindings   int `json:"expired_bindings"`
	MalformedMessages int `json:"malformed_messages"`
}

// Binding is one active lease or one observed neighbour. IP and Detail
// (the row as read) are the V1 contract; the other fields are the row's
// columns as parsed (UI-R2-E), empty when the device did not print them or
// the row could not be read column by column (then only Detail is kept).
type Binding struct {
	IP     string `json:"ip"`
	Detail string `json:"detail"`
	// Lease ("show ip dhcp binding") columns.
	ClientID string `json:"client_id,omitempty"`
	// MAC is set only on evidence: a client identifier of hardware type 1
	// (Ethernet, 01 + six octets) or an ARP hardware address. Any other
	// client identifier is never turned into a MAC.
	MAC       string `json:"mac,omitempty"`
	MACSource string `json:"mac_source,omitempty"` // client_id_type1, arp
	Expires   string `json:"expires,omitempty"`    // as printed ("Infinite" included)
	Type      string `json:"type,omitempty"`       // Automatic, Manual, ...
	State     string `json:"state,omitempty"`      // Active, Selecting, ...
	Interface string `json:"interface,omitempty"`  // Vlan10 (L3 interface, never a switch port)
	// ARP ("show ip arp") columns: age in minutes, nil for "-" (own).
	AgeMinutes *int `json:"age_minutes,omitempty"`
	// Inactive: the device printed a lease state other than Active
	// (Selecting, Expired, ...): listed, never counted as an active lease
	// (RC.4 R02). A row without a state column is as printed.
	Inactive bool `json:"inactive,omitempty"`
}

// leaseColumns: <client-id> <expiration> <type> [<state> [<interface>]].
// Expiration is "Infinite" or "Mon DD YYYY HH:MM AM" (IOS / IOS-XE).
var leaseColumns = regexp.MustCompile(`^(\S+)\s+(Infinite|[A-Z][a-z]{2}\s+\d{1,2}\s+\d{4}\s+\d{1,2}:\d{2}(?:\s*[AP]M)?)\s+([A-Za-z]+)(?:\s+([A-Za-z]+))?(?:\s+(\S+))?\s*$`)

// clientIDContinuation: a wrapped client identifier (IOS breaks long
// identifiers over several lines of dotted hex groups).
var clientIDContinuation = regexp.MustCompile(`^\s+([0-9A-Fa-f]{1,4}(?:\.[0-9A-Fa-f]{1,4})*\.?)\s*$`)

// MACFromClientID returns the MAC of an RFC 2132 client identifier of
// hardware type 1 (01 followed by exactly six octets), else "".
func MACFromClientID(id string) string {
	hex := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(id, ".", ""), ":", ""))
	if len(hex) != 14 || !strings.HasPrefix(hex, "01") {
		return ""
	}
	for _, c := range hex {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return ""
		}
	}
	return formatMAC(hex[2:])
}

// formatMAC renders 12 hex digits as aa:bb:cc:dd:ee:ff.
func formatMAC(hex string) string {
	var b strings.Builder
	for i := 0; i < 12; i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(hex[i : i+2])
	}
	return b.String()
}

var macSeparators = strings.NewReplacer(".", "", ":", "", "-", "")

// normalizeMAC accepts aabb.ccdd.eeff, aa:bb:cc:dd:ee:ff or aa-bb-...; "" otherwise.
func normalizeMAC(s string) string {
	hex := strings.ToLower(macSeparators.Replace(s))
	if len(hex) != 12 {
		return ""
	}
	for _, c := range hex {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return ""
		}
	}
	return formatMAC(hex)
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// level is the V1 anomaly rule of a pool.
func level(util float64) string {
	switch {
	case util >= 90:
		return LevelBad
	case util >= 80:
		return LevelWarn
	}
	return LevelGood
}

// finish computes the derived fields of a pool (V1: usable = total -
// excluded, available = usable - leased, utilization = leased / usable).
func finish(p *Pool) {
	usable := p.Total - p.Excluded
	if usable < 0 {
		usable = 0
	}
	p.Available = usable - p.Leased - p.Declined
	if p.Available < 0 {
		p.Available = 0
	}
	if usable > 0 {
		p.Utilization = round1(float64(p.Leased) / float64(usable) * 100)
	}
	p.Level = level(p.Utilization)
	// R02: a value derived from a count the device did not give is
	// unknown too (never computed from a 0 stand-in).
	if slices.ContainsFunc(p.Unknown, func(k string) bool { return k == "total" || k == "leased" || k == "excluded" }) {
		for _, k := range []string{"available", "utilization"} {
			if !slices.Contains(p.Unknown, k) {
				p.Unknown = append(p.Unknown, k)
			}
		}
		p.Available, p.Utilization, p.Level = 0, 0, LevelUnknown
	}
	if p.ExcludedAddresses == nil {
		p.ExcludedAddresses = []string{}
	}
	if p.Conflicts == nil {
		p.Conflicts = []string{}
	}
}

var (
	poolStart  = regexp.MustCompile(`(?im)^\s*Pool\s+(.+?)\s*:\s*$`)
	ipv4Range  = regexp.MustCompile(`(?m)(\d{1,3}(?:\.\d{1,3}){3})\s*-\s*(\d{1,3}(?:\.\d{1,3}){3})`)
	exclusion  = regexp.MustCompile(`(?im)^\s*ip\s+dhcp\s+excluded-address\s+(\d{1,3}(?:\.\d{1,3}){3})(?:\s+(\d{1,3}(?:\.\d{1,3}){3}))?\s*$`)
	leadingIP  = regexp.MustCompile(`(?m)^\s*(\d{1,3}(?:\.\d{1,3}){3})\s+`)
	bindingRow = regexp.MustCompile(`^\s*(\d{1,3}(?:\.\d{1,3}){3})(?:\s+(.+?))?\s*$`)
	arpRow     = regexp.MustCompile(`^\s*(?:Internet|IP)\s+(\d{1,3}(?:\.\d{1,3}){3})\s+(\S+)\s+([0-9A-Fa-f.:-]{11,})\s+\S+(?:\s+(.+?))?\s*$`)
	spaces     = regexp.MustCompile(`\s+`)
	incomplete = regexp.MustCompile(`(?i)\bincomplete\b`)
)

// number reads "<label> : <n>"; ok is false when the device did not
// print it.
func number(block, label string) (int, bool) {
	m := labelRE(`(?im)^\s*` + regexp.QuoteMeta(label) + `\s*:\s*(\d+)\s*$`).FindStringSubmatch(block)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// labelREs caches the per-label patterns: the labels are a fixed set,
// and compiling one per call cost more than the match.
var labelREs sync.Map // pattern -> *regexp.Regexp

func labelRE(pattern string) *regexp.Regexp {
	if re, ok := labelREs.Load(pattern); ok {
		return re.(*regexp.Regexp)
	}
	re, _ := labelREs.LoadOrStore(pattern, regexp.MustCompile(pattern))
	return re.(*regexp.Regexp)
}

func clean(text string) string { return strings.ReplaceAll(text, "\r", "") }

// ParseCiscoPools parses the stable fields of "show ip dhcp pool".
func ParseCiscoPools(text string) []Pool {
	src := clean(text)
	starts := poolStart.FindAllStringSubmatchIndex(src, -1)
	out := []Pool{}
	for i, m := range starts {
		end := len(src)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		block := src[m[1]:end]
		p := Pool{Name: strings.TrimSpace(src[m[2]:m[3]])}
		for _, f := range []struct {
			label, key string
			dst        *int
		}{{"Total addresses", "total", &p.Total}, {"Leased addresses", "leased", &p.Leased}, {"Excluded addresses", "excluded", &p.Excluded}} {
			n, ok := number(block, f.label)
			if !ok {
				p.Unknown = append(p.Unknown, f.key)
			}
			*f.dst = n
		}
		if r := ipv4Range.FindStringSubmatch(block); r != nil {
			p.Range = r[1] + " - " + r[2]
		}
		finish(&p)
		out = append(out, p)
	}
	return out
}

// ParseCiscoConflicts parses "show ip dhcp conflict" (first-seen order).
func ParseCiscoConflicts(text string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range leadingIP.FindAllStringSubmatch(clean(text), -1) {
		a, err := netip.ParseAddr(m[1])
		if err != nil || !a.Is4() || seen[a.String()] {
			continue
		}
		seen[a.String()] = true
		out = append(out, a.String())
	}
	return out
}

func u32(a netip.Addr) uint32 {
	b := a.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func fromU32(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// ParseCiscoExcluded expands "ip dhcp excluded-address" lines, refusing
// ranges wider than 65536 addresses (V1).
func ParseCiscoExcluded(text string) []string {
	out, _ := parseCiscoExcluded(text)
	return out
}

// parseCiscoExcluded is ParseCiscoExcluded with a bound on the whole
// expansion: past MaxBindings addresses it stops and reports false, so a
// few short lines cannot make every dashboard read allocate millions of
// strings. The caller then shows the exclusions as unknown.
func parseCiscoExcluded(text string) ([]string, bool) {
	complete := true
	set := map[uint32]bool{}
	for _, m := range exclusion.FindAllStringSubmatch(clean(text), -1) {
		start, err := netip.ParseAddr(m[1])
		if err != nil || !start.Is4() {
			continue
		}
		end := start
		if m[2] != "" {
			if end, err = netip.ParseAddr(m[2]); err != nil || !end.Is4() {
				continue
			}
		}
		lo, hi := u32(start), u32(end)
		if hi < lo {
			lo, hi = hi, lo
		}
		if hi-lo > maxExclusionSpan {
			continue
		}
		for v := lo; ; v++ {
			if !set[v] && len(set) >= MaxBindings {
				complete = false
				break
			}
			set[v] = true
			if v == hi {
				break
			}
		}
		if !complete {
			break
		}
	}
	vals := make([]uint32, 0, len(set))
	for v := range set {
		vals = append(vals, v)
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		out = append(out, fromU32(v).String())
	}
	return out, complete
}

// parseRange reads "a - b".
func parseRange(r string) (uint32, uint32, bool) {
	m := keaPoolRange.FindStringSubmatch(r) // the same "a - b" pattern
	if m == nil {
		return 0, 0, false
	}
	a, err1 := netip.ParseAddr(m[1])
	b, err2 := netip.ParseAddr(m[2])
	if err1 != nil || err2 != nil || !a.Is4() || !b.Is4() {
		return 0, 0, false
	}
	return u32(a), u32(b), true
}

// AttachPoolAddresses attaches the exclusions and conflicts that fall
// inside each pool's range (V1 attach_dhcp_pool_exclusions; conflicts per
// pool drive the V1 "attention" filter).
func AttachPoolAddresses(pools []Pool, excluded, conflicts []string) {
	parse := func(list []string) []netip.Addr {
		var out []netip.Addr
		for _, s := range list {
			if a, err := netip.ParseAddr(s); err == nil && a.Is4() {
				out = append(out, a)
			}
		}
		return out
	}
	ex, cf := parse(excluded), parse(conflicts)
	for i := range pools {
		pools[i].ExcludedAddresses, pools[i].Conflicts = []string{}, []string{}
		lo, hi, ok := parseRange(pools[i].Range)
		if !ok {
			continue
		}
		for _, a := range ex {
			if v := u32(a); v >= lo && v <= hi {
				pools[i].ExcludedAddresses = append(pools[i].ExcludedAddresses, a.String())
			}
		}
		for _, a := range cf {
			if v := u32(a); v >= lo && v <= hi {
				pools[i].Conflicts = append(pools[i].Conflicts, a.String())
			}
		}
		if len(pools[i].Conflicts) > 0 && (pools[i].Level == LevelGood || pools[i].Level == LevelUnknown) {
			pools[i].Level = LevelWarn
		}
	}
}

// SVI is one switch virtual interface address of the running
// configuration ("interface VlanN" with " ip address A M [secondary]").
type SVI struct {
	VLAN      int
	Interface string
	Prefix    netip.Prefix
}

var (
	sviStart = regexp.MustCompile(`(?i)^interface\s+(Vlan(\d{1,4}))\s*$`)
	sviAddr  = regexp.MustCompile(`(?i)^\s+ip\s+address\s+(\d{1,3}(?:\.\d{1,3}){3})\s+(\d{1,3}(?:\.\d{1,3}){3})(?:\s+secondary)?\s*$`)
)

// ParseCiscoSVIs parses "show running-config | include ^interface |^ ip
// address": each address line belongs to the interface line before it
// (every interface is listed, so a routed port's address never lands on
// the SVI above it); addresses of non-VLAN interfaces are ignored.
func ParseCiscoSVIs(text string) []SVI {
	var out []SVI
	cur, vlan := "", 0
	for _, line := range strings.Split(clean(text), "\n") {
		if m := sviStart.FindStringSubmatch(strings.TrimRight(line, " ")); m != nil {
			cur = m[1]
			vlan, _ = strconv.Atoi(m[2])
			if vlan < 1 || vlan > 4094 {
				cur = ""
			}
			continue
		}
		if !strings.HasPrefix(line, " ") {
			cur = "" // another interface (or anything else) ends the block
			continue
		}
		m := sviAddr.FindStringSubmatch(line)
		if m == nil || cur == "" {
			continue
		}
		a, err1 := netip.ParseAddr(m[1])
		mask, err2 := netip.ParseAddr(m[2])
		if err1 != nil || err2 != nil || !a.Is4() || !mask.Is4() {
			continue
		}
		bits, ok := maskBits(mask)
		if !ok {
			continue
		}
		out = append(out, SVI{VLAN: vlan, Interface: cur, Prefix: netip.PrefixFrom(a, bits)})
	}
	return out
}

// maskBits converts a contiguous dotted netmask to a prefix length.
func maskBits(m netip.Addr) (int, bool) {
	v := u32(m)
	n := 0
	for v&0x80000000 != 0 {
		n++
		v <<= 1
	}
	return n, v == 0
}

// AttachPoolVLANs sets the SVI of every pool whose whole range lies in
// exactly one SVI subnet (one VLAN); otherwise the VLAN stays unknown.
func AttachPoolVLANs(pools []Pool, svis []SVI) {
	for i := range pools {
		lo, hi, ok := parseRange(pools[i].Range)
		if !ok {
			continue
		}
		var hit *SVI
		vlans := map[int]bool{}
		for j := range svis {
			p := svis[j].Prefix
			if p.Contains(fromU32(lo)) && p.Contains(fromU32(hi)) {
				vlans[svis[j].VLAN] = true
				if hit == nil {
					hit = &svis[j]
				}
			}
		}
		if hit == nil || len(vlans) != 1 {
			continue
		}
		pools[i].VLAN, pools[i].Interface = hit.VLAN, hit.Interface
		pools[i].InterfaceAddress = hit.Prefix.String()
		pools[i].Subnet = hit.Prefix.Masked().String()
	}
}

// MarkPoolsUnknown records values a failed or unsupported optional
// command left unknown for every pool.
func MarkPoolsUnknown(pools []Pool, keys ...string) {
	for i := range pools {
		for _, k := range keys {
			if !slices.Contains(pools[i].Unknown, k) {
				pools[i].Unknown = append(pools[i].Unknown, k)
			}
		}
	}
}

// ParseCiscoStatistics parses "show ip dhcp server statistics".
func ParseCiscoStatistics(text string) Statistics {
	src := clean(text)
	val := func(label string) int {
		m := labelRE(`(?im)^\s*` + regexp.QuoteMeta(label) + `\s+(\d+)\s*$`).FindStringSubmatch(src)
		if m == nil {
			return 0
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return Statistics{AutomaticBindings: val("Automatic bindings"), ManualBindings: val("Manual bindings"),
		ExpiredBindings: val("Expired bindings"), MalformedMessages: val("Malformed messages")}
}

// ParseCiscoBindings parses the active leases of "show ip dhcp binding"
// (IOS and IOS-XE layouts, wrapped client identifiers joined).
func ParseCiscoBindings(text string) []Binding {
	seen := map[string]bool{}
	out := []Binding{}
	last := -1 // index of the row a continuation line belongs to
	for _, line := range strings.Split(clean(text), "\n") {
		if m := clientIDContinuation.FindStringSubmatch(line); m != nil && last >= 0 && strings.HasSuffix(out[last].ClientID, ".") {
			b := &out[last]
			b.ClientID += m[1]
			b.Detail = strings.TrimSpace(b.Detail + " " + m[1])
			if !strings.HasSuffix(b.ClientID, ".") {
				b.MAC = MACFromClientID(b.ClientID)
				if b.MAC != "" {
					b.MACSource = "client_id_type1"
				}
			}
			continue
		}
		m := bindingRow.FindStringSubmatch(line)
		if m == nil {
			last = -1
			continue
		}
		a, err := netip.ParseAddr(m[1])
		if err != nil || !a.Is4() || seen[a.String()] {
			last = -1
			continue
		}
		seen[a.String()] = true
		detail := strings.TrimSpace(spaces.ReplaceAllString(m[2], " "))
		if len(detail) > 512 {
			detail = detail[:512]
		}
		b := Binding{IP: a.String(), Detail: detail}
		if c := leaseColumns.FindStringSubmatch(detail); c != nil {
			b.ClientID, b.Expires, b.Type, b.State, b.Interface = c[1], c[2], c[3], c[4], c[5]
			b.Inactive = b.State != "" && !strings.EqualFold(b.State, "active")
			if mac := MACFromClientID(b.ClientID); mac != "" {
				b.MAC, b.MACSource = mac, "client_id_type1"
			}
		}
		out = append(out, b)
		last = len(out) - 1
		if len(out) >= MaxBindings {
			break
		}
	}
	return out
}

// ParseCiscoARP parses complete IPv4 neighbours of "show ip arp".
func ParseCiscoARP(text string) []Binding {
	seen := map[string]bool{}
	out := []Binding{}
	for _, line := range strings.Split(clean(text), "\n") {
		if incomplete.MatchString(line) {
			continue
		}
		m := arpRow.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		a, err := netip.ParseAddr(m[1])
		if err != nil || !a.Is4() || seen[a.String()] {
			continue
		}
		seen[a.String()] = true
		detail := "ARP " + m[3]
		iface := strings.TrimSpace(spaces.ReplaceAllString(m[4], " "))
		if iface != "" {
			detail += " · " + iface
		}
		b := Binding{IP: a.String(), Detail: detail, Interface: iface}
		if mac := normalizeMAC(m[3]); mac != "" {
			b.MAC, b.MACSource = mac, "arp"
		}
		if age, err := strconv.Atoi(m[2]); err == nil && age >= 0 {
			b.AgeMinutes = &age
		}
		out = append(out, b)
		if len(out) >= MaxBindings {
			break
		}
	}
	return out
}

// unsupported matches an IOS "% Invalid input" / "% Unknown command".
var unsupported = regexp.MustCompile(`(?im)^\s*%\s*(?:Invalid input|Unknown command)`)
